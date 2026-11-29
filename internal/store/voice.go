package store

// Voice-builder staging: pieces of the author's own writing gathered
// for the voice builder (docs/voice-builder.md), one Markdown file per
// candidate under <root>/.writer/voice/. This is the writer's own
// folder; nothing here is read by Transform or chat, and nothing is
// written to the reference folder until the author saves a reviewed
// result (a later step).

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxCandidateText caps one gathered piece.
	MaxCandidateText = 64 * 1024
	// MaxCandidates caps the staging area.
	MaxCandidates = 50

	maxCandidateTitle = 200
	maxCandidateRef   = 2048
	maxFlagKey        = 4096
	voiceLockKey      = ".voice" // can't collide with a project slug
)

// VoiceOrigins are where a candidate can come from.
var VoiceOrigins = map[string]bool{"paste": true, "project": true, "url": true, "upload": true, "tone": true}

// CandidateIDRe is the generated candidate ID: stamp plus random hex.
var CandidateIDRe = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}-[0-9]{6}-[a-f0-9]{8}$`)

var toneNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,150}\.md$`)

// CandidateError is a validation failure whose message is written for
// the author and safe to show as-is (no paths, no content).
type CandidateError string

func (e CandidateError) Error() string { return string(e) }

var (
	// ErrDuplicate means a candidate with the same origin and ref exists.
	ErrDuplicate = CandidateError("That piece is already gathered.")
	// ErrTooManyCandidates means the staging area is full.
	ErrTooManyCandidates = CandidateError(fmt.Sprintf("At most %d pieces can be gathered. Remove some first.", MaxCandidates))
)

// Candidate is one gathered piece of writing.
type Candidate struct {
	ID       string
	Origin   string // one of VoiceOrigins
	Title    string
	Ref      string // project slug, URL, tone file name or upload name; "" for a paste
	Gathered time.Time
	Text     string // verbatim, trimmed, LF line endings
	Bytes    int
}

// NewCandidate is what callers supply to AddCandidate.
type NewCandidate struct {
	Origin, Title, Ref, Text string
}

func (s *Store) voiceDir() string { return filepath.Join(s.Root, ".writer", "voice") }

func (s *Store) candidatePath(id string) (string, error) {
	if !CandidateIDRe.MatchString(id) {
		return "", fmt.Errorf("invalid candidate id %q", id)
	}
	return filepath.Join(s.voiceDir(), id+".md"), nil
}

// AddCandidate validates and stores a gathered piece and returns its ID.
func (s *Store) AddCandidate(nc NewCandidate) (string, error) {
	if !VoiceOrigins[nc.Origin] {
		return "", CandidateError("Unknown kind of piece.")
	}
	text := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(nc.Text, "\r\n", "\n"), "\r", "\n"))
	switch {
	case text == "":
		return "", CandidateError("The piece is empty.")
	case len(text) > MaxCandidateText:
		return "", CandidateError(fmt.Sprintf("The piece is longer than %d KB. Use the part that sounds most like you.", MaxCandidateText/1024))
	case !utf8.ValidString(text) || strings.ContainsRune(text, 0):
		return "", CandidateError("The piece isn't plain text (UTF-8).")
	}
	ref := strings.TrimSpace(nc.Ref)
	if len(ref) > maxCandidateRef || strings.ContainsAny(ref, "\n\r") {
		return "", CandidateError("The piece's link or name is too long.")
	}
	title := strings.Join(strings.Fields(nc.Title), " ")
	if r := []rune(title); len(r) > maxCandidateTitle {
		title = string(r[:maxCandidateTitle])
	}
	if title == "" {
		title = "Untitled"
	}

	defer s.lock(voiceLockKey)()
	existing, err := s.Candidates()
	if err != nil {
		return "", err
	}
	if len(existing) >= MaxCandidates {
		return "", ErrTooManyCandidates
	}
	if ref != "" {
		for _, c := range existing {
			if c.Origin == nc.Origin && c.Ref == ref {
				return "", ErrDuplicate
			}
		}
	}

	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", err
	}
	now := s.now()
	id := stamp(now) + "-" + hex.EncodeToString(rnd[:])
	path, err := s.candidatePath(id)
	if err != nil {
		return "", err
	}
	fm := "origin: " + nc.Origin + "\ntitle: " + quote(title) + "\n"
	if ref != "" {
		fm += "ref: " + quote(ref) + "\n"
	}
	fm += "gathered: " + now.Format(time.RFC3339) + "\n"
	return id, atomicWrite(path, []byte("---\n"+fm+"---\n\n"+text+"\n"))
}

