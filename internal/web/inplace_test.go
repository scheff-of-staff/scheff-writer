package web

// The editor page's actions update in place: adding or removing a
// source, or resetting the chat, answers with a message plus the
// regions that changed (sources list, tab badges, status-bar counts)
// as out-of-band swaps. Nothing reloads the page.

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/scheff-of-staff/scheff-writer/internal/store"
)

func TestAddSourceUpdatesInPlace(t *testing.T) {
	e := newSourceEnv(t, &fakeFetcher{})
	rec := e.form("/api/add-source", url.Values{"slug": {"my-piece"}, "kind": {"text"}, "text": {"Some pasted text."}})
	addOK(t, rec)
	noReload(t, "add-source", rec)
	body := rec.Body.String()
	for _, id := range []string{"sources-list", "sources-badge", "status-counts"} {
		if !oob(body, id) {
			t.Errorf("add-source: no out-of-band %s:\n%s", id, body)
		}
	}
	if !strings.Contains(body, `class="source-card"`) {
		t.Errorf("the new source isn't in the swapped list:\n%s", body)
	}
}

func TestRemoveSourceUpdatesInPlace(t *testing.T) {
	e := newEnv(t)
	name, err := e.st.AddSource("my-piece", store.NewSource{Title: "Ref", Kind: "text", Body: "Summary."})
	if err != nil {
		t.Fatal(err)
	}
	rec := e.form("/api/remove-source", url.Values{"slug": {"my-piece"}, "name": {name}})
	noReload(t, "remove-source", rec)
	body := rec.Body.String()
	for _, id := range []string{"sources-list", "sources-badge", "status-counts"} {
		if !oob(body, id) {
			t.Errorf("remove-source: no out-of-band %s:\n%s", id, body)
		}
	}
	if strings.Contains(body, `class="source-card"`) {
		t.Errorf("the removed source is still listed:\n%s", body)
	}
}

func TestChatResetUpdatesInPlace(t *testing.T) {
	e := newEnv(t)
	e.form("/api/article-chat", url.Values{"slug": {"my-piece"}, "message": {"Hello?"}})
	rec := e.form("/api/article-chat-reset", url.Values{"slug": {"my-piece"}})
	noReload(t, "chat-reset", rec)
	body := rec.Body.String()
	for _, id := range []string{"chat-messages", "chat-badge", "status-counts"} {
		if !oob(body, id) {
			t.Errorf("chat-reset: no out-of-band %s:\n%s", id, body)
		}
	}
	if !strings.Contains(body, "chat-empty") {
		t.Errorf("the chat should show its empty state:\n%s", body)
	}
}

func TestStatusChangeDoesNotReload(t *testing.T) {
	e := newEnv(t)
	rec := e.form("/api/update-project", url.Values{"slug": {"my-piece"}, "status": {"paused"}})
	noReload(t, "update-project", rec)
}

func TestCreateProjectWithHtmx(t *testing.T) {
	e := newEnv(t)
	post := func(title string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/create-project", strings.NewReader(url.Values{"title": {title}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", "Bearer "+testToken)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("HX-Request", "true")
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return rec
	}
	rec := post("Notes on Moss")
	if got := rec.Header().Get("HX-Redirect"); got != "/article?slug=notes-on-moss" {
		t.Errorf("HX-Redirect = %q", got)
	}
	rec = post("Notes on Moss")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "form-result err") ||
		!strings.Contains(rec.Body.String(), "already exists") {
		t.Errorf("duplicate: want an inline error, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestEditorPageHasUpdateTargets(t *testing.T) {
	e := newEnv(t)
	page := e.do("GET", "/article?slug=my-piece", nil, "").Body.String()
	for _, want := range []string{`id="sources-badge"`, `id="chat-badge"`, `id="status-counts"`, `id="sources-result"`, `id="toast"`} {
		if !strings.Contains(page, want) {
			t.Errorf("editor page lacks %s", want)
		}
	}
	if strings.Contains(page, "will reload") {
		t.Errorf("editor page still promises a reload")
	}
	// A plain-class target resolves to the first match in the whole
	// page; the source Remove form must name its own target.
	if regexp.MustCompile(`hx-target="\.add-result"`).MatchString(page) {
		t.Errorf("a form still targets the first .add-result on the page")
	}
}

func TestPagesWithHtmxLoadIt(t *testing.T) {
	names, _ := fs.Glob(templateFiles, "templates/*.html")
	for _, name := range names {
		b, _ := fs.ReadFile(templateFiles, name)
		s := string(b)
		if regexp.MustCompile(`hx-(get|post)=`).MatchString(s) && !strings.Contains(s, "/static/htmx.min.js") {
			t.Errorf("%s uses htmx attributes but never loads htmx", name)
		}
	}
	b, _ := fs.ReadFile(templateFiles, "templates/index.html")
	if !strings.Contains(string(b), `hx-post="/api/create-project"`) {
		t.Errorf("index: Start writing should post with htmx so an error shows inline")
	}
}
