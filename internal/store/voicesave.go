package store

// Saving a reviewed voice (docs/voice-builder.md, step 5): the only
// place the writer writes to the reference folder. It runs only on an
// explicit save by the author (Scheff contracts §1: 06_Reference/ is
// written by an explicit operator action in a package UI).
//
// One locked operation:
//  1. refuse if profile.md changed since the review page loaded;
//  2. move the current tone/*.md into tone/archive/<stamp>/;
//  3. write the new samples;
//  4. rewrite only the two voice sections of profile.md (front matter
//     and every other section stay byte-for-byte).
//
// If a later step fails, the earlier ones are undone.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// MaxVoiceSection caps one edited voice section.
	MaxVoiceSection = 4096
	// MaxToneSamples caps the samples saved at once.
	MaxToneSamples = 8

	referenceLockKey = ".reference"

	headingSentence = "## Voice — sentence-level"
	headingNever    = "## Voice — what I'd never write"
)

// ErrProfileChanged means profile.md changed after the review loaded.
var ErrProfileChanged = CandidateError("Your profile changed since you opened this review. Reload the page and check it again.")

// NewToneSample is one sample to write to tone/.
type NewToneSample struct {
	Title, Origin, Ref, Text string
}

// SaveVoiceRequest is a reviewed voice to save.
type SaveVoiceRequest struct {
	// ExpectProfileHash is ProfileHash() as it was when the review
	// page loaded.
	ExpectProfileHash string
	Sentence, Never   string
	// Samples replace the current tone/ set. Empty leaves tone/ as is.
	Samples []NewToneSample
}

// SaveVoiceResult reports what changed.
type SaveVoiceResult struct {
	Archived, Written int
	ArchiveDir        string // relative to the reference folder; "" when nothing was archived
	ProfileBytes      int    // size of the profile body after saving
}

func (s *Store) profilePath() string { return filepath.Join(s.Root, s.ReferenceDir, "profile.md") }
func (s *Store) toneDir() string     { return filepath.Join(s.Root, s.ReferenceDir, "tone") }

// ProfileHash fingerprints profile.md as it is now ("none" when missing).
func (s *Store) ProfileHash() (string, error) {
	raw, err := readFile(s.profilePath())
	if errors.Is(err, ErrNotFound) {
		return "none", nil
	}
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]), nil
}

// SaveVoice applies a reviewed voice. See the file comment.
func (s *Store) SaveVoice(req SaveVoiceRequest) (*SaveVoiceResult, error) {
	sentence, err := cleanSection(req.Sentence)
	if err != nil {
		return nil, err
	}
	never, err := cleanSection(req.Never)
	if err != nil {
		return nil, err
	}
	if len(req.Samples) > MaxToneSamples {
		return nil, CandidateError(fmt.Sprintf("At most %d samples can be saved.", MaxToneSamples))
	}
	for _, smp := range req.Samples {
		t := strings.TrimSpace(smp.Text)
		if t == "" || len(t) > MaxCandidateText || !utf8.ValidString(t) {
			return nil, CandidateError("A sample is empty, too long or not plain text.")
		}
	}
	if sentence == "" && never == "" && len(req.Samples) == 0 {
		return nil, CandidateError("Nothing to save.")
	}

	defer s.lock(referenceLockKey)()
	defer s.lock(voiceLockKey)()

	cur, err := s.ProfileHash()
	if err != nil {
		return nil, err
	}
	if cur != req.ExpectProfileHash {
		return nil, ErrProfileChanged
	}
	raw, err := readFile(s.profilePath())
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	var profile string
	if errors.Is(err, ErrNotFound) {
		profile = newProfile(sentence, never)
	} else {
		profile = replaceSection(raw, "sentence", headingSentence, sentence)
		profile = replaceSection(profile, "never", headingNever, never)
	}

	res := &SaveVoiceResult{}
	var moved [][2]string // from, to
	var written []string
	var archiveDir string
	undo := func() {
		for _, p := range written {
			_ = os.Remove(p)
		}
		for i := len(moved) - 1; i >= 0; i-- {
			_ = os.Rename(moved[i][1], moved[i][0])
		}
		if archiveDir != "" {
			_ = os.Remove(archiveDir) // only if empty
		}
	}

	if len(req.Samples) > 0 {
		names, err := s.ToneFileNames()
		if err != nil {
			return nil, err
		}
		if len(names) > 0 {
			archiveDir = filepath.Join(s.toneDir(), "archive", stamp(s.now()))
			for i := 2; ; i++ {
				if _, err := os.Stat(archiveDir); errors.Is(err, os.ErrNotExist) {
					break
				}
				archiveDir = filepath.Join(s.toneDir(), "archive", fmt.Sprintf("%s-%d", stamp(s.now()), i))
			}
			if err := os.MkdirAll(archiveDir, 0o755); err != nil {
				return nil, err
			}
			for _, n := range names {
				from, to := filepath.Join(s.toneDir(), n), filepath.Join(archiveDir, n)
				if err := os.Rename(from, to); err != nil {
					undo()
					return nil, err
				}
				moved = append(moved, [2]string{from, to})
			}
			res.Archived = len(moved)
			res.ArchiveDir, _ = filepath.Rel(filepath.Join(s.Root, s.ReferenceDir), archiveDir)
			res.ArchiveDir = filepath.ToSlash(res.ArchiveDir)
		}
		date := s.now().Format("2006-01-02")
		for i, smp := range req.Samples {
			name := fmt.Sprintf("%s-%02d-%s.md", date, i+1, sampleSlug(smp.Title))
			p := filepath.Join(s.toneDir(), name)
			if _, err := os.Stat(p); err == nil {
				undo()
				return nil, fmt.Errorf("sample %s already exists", name)
			}
			fm := "source: " + quote(smp.Origin) + "\ntitle: " + quote(smp.Title) + "\n"
			if smp.Ref != "" {
				fm += "ref: " + quote(smp.Ref) + "\n"
			}
			fm += "added: " + date + "\n"
			if err := atomicWrite(p, []byte("---\n"+fm+"---\n\n"+strings.TrimSpace(smp.Text)+"\n")); err != nil {
				undo()
				return nil, err
			}
			written = append(written, p)
		}
		res.Written = len(written)
	}

	if s.failProfileWrite {
		undo()
		return nil, errors.New("injected profile write failure")
	}
	if err := atomicWrite(s.profilePath(), []byte(profile)); err != nil {
		undo()
		return nil, err
	}
	if _, body, ok := splitFrontMatter(profile); ok {
		res.ProfileBytes = len(strings.TrimSpace(body))
	} else {
		res.ProfileBytes = len(strings.TrimSpace(profile))
	}
	return res, nil
}