// Candidates lists gathered pieces, newest first. Files that aren't
// writer-generated candidates are ignored.
func (s *Store) Candidates() ([]Candidate, error) {
	entries, err := os.ReadDir(s.voiceDir())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []Candidate
	for _, e := range entries {
		id := strings.TrimSuffix(e.Name(), ".md")
		if e.IsDir() || id == e.Name() || !CandidateIDRe.MatchString(id) {
			continue
		}
		c, err := s.Candidate(id)
		if err != nil {
			continue
		}
		out = append(out, *c)
	}
	// IDs start with a sortable UTC stamp.
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// Candidate loads one gathered piece.
func (s *Store) Candidate(id string) (*Candidate, error) {
	path, err := s.candidatePath(id)
	if err != nil {
		return nil, err
	}
	raw, err := readFile(path)
	if err != nil {
		return nil, err
	}
	fmText, body, ok := splitFrontMatter(raw)
	if !ok {
		return nil, fmt.Errorf("candidate %s has no front matter", id)
	}
	fm := parseFM(fmText)
	c := &Candidate{ID: id, Origin: fm["origin"], Title: fm["title"], Ref: fm["ref"], Text: strings.TrimSpace(body)}
	c.Gathered, _ = time.Parse(time.RFC3339, fm["gathered"])
	c.Bytes = len(c.Text)
	return c, nil
}

// RemoveCandidate deletes a gathered piece (no-op if already gone).
func (s *Store) RemoveCandidate(id string) error {
	path, err := s.candidatePath(id)
	if err != nil {
		return err
	}
	defer s.lock(voiceLockKey)()
	for _, p := range []string{path, s.keptPath(id)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// keptPath is the side file holding the author's "keep" decisions for
// a candidate's flags. Its name never matches CandidateIDRe + ".md", so
// Candidates() skips it.
func (s *Store) keptPath(id string) string {
	return filepath.Join(s.voiceDir(), id+".kept.json")
}

// KeptFlags returns the flag keys the author chose to keep.
func (s *Store) KeptFlags(id string) (map[string]bool, error) {
	if _, err := s.candidatePath(id); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	raw, err := readFile(s.keptPath(id))
	if errors.Is(err, ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var keys []string
	if err := json.Unmarshal([]byte(raw), &keys); err != nil {
		return nil, fmt.Errorf("candidate %s: kept flags unreadable", id)
	}
	for _, k := range keys {
		out[k] = true
	}
	return out, nil
}

// KeepFlag records that the author keeps a flagged value as written.
// key is opaque here (the caller's flag key).
func (s *Store) KeepFlag(id, key string) error {
	path, err := s.candidatePath(id)
	if err != nil {
		return err
	}
	if key == "" || len(key) > maxFlagKey {
		return CandidateError("Invalid flag.")
	}
	defer s.lock(voiceLockKey)()
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	kept, err := s.KeptFlags(id)
	if err != nil {
		return err
	}
	kept[key] = true
	keys := make([]string, 0, len(kept))
	for k := range kept {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	b, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	return atomicWrite(s.keptPath(id), b)
}

// RedactCandidate replaces every occurrence of match in a candidate's
// text with placeholder. Front matter is kept byte-for-byte.
func (s *Store) RedactCandidate(id, match, placeholder string) error {
	path, err := s.candidatePath(id)
	if err != nil {
		return err
	}
	if match == "" || placeholder == "" || len(match) > maxFlagKey {
		return CandidateError("Invalid flag.")
	}
	defer s.lock(voiceLockKey)()
	raw, err := readFile(path)
	if err != nil {
		return err
	}
	fmText, body, ok := splitFrontMatter(raw)
	if !ok {
		return fmt.Errorf("candidate %s has no front matter", id)
	}
	text := strings.TrimSpace(body)
	if !strings.Contains(text, match) {
		return CandidateError("That text is no longer in the piece.")
	}
	text = strings.ReplaceAll(text, match, placeholder)
	return atomicWrite(path, []byte("---\n"+fmText+"\n---\n\n"+text+"\n"))
}

// ToneFileNames lists the reference folder's tone samples (the files
// Transform reads), newest first.
func (s *Store) ToneFileNames() ([]string, error) {
	dir := filepath.Join(s.Root, s.ReferenceDir, "tone")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	type f struct {
		name string
		mod  int64
	}
	var files []f
	for _, e := range entries {
		if e.IsDir() || !toneNameRe.MatchString(e.Name()) || strings.EqualFold(e.Name(), "README.md") {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, f{e.Name(), info.ModTime().UnixNano()})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod > files[j].mod })
	out := make([]string, len(files))
	for i, x := range files {
		out[i] = x.name
	}
	return out, nil
}

// ToneSample returns one tone sample's body (front matter removed).
func (s *Store) ToneSample(name string) (string, error) {
	if !toneNameRe.MatchString(name) || strings.EqualFold(name, "README.md") {
		return "", fmt.Errorf("invalid tone sample name %q", name)
	}
	dir := filepath.Join(s.Root, s.ReferenceDir, "tone")
	p := filepath.Clean(filepath.Join(dir, name))
	if filepath.Dir(p) != dir {
		return "", fmt.Errorf("invalid tone sample name %q", name)
	}
	raw, err := readFile(p)
	if err != nil {
		return "", err
	}
	_, body, ok := splitFrontMatter(raw)
	if !ok {
		body = raw
	}
	return strings.TrimSpace(body), nil
}
