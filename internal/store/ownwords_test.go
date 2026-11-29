package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const ownWords = "I'd never write demeaning content. I try to be respectful.\nI try to balance genders. No NSFW."

func TestSaveOwnWordsInsertsBeforeVoiceSections(t *testing.T) {
	s, _ := newStore(t)
	writeRef(t, s, "profile.md", profileFixture)
	h, _ := s.ProfileHash()
	if err := s.SaveOwnWords(h, ownWords); err != nil {
		t.Fatal(err)
	}
	got := read(t, s, "06_Reference/profile.md")
	want := strings.Replace(profileFixture, "## Voice — sentence-level\n",
		"## Voice — in my own words\n\n"+ownWords+"\n\n## Voice — sentence-level\n", 1)
	if got != want {
		t.Fatalf("profile:\n%s\n---\nwant:\n%s", got, want)
	}
	if w, err := s.VoiceOwnWords(); err != nil || w != ownWords {
		t.Fatalf("read back %q, %v", w, err)
	}
	// The other sections still read as before.
	sent, never, _ := s.VoiceSections()
	if sent != "- Short declarative sentences.\n- Dry, not snarky." || never != `- "Synergies."` {
		t.Fatalf("sections = %q / %q", sent, never)
	}
}

func TestSaveOwnWordsReplacesExisting(t *testing.T) {
	s, _ := newStore(t)
	writeRef(t, s, "profile.md", profileFixture)
	h, _ := s.ProfileHash()
	_ = s.SaveOwnWords(h, "First version.")
	h, _ = s.ProfileHash()
	if err := s.SaveOwnWords(h, ownWords); err != nil {
		t.Fatal(err)
	}
	got := read(t, s, "06_Reference/profile.md")
	if strings.Count(got, "## Voice — in my own words") != 1 || strings.Contains(got, "First version.") {
		t.Fatalf("profile:\n%s", got)
	}
}

func TestSaveOwnWordsWithoutVoiceSectionsOrProfile(t *testing.T) {
	s, _ := newStore(t)
	writeRef(t, s, "profile.md", "---\nname: \"\"\n---\n\n# Profile\n\n## Who I am\n\nAn engineer.\n")
	h, _ := s.ProfileHash()
	if err := s.SaveOwnWords(h, ownWords); err != nil {
		t.Fatal(err)
	}
	if got := read(t, s, "06_Reference/profile.md"); !strings.HasSuffix(got, "An engineer.\n\n## Voice — in my own words\n\n"+ownWords+"\n") {
		t.Fatalf("profile:\n%q", got)
	}

	s2, _ := newStore(t)
	h2, _ := s2.ProfileHash()
	if err := s2.SaveOwnWords(h2, ownWords); err != nil {
		t.Fatal(err)
	}
	got := read(t, s2, "06_Reference/profile.md")
	if !strings.HasPrefix(got, "---\ntype: reference\n") || !strings.Contains(got, "## Voice — in my own words\n\n"+ownWords) {
		t.Fatalf("new profile:\n%s", got)
	}
}

func TestSaveOwnWordsClearsWithEmptyText(t *testing.T) {
	s, _ := newStore(t)
	writeRef(t, s, "profile.md", profileFixture)
	h, _ := s.ProfileHash()
	_ = s.SaveOwnWords(h, ownWords)
	h, _ = s.ProfileHash()
	if err := s.SaveOwnWords(h, "  "); err != nil {
		t.Fatal(err)
	}
	if w, _ := s.VoiceOwnWords(); w != "" {
		t.Fatalf("own words = %q", w)
	}
}

func TestSaveOwnWordsRefusals(t *testing.T) {
	s, _ := newStore(t)
	writeRef(t, s, "profile.md", profileFixture)
	h, _ := s.ProfileHash()
	writeRef(t, s, "profile.md", profileFixture+"\nEdited meanwhile.\n")
	if err := s.SaveOwnWords(h, ownWords); !errors.Is(err, ErrProfileChanged) {
		t.Fatalf("stale: err = %v", err)
	}
	h, _ = s.ProfileHash()
	for name, text := range map[string]string{
		"heading":  "fine\n## Takeover",
		"fence":    "---",
		"too long": strings.Repeat("a", MaxVoiceSection+1),
		"bad utf8": "bad \xff",
	} {
		if err := s.SaveOwnWords(h, text); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if got := read(t, s, "06_Reference/profile.md"); got != profileFixture+"\nEdited meanwhile.\n" {
		t.Fatal("a refused save changed the profile")
	}
	if _, err := os.Stat(filepath.Join(s.Root, "06_Reference", "tone")); !os.IsNotExist(err) {
		t.Fatal("own words touched tone/")
	}
}

func TestSaveVoiceKeepsOwnWords(t *testing.T) {
	s, _ := newStore(t)
	writeRef(t, s, "profile.md", profileFixture)
	h, _ := s.ProfileHash()
	_ = s.SaveOwnWords(h, ownWords)
	if _, err := s.SaveVoice(saveReq(s, t)); err != nil {
		t.Fatal(err)
	}
	if w, _ := s.VoiceOwnWords(); w != ownWords {
		t.Fatalf("own words after a voice save = %q", w)
	}
}
