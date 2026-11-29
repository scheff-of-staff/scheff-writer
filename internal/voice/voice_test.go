package voice

import (
	"strings"
	"testing"
)

func para(n int, c string) string { return strings.Repeat(c, n-1) + "." }

func TestSplitGroupsParagraphsVerbatim(t *testing.T) {
	text := para(300, "a") + "\n\n" + para(400, "b") + "\n\n\n" + para(500, "c") + "\n\n" + para(250, "d")
	ps := Split("cand1", text)
	if len(ps) != 2 {
		t.Fatalf("passages = %d: %+v", len(ps), lens(ps))
	}
	for _, p := range ps {
		if !strings.Contains(text, p.Text) {
			t.Fatalf("passage isn't a verbatim substring: %q", p.Text[:40])
		}
		if p.CandidateID != "cand1" {
			t.Fatalf("candidate = %q", p.CandidateID)
		}
	}
	// a+b reach the minimum together; c+d form the second.
	if !strings.HasPrefix(ps[0].Text, "aaa") || !strings.HasSuffix(ps[0].Text, "b.") {
		t.Fatalf("first passage = %q…", ps[0].Text[:20])
	}
	if !strings.Contains(ps[1].Text, "\n\n") || !strings.HasSuffix(ps[1].Text, "d.") {
		t.Fatalf("second passage wrong")
	}
}

func TestSplitKeepsOriginalSeparators(t *testing.T) {
	text := para(400, "a") + "\n\n\n" + para(400, "b")
	ps := Split("c", text)
	if len(ps) != 1 || ps[0].Text != text {
		t.Fatalf("got %+v", lens(ps))
	}
}

func TestSplitShortPieceIsOnePassage(t *testing.T) {
	ps := Split("c", "Short sentences win. Long ones need a reason to exist. Mostly they don't have one, and the reader can tell.")
	if len(ps) != 1 {
		t.Fatalf("passages = %d", len(ps))
	}
}

func TestSplitTinyPieceIsSkipped(t *testing.T) {
	if ps := Split("c", "Too short."); len(ps) != 0 {
		t.Fatalf("passages = %+v", ps)
	}
}

func TestSplitTrailingShortGroupJoinsPrevious(t *testing.T) {
	text := para(700, "a") + "\n\n" + para(100, "b")
	ps := Split("c", text)
	if len(ps) != 1 || ps[0].Text != text {
		t.Fatalf("got %+v", lens(ps))
	}
}

func TestSplitLongParagraphAtSentences(t *testing.T) {
	sentence := strings.Repeat("w", 99) + ". "
	text := strings.TrimSpace(strings.Repeat(sentence, 50)) // ~5,000 chars, one paragraph
	ps := Split("c", text)
	if len(ps) < 3 {
		t.Fatalf("passages = %d", len(ps))
	}
	for _, p := range ps {
		if len(p.Text) > MaxPassage {
			t.Fatalf("passage %d bytes", len(p.Text))
		}
		if !strings.HasSuffix(p.Text, ".") {
			t.Fatalf("passage doesn't end on a sentence: %q", p.Text[len(p.Text)-10:])
		}
		if !strings.Contains(text, p.Text) {
			t.Fatal("not verbatim")
		}
	}
}

func TestSplitLongParagraphWithoutSentences(t *testing.T) {
	text := strings.Repeat("é", 3000) // 6,000 bytes, no sentence breaks
	for _, p := range Split("c", text) {
		if len(p.Text) > MaxPassage || !strings.Contains(text, p.Text) {
			t.Fatalf("bad passage: %d bytes", len(p.Text))
		}
	}
}

func lens(ps []Passage) []int {
	out := make([]int, len(ps))
	for i, p := range ps {
		out[i] = len(p.Text)
	}
	return out
}

func TestFairShare(t *testing.T) {
	cases := []struct {
		sizes  []int
		budget int
		want   []int
	}{
		{[]int{100, 200}, 1000, []int{100, 200}},           // all fit
		{[]int{100, 900, 900}, 1000, []int{100, 450, 450}}, // small kept whole, large share the rest
		{[]int{600, 600}, 1000, []int{500, 500}},
		{nil, 1000, nil},
	}
	for _, c := range cases {
		got := FairShare(c.sizes, c.budget)
		if len(got) != len(c.want) {
			t.Fatalf("%v: got %v", c.sizes, got)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("%v budget %d: got %v want %v", c.sizes, c.budget, got, c.want)
			}
		}
	}
}

func mk(id, cand string, n int) Passage {
	return Passage{ID: id, CandidateID: cand, Text: strings.Repeat("x", n)}
}

func TestPackRankOrderAndCaps(t *testing.T) {
	ps := []Passage{mk("S1", "a", 1000), mk("S2", "a", 1000), mk("S3", "a", 1000), mk("S4", "b", 1000), mk("S5", "c", 1000)}
	got := Pack([]string{"S3", "S1", "S2", "S5", "S4"}, ps, 32*1024, 8, 2)
	ids := []string{}
	for _, p := range got {
		ids = append(ids, p.ID)
	}
	// S2 is the third from piece "a" and is skipped.
	if strings.Join(ids, ",") != "S3,S1,S5,S4" {
		t.Fatalf("ids = %v", ids)
	}
}

func TestPackBudgetAndMax(t *testing.T) {
	var ps []Passage
	var rank []string
	for i := 0; i < 12; i++ {
		id := "S" + string(rune('a'+i))
		ps = append(ps, mk(id, id, 5000))
		rank = append(rank, id)
	}
	got := Pack(rank, ps, 32*1024, 8, 2)
	if len(got) != 6 { // 6 × 5,000 fits 32 KB, a 7th doesn't
		t.Fatalf("len = %d", len(got))
	}
	got = Pack(rank, ps, 1<<20, 8, 2)
	if len(got) != 8 {
		t.Fatalf("max not applied: %d", len(got))
	}
}

func TestPackSkipsTooBigButKeepsGoing(t *testing.T) {
	ps := []Passage{mk("S1", "a", 30000), mk("S2", "b", 5000), mk("S3", "c", 1000)}
	got := Pack([]string{"S1", "S2", "S3"}, ps, 32*1024, 8, 2)
	if len(got) != 2 || got[0].ID != "S1" || got[1].ID != "S3" {
		t.Fatalf("got %+v", got)
	}
}

func TestPackIgnoresUnknownAndDuplicateIDs(t *testing.T) {
	ps := []Passage{mk("S1", "a", 10), mk("S2", "b", 10)}
	got := Pack([]string{"S9", "S2", "S2", "", "S1"}, ps, 1000, 8, 2)
	if len(got) != 2 || got[0].ID != "S2" || got[1].ID != "S1" {
		t.Fatalf("got %+v", got)
	}
}

func TestRoundRobinSpreadsAcrossPieces(t *testing.T) {
	groups := [][]Passage{
		{mk("a1", "a", 100), mk("a2", "a", 100), mk("a3", "a", 100)},
		{mk("b1", "b", 100)},
		{mk("c1", "c", 100), mk("c2", "c", 100)},
	}
	got := RoundRobin(groups, 450)
	ids := []string{}
	for _, p := range got {
		ids = append(ids, p.ID)
	}
	if strings.Join(ids, ",") != "a1,b1,c1,a2" {
		t.Fatalf("ids = %v", ids)
	}
	if all := RoundRobin(groups, 1<<20); len(all) != 6 {
		t.Fatalf("everything fits: %d", len(all))
	}
}
