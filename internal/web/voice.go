package web

// Voice builder, step V1a: gather pieces of the author's own writing
// into the writer's staging folder (see docs/voice-builder.md). Text is
// kept verbatim and no model is called here. These routes sit outside
// /api/v1/, so the API token can't reach them; only the signed-in
// author can.

import (
	"context"
	"errors"
	"html/template"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/scheff-of-staff/scheff-writer/internal/docx"
	"github.com/scheff-of-staff/scheff-writer/internal/store"
	"github.com/scheff-of-staff/scheff-writer/internal/usage"
	"github.com/scheff-of-staff/scheff-writer/internal/voiceflag"
)

const (
	maxVoiceForm  = store.MaxCandidateText + 16*1024
	maxVoiceFile  = docx.MaxFile
	voiceFetchMax = 2 * time.Minute
)

type voiceCandidateView struct {
	store.Candidate
	Size    string
	Pending []flagView // one per distinct value still to check
	Kept    int
	Clear   bool
}

type toneSampleView struct{ Name, Text string }

type flagView struct {
	Kind, Label, Match string
	Before, After      string
	Count              int // occurrences in the piece
}

var flagLabels = map[voiceflag.Kind]string{
	voiceflag.Email:        "Email",
	voiceflag.Phone:        "Phone",
	voiceflag.InternalLink: "Internal link",
	voiceflag.Pattern:      "Your pattern",
}

const flagContext = 60 // bytes of text shown either side of a hit

func (s *server) handleVoicePage(w http.ResponseWriter, r *http.Request) {
	data, err := s.voiceData()
	if err != nil {
		log.Printf("voice: candidates: %v", err)
		http.Error(w, "could not list gathered pieces", http.StatusInternalServerError)
		return
	}
	s.render(w, "voice.html", data)
}

// voiceData is everything the voice page shows. The full page and each
// in-place update render from it, so they never disagree.
func (s *server) voiceData() (map[string]any, error) {
	cands, err := s.cfg.Store.Candidates()
	if err != nil {
		return nil, err
	}
	gathered := map[string]bool{}
	views := make([]voiceCandidateView, 0, len(cands))
	total, clear := 0, 0
	for _, c := range cands {
		gathered[c.Origin+"\x00"+c.Ref] = true
		total += c.Bytes
		v := voiceCandidateView{Candidate: c, Size: kb(c.Bytes)}
		pending, kept, err := s.candidateFlags(c)
		if err != nil {
			log.Printf("voice: flags %s: %v", c.ID, err)
			v.Pending = []flagView{{Label: "Unreadable", Match: "Couldn't read the decisions for this piece."}}
		} else {
			v.Pending, v.Kept = pending, kept
			v.Clear = len(pending) == 0
		}
		if v.Clear {
			clear++
		}
		views = append(views, v)
	}
	projects, err := s.cfg.Store.List()
	if err != nil {
		log.Printf("voice: projects: %v", err)
	}
	var available []store.ProjectMeta
	for _, p := range projects {
		if !gathered["project\x00"+p.Slug] {
			available = append(available, p)
		}
	}
	toneNames, err := s.cfg.Store.ToneFileNames()
	if err != nil {
		log.Printf("voice: tone: %v", err)
	}
	var toneAvailable []string
	for _, n := range toneNames {
		if !gathered["tone\x00"+n] {
			toneAvailable = append(toneAvailable, n)
		}
	}
	voiceModel := s.voiceClient().Model
	if voiceModel == "" {
		voiceModel = "the model"
	}
	curSentence, curNever, err := s.cfg.Store.VoiceSections()
	if err != nil {
		log.Printf("voice: profile: %v", err)
	}
	profileHash, err := s.cfg.Store.ProfileHash()
	if err != nil {
		log.Printf("voice: profile hash: %v", err)
	}
	ownWords, err := s.cfg.Store.VoiceOwnWords()
	if err != nil {
		log.Printf("voice: own words: %v", err)
	}
	// The samples Transform and chat send today, for "What's my current
	// voice?" (the same newest-first order and count they use).
	var currentSamples []toneSampleView
	for i, n := range toneNames {
		if i == toneSampleLimit {
			break
		}
		text, err := s.cfg.Store.ToneSample(n)
		if err != nil {
			continue
		}
		currentSamples = append(currentSamples, toneSampleView{Name: n, Text: text})
	}
	return map[string]any{
		"CurrentSamples":  currentSamples,
		"HasVoice":        ownWords != "" || curSentence != "" || curNever != "" || len(currentSamples) > 0,
		"OwnWords":        ownWords,
		"Draft":           s.draftForPage(cands),
		"CurrentSentence": curSentence,
		"CurrentNever":    curNever,
		"ProfileHash":     profileHash,
		"CurrentTone":     toneNames,
		"VoiceModel":      voiceModel,
		"Auth":            s.cfg.Token != "",
		"Candidates":      views,
		"Count":           len(cands),
		"ClearCount":      clear,
		"Max":             store.MaxCandidates,
		"TotalSize":       kb(total),
		"Projects":        available,
		"ToneNames":       toneAvailable,
		"HasFetcher":      s.cfg.Fetcher != nil,
		"MaxPieceKB":      store.MaxCandidateText / 1024,
		"MaxUploadMB":     maxVoiceFile >> 20,
		"ProjectsTotal":   len(projects),
	}, nil
}

