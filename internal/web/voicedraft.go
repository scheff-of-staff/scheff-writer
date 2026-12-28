package web

// Voice builder, step V1c: draft the two voice sections and select
// sample passages from the pieces that are clear of flags (see
// docs/voice-builder.md). The result is saved as a draft in the
// writer's staging folder; nothing reaches the reference folder until
// the author reviews and saves it (V1d).

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/scheff-of-staff/scheff-writer/internal/llm"
	"github.com/scheff-of-staff/scheff-writer/internal/store"
	"github.com/scheff-of-staff/scheff-writer/internal/usage"
	"github.com/scheff-of-staff/scheff-writer/internal/voice"
)

const (
	draftInputBudget  = 96 * 1024  // piece text sent to the draft call
	selectInputBudget = 120 * 1024 // passage text sent to the select call
	toneBudget        = 32 * 1024  // matches the Transform/chat tone budget
	maxSamples        = 8
	maxPerPiece       = 2
	draftTimeout      = 8 * time.Minute
	profileSendLimit  = 4 * 1024 // Transform and chat send the first 4 KB of profile.md
)

// voiceClient is the model client for the voice builder: the writer's
// client with WRITER_VOICE_MODEL when set.
func (s *server) voiceClient() llm.Client {
	c := *s.cfg.LLM
	if s.cfg.VoiceModel != "" {
		c.Model = s.cfg.VoiceModel
	}
	return c
}

