// Package voice holds the voice builder's text handling that doesn't
// touch the network or disk: splitting a piece into passages, sharing
// an input budget fairly between pieces, and packing ranked passages
// into the tone-sample budget (docs/voice-builder.md, steps 3 and 4).
//
// Passages are always exact substrings of the author's text, so the
// excerpts that end up as samples are their words, never a model's.
package voice

import (
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// MinPassage is the size a passage grows to before it's closed.
	MinPassage = 600
	// MaxPassage caps one passage.
	MaxPassage = 2000
	// minPiece is the smallest piece worth a passage.
	minPiece = 80
)

// Passage is one excerpt of a gathered piece.
type Passage struct {
	ID          string // set by the caller (e.g. "S3")
	CandidateID string
	Text        string
}

type span struct{ start, end int }

// Split cuts text into passages of whole paragraphs, roughly
// MinPassage to MaxPassage bytes, each an exact substring of text.
func Split(candidateID, text string) []Passage {
	if len(strings.TrimSpace(text)) < minPiece {
		return nil
	}
	var groups []span
	cur := span{-1, -1}
	flush := func() {
		if cur.start >= 0 {
			groups = append(groups, cur)
			cur = span{-1, -1}
		}
	}
	for _, p := range paragraphs(text) {
		for _, piece := range cutLong(text, p) {
			if cur.start >= 0 && piece.end-cur.start > MaxPassage {
				flush()
			}
			if cur.start < 0 {
				cur.start = piece.start
			}
			cur.end = piece.end
			if cur.end-cur.start >= MinPassage {
				flush()
			}
		}
	}
	// A short tail joins the group before it when that still fits.
	if cur.start >= 0 {
		if n := len(groups); n > 0 && cur.end-groups[n-1].start <= MaxPassage && cur.end-cur.start < MinPassage {
			groups[n-1].end = cur.end
		} else {
			groups = append(groups, cur)
		}
	}
	out := make([]Passage, 0, len(groups))
	for _, g := range groups {
		out = append(out, Passage{CandidateID: candidateID, Text: text[g.start:g.end]})
	}
	return out
}

// paragraphs returns the spans of non-blank paragraphs (separated by
// one or more blank lines), trimmed of surrounding whitespace.
func paragraphs(text string) []span {
	var out []span
	i := 0
	for i < len(text) {
		for i < len(text) && isSpace(text[i]) {
			i++
		}
		if i >= len(text) {
			break
		}
		start := i
		end := strings.Index(text[i:], "\n\n")
		if end < 0 {
			end = len(text)
		} else {
			end += i
		}
		j := end
		for j > start && isSpace(text[j-1]) {
			j--
		}
		out = append(out, span{start, j})
		i = end
	}
	return out
}

// cutLong splits a paragraph longer than MaxPassage at sentence ends,
// or on rune boundaries when it has none.
func cutLong(text string, p span) []span {
	if p.end-p.start <= MaxPassage {
		return []span{p}
	}
	var out []span
	start := p.start
	for p.end-start > MaxPassage {
		limit := start + MaxPassage
		cut := -1
		for _, sep := range []string{". ", "? ", "! "} {
			if k := strings.LastIndex(text[start:limit], sep); k >= 0 && start+k+1 > cut {
				cut = start + k + 1
			}
		}
		if cut <= start+MinPassage/2 {
			cut = limit
			for cut > start && !utf8.RuneStart(text[cut]) {
				cut--
			}
		}
		out = append(out, span{start, cut})
		start = cut
		for start < p.end && isSpace(text[start]) {
			start++
		}
	}
	if start < p.end {
		out = append(out, span{start, p.end})
	}
	return out
}

func isSpace(c byte) bool { return c == ' ' || c == '\n' || c == '\t' || c == '\r' }

// FairShare divides budget between items of the given sizes: items
// smaller than an equal share keep their size, the rest split what's
// left equally (so the largest are trimmed first).
func FairShare(sizes []int, budget int) []int {
	if len(sizes) == 0 {
		return nil
	}
	out := make([]int, len(sizes))
	idx := make([]int, len(sizes))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return sizes[idx[a]] < sizes[idx[b]] })
	left := budget
	for n, i := range idx {
		share := left / (len(idx) - n)
		if sizes[i] <= share {
			out[i] = sizes[i]
		} else {
			out[i] = share
		}
		left -= out[i]
	}
	return out
}

// Pack takes passages in ranked order until the byte budget, the
// passage count or the per-piece cap stops it. A passage that doesn't
// fit is skipped and smaller ones after it are still considered.
// Unknown and repeated IDs are ignored.
func Pack(ranked []string, passages []Passage, budget, maxCount, perPiece int) []Passage {
	byID := make(map[string]Passage, len(passages))
	for _, p := range passages {
		byID[p.ID] = p
	}
	used := map[string]bool{}
	fromPiece := map[string]int{}
	total := 0
	var out []Passage
	for _, id := range ranked {
		p, ok := byID[id]
		if !ok || used[id] || len(out) >= maxCount {
			continue
		}
		if fromPiece[p.CandidateID] >= perPiece || total+len(p.Text) > budget {
			continue
		}
		used[id] = true
		fromPiece[p.CandidateID]++
		total += len(p.Text)
		out = append(out, p)
	}
	return out
}

// RoundRobin takes the first passage of each group, then the second of
// each, and so on, while they fit the byte budget, so no single piece
// crowds out the others.
func RoundRobin(groups [][]Passage, budget int) []Passage {
	var out []Passage
	total := 0
	for round := 0; ; round++ {
		more := false
		for _, g := range groups {
			if round >= len(g) {
				continue
			}
			more = true
			if total+len(g[round].Text) > budget {
				continue
			}
			total += len(g[round].Text)
			out = append(out, g[round])
		}
		if !more {
			return out
		}
	}
}
