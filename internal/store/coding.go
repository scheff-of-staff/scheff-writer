package store

import (
	"errors"
	"strings"
)

// ErrCodingTask refuses a write to a kind: coding project. Such a project
// is a task for Scheff of Staff's coding agent, not a piece of writing:
// its request is the record of what the agent ran, and its folder holds
// the agent's run record. The writer may read one but never writes it.
// (The message has no ": ", since the web layer shows the text before
// the first one.)
var ErrCodingTask = errors.New("this is a coding task, which isn't edited in the writer")

// IsCoding reports whether slug names a kind: coding project. An invalid
// slug or a missing or unreadable project is not one.
func (s *Store) IsCoding(slug string) bool {
	path, err := s.masterPath(slug)
	if err != nil {
		return false
	}
	raw, err := readFile(path)
	if err != nil {
		return false
	}
	fm, _, ok := splitFrontMatter(raw)
	return ok && strings.EqualFold(strings.TrimSpace(parseFM(fm)["kind"]), "coding")
}

// refuseCoding is the first step of every write into a project.
func (s *Store) refuseCoding(slug string) error {
	if s.IsCoding(slug) {
		return ErrCodingTask
	}
	return nil
}
