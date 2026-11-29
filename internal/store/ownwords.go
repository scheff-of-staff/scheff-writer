package store

// "In my own words": a free-text section of profile.md where the author
// describes their voice and values themselves ("I try to be respectful",
// "I'd never write NSFW content"). It is written only by an explicit
// save from the Your voice page, sent with every Transform and chat as
// part of the profile, and treated as authoritative by the voice draft.
//
// A new section goes in before the other voice sections, so it stays
// inside the first 4 KB of the profile that Transform and chat send.

import (
	"errors"
	"strings"
)

const headingOwnWords = "## Voice — in my own words"

// VoiceOwnWords returns the "in my own words" section ("" when there is
// none, or only the template's parenthesised placeholder).
func (s *Store) VoiceOwnWords() (string, error) {
	body, err := s.Profile()
	if err != nil || body == "" {
		return "", err
	}
	locs := h2Re.FindAllStringIndex(body, -1)
	for i, loc := range locs {
		h := strings.ToLower(body[loc[0]:loc[1]])
		if !strings.HasPrefix(h, "## voice") || !strings.Contains(h, "own words") {
			continue
		}
		end := len(body)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		section := strings.TrimSpace(body[loc[1]:end])
		if strings.HasPrefix(section, "(") {
			return "", nil
		}
		return section, nil
	}
	return "", nil
}

// SaveOwnWords writes the "in my own words" section, refusing if
// profile.md changed since expectHash (ProfileHash at page load). Every
// other byte of the profile is kept. Empty text clears the section.
func (s *Store) SaveOwnWords(expectHash, text string) error {
	text, err := cleanSection(text)
	if err != nil {
		return err
	}
	defer s.lock(referenceLockKey)()

	cur, err := s.ProfileHash()
	if err != nil {
		return err
	}
	if cur != expectHash {
		return ErrProfileChanged
	}
	raw, err := readFile(s.profilePath())
	missing := errors.Is(err, ErrNotFound)
	if err != nil && !missing {
		return err
	}
	if missing {
		if text == "" {
			return nil
		}
		return atomicWrite(s.profilePath(), []byte(
			"---\ntype: reference\npurpose: voice-and-background reference for scheff-writer (Transform and chat)\n"+
				"name: \"\"\npronouns: \"\"\n---\n\n# Profile\n\n"+headingOwnWords+"\n\n"+text+"\n"))
	}

	start := 0
	if strings.HasPrefix(raw, "---\n") {
		if end := strings.Index(raw[4:], "\n---"); end >= 0 {
			start = 4 + end + 4
		}
	}
	locs := h2Re.FindAllStringIndex(raw[start:], -1)
	firstVoice := -1
	for _, loc := range locs {
		h := strings.ToLower(raw[start+loc[0] : start+loc[1]])
		if !strings.HasPrefix(h, "## voice") {
			continue
		}
		if strings.Contains(h, "own words") {
			return atomicWrite(s.profilePath(), []byte(replaceSection(raw, "own words", headingOwnWords, text)))
		}
		if firstVoice < 0 {
			firstVoice = start + loc[0]
		}
	}
	if text == "" {
		return nil
	}
	if firstVoice >= 0 {
		return atomicWrite(s.profilePath(), []byte(raw[:firstVoice]+headingOwnWords+"\n\n"+text+"\n\n"+raw[firstVoice:]))
	}
	return atomicWrite(s.profilePath(), []byte(replaceSection(raw, "own words", headingOwnWords, text)))
}
