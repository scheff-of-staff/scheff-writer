package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAddCandidateRoundTrip(t *testing.T) {
	s, _ := newStore(t)
	text := "First paragraph, in my voice.\n\n  Indented second paragraph — with a dash.\n"
	id, err := s.AddCandidate(NewCandidate{Origin: "paste", Title: "  A  pasted\npiece ", Text: text})
	if err != nil {
		t.Fatal(err)
	}
	if !CandidateIDRe.MatchString(id) {
		t.Fatalf("id %q doesn't match the generated shape", id)
	}
	c, err := s.Candidate(id)
	if err != nil {
		t.Fatal(err)
	}
	if c.Origin != "paste" || c.Title != "A pasted piece" || c.Ref != "" {
		t.Fatalf("candidate = %+v", c)
	}
	if c.Text != strings.TrimSpace(text) {
		t.Fatalf("text not kept verbatim: %q", c.Text)
	}
	if !c.Gathered.Equal(time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("gathered = %v", c.Gathered)
	}
	if c.Bytes != len(c.Text) {
		t.Fatalf("bytes = %d", c.Bytes)
	}
	raw := read(t, s, filepath.Join(".writer", "voice", id+".md"))
	for _, want := range []string{"origin: paste\n", `title: "A pasted piece"`, "gathered: 2026-11-15T12:00:00Z"} {
		if !strings.Contains(raw, want) {
			t.Errorf("file missing %q:\n%s", want, raw)
		}
	}
}

