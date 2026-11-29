package web

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/scheff-of-staff/scheff-writer/internal/llm"
	"github.com/scheff-of-staff/scheff-writer/internal/store"
	"github.com/scheff-of-staff/scheff-writer/internal/voiceflag"
)

func (e *env) candidates() []store.Candidate {
	e.t.Helper()
	list, err := e.st.Candidates()
	if err != nil {
		e.t.Fatal(err)
	}
	return list
}

func (e *env) upload(filename string, data []byte) *httptest.ResponseRecorder {
	e.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		e.t.Fatal(err)
	}
	_, _ = fw.Write(data)
	_ = mw.Close()
	return e.do("POST", "/api/voice/upload", &body, mw.FormDataContentType())
}

func isErr(rec *httptest.ResponseRecorder) bool {
	return strings.Contains(rec.Body.String(), "form-result err")
}

func TestVoicePageNeedsAuth(t *testing.T) {
	e := newEnv(t)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, httptest.NewRequest("GET", "/voice", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestVoiceRoutesRefuseAPIToken(t *testing.T) {
	root := t.TempDir()
	st := store.New(root)
	apiToken := "api-token-0123456789abcdef"
	h, err := New(Config{Store: st, LLM: llm.New("", "", ""), Token: testToken, APIToken: apiToken})
	if err != nil {
		t.Fatal(err)
	}
	for _, rt := range []struct{ method, path string }{
		{"GET", "/voice"},
		{"POST", "/api/voice/add"},
		{"POST", "/api/voice/upload"},
		{"POST", "/api/voice/remove"},
		{"POST", "/api/voice/flag"},
		{"POST", "/api/voice/draft"},
		{"POST", "/api/voice/save"},
		{"POST", "/api/voice/own-words"},
	} {
		req := httptest.NewRequest(rt.method, rt.path, strings.NewReader("kind=paste&text=x"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", "Bearer "+apiToken)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		// Pages redirect to sign-in; API routes answer 401.
		refused := rec.Code == http.StatusUnauthorized ||
			(rt.method == "GET" && rec.Code == http.StatusSeeOther && strings.HasPrefix(rec.Header().Get("Location"), "/login"))
		if !refused {
			t.Errorf("%s %s with the API token = %d", rt.method, rt.path, rec.Code)
		}
	}
	if list, _ := st.Candidates(); len(list) != 0 {
		t.Fatal("the API token wrote a candidate")
	}
}

func TestVoiceRefusesCrossOrigin(t *testing.T) {
	e := newEnv(t)
	req := httptest.NewRequest("POST", "/api/voice/add", strings.NewReader("kind=paste&text=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("code = %d", rec.Code)
	}
}

func TestVoicePageListsCandidatesAndChoices(t *testing.T) {
	e := newEnv(t)
	if _, err := e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "Gathered <b>piece</b>", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	tone := filepath.Join(e.root, "06_Reference", "tone")
	_ = os.MkdirAll(tone, 0o755)
	_ = os.WriteFile(filepath.Join(tone, "sample-one.md"), []byte("Sample."), 0o644)

	rec := e.do("GET", "/voice", nil, "")
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Gathered &lt;b&gt;piece&lt;/b&gt;", "My Piece", "sample-one.md"} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(body, "<b>piece</b>") {
		t.Error("candidate title not escaped")
	}
}

func TestVoiceAddPaste(t *testing.T) {
	e := newEnv(t)
	rec := e.form("/api/voice/add", url.Values{"kind": {"paste"}, "title": {"My essay"}, "text": {"Para one.\n\nPara two."}})
	if isErr(rec) {
		t.Fatalf("error: %s", rec.Body)
	}
	list := e.candidates()
	if len(list) != 1 || list[0].Origin != "paste" || list[0].Title != "My essay" || list[0].Text != "Para one.\n\nPara two." {
		t.Fatalf("candidates = %+v", list)
	}
}

func TestVoiceAddPasteEmptyAndTooLong(t *testing.T) {
	e := newEnv(t)
	if rec := e.form("/api/voice/add", url.Values{"kind": {"paste"}, "text": {"  "}}); !isErr(rec) {
		t.Fatalf("empty paste accepted: %s", rec.Body)
	}
	long := strings.Repeat("a", store.MaxCandidateText+1)
	if rec := e.form("/api/voice/add", url.Values{"kind": {"paste"}, "text": {long}}); !isErr(rec) {
		t.Fatalf("oversize paste accepted")
	}
	if n := len(e.candidates()); n != 0 {
		t.Fatalf("candidates = %d", n)
	}
}

func TestVoiceAddProject(t *testing.T) {
	e := newEnv(t)
	if _, err := e.st.SaveBody("my-piece", "# My Piece\n\nThe body I wrote.", "manual"); err != nil {
		t.Fatal(err)
	}
	rec := e.form("/api/voice/add", url.Values{"kind": {"project"}, "slug": {"my-piece"}})
	if isErr(rec) {
		t.Fatalf("error: %s", rec.Body)
	}
	list := e.candidates()
	if len(list) != 1 || list[0].Origin != "project" || list[0].Ref != "my-piece" || list[0].Title != "My Piece" ||
		list[0].Text != "# My Piece\n\nThe body I wrote." {
		t.Fatalf("candidates = %+v", list)
	}
	if rec := e.form("/api/voice/add", url.Values{"kind": {"project"}, "slug": {"my-piece"}}); !isErr(rec) {
		t.Fatal("duplicate project accepted")
	}
	for _, slug := range []string{"missing", "../etc", ""} {
		if rec := e.form("/api/voice/add", url.Values{"kind": {"project"}, "slug": {slug}}); !isErr(rec) {
			t.Errorf("slug %q accepted", slug)
		}
	}
}

func TestVoiceAddTone(t *testing.T) {
	e := newEnv(t)
	tone := filepath.Join(e.root, "06_Reference", "tone")
	_ = os.MkdirAll(tone, 0o755)
	_ = os.WriteFile(filepath.Join(tone, "a-sample.md"), []byte("---\nsource: x\n---\n\nSample body."), 0o644)
	rec := e.form("/api/voice/add", url.Values{"kind": {"tone"}, "name": {"a-sample.md"}})
	if isErr(rec) {
		t.Fatalf("error: %s", rec.Body)
	}
	list := e.candidates()
	if len(list) != 1 || list[0].Origin != "tone" || list[0].Ref != "a-sample.md" || list[0].Text != "Sample body." {
		t.Fatalf("candidates = %+v", list)
	}
	for _, name := range []string{"../profile.md", "README.md", "missing.md"} {
		if rec := e.form("/api/voice/add", url.Values{"kind": {"tone"}, "name": {name}}); !isErr(rec) {
			t.Errorf("tone %q accepted", name)
		}
	}
}

func TestVoiceAddURL(t *testing.T) {
	f := &fakeFetcher{doc: htmlDoc("https://example.org/final", "Readable page text.")}
	e := newSourceEnv(t, f)
	rec := e.form("/api/voice/add", url.Values{"kind": {"url"}, "url": {"https://example.org/post"}})
	if isErr(rec) {
		t.Fatalf("error: %s", rec.Body)
	}
	if f.url != "https://example.org/post" {
		t.Fatalf("fetched %q", f.url)
	}
	list := e.candidates()
	if len(list) != 1 || list[0].Origin != "url" || list[0].Ref != "https://example.org/final" ||
		list[0].Title != "Page" || list[0].Text != "Readable page text." {
		t.Fatalf("candidates = %+v", list)
	}
	if e.model.calls != 0 {
		t.Fatal("gathering a URL called the model")
	}
}

func TestVoiceAddURLRefusals(t *testing.T) {
	cases := map[string]struct {
		f   *fakeFetcher
		url string
	}{
		"not http":   {&fakeFetcher{doc: htmlDoc("https://x", "t")}, "file:///etc/passwd"},
		"fetch fail": {&fakeFetcher{err: errors.New("fetch failed: 404")}, "https://example.org/a"},
		"pdf":        {&fakeFetcher{doc: pdfDoc("https://example.org/a.pdf", []byte("%PDF-1.7"), false)}, "https://example.org/a.pdf"},
		"no text":    {&fakeFetcher{doc: htmlDoc("https://example.org/a", "  ")}, "https://example.org/a"},
		"too long":   {&fakeFetcher{doc: htmlDoc("https://example.org/a", strings.Repeat("w", store.MaxCandidateText+1))}, "https://example.org/a"},
	}
	for name, c := range cases {
		e := newSourceEnv(t, c.f)
		if rec := e.form("/api/voice/add", url.Values{"kind": {"url"}, "url": {c.url}}); !isErr(rec) {
			t.Errorf("%s: accepted", name)
		}
		if n := len(e.candidates()); n != 0 {
			t.Errorf("%s: %d candidates written", name, n)
		}
	}
}

func TestVoiceAddURLWithoutForager(t *testing.T) {
	e := newEnv(t)
	rec := e.form("/api/voice/add", url.Values{"kind": {"url"}, "url": {"https://example.org/a"}})
	if !isErr(rec) || !strings.Contains(rec.Body.String(), "forager") {
		t.Fatalf("body = %s", rec.Body)
	}
}

func TestVoiceAddUnknownKind(t *testing.T) {
	e := newEnv(t)
	if rec := e.form("/api/voice/add", url.Values{"kind": {"email"}, "text": {"x"}}); !isErr(rec) {
		t.Fatal("unknown kind accepted")
	}
}

func docxBytes(t *testing.T, paragraphs ...string) []byte {
	t.Helper()
	var xml strings.Builder
	xml.WriteString(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`)
	for _, p := range paragraphs {
		xml.WriteString(`<w:p><w:r><w:t>` + p + `</w:t></w:r></w:p>`)
	}
	xml.WriteString(`</w:body></w:document>`)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("word/document.xml")
	_, _ = w.Write([]byte(xml.String()))
	_ = zw.Close()
	return buf.Bytes()
}

func TestVoiceUploadFormats(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		name string
		data []byte
		want string
	}{
		{"essay.md", []byte("# Essay\n\nMarkdown body."), "# Essay\n\nMarkdown body."},
		{"notes.TXT", []byte("Plain text\r\nnotes."), "Plain text\nnotes."},
		{"letter.docx", docxBytes(t, "Dear reader,", "A Word document."), "Dear reader,\n\nA Word document."},
	} {
		rec := e.upload(c.name, c.data)
		if isErr(rec) {
			t.Fatalf("%s: %s", c.name, rec.Body)
		}
		var got *store.Candidate
		for _, cand := range e.candidates() {
			if cand.Ref == c.name {
				got = &cand
			}
		}
		if got == nil || got.Origin != "upload" || got.Text != c.want {
			t.Fatalf("%s: candidate = %+v", c.name, got)
		}
	}
	titles := map[string]bool{}
	for _, c := range e.candidates() {
		titles[c.Title] = true
	}
	for _, want := range []string{"essay", "notes", "letter"} {
		if !titles[want] {
			t.Errorf("missing title %q in %v", want, titles)
		}
	}
}

func TestVoiceUploadRefusals(t *testing.T) {
	e := newEnv(t)
	cases := map[string][]byte{
		"report.pdf":     []byte("%PDF-1.7"),
		"image.png":      {0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a},
		"renamed.docx":   []byte("this is not a zip"),
		"binary.txt":     {'o', 'k', 0x00, 0x01},
		"latin1.md":      []byte("caf\xe9"),
		"huge.md":        bytes.Repeat([]byte("a"), store.MaxCandidateText+1),
		"noextension":    []byte("text"),
		"../../evil.txt": []byte("text"),
	}
	for name, data := range cases {
		if rec := e.upload(name, data); !isErr(rec) {
			if name == "../../evil.txt" {
				// Accepted only if the name was reduced to a safe title.
				list := e.candidates()
				if len(list) != 1 || strings.Contains(list[0].Title, "/") {
					t.Errorf("%s: unsafe title %+v", name, list)
				}
				_ = e.st.RemoveCandidate(list[0].ID)
				continue
			}
			t.Errorf("%s: accepted", name)
		}
	}
	if n := len(e.candidates()); n != 0 {
		t.Fatalf("%d candidates written", n)
	}
}

func TestVoiceRemove(t *testing.T) {
	e := newEnv(t)
	id, _ := e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "p", Text: "x"})
	if rec := e.form("/api/voice/remove", url.Values{"id": {"../../06_Reference/profile"}}); !isErr(rec) {
		t.Fatal("bad id accepted")
	}
	if rec := e.form("/api/voice/remove", url.Values{"id": {id}}); isErr(rec) {
		t.Fatalf("error: %s", rec.Body)
	}
	if n := len(e.candidates()); n != 0 {
		t.Fatalf("%d candidates left", n)
	}
}

// --- V1b: flags -----------------------------------------------------

func newVoiceEnv(t *testing.T, patterns ...string) *env {
	t.Helper()
	root := t.TempDir()
	st := store.New(root)
	sc, err := voiceflag.NewScanner(patterns)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(Config{Store: st, LLM: llm.New("", "", ""), Token: testToken, VoiceScanner: sc})
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, root: root, st: st, h: h}
}

const flaggedText = "Reach me at jo@example.org or +1 (416) 555-0199.\n\nThe runbook is at http://wiki.corp/db. Acme Corp approved it."

func (e *env) flag(id, kind, match, action string) *httptest.ResponseRecorder {
	return e.form("/api/voice/flag", url.Values{"id": {id}, "kind": {kind}, "match": {match}, "action": {action}})
}

func TestVoicePageShowsFlagsInContext(t *testing.T) {
	e := newVoiceEnv(t, `acme corp`)
	_, _ = e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "Flagged", Text: flaggedText})
	_, _ = e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "Clean", Text: "Nothing private here."})
	body := e.do("GET", "/voice", nil, "").Body.String()
	for _, want := range []string{
		"4 to check", "Clear",
		"jo@example.org", "(416) 555-0199", "http://wiki.corp/db", "Acme Corp",
		"Reach me at ", // context before the first hit
		`name="action" value="keep"`, `name="action" value="redact"`,
		"1 of 2 pieces clear",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestVoiceFlagKeep(t *testing.T) {
	e := newVoiceEnv(t)
	id, _ := e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "p", Text: "Mail jo@example.org. Again: jo@example.org."})
	if rec := e.flag(id, "email", "jo@example.org", "keep"); isErr(rec) {
		t.Fatalf("error: %s", rec.Body)
	}
	kept, _ := e.st.KeptFlags(id)
	if !kept[voiceflag.Flag{Kind: voiceflag.Email, Match: "jo@example.org"}.Key()] {
		t.Fatalf("kept = %v", kept)
	}
	c, _ := e.st.Candidate(id)
	if c.Text != "Mail jo@example.org. Again: jo@example.org." {
		t.Fatalf("keep changed the text: %q", c.Text)
	}
	body := e.do("GET", "/voice", nil, "").Body.String()
	if !strings.Contains(body, "1 of 1 pieces clear") || !strings.Contains(body, "1 kept") {
		t.Fatalf("page after keep doesn't show the piece as clear")
	}
}

func TestVoiceFlagRedact(t *testing.T) {
	e := newVoiceEnv(t, `acme corp`)
	id, _ := e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "p", Text: flaggedText})
	for _, f := range []struct{ kind, match string }{
		{"email", "jo@example.org"}, {"phone", "+1 (416) 555-0199"}, {"internal-link", "http://wiki.corp/db"}, {"pattern", "Acme Corp"},
	} {
		if rec := e.flag(id, f.kind, f.match, "redact"); isErr(rec) {
			t.Fatalf("%s: %s", f.kind, rec.Body)
		}
	}
	c, _ := e.st.Candidate(id)
	want := "Reach me at [email] or [phone].\n\nThe runbook is at [internal link]. [redacted] approved it."
	if c.Text != want {
		t.Fatalf("text = %q", c.Text)
	}
}

func TestVoiceFlagRefusesWhatTheScanDidntFind(t *testing.T) {
	e := newVoiceEnv(t)
	id, _ := e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "p", Text: "Mail jo@example.org about the plan."})
	cases := map[string][4]string{
		"not a flag":     {id, "email", "the plan", "redact"},
		"wrong kind":     {id, "phone", "jo@example.org", "keep"},
		"unknown kind":   {id, "name", "jo@example.org", "keep"},
		"unknown action": {id, "email", "jo@example.org", "delete"},
		"bad id":         {"../../06_Reference/profile", "email", "jo@example.org", "keep"},
		"missing piece":  {"2026-11-15-120000-00000000", "email", "jo@example.org", "keep"},
	}
	for name, c := range cases {
		if rec := e.flag(c[0], c[1], c[2], c[3]); !isErr(rec) {
			t.Errorf("%s: accepted", name)
		}
	}
	c, _ := e.st.Candidate(id)
	if c.Text != "Mail jo@example.org about the plan." {
		t.Fatalf("text changed: %q", c.Text)
	}
	if kept, _ := e.st.KeptFlags(id); len(kept) != 0 {
		t.Fatalf("kept = %v", kept)
	}
}

func TestVoiceScannerDefaultsWhenUnset(t *testing.T) {
	e := newEnv(t) // no VoiceScanner configured: built-in checks still run
	_, _ = e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "p", Text: "jo@example.org"})
	if body := e.do("GET", "/voice", nil, "").Body.String(); !strings.Contains(body, "1 to check") {
		t.Fatal("built-in checks didn't run without a configured scanner")
	}
}

// --- V1c: draft and select ------------------------------------------

// voiceModel answers the draft and select calls differently and keeps
// every request it saw.
type voiceModel struct {
	draft, sel string
	reqs       []map[string]any
	users      []string
	status     int
}

func (m *voiceModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req map[string]any
	_ = json.NewDecoder(r.Body).Decode(&req)
	m.reqs = append(m.reqs, req)
	msgs, _ := req["messages"].([]any)
	sys, user := "", ""
	if len(msgs) == 2 {
		sys, _ = msgs[0].(map[string]any)["content"].(string)
		user, _ = msgs[1].(map[string]any)["content"].(string)
	}
	m.users = append(m.users, user)
	if m.status != 0 {
		w.WriteHeader(m.status)
		_, _ = w.Write([]byte(`{"error":"upstream down"}`))
		return
	}
	content := m.draft
	if strings.Contains(sys, "pick passages") {
		content = m.sel
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []map[string]any{{"message": map[string]any{"content": content}}},
		"usage":   map[string]any{"prompt_tokens": 100, "completion_tokens": 20},
	})
}

func newDraftEnv(t *testing.T, m *voiceModel, voiceModelName string) *env {
	t.Helper()
	root := t.TempDir()
	st := store.New(root)
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	h, err := New(Config{Store: st, LLM: llm.New(srv.URL, "k", "everyday-model"), Token: testToken, VoiceModel: voiceModelName})
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, root: root, st: st, h: h}
}

var longPiece = strings.Repeat("Short sentences win. Long ones need a reason to exist, and most don't have one. ", 12)

const okDraft = `{"sentence_level":[{"text":"Short declarative sentences.","pieces":["P1"]}],"never_write":[{"text":"No corporate filler.","pieces":["P1","P2"]}]}`
const okSelect = `{"ranked":[{"id":"S1","reason":"Dry and direct."}]}`

func TestVoiceDraftUsesOnlyClearPiecesAndVoiceModel(t *testing.T) {
	m := &voiceModel{draft: okDraft, sel: okSelect}
	e := newDraftEnv(t, m, "voice-model")
	clearID, _ := e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "Clear one", Text: longPiece})
	_, _ = e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "Flagged", Text: "SECRET-FLAGGED piece, mail jo@example.org about it. " + longPiece})

	rec := e.form("/api/voice/draft", url.Values{})
	if isErr(rec) {
		t.Fatalf("error: %s", rec.Body)
	}
	if len(m.reqs) != 2 {
		t.Fatalf("model calls = %d", len(m.reqs))
	}
	for i, req := range m.reqs {
		if req["model"] != "voice-model" {
			t.Errorf("call %d model = %v", i, req["model"])
		}
		if strings.Contains(m.users[i], "SECRET-FLAGGED") {
			t.Errorf("call %d sent a piece with unchecked flags", i)
		}
	}
	d, err := e.st.VoiceDraft()
	if err != nil || d == nil {
		t.Fatalf("draft = %v, err = %v", d, err)
	}
	if d.Model != "voice-model" || len(d.SentenceLevel) != 1 || d.SentenceLevel[0].Pieces[0] != clearID {
		t.Fatalf("draft = %+v", d)
	}
	if len(d.NeverWrite) != 1 || len(d.NeverWrite[0].Pieces) != 1 {
		t.Fatalf("unknown piece label kept: %+v", d.NeverWrite)
	}
	if len(d.Samples) != 1 || d.Samples[0].CandidateID != clearID || d.Samples[0].Reason != "Dry and direct." {
		t.Fatalf("samples = %+v", d.Samples)
	}
	if !strings.Contains(longPiece, d.Samples[0].Text) {
		t.Fatal("sample text isn't verbatim from the piece")
	}
	if len(d.Basis) != 1 || d.Basis[0].CandidateID != clearID {
		t.Fatalf("basis = %+v", d.Basis)
	}
	if _, err := os.Stat(filepath.Join(e.root, "06_Reference")); !os.IsNotExist(err) {
		t.Fatal("drafting touched the reference folder")
	}
}

func TestVoiceDraftFallsBackToWriterModel(t *testing.T) {
	m := &voiceModel{draft: okDraft, sel: okSelect}
	e := newDraftEnv(t, m, "")
	_, _ = e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "c", Text: longPiece})
	if rec := e.form("/api/voice/draft", url.Values{}); isErr(rec) {
		t.Fatalf("error: %s", rec.Body)
	}
	if m.reqs[0]["model"] != "everyday-model" {
		t.Fatalf("model = %v", m.reqs[0]["model"])
	}
}

func TestVoiceDraftSendsCurrentSections(t *testing.T) {
	m := &voiceModel{draft: okDraft, sel: okSelect}
	e := newDraftEnv(t, m, "")
	ref := filepath.Join(e.root, "06_Reference")
	_ = os.MkdirAll(ref, 0o755)
	_ = os.WriteFile(filepath.Join(ref, "profile.md"), []byte("# Profile\n\n## Voice — sentence-level\n\n- Dry, not snarky.\n"), 0o644)
	_, _ = e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "c", Text: longPiece})
	_ = e.form("/api/voice/draft", url.Values{})
	if !strings.Contains(m.users[0], "- Dry, not snarky.") {
		t.Fatal("current voice section not sent to the draft call")
	}
}

func TestVoiceDraftRefusals(t *testing.T) {
	// Nothing clear.
	m := &voiceModel{draft: okDraft, sel: okSelect}
	e := newDraftEnv(t, m, "")
	_, _ = e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "f", Text: "jo@example.org " + longPiece})
	if rec := e.form("/api/voice/draft", url.Values{}); !isErr(rec) || len(m.reqs) != 0 {
		t.Fatalf("drafted with nothing clear: %s (calls %d)", rec.Body, len(m.reqs))
	}
	// Model not configured.
	e2 := newEnv(t)
	_, _ = e2.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "c", Text: longPiece})
	e2.h, _ = New(Config{Store: e2.st, LLM: llm.New("", "", ""), Token: testToken})
	if rec := e2.form("/api/voice/draft", url.Values{}); !isErr(rec) {
		t.Fatal("drafted without a model")
	}
	// Upstream failure: no draft saved, nothing leaked.
	m3 := &voiceModel{status: 502}
	e3 := newDraftEnv(t, m3, "")
	_, _ = e3.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "c", Text: longPiece})
	rec := e3.form("/api/voice/draft", url.Values{})
	if !isErr(rec) || strings.Contains(rec.Body.String(), "upstream down") {
		t.Fatalf("body = %s", rec.Body)
	}
	if d, _ := e3.st.VoiceDraft(); d != nil {
		t.Fatal("a failed draft was saved")
	}
}

func TestVoicePageShowsDraftAndStaleness(t *testing.T) {
	m := &voiceModel{draft: okDraft, sel: okSelect}
	e := newDraftEnv(t, m, "voice-model")
	id, _ := e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "Clear one", Text: longPiece})
	_ = e.form("/api/voice/draft", url.Values{})
	body := e.do("GET", "/voice", nil, "").Body.String()
	for _, want := range []string{"Short declarative sentences.", "No corporate filler.", "Dry and direct.", "Clear one", "voice-model"} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(body, "out of date") {
		t.Fatal("fresh draft marked out of date")
	}
	_ = e.st.RemoveCandidate(id)
	if body := e.do("GET", "/voice", nil, "").Body.String(); !strings.Contains(body, "out of date") {
		t.Fatal("stale draft not marked")
	}
}

// --- V1d: review and save -------------------------------------------

// draftedEnv returns an env with one clear piece and a fresh draft.
func draftedEnv(t *testing.T) (*env, string) {
	t.Helper()
	m := &voiceModel{draft: okDraft, sel: okSelect}
	e := newDraftEnv(t, m, "voice-model")
	id, _ := e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "Clear one", Text: longPiece})
	if rec := e.form("/api/voice/draft", url.Values{}); isErr(rec) {
		t.Fatalf("draft: %s", rec.Body)
	}
	return e, id
}

func (e *env) saveForm(extra url.Values) url.Values {
	e.t.Helper()
	d, _ := e.st.VoiceDraft()
	h, _ := e.st.ProfileHash()
	v := url.Values{
		"draft_created": {d.Created.Format(time.RFC3339Nano)},
		"profile_hash":  {h},
		"sentence":      {"- Short declarative sentences, edited by me."},
		"never":         {"- No corporate filler."},
		"sample":        {"0"},
	}
	for k, vals := range extra {
		v[k] = vals
	}
	return v
}

func TestVoiceReviewPageShowsCurrentProposedAndArchive(t *testing.T) {
	e, _ := draftedEnv(t)
	ref := filepath.Join(e.root, "06_Reference")
	_ = os.MkdirAll(filepath.Join(ref, "tone"), 0o755)
	_ = os.WriteFile(filepath.Join(ref, "profile.md"), []byte("# Profile\n\n## Voice — sentence-level\n\n- The current bullet.\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ref, "tone", "an-old-sample.md"), []byte("Old."), 0o644)
	body := e.do("GET", "/voice", nil, "").Body.String()
	for _, want := range []string{
		"- The current bullet.",                             // current section
		`name="sentence"`, "- Short declarative sentences.", // proposed, editable
		`name="sample" value="0"`, // sample checkbox
		"an-old-sample.md",        // will be archived
		`name="profile_hash"`, `name="draft_created"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("review page missing %q", want)
		}
	}
}

func TestVoiceSaveWritesProfileAndSamples(t *testing.T) {
	e, _ := draftedEnv(t)
	rec := e.form("/api/voice/save", e.saveForm(nil))
	if isErr(rec) {
		t.Fatalf("error: %s", rec.Body)
	}
	sent, never, _ := e.st.VoiceSections()
	if sent != "- Short declarative sentences, edited by me." || never != "- No corporate filler." {
		t.Fatalf("sections = %q / %q", sent, never)
	}
	samples, _ := e.st.ToneSamples(8)
	if len(samples) != 1 || !strings.Contains(longPiece, samples[0]) {
		t.Fatalf("samples = %q", samples)
	}
	if d, _ := e.st.VoiceDraft(); d != nil {
		t.Fatal("draft not cleared after saving")
	}
	if list, _ := e.st.Candidates(); len(list) != 1 {
		t.Fatal("gathered pieces should stay for next time")
	}
}

func TestVoiceSaveSampleTextComesFromDraftNotForm(t *testing.T) {
	e, _ := draftedEnv(t)
	rec := e.form("/api/voice/save", e.saveForm(url.Values{"sample_text": {"INJECTED"}, "sample": {"0", "7", "-1", "x"}}))
	if isErr(rec) {
		t.Fatalf("error: %s", rec.Body)
	}
	samples, _ := e.st.ToneSamples(8)
	if len(samples) != 1 || strings.Contains(samples[0], "INJECTED") {
		t.Fatalf("samples = %q", samples)
	}
}

func TestVoiceSaveWithNoSamplesTicked(t *testing.T) {
	e, _ := draftedEnv(t)
	ref := filepath.Join(e.root, "06_Reference", "tone")
	_ = os.MkdirAll(ref, 0o755)
	_ = os.WriteFile(filepath.Join(ref, "keep.md"), []byte("Keep."), 0o644)
	v := e.saveForm(nil)
	v.Del("sample")
	if rec := e.form("/api/voice/save", v); isErr(rec) {
		t.Fatalf("error: %s", rec.Body)
	}
	if names, _ := e.st.ToneFileNames(); len(names) != 1 || names[0] != "keep.md" {
		t.Fatalf("samples changed: %v", names)
	}
}

func TestVoiceSaveRefusals(t *testing.T) {
	cases := map[string]func(e *env, id string) url.Values{
		"stale draft": func(e *env, id string) url.Values {
			_ = e.st.RemoveCandidate(id)
			return e.saveForm(nil)
		},
		"redrafted since": func(e *env, id string) url.Values {
			return e.saveForm(url.Values{"draft_created": {"2020-01-01T00:00:00Z"}})
		},
		"profile changed": func(e *env, id string) url.Values {
			v := e.saveForm(nil)
			ref := filepath.Join(e.root, "06_Reference")
			_ = os.MkdirAll(ref, 0o755)
			_ = os.WriteFile(filepath.Join(ref, "profile.md"), []byte("# Profile\n"), 0o644)
			return v
		},
		"heading in section": func(e *env, id string) url.Values {
			return e.saveForm(url.Values{"sentence": {"- ok\n# Takeover"}})
		},
		"no draft": func(e *env, id string) url.Values {
			v := e.saveForm(nil)
			_ = e.st.ClearVoiceDraft()
			return v
		},
	}
	for name, mk := range cases {
		e, id := draftedEnv(t)
		before, _ := e.st.ProfileHash()
		rec := e.form("/api/voice/save", mk(e, id))
		if !isErr(rec) {
			t.Errorf("%s: accepted", name)
			continue
		}
		if names, _ := e.st.ToneFileNames(); len(names) != 0 {
			t.Errorf("%s: samples written %v", name, names)
		}
		if name != "profile changed" {
			if after, _ := e.st.ProfileHash(); after != before {
				t.Errorf("%s: profile changed", name)
			}
		}
	}
}

// --- in-place updates (no page reloads) ------------------------------

func noReload(t *testing.T, name string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if strings.Contains(rec.Body.String(), "location.reload") {
		t.Errorf("%s: response reloads the page", name)
	}
}

// oob reports whether the response carries an out-of-band swap for id.
func oob(body, id string) bool {
	i := strings.Index(body, `id="`+id+`"`)
	if i < 0 {
		return false
	}
	start := strings.LastIndex(body[:i], "<")
	end := strings.Index(body[i:], ">")
	return start >= 0 && end >= 0 && strings.Contains(body[start:i+end], `hx-swap-oob="true"`)
}

func TestVoiceFlagSwapsOnlyThatPieceAndCounts(t *testing.T) {
	e := newVoiceEnv(t)
	id, _ := e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "One", Text: "Mail jo@example.org today."})
	_, _ = e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "Other", Text: "Nothing private."})
	rec := e.flag(id, "email", "jo@example.org", "keep")
	noReload(t, "flag", rec)
	body := rec.Body.String()
	if !strings.Contains(body, `id="piece-`+id+`"`) || oob(body, "piece-"+id) {
		t.Fatal("the flagged piece isn't the main (in-place) swap")
	}
	if strings.Contains(body, "Other") {
		t.Fatal("other pieces were re-sent; their open/closed state would be lost")
	}
	for _, region := range []string{"voice-list-head", "draft-bar"} {
		if !oob(body, region) {
			t.Errorf("no out-of-band update for #%s", region)
		}
	}
	if !strings.Contains(body, "2 of 2 pieces clear") {
		t.Error("counts not refreshed")
	}
}

