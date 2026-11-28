package web

// Voice builder, step V1c: draft the two voice sections and select
// sample passages from the pieces that are clear of flags (see
// docs/voice-builder.md). The result is saved as a draft in the
// writer's staging folder; nothing reaches the reference folder until
// the author reviews and saves it (V1d).

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/scheff-of-staff/scheff-writer/internal/llm"
	"github.com/scheff-of-staff/scheff-writer/internal/store"
	"github.com/scheff-of-staff/scheff-writer/internal/voice"
)

const (
	draftInputBudget  = 96 * 1024  // piece text sent to the draft call
	selectInputBudget = 120 * 1024 // passage text sent to the select call
	toneBudget        = 32 * 1024  // matches the Transform/chat tone budget
	maxSamples        = 8
	maxPerPiece       = 2
	draftTimeout      = 8 * time.Minute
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

	ctx, cancel := context.WithTimeout(r.Context(), draftTimeout)
	defer cancel()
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
		ranked, err := client.SelectPassages(ctx, refs)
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
	fragmentOK(w, fmt.Sprintf("Drafted from %d piece%s.", len(pieces), plural(len(pieces))), 1)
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
	Stale         bool
	SentenceLevel []pointView
	NeverWrite    []pointView
	SamplesSize   string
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
