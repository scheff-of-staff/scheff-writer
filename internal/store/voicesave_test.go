package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeRef(t *testing.T, s *Store, rel, body string) {
	t.Helper()
	p := filepath.Join(s.Root, "06_Reference", rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func saveReq(s *Store, t *testing.T) SaveVoiceRequest {
	t.Helper()
	h, err := s.ProfileHash()
	if err != nil {
		t.Fatal(err)
	}
	return SaveVoiceRequest{
		ExpectProfileHash: h,
		Sentence:          "- New sentence bullet.\n- Another.",
		Never:             "- New never bullet.",
		Samples: []NewToneSample{
			{Title: "Handoffs: what works", Origin: "project", Ref: "on-call-handoffs", Text: "Most handoffs fail for a boring reason."},
			{Title: "Rain", Origin: "tone", Ref: "cycling.md", Text: "Rain doesn't make you slower."},
		},
	}
}

func TestSaveVoiceRewritesOnlyVoiceSections(t *testing.T) {
	s, _ := newStore(t)
	writeRef(t, s, "profile.md", profileFixture)
	if _, err := s.SaveVoice(saveReq(s, t)); err != nil {
		t.Fatal(err)
	}
	got := read(t, s, "06_Reference/profile.md")
	want := strings.Replace(profileFixture,
		"## Voice — sentence-level\n\n- Short declarative sentences.\n- Dry, not snarky.\n\n",
		"## Voice — sentence-level\n\n- New sentence bullet.\n- Another.\n\n", 1)
	want = strings.Replace(want,
		"## Voice — what I'd never write\n\n- \"Synergies.\"\n\n",
		"## Voice — what I'd never write\n\n- New never bullet.\n\n", 1)
	if got != want {
		t.Fatalf("profile:\n%s\n---\nwant:\n%s", got, want)
	}
}

func TestSaveVoiceSectionAtEndOfFile(t *testing.T) {
	s, _ := newStore(t)
	writeRef(t, s, "profile.md", "---\nname: \"\"\n---\n\n# Profile\n\n## Voice — what I'd never write\n\n- old\n")
	req := saveReq(s, t)
	if _, err := s.SaveVoice(req); err != nil {
		t.Fatal(err)
	}
	got := read(t, s, "06_Reference/profile.md")
	want := "---\nname: \"\"\n---\n\n# Profile\n\n## Voice — what I'd never write\n\n- New never bullet.\n" +
		"\n## Voice — sentence-level\n\n- New sentence bullet.\n- Another.\n"
	if got != want {
		t.Fatalf("profile:\n%q\nwant:\n%q", got, want)
	}
}

func TestSaveVoiceCreatesProfile(t *testing.T) {
	s, _ := newStore(t)
	if _, err := s.SaveVoice(saveReq(s, t)); err != nil {
		t.Fatal(err)
	}
	got := read(t, s, "06_Reference/profile.md")
	for _, want := range []string{"---\ntype: reference\n", "# Profile", "## Voice — sentence-level\n\n- New sentence bullet.", "## Voice — what I'd never write\n\n- New never bullet."} {
		if !strings.Contains(got, want) {
			t.Errorf("new profile missing %q:\n%s", want, got)
		}
	}
	sent, never, _ := s.VoiceSections()
	if sent != "- New sentence bullet.\n- Another." || never != "- New never bullet." {
		t.Fatalf("round trip: %q / %q", sent, never)
	}
}

func TestSaveVoiceArchivesAndWritesSamples(t *testing.T) {
	s, c := newStore(t)
	c.t = time.Date(2026, 11, 28, 16, 30, 0, 0, time.UTC)
	writeRef(t, s, "tone/README.md", "how to use")
	writeRef(t, s, "tone/old-one.md", "Old one.")
	writeRef(t, s, "tone/old two.md", "Old two.")
	writeRef(t, s, "tone/archive/2026-01-01-000000/older.md", "Older.")
	res, err := s.SaveVoice(saveReq(s, t))
	if err != nil {
		t.Fatal(err)
	}
	if res.Archived != 2 || res.Written != 2 || res.ArchiveDir != "tone/archive/2026-11-28-163000" {
		t.Fatalf("result = %+v", res)
	}
	for _, rel := range []string{"tone/archive/2026-11-28-163000/old-one.md", "tone/archive/2026-11-28-163000/old two.md", "tone/README.md", "tone/archive/2026-01-01-000000/older.md"} {
		if _, err := os.Stat(filepath.Join(s.Root, "06_Reference", rel)); err != nil {
			t.Errorf("missing %s: %v", rel, err)
		}
	}
	names, _ := s.ToneFileNames()
	if len(names) != 2 {
		t.Fatalf("tone files = %v", names)
	}
	for _, n := range names {
		if !toneNameRe.MatchString(n) || !strings.HasPrefix(n, "2026-11-28-") {
			t.Errorf("bad sample name %q", n)
		}
	}
	samples, _ := s.ToneSamples(8)
	joined := strings.Join(samples, "|")
	if !strings.Contains(joined, "Most handoffs fail for a boring reason.") || strings.Contains(joined, "Old one.") {
		t.Fatalf("Transform would read: %q", joined)
	}
	raw := read(t, s, filepath.Join("06_Reference", "tone", names[0]))
	if !strings.Contains(raw, "source: ") || !strings.Contains(raw, "added: 2026-11-28") {
		t.Fatalf("sample front matter:\n%s", raw)
	}
}

func TestSaveVoiceRefusesChangedProfile(t *testing.T) {
	s, _ := newStore(t)
	writeRef(t, s, "profile.md", profileFixture)
	writeRef(t, s, "tone/old.md", "Old.")
	req := saveReq(s, t)
	writeRef(t, s, "profile.md", profileFixture+"\nEdited by hand meanwhile.\n")
	_, err := s.SaveVoice(req)
	if !errors.Is(err, ErrProfileChanged) {
		t.Fatalf("err = %v", err)
	}
	if got := read(t, s, "06_Reference/profile.md"); !strings.HasSuffix(got, "Edited by hand meanwhile.\n") {
		t.Fatal("profile overwritten")
	}
	if names, _ := s.ToneFileNames(); len(names) != 1 || names[0] != "old.md" {
		t.Fatalf("samples touched: %v", names)
	}
}

func TestSaveVoiceRefusesWhenProfileAppeared(t *testing.T) {
	s, _ := newStore(t)
	req := saveReq(s, t) // hash of "no profile"
	writeRef(t, s, "profile.md", profileFixture)
	if _, err := s.SaveVoice(req); !errors.Is(err, ErrProfileChanged) {
		t.Fatalf("err = %v", err)
	}
}

func TestSaveVoiceValidation(t *testing.T) {
	s, _ := newStore(t)
	base := saveReq(s, t)
	cases := map[string]func(r *SaveVoiceRequest){
		"heading in section": func(r *SaveVoiceRequest) { r.Sentence = "- ok\n## Sneaky heading\n- more" },
		"front matter fence": func(r *SaveVoiceRequest) { r.Never = "---\nname: x\n---" },
		"section too long":   func(r *SaveVoiceRequest) { r.Sentence = strings.Repeat("a", MaxVoiceSection+1) },
		"too many samples":   func(r *SaveVoiceRequest) { r.Samples = make([]NewToneSample, MaxToneSamples+1) },
		"empty sample":       func(r *SaveVoiceRequest) { r.Samples = []NewToneSample{{Title: "t", Text: "  "}} },
		"sample too long": func(r *SaveVoiceRequest) {
			r.Samples = []NewToneSample{{Title: "t", Text: strings.Repeat("a", MaxCandidateText+1)}}
		},
		"nothing to save":    func(r *SaveVoiceRequest) { r.Sentence, r.Never, r.Samples = " ", "", nil },
		"invalid utf-8 text": func(r *SaveVoiceRequest) { r.Never = "bad \xff" },
	}
	for name, mutate := range cases {
		r := base
		r.Samples = append([]NewToneSample(nil), base.Samples...)
		mutate(&r)
		if _, err := s.SaveVoice(r); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := os.Stat(filepath.Join(s.Root, "06_Reference")); !os.IsNotExist(err) {
		t.Fatal("a refused save wrote something")
	}
}

func TestSaveVoiceKeepsSamplesWhenNoneGiven(t *testing.T) {
	s, _ := newStore(t)
	writeRef(t, s, "tone/keep-me.md", "Keep me.")
	r := saveReq(s, t)
	r.Samples = nil
	res, err := s.SaveVoice(r)
	if err != nil {
		t.Fatal(err)
	}
	if res.Archived != 0 {
		t.Fatalf("archived = %d", res.Archived)
	}
	if names, _ := s.ToneFileNames(); len(names) != 1 || names[0] != "keep-me.md" {
		t.Fatalf("samples = %v", names)
	}
}

func TestSaveVoiceRollsBackOnFailure(t *testing.T) {
	s, _ := newStore(t)
	writeRef(t, s, "profile.md", profileFixture)
	writeRef(t, s, "tone/old.md", "Old.")
	r := saveReq(s, t)
	s.failProfileWrite = true
	if _, err := s.SaveVoice(r); err == nil {
		t.Fatal("injected failure not reported")
	}
	if got := read(t, s, "06_Reference/profile.md"); got != profileFixture {
		t.Fatal("profile changed")
	}
	names, _ := s.ToneFileNames()
	if len(names) != 1 || names[0] != "old.md" {
		t.Fatalf("samples not restored: %v", names)
	}
	entries, _ := os.ReadDir(filepath.Join(s.Root, "06_Reference", "tone", "archive"))
	for _, e := range entries {
		sub, _ := os.ReadDir(filepath.Join(s.Root, "06_Reference", "tone", "archive", e.Name()))
		if len(sub) != 0 {
			t.Fatalf("archive left behind: %s", e.Name())
		}
	}
}

func TestClearVoiceDraft(t *testing.T) {
	s, _ := newStore(t)
	_ = s.SaveVoiceDraft(&VoiceDraft{Model: "m"})
	if err := s.ClearVoiceDraft(); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.VoiceDraft(); d != nil {
		t.Fatal("draft still there")
	}
	if err := s.ClearVoiceDraft(); err != nil {
		t.Fatalf("second clear: %v", err)
	}
}