// Regions of the voice page that an action can update in place (see
// the {{define}} blocks in voice.html). Each is sent as an htmx
// out-of-band swap, so nothing reloads the page.
var (
	regionsAfterListChange = []string{"voice-list-head", "voice-pieces", "voice-draftbar", "voice-review", "voice-choice-project", "voice-choice-tone"}
	regionsAfterFlag       = []string{"voice-list-head", "voice-draftbar", "voice-review"}
	regionsAfterDraft      = []string{"voice-review"}
	regionsAfterSave       = []string{"voice-review", "voice-draftbar", "voice-choice-tone", "voice-current", "voice-own-words"}
	regionsAfterOwnWords   = []string{"voice-own-words", "voice-current", "voice-review"}
)

// writeRegions appends the named regions as out-of-band swaps.
func (s *server) writeRegions(w http.ResponseWriter, data map[string]any, names ...string) {
	data["OOB"] = true
	for _, n := range names {
		if err := s.tpl.ExecuteTemplate(w, n, data); err != nil {
			log.Printf("render region %s: %v", n, err)
		}
	}
	data["OOB"] = false
}

// voiceUpdate answers an action: an optional confirmation for the
// element the request targets, then the regions it changed.
func (s *server) voiceUpdate(w http.ResponseWriter, okHTML string, extra map[string]any, regions ...string) {
	data, err := s.voiceData()
	if err != nil {
		log.Printf("voice: update: %v", err)
		fragmentErr(w, "Saved, but the page couldn't refresh. Reload it.")
		return
	}
	for k, v := range extra {
		data[k] = v
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if okHTML != "" {
		fragmentOK(w, okHTML)
	}
	s.writeRegions(w, data, regions...)
}

// voiceErrAt shows an error at selector instead of the request's own
// target (used where the target is a whole piece or nothing).
func voiceErrAt(w http.ResponseWriter, selector, msg string) {
	w.Header().Set("HX-Retarget", selector)
	w.Header().Set("HX-Reswap", "innerHTML")
	fragmentErr(w, msg)
}

func pieceResult(id string) string { return "#piece-" + id + " .piece-result" }

const listResult = "#voice-list-head .list-result"

func (s *server) handleVoiceAdd(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxVoiceForm)
	if err := r.ParseForm(); err != nil {
		fragmentErr(w, "That's too much text for one piece.")
		return
	}
	kind := r.PostFormValue("kind")
	var nc store.NewCandidate
	switch kind {
	case "paste":
		nc = store.NewCandidate{Origin: "paste", Title: r.PostFormValue("title"), Text: r.PostFormValue("text")}
	case "project":
		slug, ok := formSlug(r)
		if !ok {
			fragmentErr(w, "Pick a piece from the writer.")
			return
		}
		p, err := s.cfg.Store.Load(slug)
		if err != nil {
			fragmentErr(w, "That piece isn't in the writer.")
			return
		}
		nc = store.NewCandidate{Origin: "project", Title: p.Title, Ref: slug, Text: p.Editable}
	case "tone":
		name := r.PostFormValue("name")
		text, err := s.cfg.Store.ToneSample(name)
		if err != nil {
			fragmentErr(w, "That sample isn't in the tone folder.")
			return
		}
		nc = store.NewCandidate{Origin: "tone", Title: strings.TrimSuffix(name, ".md"), Ref: name, Text: text}
	case "url":
		var msg string
		nc, msg = s.voiceFetch(r.Context(), strings.TrimSpace(r.PostFormValue("url")))
		if msg != "" {
			fragmentErr(w, msg)
			return
		}
	default:
		fragmentErr(w, "Unknown kind of piece.")
		return
	}
	s.addCandidate(w, nc)
}

