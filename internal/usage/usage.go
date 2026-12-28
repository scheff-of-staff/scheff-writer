// Package usage labels the writer's model calls, so the gateway's spend
// log can be read per project and per stage (Scheff contracts §5,
// "Usage labels").
//
// Labels ride the request's context from a handler to the model client
// and the forager client, which send them on: to the gateway as the
// headers x-litellm-tags and x-litellm-session-id, to forager as a
// gather request's tags and session. They hold the project's slug and
// fixed words, never a title or text, and the model never sees them.
package usage

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// The vocabulary the writer uses.
const (
	Service          = "writer"
	KindWriting      = "writing"      // a project's piece: polish, chat, sources
	KindVoice        = "voice"        // the voice builder
	StageTransform   = "transform"    // Transform, the polish
	StageChat        = "chat"         // a chat turn, from the editor or the API
	StageExtract     = "extract"      // summarising a source
	StageVoiceDraft  = "voice-draft"  // drafting the voice sections
	StageVoiceSelect = "voice-select" // choosing the sample passages
	// MaxTags caps the tags on one call, as forager does.
	MaxTags = 16
)

// A tag is `key:value` with a lower-case key and a value of letters,
// digits, dots, underscores, slashes and hyphens; a session is a
// path-like string of the same characters. Both become HTTP header
// values, so nothing a header can't carry gets in.
var (
	tagRe     = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}:[A-Za-z0-9._/-]{1,64}$`)
	sessionRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,128}$`)
)

// Labels are a call's tags and, for a call that is part of a run, the
// run's session.
type Labels struct {
	Tags    []string
	Session string
}

// Writing labels work on a project's piece. An empty stage leaves the
// stage out (forager names its own).
func Writing(project, stage string) Labels {
	return Labels{Tags: tags(KindWriting, project, stage)}
}

// Voice labels the voice builder's work, which belongs to no project.
func Voice(stage string) Labels {
	return Labels{Tags: tags(KindVoice, "", stage)}
}

func tags(kind, project, stage string) []string {
	t := []string{"service:" + Service, "kind:" + kind}
	if project != "" {
		t = append(t, "project:"+project)
	}
	if stage != "" {
		t = append(t, "stage:"+stage)
	}
	return t
}

type labelsKey struct{}

// With returns ctx carrying l, in place of any labels it carried.
func With(ctx context.Context, l Labels) context.Context {
	return context.WithValue(ctx, labelsKey{}, l)
}

// From returns the labels ctx carries, or none.
func From(ctx context.Context) Labels {
	l, _ := ctx.Value(labelsKey{}).(Labels)
	return l
}

// WithStage returns ctx whose labels carry stage as their one stage
// tag. The labels ctx itself carries are left as they were.
func WithStage(ctx context.Context, stage string) context.Context {
	l := From(ctx)
	t := make([]string, 0, len(l.Tags)+1)
	for _, tag := range l.Tags {
		if !strings.HasPrefix(tag, "stage:") {
			t = append(t, tag)
		}
	}
	l.Tags = append(t, "stage:"+stage)
	return With(ctx, l)
}

// Clean returns the labels a header or a gather request can carry: the
// valid tags, each once, at most MaxTags of them, and the session if it
// is valid. l itself is left as it was.
func (l Labels) Clean() Labels {
	var out Labels
	for _, t := range l.Tags {
		if len(out.Tags) == MaxTags {
			break
		}
		if tagRe.MatchString(t) && !slices.Contains(out.Tags, t) {
			out.Tags = append(out.Tags, t)
		}
	}
	if sessionRe.MatchString(l.Session) {
		out.Session = l.Session
	}
	return out
}

// SetHeaders adds the gateway's label headers for ctx's labels to r.
func SetHeaders(ctx context.Context, r *http.Request) {
	l := From(ctx).Clean()
	if len(l.Tags) > 0 {
		r.Header.Set("x-litellm-tags", strings.Join(l.Tags, ","))
	}
	if l.Session != "" {
		r.Header.Set("x-litellm-session-id", l.Session)
	}
}