var fenceLine = regexp.MustCompile(`^-{3,}\s*$`)

// cleanSection validates an edited section: plain text, no headings or
// front-matter fences (they would change the profile's structure).
func cleanSection(s string) (string, error) {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"))
	switch {
	case len(s) > MaxVoiceSection:
		return "", CandidateError(fmt.Sprintf("A voice section is longer than %d KB.", MaxVoiceSection/1024))
	case !utf8.ValidString(s) || strings.ContainsRune(s, 0):
		return "", CandidateError("A voice section isn't plain text.")
	}
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(t, "#") || fenceLine.MatchString(t) {
			return "", CandidateError("Voice sections can't contain headings or --- lines.")
		}
	}
	return s, nil
}

// replaceSection swaps the body of the first "## Voice…" heading whose
// text contains key, keeping every other byte. A missing section is
// appended with the canonical heading.
func replaceSection(raw, key, heading, text string) string {
	start := 0
	if strings.HasPrefix(raw, "---\n") {
		if end := strings.Index(raw[4:], "\n---"); end >= 0 {
			start = 4 + end + 4
		}
	}
	locs := h2Re.FindAllStringIndex(raw[start:], -1)
	for i, loc := range locs {
		h := strings.ToLower(raw[start+loc[0] : start+loc[1]])
		if !strings.HasPrefix(h, "## voice") || !strings.Contains(h, key) {
			continue
		}
		bodyStart := start + loc[1]
		if i+1 < len(locs) {
			next := start + locs[i+1][0]
			return raw[:bodyStart] + "\n\n" + text + "\n\n" + raw[next:]
		}
		return raw[:bodyStart] + "\n\n" + text + "\n"
	}
	out := raw
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	return out + "\n" + heading + "\n\n" + text + "\n"
}

func newProfile(sentence, never string) string {
	return "---\ntype: reference\npurpose: voice-and-background reference for scheff-writer (Transform and chat)\n" +
		"name: \"\"\npronouns: \"\"\n---\n\n# Profile\n\n" +
		headingSentence + "\n\n" + sentence + "\n\n" + headingNever + "\n\n" + never + "\n"
}

var sampleSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

func sampleSlug(title string) string {
	s := strings.Trim(sampleSlugRe.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(s) > 60 {
		s = strings.TrimRight(s[:60], "-")
	}
	if s == "" {
		s = "sample"
	}
	return s
}

// ClearVoiceDraft removes the saved draft (no-op if there is none).
func (s *Store) ClearVoiceDraft() error {
	defer s.lock(voiceLockKey)()
	if err := os.Remove(s.draftPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
