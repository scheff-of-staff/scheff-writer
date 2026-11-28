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