func TestAddCandidateNormalisesLineEndings(t *testing.T) {
	s, _ := newStore(t)
	id, err := s.AddCandidate(NewCandidate{Origin: "upload", Title: "notes.txt", Text: "one\r\ntwo\rthree"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Candidate(id)
	if c.Text != "one\ntwo\nthree" {
		t.Fatalf("text = %q", c.Text)
	}
}

func TestAddCandidateValidation(t *testing.T) {
	s, _ := newStore(t)
	cases := map[string]NewCandidate{
		"unknown origin": {Origin: "email", Title: "x", Text: "x"},
		"empty text":     {Origin: "paste", Title: "x", Text: "   \n "},
		"too long":       {Origin: "paste", Title: "x", Text: strings.Repeat("a", MaxCandidateText+1)},
		"invalid utf-8":  {Origin: "paste", Title: "x", Text: "ok \xff\xfe"},
		"nul byte":       {Origin: "paste", Title: "x", Text: "ok\x00"},
		"ref too long":   {Origin: "url", Title: "x", Ref: "https://example.org/" + strings.Repeat("a", 2100), Text: "x"},
	}
	for name, nc := range cases {
		if _, err := s.AddCandidate(nc); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if list, _ := s.Candidates(); len(list) != 0 {
		t.Fatalf("rejected candidates were written: %d", len(list))
	}
}

func TestAddCandidateTitleCapped(t *testing.T) {
	s, _ := newStore(t)
	id, err := s.AddCandidate(NewCandidate{Origin: "paste", Title: strings.Repeat("é", 400), Text: "x"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := s.Candidate(id)
	if n := len([]rune(c.Title)); n != maxCandidateTitle {
		t.Fatalf("title runes = %d", n)
	}
}

func TestAddCandidateUntitledDefault(t *testing.T) {
	s, _ := newStore(t)
	id, _ := s.AddCandidate(NewCandidate{Origin: "paste", Text: "x"})
	c, _ := s.Candidate(id)
	if c.Title != "Untitled" {
		t.Fatalf("title = %q", c.Title)
	}
}

func TestAddCandidateRefusesDuplicateRef(t *testing.T) {
	s, _ := newStore(t)
	if _, err := s.AddCandidate(NewCandidate{Origin: "url", Ref: "https://example.org/a", Title: "A", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	_, err := s.AddCandidate(NewCandidate{Origin: "url", Ref: "https://example.org/a", Title: "A again", Text: "y"})
	if !errors.Is(err, ErrDuplicate) {
		t.Fatalf("err = %v, want ErrDuplicate", err)
	}
	// Same ref, different origin is a different thing.
	if _, err := s.AddCandidate(NewCandidate{Origin: "project", Ref: "https://example.org/a", Title: "B", Text: "z"}); err != nil {
		t.Fatalf("different origin refused: %v", err)
	}
	// Pastes have no ref and never collide.
	for i := 0; i < 2; i++ {
		if _, err := s.AddCandidate(NewCandidate{Origin: "paste", Title: "P", Text: "same"}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAddCandidateCountLimit(t *testing.T) {
	s, c := newStore(t)
	for i := 0; i < MaxCandidates; i++ {
		c.t = c.t.Add(time.Second)
		if _, err := s.AddCandidate(NewCandidate{Origin: "paste", Title: "p", Text: "x"}); err != nil {
			t.Fatalf("add %d: %v", i, err)
		}
	}
	if _, err := s.AddCandidate(NewCandidate{Origin: "paste", Title: "p", Text: "x"}); !errors.Is(err, ErrTooManyCandidates) {
		t.Fatalf("err = %v, want ErrTooManyCandidates", err)
	}
}

func TestCandidatesNewestFirstAndSkipsStrayFiles(t *testing.T) {
	s, c := newStore(t)
	first, _ := s.AddCandidate(NewCandidate{Origin: "paste", Title: "first", Text: "1"})
	c.t = c.t.Add(time.Minute)
	second, _ := s.AddCandidate(NewCandidate{Origin: "paste", Title: "second", Text: "2"})
	dir := filepath.Join(s.Root, ".writer", "voice")
	for name, body := range map[string]string{"notes.md": "stray", "README.md": "x", "2026-11-15-120000-zzzzzzzz.md": "bad id"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.Candidates()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != second || list[1].ID != first {
		t.Fatalf("list = %+v", list)
	}
}

func TestCandidatesEmptyWhenNoFolder(t *testing.T) {
	s, _ := newStore(t)
	list, err := s.Candidates()
	if err != nil || len(list) != 0 {
		t.Fatalf("list = %v, err = %v", list, err)
	}
}

func TestCandidateRejectsBadIDs(t *testing.T) {
	s, _ := newStore(t)
	for _, id := range []string{"", "../profile", "2026-11-15-120000-abcdef01/../../x", "../../06_Reference/profile", "2026-11-15-120000-ABCDEF01"} {
		if _, err := s.Candidate(id); err == nil {
			t.Errorf("Candidate(%q) accepted", id)
		}
		if err := s.RemoveCandidate(id); err == nil {
			t.Errorf("RemoveCandidate(%q) accepted", id)
		}
	}
}

func TestRemoveCandidate(t *testing.T) {
	s, _ := newStore(t)
	id, _ := s.AddCandidate(NewCandidate{Origin: "paste", Title: "p", Text: "x"})
	if err := s.RemoveCandidate(id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Candidate(id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if err := s.RemoveCandidate(id); err != nil {
		t.Fatalf("second remove: %v", err)
	}
}

func TestToneFileNamesAndSample(t *testing.T) {
	s, _ := newStore(t)
	dir := filepath.Join(s.Root, "06_Reference", "tone")
	if err := os.MkdirAll(filepath.Join(dir, "archive"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"old-piece.md": "---\nsource: blog\n---\n\nOld piece body.\n",
		"new piece.md": "New piece, no front matter.",
		"README.md":    "how to use this folder",
		"notes.txt":    "not markdown",
	}
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	i := 0
	for _, name := range []string{"old-piece.md", "README.md", "notes.txt", "new piece.md"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(files[name]), 0o644); err != nil {
			t.Fatal(err)
		}
		mt := base.Add(time.Duration(i) * time.Hour)
		_ = os.Chtimes(p, mt, mt)
		i++
	}
	names, err := s.ToneFileNames()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, ",") != "new piece.md,old-piece.md" {
		t.Fatalf("names = %v", names)
	}
	body, err := s.ToneSample("old-piece.md")
	if err != nil || body != "Old piece body." {
		t.Fatalf("body = %q, err = %v", body, err)
	}
	for _, bad := range []string{"README.md", "notes.txt", "../profile.md", "archive", "missing.md", ""} {
		if _, err := s.ToneSample(bad); err == nil {
			t.Errorf("ToneSample(%q) accepted", bad)
		}
	}
}

func TestVoiceStagingIsOutsideReference(t *testing.T) {
	s, _ := newStore(t)
	if _, err := s.AddCandidate(NewCandidate{Origin: "paste", Title: "p", Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Root, "06_Reference")); !os.IsNotExist(err) {
		t.Fatalf("gathering touched the reference folder: %v", err)
	}
}

func TestKeepFlagPersistsAndRemoveCleansUp(t *testing.T) {
	s, _ := newStore(t)
	id, _ := s.AddCandidate(NewCandidate{Origin: "paste", Title: "p", Text: "Mail a@example.org"})
	kept, err := s.KeptFlags(id)
	if err != nil || len(kept) != 0 {
		t.Fatalf("kept = %v, err = %v", kept, err)
	}
	for _, k := range []string{"email\x00a@example.org", "phone\x00020 7946 0958", "email\x00a@example.org"} {
		if err := s.KeepFlag(id, k); err != nil {
			t.Fatal(err)
		}
	}
	kept, _ = s.KeptFlags(id)
	if len(kept) != 2 || !kept["email\x00a@example.org"] || !kept["phone\x00020 7946 0958"] {
		t.Fatalf("kept = %v", kept)
	}
	// The side file isn't listed as a candidate.
	if list, _ := s.Candidates(); len(list) != 1 {
		t.Fatalf("candidates = %d", len(list))
	}
	if err := s.RemoveCandidate(id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Root, ".writer", "voice", id+".kept.json")); !os.IsNotExist(err) {
		t.Fatalf("side file left behind: %v", err)
	}
}

func TestKeepFlagValidation(t *testing.T) {
	s, _ := newStore(t)
	id, _ := s.AddCandidate(NewCandidate{Origin: "paste", Title: "p", Text: "x"})
	if err := s.KeepFlag(id, ""); err == nil {
		t.Error("empty key accepted")
	}
	if err := s.KeepFlag(id, strings.Repeat("k", maxFlagKey+1)); err == nil {
		t.Error("overlong key accepted")
	}
	if err := s.KeepFlag("2026-11-15-120000-00000000", "email\x00a@b.co"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing candidate: err = %v", err)
	}
	if err := s.KeepFlag("../x", "email\x00a@b.co"); err == nil {
		t.Error("bad id accepted")
	}
}

func TestRedactCandidate(t *testing.T) {
	s, _ := newStore(t)
	text := "Mail a@example.org today.\n\nOr a@example.org tomorrow."
	id, _ := s.AddCandidate(NewCandidate{Origin: "url", Title: "T", Ref: "https://example.org/p", Text: text})
	before := read(t, s, filepath.Join(".writer", "voice", id+".md"))
	if err := s.RedactCandidate(id, "a@example.org", "[email]"); err != nil {
		t.Fatal(err)
	}
	c, _ := s.Candidate(id)
	if c.Text != "Mail [email] today.\n\nOr [email] tomorrow." {
		t.Fatalf("text = %q", c.Text)
	}
	if c.Origin != "url" || c.Ref != "https://example.org/p" || c.Title != "T" {
		t.Fatalf("front matter changed: %+v", c)
	}
	after := read(t, s, filepath.Join(".writer", "voice", id+".md"))
	fmBefore, _, _ := splitFrontMatter(before)
	fmAfter, _, _ := splitFrontMatter(after)
	if fmBefore != fmAfter {
		t.Fatalf("front matter not kept byte-for-byte:\n%s\n---\n%s", fmBefore, fmAfter)
	}
	if err := s.RedactCandidate(id, "a@example.org", "[email]"); err == nil {
		t.Fatal("redacting text that's gone was accepted")
	}
}

func TestRedactCandidateValidation(t *testing.T) {
	s, _ := newStore(t)
	id, _ := s.AddCandidate(NewCandidate{Origin: "paste", Title: "p", Text: "secret"})
	for name, args := range map[string][2]string{
		"empty match":       {"", "[x]"},
		"empty placeholder": {"secret", ""},
		"long match":        {strings.Repeat("s", maxFlagKey+1), "[x]"},
	} {
		if err := s.RedactCandidate(id, args[0], args[1]); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := s.RedactCandidate("../x", "secret", "[x]"); err == nil {
		t.Error("bad id accepted")
	}
}

func TestVoiceDraftRoundTrip(t *testing.T) {
	s, _ := newStore(t)
	if d, err := s.VoiceDraft(); err != nil || d != nil {
		t.Fatalf("no draft yet: d = %v, err = %v", d, err)
	}
	in := &VoiceDraft{
		Created:       time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC),
		Model:         "voice-model",
		SentenceLevel: []VoicePoint{{Text: "Short sentences.", Pieces: []string{"c1"}}},
		NeverWrite:    []VoicePoint{{Text: "No filler.", Pieces: []string{"c2"}}},
		Samples:       []VoiceSample{{CandidateID: "c1", Title: "T", Origin: "paste", Text: "Verbatim passage.", Reason: "Dry."}},
		Basis:         []VoiceBasis{{CandidateID: "c1", Hash: "abc"}},
	}
	if err := s.SaveVoiceDraft(in); err != nil {
		t.Fatal(err)
	}
	out, err := s.VoiceDraft()
	if err != nil {
		t.Fatal(err)
	}
	if out.Model != "voice-model" || out.SentenceLevel[0].Text != "Short sentences." ||
		out.Samples[0].Text != "Verbatim passage." || out.Basis[0].Hash != "abc" || !out.Created.Equal(in.Created) {
		t.Fatalf("round trip = %+v", out)
	}
	// The draft file isn't listed as a candidate.
	if list, _ := s.Candidates(); len(list) != 0 {
		t.Fatalf("candidates = %d", len(list))
	}
	if _, err := os.Stat(filepath.Join(s.Root, "06_Reference")); !os.IsNotExist(err) {
		t.Fatal("saving a draft touched the reference folder")
	}
}

func TestCandidateHashChangesWithText(t *testing.T) {
	a, b := CandidateHash("one"), CandidateHash("one ")
	if a == "" || a == b || a != CandidateHash("one") {
		t.Fatalf("hashes: %q %q", a, b)
	}
}

const profileFixture = `---
type: reference
name: ""
---

# Profile

Intro paragraph.

## Who I am

An engineer.

## Voice — sentence-level

- Short declarative sentences.
- Dry, not snarky.

## Voice — what I'd never write

- "Synergies."

## Audience

Peers.
`

func TestVoiceSections(t *testing.T) {
	s, _ := newStore(t)
	sent, never, err := s.VoiceSections()
	if err != nil || sent != "" || never != "" {
		t.Fatalf("no profile: %q %q %v", sent, never, err)
	}
	dir := filepath.Join(s.Root, "06_Reference")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "profile.md"), []byte(profileFixture), 0o644)
	sent, never, err = s.VoiceSections()
	if err != nil {
		t.Fatal(err)
	}
	if sent != "- Short declarative sentences.\n- Dry, not snarky." || never != `- "Synergies."` {
		t.Fatalf("sections = %q / %q", sent, never)
	}
}

func TestVoiceSectionsIgnoresTemplatePlaceholder(t *testing.T) {
	s, _ := newStore(t)
	dir := filepath.Join(s.Root, "06_Reference")
	_ = os.MkdirAll(dir, 0o755)
	tpl := "# Profile\n\n## Voice — sentence-level\n\n(Bullets are fine. Specific. Example:\n- Short.)\n\n## Voice — what I'd never write\n\n(Two-three lines.)\n"
	_ = os.WriteFile(filepath.Join(dir, "profile.md"), []byte(tpl), 0o644)
	sent, never, err := s.VoiceSections()
	if err != nil || sent != "" || never != "" {
		t.Fatalf("template read as content: %q / %q (%v)", sent, never, err)
	}
}