// clearCandidates returns the gathered pieces with nothing left to
// check. A piece whose decisions can't be read is treated as not clear.
func (s *server) clearCandidates() ([]store.Candidate, error) {
	cands, err := s.cfg.Store.Candidates()
	if err != nil {
		return nil, err
	}
	var out []store.Candidate
	for _, c := range cands {
		pending, _, err := s.candidateFlags(c)
		if err == nil && len(pending) == 0 {
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *server) handleVoiceDraft(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(draftTimeout + time.Minute))

	select {
	case s.draftSem <- struct{}{}:
		defer func() { <-s.draftSem }()
	default:
		fragmentErr(w, "A draft is already running. Wait for it to finish.")
		return
	}

	pieces, err := s.clearCandidates()
	if err != nil {
		log.Printf("voice: draft: candidates: %v", err)
		fragmentErr(w, "Couldn't read the gathered pieces.")
		return
	}
	if len(pieces) == 0 {
		fragmentErr(w, "No piece is clear yet. Keep or redact the flags first.")
		return
	}
	client := s.voiceClient()

	// Draft: every clear piece, sharing the input budget.
	labelOf := map[string]string{} // candidate ID -> P label
	idOf := map[string]string{}    // P label -> candidate ID
	sizes := make([]int, len(pieces))
	for i, c := range pieces {
		sizes[i] = len(c.Text)
	}
	shares := voice.FairShare(sizes, draftInputBudget)
	req := llm.DraftVoiceRequest{}
	for i, c := range pieces {
		l := "P" + strconv.Itoa(i+1)
		labelOf[c.ID], idOf[l] = l, c.ID
		req.Pieces = append(req.Pieces, llm.VoicePiece{Label: l, Title: c.Title, Text: cutRunes(c.Text, shares[i])})
	}
	req.CurrentSentence, req.CurrentNever, err = s.cfg.Store.VoiceSections()
	if err != nil {
		log.Printf("voice: draft: profile: %v", err)
	}
	if req.OwnWords, err = s.cfg.Store.VoiceOwnWords(); err != nil {
		log.Printf("voice: draft: own words: %v", err)
	}

	ctx, cancel := context.WithTimeout(r.Context(), draftTimeout)
	defer cancel()
	ctx = usage.With(ctx, usage.Voice(usage.StageVoiceDraft))
	d, err := client.DraftVoice(ctx, req)
	if err != nil {
		log.Printf("voice: draft: model=%s: %v", client.Model, err)
		fragmentErr(w, "Drafting failed: "+errClause(err))
		return
	}

	// Select: passages from every piece, spread fairly, then packed.
	groups := make([][]voice.Passage, 0, len(pieces))
	n := 0
	for _, c := range pieces {
		ps := voice.Split(c.ID, c.Text)
		for i := range ps {
			n++
			ps[i].ID = "S" + strconv.Itoa(n)
		}
		groups = append(groups, ps)
	}
	offered := voice.RoundRobin(groups, selectInputBudget)
	var samples []store.VoiceSample
	if len(offered) > 0 {
		refs := make([]llm.PassageRef, len(offered))
		for i, p := range offered {
			refs[i] = llm.PassageRef{Label: p.ID, Piece: labelOf[p.CandidateID], Text: p.Text}
		}
		ranked, err := client.SelectPassages(usage.WithStage(ctx, usage.StageVoiceSelect), refs)
		if err != nil {
			log.Printf("voice: select: model=%s: %v", client.Model, err)
			fragmentErr(w, "Choosing passages failed: "+errClause(err))
			return
		}
		order := make([]string, len(ranked))
		reason := map[string]string{}
		for i, rp := range ranked {
			order[i], reason[rp.Label] = rp.Label, rp.Reason
		}
		byID := map[string]store.Candidate{}
		for _, c := range pieces {
			byID[c.ID] = c
		}
		for _, p := range voice.Pack(order, offered, toneBudget, maxSamples, maxPerPiece) {
			c := byID[p.CandidateID]
			samples = append(samples, store.VoiceSample{
				CandidateID: c.ID, Title: c.Title, Origin: c.Origin, Ref: c.Ref, Text: p.Text, Reason: reason[p.ID],
			})
		}
	}

	draft := &store.VoiceDraft{
		Created:       time.Now().UTC(),
		Model:         client.Model,
		SentenceLevel: toPoints(d.SentenceLevel, idOf),
		NeverWrite:    toPoints(d.NeverWrite, idOf),
		Samples:       samples,
	}
	for _, c := range pieces {
		draft.Basis = append(draft.Basis, store.VoiceBasis{CandidateID: c.ID, Hash: store.CandidateHash(c.Text)})
	}
	if err := s.cfg.Store.SaveVoiceDraft(draft); err != nil {
		log.Printf("voice: draft: save: %v", err)
		fragmentErr(w, "Saving the draft failed.")
		return
	}
	// Metadata only.
	log.Printf("voice: drafted model=%s pieces=%d bullets=%d+%d passages=%d samples=%d in=%d out=%d ms=%d",
		client.Model, len(pieces), len(d.SentenceLevel), len(d.NeverWrite), len(offered), len(samples),
		d.InputTokens, d.OutputTokens, d.Elapsed.Milliseconds())
	s.voiceUpdate(w, fmt.Sprintf("Drafted from %d piece%s. Review it below.", len(pieces), plural(len(pieces))), nil, regionsAfterDraft...)
}

func toPoints(bs []llm.VoiceBullet, idOf map[string]string) []store.VoicePoint {
	out := make([]store.VoicePoint, 0, len(bs))
	for _, b := range bs {
		p := store.VoicePoint{Text: b.Text}
		for _, l := range b.Pieces {
			if id, ok := idOf[l]; ok {
				p.Pieces = append(p.Pieces, id)
			}
		}
		out = append(out, p)
	}
	return out
}

// draftView is the draft as the page shows it.
type draftView struct {
	*store.VoiceDraft
	Stale            bool
	SentenceLevel    []pointView
	NeverWrite       []pointView
	SamplesSize      string
	ProposedSentence string // editable Markdown on the review page
	ProposedNever    string
	CreatedStamp     string // echoed back on save
}

type pointView struct {
	Text    string
	Sources []string // titles of the pieces behind it
}

func (s *server) draftForPage(cands []store.Candidate) *draftView {
	d, err := s.cfg.Store.VoiceDraft()
	if err != nil {
		log.Printf("voice: draft unreadable: %v", err)
		return nil
	}
	if d == nil {
		return nil
	}
	titles := map[string]string{}
	for _, c := range cands {
		titles[c.ID] = c.Title
	}
	v := &draftView{VoiceDraft: d}
	view := func(ps []store.VoicePoint) []pointView {
		out := make([]pointView, 0, len(ps))
		for _, p := range ps {
			pv := pointView{Text: p.Text}
			for _, id := range p.Pieces {
				if t, ok := titles[id]; ok {
					pv.Sources = append(pv.Sources, t)
				} else {
					pv.Sources = append(pv.Sources, "a removed piece")
				}
			}
			out = append(out, pv)
		}
		return out
	}
	v.SentenceLevel, v.NeverWrite = view(d.SentenceLevel), view(d.NeverWrite)
	v.ProposedSentence, v.ProposedNever = bulletLines(v.SentenceLevel), bulletLines(v.NeverWrite)
	v.CreatedStamp = d.Created.Format(time.RFC3339Nano)
	total := 0
	for _, smp := range d.Samples {
		total += len(smp.Text)
	}
	v.SamplesSize = kb(total)

	// Stale when the clear set or any of its texts changed since.
	clear, err := s.clearCandidates()
	if err != nil {
		v.Stale = true
		return v
	}
	now := map[string]string{}
	for _, c := range clear {
		now[c.ID] = store.CandidateHash(c.Text)
	}
	if len(now) != len(d.Basis) {
		v.Stale = true
	}
	for _, b := range d.Basis {
		if now[b.CandidateID] != b.Hash {
			v.Stale = true
		}
	}
	return v
}

// cutRunes truncates s to at most n bytes on a rune boundary.
func cutRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n]
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// bulletLines renders drafted points as the Markdown list the author
// edits on the review page.
func bulletLines(ps []pointView) string {
	lines := make([]string, len(ps))
	for i, p := range ps {
		lines[i] = "- " + p.Text
	}
	return strings.Join(lines, "\n")
}

