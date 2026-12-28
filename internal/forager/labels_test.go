package forager

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/scheff-of-staff/scheff-writer/internal/usage"
)

// gatherBody serves one document and keeps the raw request body.
func gatherBody(t *testing.T) (*Client, *map[string]any) {
	t.Helper()
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var fresh map[string]any
		if err := json.Unmarshal(raw, &fresh); err != nil {
			t.Errorf("request body: %v", err)
		}
		got = fresh
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"docs":[{"source":{"url":"https://example.org/a"},"title":"A","mime":"text/html","text":"Text."}]}`))
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL, "tok"), &got
}

func TestFetchOneSendsTheLabels(t *testing.T) {
	c, got := gatherBody(t)
	ctx := usage.With(context.Background(), usage.Labels{
		Tags:    []string{"service:writer", "kind:writing", "project:my-piece", "Bad Tag"},
		Session: "writing/my-piece/20261227T100000Z",
	})
	if _, err := c.FetchOne(ctx, "https://example.org/a"); err != nil {
		t.Fatal(err)
	}
	var tags []string
	for _, v := range (*got)["tags"].([]any) {
		tags = append(tags, v.(string))
	}
	if want := []string{"service:writer", "kind:writing", "project:my-piece"}; !slices.Equal(tags, want) {
		t.Errorf("tags %v, want %v", tags, want)
	}
	if s := (*got)["session"]; s != "writing/my-piece/20261227T100000Z" {
		t.Errorf("session %v", s)
	}
}

func TestFetchOneWithoutLabelsSendsNeitherField(t *testing.T) {
	c, got := gatherBody(t)
	if _, err := c.FetchOne(context.Background(), "https://example.org/a"); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"tags", "session"} {
		if _, ok := (*got)[k]; ok {
			t.Errorf("%s sent without labels: an older forager refuses unknown fields", k)
		}
	}
	junk := usage.With(context.Background(), usage.Labels{Tags: []string{"No:good"}, Session: "not a session"})
	if _, err := c.FetchOne(junk, "https://example.org/a"); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"tags", "session"} {
		if _, ok := (*got)[k]; ok {
			t.Errorf("%s sent when every label was invalid", k)
		}
	}
}