func TestVoiceFlagErrorStaysNextToThePiece(t *testing.T) {
	e := newVoiceEnv(t)
	id, _ := e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "p", Text: "Mail jo@example.org."})
	rec := e.flag(id, "email", "not-a-flag", "keep")
	if !isErr(rec) || rec.Header().Get("HX-Retarget") != "#piece-"+id+" .piece-result" || rec.Header().Get("HX-Reswap") != "innerHTML" {
		t.Fatalf("retarget = %q reswap = %q", rec.Header().Get("HX-Retarget"), rec.Header().Get("HX-Reswap"))
	}
}

func TestVoiceAddRefreshesListInPlace(t *testing.T) {
	e := newEnv(t)
	rec := e.form("/api/voice/add", url.Values{"kind": {"project"}, "slug": {"my-piece"}})
	noReload(t, "add", rec)
	body := rec.Body.String()
	for _, region := range []string{"voice-list-head", "pieces", "draft-bar", "choice-project", "choice-tone"} {
		if !oob(body, region) {
			t.Errorf("no out-of-band update for #%s", region)
		}
	}
	if !strings.Contains(body, "My Piece") {
		t.Fatal("new piece not in the refreshed list")
	}
	if strings.Contains(body, `<option value="my-piece">`) {
		t.Fatal("gathered project still offered in the pick list")
	}
}

