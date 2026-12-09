package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A kind: coding project is a task for the coding agent: its request is
// the record of what ran, and its folder holds the agent's run record.
// The writer reads it but never writes it.
const codingFixture = `---
type: project
kind: "coding"
coding_status: review
status: active
repo: scheff-of-staff/scheff-reader
branch: coder/reader-undo
---

# Reader: Undo on a collapsed card

## Request

Add an Undo affordance after a card is collapsed.

## Log

- 2026-12-07T10:00:00Z — coder: proposed · form
`

func withCoding(t *testing.T) (*Store, string) {
	t.Helper()
	s, _ := newStore(t)
	path := filepath.Join(s.Root, "04_Projects", "reader-undo.md")
	if err := os.WriteFile(path, []byte(codingFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	return s, path
}

func TestIsCoding(t *testing.T) {
	s, _ := withCoding(t)
	if !s.IsCoding("reader-undo") {
		t.Error("a kind: coding project isn't recognised")
	}
	if s.IsCoding("my-article") {
		t.Error("a research project is taken for a coding one")
	}
	if s.IsCoding("no-such-project") || s.IsCoding("../x") {
		t.Error("a missing or invalid slug is taken for a coding project")
	}
}

func TestEveryProjectWriteRefusesACodingTask(t *testing.T) {
	s, path := withCoding(t)
	png := append([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}, make([]byte, 32)...)
	writes := map[string]func() error{
		"SaveBody":  func() error { _, err := s.SaveBody("reader-undo", "Rewritten.", "manual"); return err },
		"SetStatus": func() error { return s.SetStatus("reader-undo", "done") },
		"AppendChat": func() error {
			return s.AppendChat("reader-undo", "hi", "hello")
		},
		"ResetChat": func() error { return s.ResetChat("reader-undo") },
		"AddSource": func() error {
			_, err := s.AddSource("reader-undo", NewSource{Title: "A note", Kind: "text", Body: "Some text."})
			return err
		},
		"RemoveSource":   func() error { return s.RemoveSource("reader-undo", "a-note") },
		"SaveAttachment": func() error { _, err := s.SaveAttachment("reader-undo", "image/png", png); return err },
	}
	for name, write := range writes {
		if err := write(); !errors.Is(err, ErrCodingTask) {
			t.Errorf("%s: err = %v, want ErrCodingTask", name, err)
		}
	}
	if got, _ := os.ReadFile(path); string(got) != codingFixture {
		t.Error("the coding project's file changed")
	}
	if _, err := os.Stat(filepath.Join(s.Root, "04_Projects", "reader-undo")); !errors.Is(err, os.ErrNotExist) {
		t.Error("the writer created files in the coding project's folder")
	}
}

func TestACodingTaskCanStillBeRead(t *testing.T) {
	s, _ := withCoding(t)
	p, err := s.Load("reader-undo")
	if err != nil || p.FrontMatter["kind"] != "coding" {
		t.Fatalf("Load: %v %v", p, err)
	}
}

func TestOrdinaryProjectsAreStillWritten(t *testing.T) {
	s, _ := withCoding(t)
	if _, err := s.SaveBody("my-article", "# My Article\n\nNew body.", "manual"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus("my-article", "paused"); err != nil {
		t.Fatal(err)
	}
}
