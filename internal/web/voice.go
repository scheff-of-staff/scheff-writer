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
)

const (
	maxVoiceForm  = store.MaxCandidateText + 16*1024
	maxVoiceFile  = docx.MaxFile
	voiceFetchMax = 2 * time.Minute
)

type voiceCandidateView struct {
	store.Candidate
	Size string
}

func (s *server) handleVoicePage(w http.ResponseWriter, r *http.Request) {
	cands, err := s.cfg.Store.Candidates()
	if err != nil {
		log.Printf("voice: candidates: %v", err)
		http.Error(w, "could not list gathered pieces", http.StatusInternalServerError)
		return
	}
	gathered := map[string]bool{}
	views := make([]voiceCandidateView, 0, len(cands))
	total := 0
	for _, c := range cands {
		gathered[c.Origin+"\x00"+c.Ref] = true
		total += c.Bytes
		views = append(views, voiceCandidateView{Candidate: c, Size: kb(c.Bytes)})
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
	s.render(w, "voice.html", map[string]any{
		"Auth":          s.cfg.Token != "",
		"Candidates":    views,
		"Count":         len(cands),
		"Max":           store.MaxCandidates,
		"TotalSize":     kb(total),
		"Projects":      available,
		"ToneNames":     toneAvailable,
		"HasFetcher":    s.cfg.Fetcher != nil,
		"MaxPieceKB":    store.MaxCandidateText / 1024,
		"MaxUploadMB":   maxVoiceFile >> 20,
		"ProjectsTotal": len(projects),
	})
}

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
	fragmentOK(w, "Gathered <strong>"+template.HTMLEscapeString(strings.Join(strings.Fields(nc.Title), " "))+"</strong>.", 1)
}

func (s *server) handleVoiceRemove(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		fragmentErr(w, "Couldn't read the form.")
		return
	}
	id := r.PostFormValue("id")
	if !store.CandidateIDRe.MatchString(id) {
		fragmentErr(w, "Unknown piece.")
		return
	}
	if err := s.cfg.Store.RemoveCandidate(id); err != nil {
		log.Printf("voice: remove %s: %v", id, err)
		fragmentErr(w, "Removing the piece failed.")
		return
	}
	log.Printf("voice: removed %s", id)
	fragmentOK(w, "Removed.", 1)
}
