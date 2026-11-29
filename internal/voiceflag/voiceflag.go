// Package voiceflag finds text in a gathered writing sample that may be
// private: email addresses, phone numbers, links to internal hosts, and
// anything matching the operator's own patterns. It only reports; the
// author decides to keep or redact each hit (docs/voice-builder.md,
// step 2). Pure functions, no I/O beyond reading a patterns file the
// caller opens.
//
// The checks lean towards flagging: a false positive costs one "keep"
// click, a miss sends private text to a model provider on every call.
package voiceflag

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Kind is what a flag found.
type Kind string

const (
	Email        Kind = "email"
	Phone        Kind = "phone"
	InternalLink Kind = "internal-link"
	Pattern      Kind = "pattern"
)

// ValidKind reports whether k names a Kind.
func ValidKind(k string) bool {
	switch Kind(k) {
	case Email, Phone, InternalLink, Pattern:
		return true
	}
	return false
}

// Placeholder is the text a redacted hit is replaced with.
func Placeholder(k Kind) string {
	switch k {
	case Email:
		return "[email]"
	case Phone:
		return "[phone]"
	case InternalLink:
		return "[internal link]"
	}
	return "[redacted]"
}

const (
	// MaxFlags caps the flags reported for one text.
	MaxFlags = 500
	// MaxPatterns caps the operator's pattern file.
	MaxPatterns   = 500
	maxPatternLen = 500
)

// Flag is one hit. Start and End are byte offsets into the text.
type Flag struct {
	Kind       Kind
	Match      string
	Start, End int
}

// Key identifies a flag by what it found, not where: keeping a value
// keeps every occurrence of it in that piece.
func (f Flag) Key() string { return string(f.Kind) + "\x00" + f.Match }

var (
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
	phoneRe = regexp.MustCompile(`\+?\(?\d[\d .()-]{7,}\d`)
	isoDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)
	urlRe   = regexp.MustCompile(`(?i)\bhttps?://[^\s<>"'` + "`" + `]+`)
	// Bare host names under an internal suffix, e.g. "build01.internal".
	bareHostRe = regexp.MustCompile(`(?i)\b[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*\.(?:local|internal|lan|corp|intranet|localdomain|home\.arpa|ts\.net)\b`)
)

// internalSuffixes are host suffixes that never name a public site.
var internalSuffixes = []string{
	".local", ".internal", ".lan", ".corp", ".home", ".intranet", ".private",
	".localdomain", ".localhost", ".home.arpa", ".ts.net",
}

// Scanner holds the operator's compiled patterns. The zero value (and
// a nil *Scanner) runs the built-in checks only.
type Scanner struct {
	patterns []*regexp.Regexp
}

// NewScanner compiles patterns case-insensitively.
func NewScanner(patterns []string) (*Scanner, error) {
	s := &Scanner{}
	for i, p := range patterns {
		re, err := regexp.Compile("(?i)" + p)
		if err != nil {
			// Never echo the pattern or the parser's message (which
			// quotes it): patterns are personal data and this ends up
			// in logs.
			return nil, fmt.Errorf("pattern %d (counting non-comment lines) isn't a valid Go regular expression (no lookarounds or backreferences)", i+1)
		}
		s.patterns = append(s.patterns, re)
	}
	return s, nil
}

// ParsePatterns reads one regular expression per line; blank lines and
// lines starting with # are skipped (the .pii-patterns format).
func ParsePatterns(r io.Reader) ([]string, error) {
	var out []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), maxPatternLen+2)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if len(line) > maxPatternLen {
			return nil, fmt.Errorf("a pattern is longer than %d characters", maxPatternLen)
		}
		if len(out) >= MaxPatterns {
			return nil, fmt.Errorf("more than %d patterns", MaxPatterns)
		}
		out = append(out, line)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("a pattern is longer than %d characters", maxPatternLen)
	}
	return out, nil
}

// Scan returns the flags in text, in order, with overlapping hits
// merged into the outermost one.
func (s *Scanner) Scan(text string) []Flag {
	var all []Flag
	add := func(k Kind, start, end int) {
		if end > start {
			all = append(all, Flag{Kind: k, Match: text[start:end], Start: start, End: end})
		}
	}
	for _, loc := range urlRe.FindAllStringIndex(text, -1) {
		start, end := loc[0], trimURLEnd(text, loc[0], loc[1])
		if internalURL(text[start:end]) {
			add(InternalLink, start, end)
		}
	}
	for _, loc := range bareHostRe.FindAllStringIndex(text, -1) {
		add(InternalLink, loc[0], loc[1])
	}
	for _, loc := range emailRe.FindAllStringIndex(text, -1) {
		add(Email, loc[0], loc[1])
	}
	for _, loc := range phoneRe.FindAllStringIndex(text, -1) {
		m := text[loc[0]:loc[1]]
		if isoDate.MatchString(m) || (loc[0] > 0 && isWordByte(text[loc[0]-1])) {
			continue
		}
		if n := countDigits(m); n >= 9 && n <= 15 {
			add(Phone, loc[0], loc[1])
		}
	}
	if s != nil {
		for _, re := range s.patterns {
			for _, loc := range re.FindAllStringIndex(text, -1) {
				add(Pattern, loc[0], loc[1])
			}
		}
	}

	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Start != all[j].Start {
			return all[i].Start < all[j].Start
		}
		return all[i].End > all[j].End
	})
	var out []Flag
	end := -1
	for _, f := range all {
		if f.Start < end {
			continue // inside an earlier, outer hit
		}
		out = append(out, f)
		end = f.End
		if len(out) == MaxFlags {
			break
		}
	}
	return out
}

// trimURLEnd drops sentence punctuation after a URL, and a closing
// bracket that has no opening partner inside it.
func trimURLEnd(text string, start, end int) int {
	for end > start {
		c := text[end-1]
		switch c {
		case '.', ',', ';', ':', '!', '?', '\'', '"':
			end--
			continue
		case ')', ']':
			open, closeB := byte('('), byte(')')
			if c == ']' {
				open, closeB = '[', ']'
			}
			u := text[start:end]
			if strings.Count(u, string(closeB)) > strings.Count(u, string(open)) {
				end--
				continue
			}
		}
		break
	}
	return end
}

func internalURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return true // unparseable: let the author look at it
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	switch {
	case host == "", host == "localhost":
		return true
	case net.ParseIP(host) != nil:
		return true
	case !strings.Contains(host, "."):
		return true
	}
	for _, suf := range internalSuffixes {
		if strings.HasSuffix(host, suf) {
			return true
		}
	}
	return false
}

func countDigits(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			n++
		}
	}
	return n
}

func isWordByte(c byte) bool {
	return c == '_' || c == '.' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
