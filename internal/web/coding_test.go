package web

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A kind: coding project is a task for Scheff of Staff's coding agent,
// not a piece of writing: its request is the record of what ran. The
// writer neither lists it nor opens it in the editor, and refuses every
// write to it before any model call.
const codingProject = "---\ntype: project\nkind: coding\ncoding_status: review\nstatus: active\n---\n\n" +
	"# Reader: Undo on a collapsed card\n\n## Request\n\nAdd an Undo affordance after a card is collapsed.\n\n## Log\n\n- 2026-12-07T10:00:00Z — coder: proposed · form\n"

const testProjectURL = "https://dash.example:8444/project?slug="

func newCodingEnv(t *testing.T, projectURL string) *env {
	t.Helper()
	e := newAPIEnv(t, func(c *Config) { c.ProjectURL = projectURL })
	if err := os.WriteFile(filepath.Join(e.root, "04_Projects", "reader-undo.md"), []byte(codingProject), 0o644); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestArticleSendsACodingTaskToItsProjectPage(t *testing.T) {
	e := newCodingEnv(t, testProjectURL)
	rec := e.do("GET", "/article?slug=reader-undo", nil, "")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != testProjectURL+"reader-undo" {
		t.Fatalf("%d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestArticleRefusesACodingTaskWithoutAProjectURL(t *testing.T) {
	e := newCodingEnv(t, "")
	rec := e.do("GET", "/article?slug=reader-undo", nil, "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "coding task") {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `name="body"`) {
		t.Fatal("the editor was rendered for a coding task")
	}
}

func TestOrdinaryPieceStillOpens(t *testing.T) {
	e := newCodingEnv(t, testProjectURL)
	rec := e.do("GET", "/article?slug=my-piece", nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `name="body"`) {
		t.Fatalf("%d", rec.Code)
	}
}

func TestIndexListsNoCodingTasks(t *testing.T) {
	e := newCodingEnv(t, "")
	body := e.do("GET", "/", nil, "").Body.String()
	if !strings.Contains(body, "My Piece") {
		t.Error("the ordinary piece is missing")
	}
	if strings.Contains(body, "Undo on a collapsed card") || strings.Contains(body, "reader-undo") {
		t.Error("a coding task is listed among the pieces")
	}
}

func TestEveryWriteToACodingTaskIsRefusedBeforeAModelCall(t *testing.T) {
	e := newCodingEnv(t, "")
	before := e.file("04_Projects/reader-undo.md")
	slug := url.Values{"slug": {"reader-undo"}}
	with := func(extra url.Values) url.Values {
		v := url.Values{}
		for k, vs := range slug {
			v[k] = vs
		}
		for k, vs := range extra {
			v[k] = vs
		}
		return v
	}
	writes := []struct {
		path string
		vals url.Values
	}{
		{"/api/update-project", with(url.Values{"body": {"Rewritten."}})},
		{"/api/update-project", with(url.Values{"status": {"done"}})},
		{"/api/transform-article", with(url.Values{"body": {"A draft to polish."}})},
		{"/api/article-chat", with(url.Values{"message": {"hi"}})},
		{"/api/article-chat-reset", slug},
		{"/api/add-source", with(url.Values{"kind": {"text"}, "title": {"A note"}, "text": {"Some text."}})},
		{"/api/remove-source", with(url.Values{"name": {"a-note"}})},
	}
	for _, w := range writes {
		rec := e.form(w.path, w.vals)
		if !strings.Contains(rec.Body.String(), "coding task") {
			t.Errorf("%s %v: no refusal: %d %q", w.path, w.vals, rec.Code, rec.Body.String())
		}
	}
	rec := e.api("/api/v1/projects/reader-undo/chat", `{"message":"hi"}`, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "coding task") {
		t.Errorf("API chat: %d %q", rec.Code, rec.Body.String())
	}
	if e.model.calls != 0 {
		t.Errorf("%d model calls for a coding task", e.model.calls)
	}
	if e.file("04_Projects/reader-undo.md") != before {
		t.Error("the coding task's file changed")
	}
	if _, err := os.Stat(filepath.Join(e.root, "04_Projects", "reader-undo")); !os.IsNotExist(err) {
		t.Error("the writer created files in the coding task's folder")
	}
}
