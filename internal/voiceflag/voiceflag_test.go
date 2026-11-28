package voiceflag

import (
	"strings"
	"testing"
)

type hit struct {
	kind  Kind
	match string
}

func hits(fs []Flag) []hit {
	out := make([]hit, len(fs))
	for i, f := range fs {
		out[i] = hit{f.Kind, f.Match}
	}
	return out
}

func eq(a, b []hit) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func scan(t *testing.T, patterns []string, text string) []Flag {
	t.Helper()
	s, err := NewScanner(patterns)
	if err != nil {
		t.Fatal(err)
	}
	return s.Scan(text)
}

func TestScanEmails(t *testing.T) {
	got := hits(scan(t, nil, "Write to jo.smith+news@example.org, or JO@Mail.Example.co.uk."))
	want := []hit{{Email, "jo.smith+news@example.org"}, {Email, "JO@Mail.Example.co.uk"}}
	if !eq(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestScanPhones(t *testing.T) {
	text := "Call +1 (416) 555-0199 or 020 7946 0958. Not 2026-11-28 12:00, not 42, not 1234567, not v1.2.3.4."
	got := hits(scan(t, nil, text))
	want := []hit{{Phone, "+1 (416) 555-0199"}, {Phone, "020 7946 0958"}}
	if !eq(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestScanInternalLinks(t *testing.T) {
	text := strings.Join([]string{
		"public https://example.org/post is fine,",
		"see http://wiki.corp/runbooks/db,",
		"https://192.168.1.20:8443/admin,",
		"http://localhost:3000/x,",
		"https://grafana/d/abc (no dot),",
		"https://box.tail1234.ts.net/,",
		"http://[fd00::1]/,",
		"and the bare host build01.internal too.",
	}, " ")
	got := hits(scan(t, nil, text))
	want := []hit{
		{InternalLink, "http://wiki.corp/runbooks/db"},
		{InternalLink, "https://192.168.1.20:8443/admin"},
		{InternalLink, "http://localhost:3000/x"},
		{InternalLink, "https://grafana/d/abc"},
		{InternalLink, "https://box.tail1234.ts.net/"},
		{InternalLink, "http://[fd00::1]/"},
		{InternalLink, "build01.internal"},
	}
	if !eq(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestScanTrailingPunctuationNotPartOfLink(t *testing.T) {
	got := hits(scan(t, nil, "(see http://wiki.corp/page)."))
	if !eq(got, []hit{{InternalLink, "http://wiki.corp/page"}}) {
		t.Fatalf("got %v", got)
	}
}

func TestScanOperatorPatternsCaseInsensitive(t *testing.T) {
	got := hits(scan(t, []string{`acme\s+corp`, `project[- ]falcon`}, "At ACME  Corp we shipped Project Falcon."))
	want := []hit{{Pattern, "ACME  Corp"}, {Pattern, "Project Falcon"}}
	if !eq(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestScanOverlapKeepsOuter(t *testing.T) {
	// An email inside an internal link, a pattern inside an email.
	got := hits(scan(t, []string{`acme`}, "http://wiki.corp/u/a@acme.com and b@acme.com"))
	want := []hit{{InternalLink, "http://wiki.corp/u/a@acme.com"}, {Email, "b@acme.com"}}
	if !eq(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestScanOffsetsPointAtMatch(t *testing.T) {
	text := "héllo — mail me@example.org now"
	fs := scan(t, nil, text)
	if len(fs) != 1 || text[fs[0].Start:fs[0].End] != fs[0].Match {
		t.Fatalf("flags = %+v", fs)
	}
}

func TestScanSortedAndCapped(t *testing.T) {
	text := strings.Repeat("x@example.org ", MaxFlags+20)
	fs := scan(t, nil, text)
	if len(fs) != MaxFlags {
		t.Fatalf("len = %d", len(fs))
	}
	for i := 1; i < len(fs); i++ {
		if fs[i].Start < fs[i-1].Start {
			t.Fatal("not sorted")
		}
	}
}

func TestScanCleanText(t *testing.T) {
	if fs := scan(t, nil, "Rain doesn't make you slower. See https://example.org/rain."); len(fs) != 0 {
		t.Fatalf("flags = %+v", fs)
	}
}

func TestNilScannerStillScansBuiltIns(t *testing.T) {
	var s *Scanner
	if fs := s.Scan("a@example.org"); len(fs) != 1 {
		t.Fatalf("flags = %+v", fs)
	}
}

func TestEmptyPatternMatchesIgnored(t *testing.T) {
	if fs := scan(t, []string{`x*`}, "abc"); len(fs) != 0 {
		t.Fatalf("flags = %+v", fs)
	}
}

func TestKeyDistinguishesKindAndMatch(t *testing.T) {
	a := Flag{Kind: Email, Match: "a@b.co"}.Key()
	b := Flag{Kind: Pattern, Match: "a@b.co"}.Key()
	c := Flag{Kind: Email, Match: "a@b.co", Start: 9}.Key()
	if a == b || a != c {
		t.Fatalf("keys: %q %q %q", a, b, c)
	}
}

func TestParsePatterns(t *testing.T) {
	in := "# comment\n\n  acme\\.com  \n#another\nproject falcon\n"
	got, err := ParsePatterns(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, "|") != `acme\.com|project falcon` {
		t.Fatalf("got %q", got)
	}
}

func TestParsePatternsLimits(t *testing.T) {
	if _, err := ParsePatterns(strings.NewReader(strings.Repeat("a\n", MaxPatterns+1))); err == nil {
		t.Error("too many patterns accepted")
	}
	if _, err := ParsePatterns(strings.NewReader(strings.Repeat("a", maxPatternLen+1))); err == nil {
		t.Error("overlong pattern accepted")
	}
}

func TestNewScannerReportsBadPatternLine(t *testing.T) {
	_, err := NewScanner([]string{"fine", "(?<=lookbehind)x"})
	if err == nil || !strings.Contains(err.Error(), "pattern 2") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "lookbehind") {
		t.Fatalf("error echoes the pattern: %v", err)
	}
}

func TestPlaceholder(t *testing.T) {
	for k, want := range map[Kind]string{Email: "[email]", Phone: "[phone]", InternalLink: "[internal link]", Pattern: "[redacted]"} {
		if got := Placeholder(k); got != want {
			t.Errorf("%s: %q", k, got)
		}
	}
	if !ValidKind("email") || ValidKind("name") {
		t.Error("ValidKind")
	}
}
