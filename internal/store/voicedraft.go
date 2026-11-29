package store

// The voice builder's draft (step 3–4 output) lives beside the gathered
// pieces as .writer/voice/draft.json until the author reviews it. It is
// never read by Transform or chat.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const maxDraftFile = 256 * 1024

// VoicePoint is one drafted bullet and the candidate IDs behind it.
type VoicePoint struct {
	Text   string   `json:"text"`
	Pieces []string `json:"pieces"`
}

// VoiceSample is one selected passage, verbatim from a candidate.
type VoiceSample struct {
	CandidateID string `json:"candidate_id"`
	Title       string `json:"title"`
	Origin      string `json:"origin"`
	Ref         string `json:"ref,omitempty"`
	Text        string `json:"text"`
	Reason      string `json:"reason"`
}

// VoiceBasis records a candidate and its text hash at draft time, so a
// later change makes the draft visibly stale.
type VoiceBasis struct {
	CandidateID string `json:"candidate_id"`
	Hash        string `json:"hash"`
}

// VoiceDraft is a drafted voice awaiting review.
type VoiceDraft struct {
	Created       time.Time     `json:"created"`
	Model         string        `json:"model"`
	SentenceLevel []VoicePoint  `json:"sentence_level"`
	NeverWrite    []VoicePoint  `json:"never_write"`
	Samples       []VoiceSample `json:"samples"`
	Basis         []VoiceBasis  `json:"basis"`
}

func (s *Store) draftPath() string { return filepath.Join(s.voiceDir(), "draft.json") }

// CandidateHash fingerprints a candidate's text.
func CandidateHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}

// SaveVoiceDraft replaces the current draft.
func (s *Store) SaveVoiceDraft(d *VoiceDraft) error {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if len(b) > maxDraftFile {
		return errors.New("draft too large")
	}
	defer s.lock(voiceLockKey)()
	return atomicWrite(s.draftPath(), b)
}

// VoiceDraft returns the current draft, or nil when there is none.
func (s *Store) VoiceDraft() (*VoiceDraft, error) {
	raw, err := readFile(s.draftPath())
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var d VoiceDraft
	if err := json.Unmarshal([]byte(raw), &d); err != nil {
		return nil, fmt.Errorf("voice draft unreadable")
	}
	return &d, nil
}

var h2Re = regexp.MustCompile(`(?m)^## .*$`)

// VoiceSections returns the bodies of profile.md's two voice sections
// ("## Voice — sentence-level" and "## Voice — what I'd never write").
// A missing profile, a missing section or the template's parenthesised
// placeholder all read as "".
func (s *Store) VoiceSections() (sentence, never string, err error) {
	body, err := s.Profile()
	if err != nil || body == "" {
		return "", "", err
	}
	locs := h2Re.FindAllStringIndex(body, -1)
	for i, loc := range locs {
		heading := strings.ToLower(body[loc[0]:loc[1]])
		if !strings.HasPrefix(heading, "## voice") {
			continue
		}
		end := len(body)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		section := strings.TrimSpace(body[loc[1]:end])
		if strings.HasPrefix(section, "(") {
			section = "" // the template's instructions, not the author's words
		}
		switch {
		case strings.Contains(heading, "sentence"):
			sentence = section
		case strings.Contains(heading, "never"):
			never = section
		}
	}
	return sentence, never, nil
}
