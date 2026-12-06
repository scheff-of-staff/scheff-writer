package web

// Every writer page links back to the hub's Dashboard and Projects in
// its header. The editor's header also stays on screen: the page is
// sized to the window on laptops (checked in a browser, not here).

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/scheff-of-staff/scheff-writer/internal/llm"
	"github.com/scheff-of-staff/scheff-writer/internal/store"
)

func newNavEnv(t *testing.T, home string) *env {
	t.Helper()
	root := t.TempDir()
	st := store.New(root)
	if err := st.Create("my-piece", "My Piece"); err != nil {
		t.Fatal(err)
	}
	fm := &fakeModel{reply: "A reply."}
	srv := httptest.NewServer(fm)
	t.Cleanup(srv.Close)
	h, err := New(Config{Store: st, LLM: llm.New(srv.URL, "k", "test-model"), Token: testToken, HomeURL: home})
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, root: root, st: st, h: h, model: fm}
}

func TestHeaderLinksBackToTheHub(t *testing.T) {
	for _, home := range []string{"https://dash.example:8444/", "https://dash.example:8444"} {
		e := newNavEnv(t, home)
		for _, page := range []string{"/", "/voice", "/article?slug=my-piece"} {
			body := e.do("GET", page, nil, "").Body.String()
			for _, want := range []string{
				`href="https://dash.example:8444/">Dashboard ↗</a>`,
				`href="https://dash.example:8444/projects">Projects ↗</a>`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("home %q, page %s: header lacks %s", home, page, want)
				}
			}
		}
	}
}

func TestHeaderWithoutHomeHasNoHubLinks(t *testing.T) {
	e := newNavEnv(t, "")
	body := e.do("GET", "/article?slug=my-piece", nil, "").Body.String()
	if strings.Contains(body, "Dashboard ↗") || strings.Contains(body, "Projects ↗") {
		t.Errorf("hub links shown with no HomeURL")
	}
}