// voiceFetch gets a published page through forager. It returns an
// author-facing message on failure.
func (s *server) voiceFetch(ctx context.Context, raw string) (store.NewCandidate, string) {
	if s.cfg.Fetcher == nil {
		return store.NewCandidate{}, "Adding by URL needs scheff-forager (WRITER_FORAGER_URL). Paste the text instead."
	}
	if !validSourceURL(raw) {
		return store.NewCandidate{}, "Give a full http(s) URL."
	}
	select {
	case s.sourceSem <- struct{}{}:
		defer func() { <-s.sourceSem }()
	default:
		return store.NewCandidate{}, "Another fetch is running. Try again in a moment."
	}
	ctx, cancel := context.WithTimeout(ctx, voiceFetchMax)
	defer cancel()
	ctx = usage.With(ctx, usage.Voice(""))
	doc, err := s.cfg.Fetcher.FetchOne(ctx, raw)
	if err != nil {
		log.Printf("voice: fetch: %v", err)
		return store.NewCandidate{}, "Couldn't fetch that URL: " + fetchReason(err) + ". Paste the text instead."
	}
	switch {
	case doc.MIME == "application/pdf":
		return store.NewCandidate{}, "PDFs aren't supported for voice samples. Paste the text instead."
	case strings.TrimSpace(doc.Text) == "":
		return store.NewCandidate{}, "No readable text at that URL. Paste the text instead."
	case len(strings.TrimSpace(doc.Text)) > store.MaxCandidateText:
		return store.NewCandidate{}, "That page has more than 64 KB of text. Paste the part that sounds most like you."
	}
	ref := raw
	if doc.Source.URL != "" {
		ref = doc.Source.URL
	}
	title := doc.Title
	if title == "" {
		if u, err := url.Parse(ref); err == nil {
			title = u.Hostname()
		}
	}
	return store.NewCandidate{Origin: "url", Title: title, Ref: ref, Text: doc.Text}, ""
}

func (s *server) handleVoiceUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxVoiceFile+64*1024)
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct != "multipart/form-data" {
		fragmentErr(w, "Choose a file to upload.")
		return
	}
	mr, err := r.MultipartReader()
	if err != nil {
		fragmentErr(w, "Couldn't read the upload.")
		return
	}
	var (
		name string
		data []byte
	)
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			fragmentErr(w, "Couldn't read the upload.")
			return
		}
		if part.FormName() == "file" && name == "" {
			name = part.FileName() // base name only (mime/multipart strips directories)
			data, err = io.ReadAll(io.LimitReader(part, maxVoiceFile+1))
			if err != nil {
				fragmentErr(w, "Couldn't read the upload.")
				return
			}
		}
		_ = part.Close()
	}
	if name == "" {
		fragmentErr(w, "Choose a file to upload.")
		return
	}
	if len(data) > maxVoiceFile {
		fragmentErr(w, "That file is larger than 5 MB.")
		return
	}
	ext := strings.ToLower(filepath.Ext(name))
	title := strings.TrimSuffix(name, filepath.Ext(name))
	var text string
	switch ext {
	case ".md", ".markdown", ".txt":
		if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
			fragmentErr(w, "That file isn't plain text (UTF-8). Save it as UTF-8 text and try again.")
			return
		}
		text = string(data)
	case ".docx":
		t, err := docx.Text(data)
		switch {
		case errors.Is(err, docx.ErrNotDocx):
			fragmentErr(w, "That file isn't a Word (.docx) document.")
			return
		case errors.Is(err, docx.ErrTooLarge):
			fragmentErr(w, "That document is too large.")
			return
		case errors.Is(err, docx.ErrNoText):
			fragmentErr(w, "That document has no text.")
			return
		case err != nil:
			fragmentErr(w, "Couldn't read that document.")
			return
		}
		text = t
	case ".pdf":
		fragmentErr(w, "PDFs aren't supported for voice samples. Paste the text instead.")
		return
	default:
		fragmentErr(w, "Upload a .md, .txt or .docx file.")
		return
	}
	s.addCandidate(w, store.NewCandidate{Origin: "upload", Title: title, Ref: name, Text: text})
}

