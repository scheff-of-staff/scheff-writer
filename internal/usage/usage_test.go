package usage

import (
	"context"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestWritingAndVoiceTags(t *testing.T) {
	for _, tc := range []struct {
		name string
		got  Labels
		want []string
	}{
		{"writing", Writing("my-piece", StageTransform), []string{"service:writer", "kind:writing", "project:my-piece", "stage:transform"}},
		{"writing, no stage", Writing("my-piece", ""), []string{"service:writer", "kind:writing", "project:my-piece"}},
		{"voice", Voice(StageVoiceDraft), []string{"service:writer", "kind:voice", "stage:voice-draft"}},
		{"voice, no stage", Voice(""), []string{"service:writer", "kind:voice"}},
	} {
		if !slices.Equal(tc.got.Tags, tc.want) {
			t.Errorf("%s: tags %v, want %v", tc.name, tc.got.Tags, tc.want)
		}
		if tc.got.Session != "" {
			t.Errorf("%s: session %q, want none", tc.name, tc.got.Session)
		}
	}
	for stage, want := range map[string]string{
		StageTransform: "transform", StageChat: "chat", StageExtract: "extract",
		StageVoiceDraft: "voice-draft", StageVoiceSelect: "voice-select",
	} {
		if stage != want {
			t.Errorf("stage %q, want %q", stage, want)
		}
	}
}

func TestTheContextCarriesLabels(t *testing.T) {
	if l := From(context.Background()); l.Tags != nil || l.Session != "" {
		t.Fatalf("labels from a bare context: %+v", l)
	}
	in := Labels{Tags: []string{"service:writer", "kind:writing"}, Session: "writing/my-piece/20261227T100000Z"}
	got := From(With(context.Background(), in))
	if !slices.Equal(got.Tags, in.Tags) || got.Session != in.Session {
		t.Fatalf("labels %+v, want %+v", got, in)
	}
}

func TestWithStageReplacesTheStage(t *testing.T) {
	base := With(context.Background(), Writing("my-piece", StageExtract))
	next := WithStage(base, StageChat)
	if got, want := From(next).Tags, []string{"service:writer", "kind:writing", "project:my-piece", "stage:chat"}; !slices.Equal(got, want) {
		t.Errorf("tags %v, want %v", got, want)
	}
	if got := From(base).Tags; got[len(got)-1] != "stage:extract" || len(got) != 4 {
		t.Errorf("WithStage changed the labels it started from: %v", got)
	}
	added := WithStage(With(context.Background(), Voice("")), StageVoiceSelect)
	if got, want := From(added).Tags, []string{"service:writer", "kind:voice", "stage:voice-select"}; !slices.Equal(got, want) {
		t.Errorf("tags %v, want %v", got, want)
	}
	session := With(context.Background(), Labels{Tags: []string{"stage:a"}, Session: "writing/my-piece/20261227T100000Z"})
	if got := From(WithStage(session, "b")); got.Session != "writing/my-piece/20261227T100000Z" || !slices.Equal(got.Tags, []string{"stage:b"}) {
		t.Errorf("labels %+v", got)
	}
}

func TestCleanKeepsWhatAHeaderCarries(t *testing.T) {
	in := Labels{
		Tags: []string{
			"service:writer",
			"Kind:writing",                    // upper-case key
			"project:a b",                     // a space
			"stage:x,y",                       // a comma would split the header
			"kind:" + strings.Repeat("v", 65), // value too long
			strings.Repeat("k", 33) + ":v",    // key too long
			"",                                // empty
			"nocolon",                         // no key
			"project:",                        // no value
			"project:my-piece",
			"service:writer", // a repeat
			"project:ünïcode",
		},
		Session: "writing/my piece/1",
	}
	got := in.Clean()
	if want := []string{"service:writer", "project:my-piece"}; !slices.Equal(got.Tags, want) {
		t.Errorf("tags %v, want %v", got.Tags, want)
	}
	if got.Session != "" {
		t.Errorf("session %q kept", got.Session)
	}
	if len(in.Tags) != 12 || in.Tags[1] != "Kind:writing" {
		t.Errorf("Clean changed its input: %v", in.Tags)
	}
	ok := Labels{Tags: []string{"stage:voice-draft", "project:my_piece.v2/x"}, Session: "writing/my-piece/20261227T100000Z"}.Clean()
	if len(ok.Tags) != 2 || ok.Session != "writing/my-piece/20261227T100000Z" {
		t.Errorf("valid labels dropped: %+v", ok)
	}
	if got := (Labels{Session: strings.Repeat("s", 129)}).Clean().Session; got != "" {
		t.Errorf("a 129-character session kept")
	}
	if got := (Labels{Session: strings.Repeat("s", 128)}).Clean().Session; len(got) != 128 {
		t.Errorf("a 128-character session dropped")
	}
	var many []string
	for i := range 20 {
		many = append(many, "project:p"+strconv.Itoa(i))
	}
	capped := Labels{Tags: many}.Clean()
	if len(capped.Tags) != MaxTags || MaxTags != 16 || capped.Tags[15] != "project:p15" {
		t.Errorf("cap: %d tags, last %q", len(capped.Tags), capped.Tags[len(capped.Tags)-1])
	}
	if got := (Labels{}).Clean(); got.Tags != nil || got.Session != "" {
		t.Errorf("empty labels cleaned to %+v", got)
	}
}

func TestSetHeaders(t *testing.T) {
	bare := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	SetHeaders(context.Background(), bare)
	if _, ok := bare.Header["X-Litellm-Tags"]; ok {
		t.Error("tags header without labels")
	}
	if _, ok := bare.Header["X-Litellm-Session-Id"]; ok {
		t.Error("session header without labels")
	}

	r := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	ctx := With(context.Background(), Labels{
		Tags:    []string{"service:writer", "kind:writing", "bad tag", "project:my-piece"},
		Session: "writing/my-piece/20261227T100000Z",
	})
	SetHeaders(ctx, r)
	if got := r.Header.Get("x-litellm-tags"); got != "service:writer,kind:writing,project:my-piece" {
		t.Errorf("tags header %q", got)
	}
	if got := r.Header.Get("x-litellm-session-id"); got != "writing/my-piece/20261227T100000Z" {
		t.Errorf("session header %q", got)
	}

	junk := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	SetHeaders(With(context.Background(), Labels{Tags: []string{"Bad:tag"}, Session: "no spaces allowed"}), junk)
	if len(junk.Header.Values("x-litellm-tags")) != 0 || len(junk.Header.Values("x-litellm-session-id")) != 0 {
		t.Errorf("headers from invalid labels: %v", junk.Header)
	}
}
