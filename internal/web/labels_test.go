package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"testing"

	"github.com/scheff-of-staff/scheff-writer/internal/forager"
	"github.com/scheff-of-staff/scheff-writer/internal/llm"
	"github.com/scheff-of-staff/scheff-writer/internal/store"
	"github.com/scheff-of-staff/scheff-writer/internal/usage"
)

// labelModel keeps each call's headers. Its one reply satisfies every
// caller: plain text for polish and chat, and the JSON that source
// extraction, the voice draft and passage selection read.
type labelModel struct {
	mu      sync.Mutex
	headers []http.Header
}

const labelReply = `{"title":"A title","summary":"The summary.","key_points":["One point"],` +
	`"sentence_level":[{"text":"Short sentences.","pieces":["P1"]}],"never_write":[{"text":"No filler.","pieces":["P1"]}],` +
	`"ranked":[{"id":"S1","reason":"Dry."}]}`

func (m *labelModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.headers = append(m.headers, r.Header.Clone())
	m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []map[string]any{{"message": map[string]any{"content": labelReply}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
	})
}

func (m *labelModel) calls() []http.Header {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.headers)
}

// labelFetcher returns doc and keeps the labels its context carried.
type labelFetcher struct {
	doc    *forager.Doc
	labels usage.Labels
	calls  int
}

func (f *labelFetcher) FetchOne(ctx context.Context, _ string) (*forager.Doc, error) {
	f.calls++
	f.labels = usage.From(ctx)
	return f.doc, nil
}

func newLabelEnv(t *testing.T, f SourceFetcher) (*env, *labelModel) {
	t.Helper()
	root := t.TempDir()
	st := store.New(root)
	if err := st.Create("my-piece", "My Piece"); err != nil {
		t.Fatal(err)
	}
	m := &labelModel{}
	srv := httptest.NewServer(m)
	t.Cleanup(srv.Close)
	cfg := Config{Store: st, LLM: llm.New(srv.URL, "k", "test-model"), Token: testToken,
		APIToken: testAPIToken, APIModels: []string{"test-model"}}
	if f != nil {
		cfg.Fetcher = f
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &env{t: t, root: root, st: st, h: h}, m
}

func tagsOf(t *testing.T, h http.Header, want string) {
	t.Helper()
	if got := h.Get("x-litellm-tags"); got != want {
		t.Errorf("tags header %q, want %q", got, want)
	}
	if got := h.Values("x-litellm-session-id"); len(got) != 0 {
		t.Errorf("session header %v: the writer's calls are not runs", got)
	}
}

func TestTransformLabelsItsCall(t *testing.T) {
	e, m := newLabelEnv(t, nil)
	rec := e.form("/api/transform-article", url.Values{"slug": {"my-piece"}, "body": {"rough words"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("transform %d %s", rec.Code, rec.Body)
	}
	calls := m.calls()
	if len(calls) != 1 {
		t.Fatalf("%d model calls", len(calls))
	}
	tagsOf(t, calls[0], "service:writer,kind:writing,project:my-piece,stage:transform")
}

func TestChatLabelsItsCallFromTheEditorAndTheAPI(t *testing.T) {
	e, m := newLabelEnv(t, nil)
	e.form("/api/article-chat", url.Values{"slug": {"my-piece"}, "body": {"draft"}, "message": {"What next?"}})
	if rec := e.api(chatPath, `{"message":"hi"}`, nil); rec.Code != http.StatusOK {
		t.Fatalf("api chat %d %s", rec.Code, rec.Body)
	}
	calls := m.calls()
	if len(calls) != 2 {
		t.Fatalf("%d model calls", len(calls))
	}
	for _, h := range calls {
		tagsOf(t, h, "service:writer,kind:writing,project:my-piece,stage:chat")
	}
}

func TestAddSourceLabelsTheFetchAndTheSummary(t *testing.T) {
	f := &labelFetcher{doc: htmlDoc("https://example.org/final", "Readable page text.")}
	e, m := newLabelEnv(t, f)
	addOK(t, e.form("/api/add-source", url.Values{"slug": {"my-piece"}, "kind": {"url"},
		"url": {"https://example.org/post"}, "model": {"claude-fast"}, "depth": {"low"}}))
	if f.calls != 1 {
		t.Fatalf("%d fetches", f.calls)
	}
	// forager puts its own service and stage in place of these.
	if want := []string{"service:writer", "kind:writing", "project:my-piece", "stage:extract"}; !slices.Equal(f.labels.Tags, want) {
		t.Errorf("fetch labels %v, want %v", f.labels.Tags, want)
	}
	addOK(t, e.form("/api/add-source", url.Values{"slug": {"my-piece"}, "kind": {"text"},
		"text": {"Pasted text."}, "model": {"claude-fast"}, "depth": {"low"}}))
	calls := m.calls()
	if len(calls) != 2 {
		t.Fatalf("%d model calls", len(calls))
	}
	for _, h := range calls {
		tagsOf(t, h, "service:writer,kind:writing,project:my-piece,stage:extract")
	}
}

func TestVoiceDraftLabelsBothCalls(t *testing.T) {
	e, m := newLabelEnv(t, nil)
	if _, err := e.st.AddCandidate(store.NewCandidate{Origin: "paste", Title: "Clear one", Text: longPiece}); err != nil {
		t.Fatal(err)
	}
	if rec := e.form("/api/voice/draft", url.Values{}); isErr(rec) {
		t.Fatalf("draft: %s", rec.Body)
	}
	calls := m.calls()
	if len(calls) != 2 {
		t.Fatalf("%d model calls", len(calls))
	}
	tagsOf(t, calls[0], "service:writer,kind:voice,stage:voice-draft")
	tagsOf(t, calls[1], "service:writer,kind:voice,stage:voice-select")
}

func TestVoiceFetchLabelsTheGather(t *testing.T) {
	f := &labelFetcher{doc: htmlDoc("https://example.org/final", "Readable page text.")}
	e, _ := newLabelEnv(t, f)
	if rec := e.form("/api/voice/add", url.Values{"kind": {"url"}, "url": {"https://example.org/post"}}); isErr(rec) {
		t.Fatalf("add: %s", rec.Body)
	}
	if want := []string{"service:writer", "kind:voice"}; f.calls != 1 || !slices.Equal(f.labels.Tags, want) {
		t.Errorf("%d fetches, labels %v, want %v", f.calls, f.labels.Tags, want)
	}
}