func (s *server) addCandidate(w http.ResponseWriter, nc store.NewCandidate) {
	id, err := s.cfg.Store.AddCandidate(nc)
	if err != nil {
		var ce store.CandidateError
		if errors.As(err, &ce) {
			fragmentErr(w, ce.Error())
			return
		}
		log.Printf("voice: add %s: %v", nc.Origin, err)
		fragmentErr(w, "Saving the piece failed.")
		return
	}
	// Metadata only: never the text, title or link.
	log.Printf("voice: gathered %s origin=%s bytes=%d", id, nc.Origin, len(nc.Text))
	s.voiceUpdate(w, "Gathered <strong>"+template.HTMLEscapeString(strings.Join(strings.Fields(nc.Title), " "))+"</strong>.", nil, regionsAfterListChange...)
}

func (s *server) handleVoiceRemove(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		voiceErrAt(w, listResult, "Couldn't read the form.")
		return
	}
	id := r.PostFormValue("id")
	if !store.CandidateIDRe.MatchString(id) {
		voiceErrAt(w, listResult, "Unknown piece.")
		return
	}
	if err := s.cfg.Store.RemoveCandidate(id); err != nil {
		log.Printf("voice: remove %s: %v", id, err)
		voiceErrAt(w, pieceResult(id), "Removing the piece failed.")
		return
	}
	log.Printf("voice: removed %s", id)
	s.voiceUpdate(w, "", nil, regionsAfterListChange...)
}

// candidateFlags scans a piece and splits the hits into the distinct
// values still to check and the number of distinct values kept.
func (s *server) candidateFlags(c store.Candidate) ([]flagView, int, error) {
	kept, err := s.cfg.Store.KeptFlags(c.ID)
	if err != nil {
		return nil, 0, err
	}
	var pending []flagView
	seen := map[string]int{} // key -> index in pending, or -1 if kept
	keptN := 0
	for _, f := range s.cfg.VoiceScanner.Scan(c.Text) {
		k := f.Key()
		if i, ok := seen[k]; ok {
			if i >= 0 {
				pending[i].Count++
			}
			continue
		}
		if kept[k] {
			seen[k] = -1
			keptN++
			continue
		}
		seen[k] = len(pending)
		before, after := contextAround(c.Text, f.Start, f.End)
		pending = append(pending, flagView{
			Kind: string(f.Kind), Label: flagLabels[f.Kind], Match: f.Match,
			Before: before, After: after, Count: 1,
		})
	}
	return pending, keptN, nil
}

// contextAround returns up to flagContext bytes either side of a hit,
// cut on rune boundaries, on one line.
func contextAround(text string, start, end int) (string, string) {
	from := start - flagContext
	if from < 0 {
		from = 0
	}
	for from > 0 && !utf8.RuneStart(text[from]) {
		from++
	}
	to := end + flagContext
	if to > len(text) {
		to = len(text)
	}
	for to < len(text) && !utf8.RuneStart(text[to]) {
		to--
	}
	before, after := text[from:start], text[end:to]
	if from > 0 {
		before = "…" + before
	}
	if to < len(text) {
		after += "…"
	}
	oneLine := strings.NewReplacer("\r", " ", "\n", " ")
	return oneLine.Replace(before), oneLine.Replace(after)
}