func TestVoiceUploadRefreshesListInPlace(t *testing.T) {
	e := newEnv(t)
	rec := e.upload("essay.md", []byte("# Essay\n\nBody."))
	noReload(t, "upload", rec)
	if !oob(rec.Body.String(), "pieces") {
		t.Fatal("no list update")
	}
}

func TestVoiceRemoveRefreshesListInPlace(t *testing.T) {
	e := newEnv(t)
	id, _ := e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "Going away", Text: "x"})
	rec := e.form("/api/voice/remove", url.Values{"id": {id}})
	noReload(t, "remove", rec)
	body := rec.Body.String()
	if !oob(body, "pieces") || strings.Contains(body, "Going away") {
		t.Fatal("list not refreshed without the removed piece")
	}
	if rec := e.form("/api/voice/remove", url.Values{"id": {"bad"}}); rec.Header().Get("HX-Retarget") == "" {
		t.Fatal("remove error has nowhere to show")
	}
}

func TestVoiceDraftFillsReviewInPlace(t *testing.T) {
	m := &voiceModel{draft: okDraft, sel: okSelect}
	e := newDraftEnv(t, m, "")
	_, _ = e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "c", Text: longPiece})
	rec := e.form("/api/voice/draft", url.Values{})
	noReload(t, "draft", rec)
	body := rec.Body.String()
	if !oob(body, "review") || !strings.Contains(body, "Short declarative sentences.") {
		t.Fatal("review not filled in place")
	}
	if !strings.Contains(body, "form-result ok") {
		t.Fatal("no confirmation next to the button")
	}
}

