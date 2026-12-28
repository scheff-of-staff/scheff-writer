package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	ul "github.com/scheff-of-staff/scheff-writer/internal/usage"
)

// headerModel answers every call with reply and keeps each call's
// headers.
type headerModel struct {
	mu      sync.Mutex
	reply   string
	headers []http.Header
}

func (m *headerModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	m.headers = append(m.headers, r.Header.Clone())
	reply := m.reply
	m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []map[string]any{{"message": map[string]any{"content": reply}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
	})
}

func (m *headerModel) last() http.Header {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.headers) == 0 {
		return nil
	}
	return m.headers[len(m.headers)-1]
}

// everyCall makes each of the client's model calls once with ctx.
func everyCall(c *Client, m *headerModel, ctx context.Context) []struct {
	name string
	run  func() error
} {
	set := func(reply string) { m.mu.Lock(); m.reply = reply; m.mu.Unlock() }
	return []struct {
		name string
		run  func() error
	}{
		{"transform", func() error {
			set("Polished words.")
			_, err := c.Transform(ctx, TransformRequest{RawDraft: "rough words"})
			return err
		}},
		{"chat", func() error {
			set("A reply.")
			_, err := c.Chat(ctx, ChatRequest{RawDraft: "draft", UserMessage: "What next?"})
			return err
		}},
		{"extract", func() error {
			set(`{"title":"A title","summary":"The summary.","key_points":["One point"]}`)
			_, err := c.ExtractSource(ctx, ExtractRequest{Text: "Some pasted text.", Depth: "low"})
			return err
		}},
		{"voice draft", func() error {
			set(`{"sentence_level":[{"text":"Short sentences.","pieces":["P1"]}],"never_write":[{"text":"No filler.","pieces":["P1"]}]}`)
			_, err := c.DraftVoice(ctx, DraftVoiceRequest{Pieces: []VoicePiece{{Label: "P1", Title: "One", Text: "Short sentences win."}}})
			return err
		}},
		{"voice select", func() error {
			set(`{"ranked":[{"id":"S1","reason":"Dry."}]}`)
			_, err := c.SelectPassages(ctx, []PassageRef{{Label: "S1", Piece: "P1", Text: "Short sentences win."}})
			return err
		}},
	}
}

func TestEveryModelCallSendsTheLabels(t *testing.T) {
	m := &headerModel{}
	srv := httptest.NewServer(m)
	defer srv.Close()
	c := New(srv.URL, "k", "test-model")
	ctx := ul.With(context.Background(), ul.Labels{
		Tags:    []string{"service:writer", "kind:writing", "project:my-piece", "stage:transform", "not a tag"},
		Session: "writing/my-piece/20261227T100000Z",
	})
	for _, call := range everyCall(c, m, ctx) {
		if err := call.run(); err != nil {
			t.Fatalf("%s: %v", call.name, err)
		}
		h := m.last()
		if got := h.Get("x-litellm-tags"); got != "service:writer,kind:writing,project:my-piece,stage:transform" {
			t.Errorf("%s: tags header %q", call.name, got)
		}
		if got := h.Get("x-litellm-session-id"); got != "writing/my-piece/20261227T100000Z" {
			t.Errorf("%s: session header %q", call.name, got)
		}
		if got := h.Get("Authorization"); got != "Bearer k" {
			t.Errorf("%s: authorization %q", call.name, got)
		}
	}
	if len(m.headers) != 5 {
		t.Fatalf("%d calls, want 5", len(m.headers))
	}
}

func TestNoLabelsNoLabelHeaders(t *testing.T) {
	m := &headerModel{}
	srv := httptest.NewServer(m)
	defer srv.Close()
	c := New(srv.URL, "k", "test-model")
	for _, call := range everyCall(c, m, context.Background()) {
		if err := call.run(); err != nil {
			t.Fatalf("%s: %v", call.name, err)
		}
		h := m.last()
		if len(h.Values("x-litellm-tags")) != 0 || len(h.Values("x-litellm-session-id")) != 0 {
			t.Errorf("%s: label headers without labels: %v", call.name, h)
		}
		if got := h.Get("Content-Type"); got != "application/json" {
			t.Errorf("%s: content type %q", call.name, got)
		}
	}
}