// handleVoiceFlag keeps or redacts one flagged value. It only acts on
// a value the scan finds in the piece right now, so it can't be used
// to rewrite arbitrary text.
func (s *server) handleVoiceFlag(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if err := r.ParseForm(); err != nil {
		voiceErrAt(w, listResult, "Couldn't read the form.")
		return
	}
	id, kind, match, action := r.PostFormValue("id"), r.PostFormValue("kind"), r.PostFormValue("match"), r.PostFormValue("action")
	if !store.CandidateIDRe.MatchString(id) {
		voiceErrAt(w, listResult, "Unknown piece.")
		return
	}
	if !voiceflag.ValidKind(kind) || (action != "keep" && action != "redact") {
		voiceErrAt(w, pieceResult(id), "Unknown flag.")
		return
	}
	c, err := s.cfg.Store.Candidate(id)
	if err != nil {
		voiceErrAt(w, listResult, "That piece is gone. Reload the page.")
		return
	}
	want := voiceflag.Flag{Kind: voiceflag.Kind(kind), Match: match}.Key()
	found := false
	for _, f := range s.cfg.VoiceScanner.Scan(c.Text) {
		if f.Key() == want {
			found = true
			break
		}
	}
	if !found {
		voiceErrAt(w, pieceResult(id), "That flag is no longer in the piece.")
		return
	}
	if action == "keep" {
		err = s.cfg.Store.KeepFlag(id, want)
	} else {
		err = s.cfg.Store.RedactCandidate(id, match, voiceflag.Placeholder(voiceflag.Kind(kind)))
	}
	if err != nil {
		var ce store.CandidateError
		if errors.As(err, &ce) {
			voiceErrAt(w, pieceResult(id), ce.Error())
			return
		}
		log.Printf("voice: flag %s %s: %v", id, action, err)
		voiceErrAt(w, pieceResult(id), "Saving the decision failed.")
		return
	}
	// Metadata only: never the flagged value.
	log.Printf("voice: flag %s kind=%s action=%s", id, kind, action)
	s.voicePieceUpdate(w, id, regionsAfterFlag...)
}

// voicePieceUpdate re-renders one piece in place (the request's own
// target) plus the regions its change affects.
func (s *server) voicePieceUpdate(w http.ResponseWriter, id string, regions ...string) {
	data, err := s.voiceData()
	if err != nil {
		log.Printf("voice: update: %v", err)
		voiceErrAt(w, pieceResult(id), "Saved, but the page couldn't refresh. Reload it.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	for _, v := range data["Candidates"].([]voiceCandidateView) {
		if v.ID == id {
			if err := s.tpl.ExecuteTemplate(w, "voice-piece", v); err != nil {
				log.Printf("voice: render piece: %v", err)
			}
		}
	}
	s.writeRegions(w, data, regions...)
}

// handleVoiceOwnWords saves the "in my own words" section of profile.md:
// the author's own text, no model involved. Refused if the profile
// changed since the page loaded.
func (s *server) handleVoiceOwnWords(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, store.MaxVoiceSection+16*1024)
	if err := r.ParseForm(); err != nil {
		fragmentErr(w, "That's longer than 4 KB.")
		return
	}
	err := s.cfg.Store.SaveOwnWords(r.PostFormValue("profile_hash"), r.PostFormValue("own_words"))
	if err != nil {
		var ce store.CandidateError
		if errors.As(err, &ce) {
			fragmentErr(w, ce.Error())
			return
		}
		log.Printf("voice: own words: %v", err)
		fragmentErr(w, "Saving failed. Nothing was changed.")
		return
	}
	log.Printf("voice: own words saved bytes=%d", len(strings.TrimSpace(r.PostFormValue("own_words"))))
	s.voiceUpdate(w, "", map[string]any{"OwnWordsSaved": true}, regionsAfterOwnWords...)
}