func TestVoiceSaveShowsSavedInPlace(t *testing.T) {
	e, _ := draftedEnv(t)
	rec := e.form("/api/voice/save", e.saveForm(nil))
	noReload(t, "save", rec)
	body := rec.Body.String()
	if !oob(body, "review") || !strings.Contains(body, "Saved.") || strings.Contains(body, `hx-post="/api/voice/save"`) {
		t.Fatal("review not replaced by a saved notice")
	}
	for _, region := range []string{"draft-bar", "choice-tone"} {
		if !oob(body, region) {
			t.Errorf("no out-of-band update for #%s", region)
		}
	}
	bad := e.form("/api/voice/save", url.Values{"draft_created": {"x"}})
	if bad.Header().Get("HX-Retarget") != "#review .save-result" {
		t.Fatalf("save error retarget = %q", bad.Header().Get("HX-Retarget"))
	}
}

// --- current voice ----------------------------------------------------

func TestVoicePageShowsCurrentVoice(t *testing.T) {
	e := newEnv(t)
	ref := filepath.Join(e.root, "06_Reference")
	_ = os.MkdirAll(filepath.Join(ref, "tone"), 0o755)
	_ = os.WriteFile(filepath.Join(ref, "profile.md"), []byte("# Profile\n\n## Voice — sentence-level\n\n- Short <b>sentences</b>.\n\n## Voice — what I'd never write\n\n- Synergies.\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ref, "tone", "rain.md"), []byte("---\nsource: x\n---\n\nRain doesn't make you slower."), 0o644)
	body := e.do("GET", "/voice", nil, "").Body.String()
	for _, want := range []string{"What's my current voice?", `id="current-voice"`, "<dialog", "Short &lt;b&gt;sentences&lt;/b&gt;.", "- Synergies.", "rain.md", "Rain doesn&#39;t make you slower."} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
}

func TestVoicePageWithoutVoiceSaysSo(t *testing.T) {
	e := newEnv(t)
	body := e.do("GET", "/voice", nil, "").Body.String()
	if strings.Contains(body, "What's my current voice?") || !strings.Contains(body, "No voice saved yet") {
		t.Fatal("empty state wrong")
	}
}

func TestVoiceSaveRefreshesCurrentVoice(t *testing.T) {
	e, _ := draftedEnv(t)
	rec := e.form("/api/voice/save", e.saveForm(nil))
	body := rec.Body.String()
	if !oob(body, "current-voice") || !strings.Contains(body, "edited by me") {
		t.Fatal("current voice not refreshed after saving")
	}
}

func TestDraftBarStatusHasItsOwnRow(t *testing.T) {
	e := newEnv(t)
	body := e.do("GET", "/voice", nil, "").Body.String()
	i := strings.Index(body, `id="draft-bar"`)
	if i < 0 || !strings.Contains(body[i:], `class="bar-status"`) {
		t.Fatal("draft bar has no separate status row")
	}
}

// --- in my own words --------------------------------------------------

func TestOwnWordsCardAndSave(t *testing.T) {
	e := newEnv(t)
	body := e.do("GET", "/voice", nil, "").Body.String()
	if !strings.Contains(body, `id="own-words"`) || !strings.Contains(body, `name="own_words"`) {
		t.Fatal("no own-words card")
	}
	h, _ := e.st.ProfileHash()
	rec := e.form("/api/voice/own-words", url.Values{"profile_hash": {h}, "own_words": {"I try to be respectful."}})
	if isErr(rec) {
		t.Fatalf("error: %s", rec.Body)
	}
	noReload(t, "own words", rec)
	out := rec.Body.String()
	for _, region := range []string{"own-words", "current-voice", "review"} {
		if !oob(out, region) {
			t.Errorf("no out-of-band update for #%s", region)
		}
	}
	if w, _ := e.st.VoiceOwnWords(); w != "I try to be respectful." {
		t.Fatalf("saved = %q", w)
	}
	page := e.do("GET", "/voice", nil, "").Body.String()
	if !strings.Contains(page, "What's my current voice?") || strings.Count(page, "I try to be respectful.") < 2 {
		t.Fatal("own words not shown in the card and the current-voice dialog")
	}
}

func TestOwnWordsRefusesStaleProfile(t *testing.T) {
	e := newEnv(t)
	h, _ := e.st.ProfileHash()
	ref := filepath.Join(e.root, "06_Reference")
	_ = os.MkdirAll(ref, 0o755)
	_ = os.WriteFile(filepath.Join(ref, "profile.md"), []byte("# Profile\n"), 0o644)
	rec := e.form("/api/voice/own-words", url.Values{"profile_hash": {h}, "own_words": {"x"}})
	if !isErr(rec) || !strings.Contains(rec.Body.String(), "changed") {
		t.Fatalf("body = %s", rec.Body)
	}
	if rec := e.form("/api/voice/own-words", url.Values{"profile_hash": {h}, "own_words": {"## Takeover"}}); !isErr(rec) {
		t.Fatal("heading accepted")
	}
}

func TestDraftSendsOwnWords(t *testing.T) {
	m := &voiceModel{draft: okDraft, sel: okSelect}
	e := newDraftEnv(t, m, "")
	h, _ := e.st.ProfileHash()
	_ = e.st.SaveOwnWords(h, "I try to balance genders.")
	_, _ = e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "c", Text: longPiece})
	_ = e.form("/api/voice/draft", url.Values{})
	if len(m.users) == 0 || !strings.Contains(m.users[0], "I try to balance genders.") {
		t.Fatal("own words not sent to the draft call")
	}
}
