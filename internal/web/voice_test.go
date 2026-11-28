package web

import (
	"archive/zip"
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
