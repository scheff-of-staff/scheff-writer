package llm

// An empty answer from the model says why: the stop reason it gave
// (declined, length limit, ...), instead of a bare "empty reply" the
// operator can't act on.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func emptyServer(t *testing.T, reason string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		choice := map[string]any{"message": map[string]any{"role": "assistant", "content": ""}}
		if reason != "" {
			choice["finish_reason"] = reason
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{choice}, "usage": map[string]int{"prompt_tokens": 9, "completion_tokens": 0}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestEmptyChatReplySaysWhy(t *testing.T) {
	for reason, want := range map[string]string{
		"content_filter":        "declined",
		"refusal":               "declined",
		"length":                "length limit",
		"tool_calls":            "stop reason tool_calls",
		"":                      "model returned an empty reply",
		"weird reason <script>": "model returned an empty reply",
	} {
		srv := emptyServer(t, reason)
		_, err := New(srv.URL, "k", "m").Chat(context.Background(), ChatRequest{UserMessage: "hi"})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("reason %q: err = %v, want it to mention %q", reason, err, want)
		}
		if err != nil && strings.Contains(err.Error(), ": ") {
			t.Errorf("reason %q: %q has \": \"; the web layer would cut the explanation off", reason, err)
		}
		if err != nil && strings.Contains(err.Error(), "<script>") {
			t.Errorf("reason %q: the model's text reached the message: %v", reason, err)
		}
	}
}

func TestEmptyTransformSaysWhy(t *testing.T) {
	srv := emptyServer(t, "length")
	_, err := New(srv.URL, "k", "m").Transform(context.Background(), TransformRequest{RawDraft: "d"})
	if err == nil || !strings.Contains(err.Error(), "length limit") {
		t.Errorf("err = %v", err)
	}
}