// handleVoiceSave applies a reviewed draft: the edited voice sections
// from the form, and the ticked samples taken from the saved draft
// (never from the form). It is the only route that writes to the
// reference folder.
func (s *server) handleVoiceSave(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 3*store.MaxVoiceSection+16*1024)
	if err := r.ParseForm(); err != nil {
		voiceErrAt(w, "#review .save-result", "The voice sections are too long.")
		return
	}
	d, err := s.cfg.Store.VoiceDraft()
	if err != nil || d == nil {
		voiceErrAt(w, "#review .save-result", "There's no draft to save. Draft your voice first.")
		return
	}
	if r.PostFormValue("draft_created") != d.Created.Format(time.RFC3339Nano) {
		voiceErrAt(w, "#review .save-result", "A newer draft exists. Reload the page and review that one.")
		return
	}
	cands, err := s.cfg.Store.Candidates()
	if err != nil {
		voiceErrAt(w, "#review .save-result", "Couldn't read the gathered pieces.")
		return
	}
	if v := s.draftForPage(cands); v == nil || v.Stale {
		voiceErrAt(w, "#review .save-result", "This draft is out of date. Redraft before saving.")
		return
	}

	picked := map[int]bool{}
	var samples []store.NewToneSample
	for _, raw := range r.PostForm["sample"] {
		i, err := strconv.Atoi(raw)
		if err != nil || i < 0 || i >= len(d.Samples) || picked[i] {
			continue
		}
		picked[i] = true
	}
	for i, smp := range d.Samples {
		if picked[i] {
			samples = append(samples, store.NewToneSample{Title: smp.Title, Origin: smp.Origin, Ref: smp.Ref, Text: smp.Text})
		}
	}

	res, err := s.cfg.Store.SaveVoice(store.SaveVoiceRequest{
		ExpectProfileHash: r.PostFormValue("profile_hash"),
		Sentence:          r.PostFormValue("sentence"),
		Never:             r.PostFormValue("never"),
		Samples:           samples,
	})
	if err != nil {
		var ce store.CandidateError
		if errors.As(err, &ce) {
			voiceErrAt(w, "#review .save-result", ce.Error())
			return
		}
		log.Printf("voice: save: %v", err)
		voiceErrAt(w, "#review .save-result", "Saving failed. Nothing was changed.")
		return
	}
	if err := s.cfg.Store.ClearVoiceDraft(); err != nil {
		log.Printf("voice: save: clear draft: %v", err)
	}
	// Metadata only.
	log.Printf("voice: saved samples=%d archived=%d profile_bytes=%d", res.Written, res.Archived, res.ProfileBytes)

	msg := "Transform and chat now use your new voice."
	if res.Archived > 0 {
		msg += fmt.Sprintf(" %d earlier sample%s moved to %s.", res.Archived, plural(res.Archived), template.HTMLEscapeString(res.ArchiveDir))
	}
	if res.ProfileBytes > profileSendLimit {
		msg += fmt.Sprintf(" Note: your profile is now %s and only the first 4 KB is sent to the model.", kb(res.ProfileBytes))
	}
	s.voiceUpdate(w, "", map[string]any{"Saved": template.HTML(msg)}, regionsAfterSave...)
}
