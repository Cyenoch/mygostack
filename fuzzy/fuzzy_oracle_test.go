// Fuzzy oracles verifying ASCII fast-path equivalence against a naive 2D
// unicode.SimpleFold rune DP (including cross-ASCII 's'/'ſ' and 'k'/'K' folds
// and >16384-cell greedy windows), long-lived Matcher scratch-slab isolation &
// lossless UTF-8 SpansInto/TextRangesInto clamping, and multi-field weight
// monotonicity & WithCrossFieldTerms iff laws.
//
//	MatchString("kelvin", "Kelvin") // -> matches cross-ASCII SimpleFold identically to Unicode DP
//	reusedMatcher.MatchFields(p, 2, ...) // -> equals fresh NewMatcher() after prior 4-field call
//	SpansInto(dst, utf8Text, midRuneRanges, hl) // -> 0 empty spans, valid UTF-8, joins to utf8Text
//	MatchFields(Compile("a b", WithCrossFieldTerms(true)), ...) // -> ok iff every term matches a weight>0 field
package fuzzy_test

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/Cyenoch/mygostack/fuzzy"
	"github.com/Cyenoch/mygostack/internal/oracle"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// =============================================================================
// Shared Naive From-Scratch Reference Model (2D unicode.SimpleFold Rune DP)
// =============================================================================

const refNegInf = math.MinInt / 4

func refRuneEq(a, b rune, caseSensitive bool) bool {
	if a == b {
		return true
	}
	if caseSensitive {
		return false
	}
	for f := unicode.SimpleFold(a); f != a; f = unicode.SimpleFold(f) {
		if f == b {
			return true
		}
	}
	return false
}

func refPosBonus(runes []rune, pos int, w fuzzy.Weights) int {
	if pos == 0 {
		return w.FirstChar
	}
	prev := runes[pos-1]
	curr := runes[pos]
	if prev == '/' {
		return w.Boundary + w.PathSep
	}
	if !unicode.IsLetter(prev) && !unicode.IsDigit(prev) {
		return w.Boundary
	}
	if unicode.Is(unicode.Han, curr) || unicode.Is(unicode.Han, prev) {
		return w.Boundary
	}
	if (unicode.IsLower(prev) && unicode.IsUpper(curr)) ||
		(unicode.IsLetter(prev) && unicode.IsDigit(curr)) {
		return w.CamelCase
	}
	return 0
}

func refNextChunk(prevBonus, currBonus int, w fuzzy.Weights) int {
	capCarry := max(w.Consecutive, w.Boundary)
	carry := min(prevBonus, capCarry)
	return max(carry, w.Consecutive, currBonus)
}

// refMatchTermDP aligns a single non-empty term against text using a naive 2D
// table over []rune with zero ASCII fast-paths or single-char / exact-run shortcuts.
// Returns inDP=false when winLen*mLen > 16384 (where production uses bounded greedy fallback).
func refMatchTermDP(term, text string, w fuzzy.Weights, cs bool) (score, textRunes int, ranges []fuzzy.Range, inDP, ok bool) {
	q := []rune(term)
	mLen := len(q)
	if text == "" || mLen == 0 {
		return 0, 0, nil, true, mLen == 0
	}
	var runes []rune
	var byteOff []int
	for idx, r := range text {
		runes = append(runes, r)
		byteOff = append(byteOff, idx)
	}
	byteOff = append(byteOff, len(text))
	n := len(runes)
	if n < mLen {
		return 0, n, nil, true, false
	}

	qi := 0
	first := 0
	endFirst := 0
	for i := range n {
		if refRuneEq(runes[i], q[qi], cs) {
			if qi == 0 {
				first = i
			}
			qi++
			if qi == mLen {
				endFirst = i
				break
			}
		}
	}
	if qi < mLen {
		return 0, n, nil, true, false
	}

	lastEnd := n - 1
	if mLen > 1 {
		lastEnd = endFirst
		for i := n - 1; i > endFirst; i-- {
			if refRuneEq(runes[i], q[mLen-1], cs) {
				lastEnd = i
				break
			}
		}
	}

	winLen := lastEnd - first + 1
	if mLen > 1 && winLen > 16384/mLen {
		return 0, n, nil, false, true
	}

	bonus := make([]int, winLen)
	for k := range winLen {
		bonus[k] = refPosBonus(runes, first+k, w)
	}

	scores := make([][]int, mLen)
	chunks := make([][]int, mLen)
	parent := make([][]int, mLen)
	for i := range mLen {
		scores[i] = make([]int, winLen)
		chunks[i] = make([]int, winLen)
		parent[i] = make([]int, winLen)
		for k := range winLen {
			scores[i][k] = refNegInf
			parent[i][k] = -1
		}
	}

	for k := range winLen {
		if refRuneEq(runes[first+k], q[0], cs) {
			sc := w.Match + bonus[k]
			if mLen == 1 && first+k == 0 {
				sc += w.ExactPrefix
			}
			scores[0][k] = sc
			chunks[0][k] = bonus[k]
			parent[0][k] = 0
		}
	}

	for i := 1; i < mLen; i++ {
		for k := i; k < winLen; k++ {
			if !refRuneEq(runes[first+k], q[i], cs) {
				continue
			}
			best := refNegInf
			bestFrom := -1
			bestChunk := 0

			if scores[i-1][k-1] > refNegInf {
				cb := refNextChunk(chunks[i-1][k-1], bonus[k], w)
				best = scores[i-1][k-1] + w.Match + cb
				bestFrom = k - 1
				bestChunk = cb
			}
			for prevK := 0; prevK <= k-2; prevK++ {
				if scores[i-1][prevK] <= refNegInf {
					continue
				}
				gap := k - prevK - 1
				sc := scores[i-1][prevK] + w.GapStart + (gap-1)*w.GapExtend + w.Match + bonus[k]
				if sc > best {
					best = sc
					bestFrom = prevK
					bestChunk = bonus[k]
				}
			}
			if i == mLen-1 && first == 0 && k == mLen-1 && best > refNegInf {
				best += w.ExactPrefix
			}
			scores[i][k] = best
			chunks[i][k] = bestChunk
			parent[i][k] = bestFrom
		}
	}

	bestScore := refNegInf
	bestEndK := -1
	for k := mLen - 1; k < winLen; k++ {
		if scores[mLen-1][k] > bestScore {
			bestScore = scores[mLen-1][k]
			bestEndK = k
		}
	}

	pos := make([]int, mLen)
	curK := bestEndK
	for i := mLen - 1; i >= 0; i-- {
		pos[i] = first + curK
		curK = parent[i][curK]
	}

	var raw []fuzzy.Range
	for _, pIdx := range pos {
		raw = append(raw, fuzzy.Range{Start: byteOff[pIdx], End: byteOff[pIdx+1]})
	}
	return bestScore, n, refCoalesceRanges(raw), true, true
}

func refCoalesceRanges(src []fuzzy.Range) []fuzzy.Range {
	if len(src) == 0 {
		return nil
	}
	sorted := slices.Clone(src)
	slices.SortFunc(sorted, func(a, b fuzzy.Range) int {
		return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(a.End, b.End))
	})
	out := []fuzzy.Range{sorted[0]}
	for _, r := range sorted[1:] {
		last := &out[len(out)-1]
		if r.Start <= last.End {
			if r.End > last.End {
				last.End = r.End
			}
		} else {
			out = append(out, r)
		}
	}
	return out
}

func refSplitTerms(query string, multiTerm bool) []string {
	if multiTerm {
		return strings.Fields(query)
	}
	if query == "" {
		return nil
	}
	return []string{query}
}

func refMatchPatternDP(query, text string, cs, multiTerm bool, w fuzzy.Weights) (alignScore, lenPenalty int, ranges []fuzzy.Range, allInDP, ok bool) {
	terms := refSplitTerms(query, multiTerm)
	if len(terms) == 0 {
		return 0, 0, nil, true, true
	}
	if text == "" {
		return 0, 0, nil, true, false
	}
	allInDP = true
	totalScore := 0
	totalQueryRunes := 0
	textRunes := 0
	var collected []fuzzy.Range
	for _, tm := range terms {
		totalQueryRunes += utf8.RuneCountInString(tm)
		sc, tr, rgs, inDP, matched := refMatchTermDP(tm, text, w, cs)
		if !matched {
			return 0, 0, nil, allInDP && inDP, false
		}
		if !inDP {
			allInDP = false
		}
		totalScore += sc
		textRunes = tr
		collected = append(collected, rgs...)
	}
	lp := 0
	if extra := textRunes - totalQueryRunes; extra > 0 {
		lp = extra * w.LengthPenalty
	}
	if !allInDP {
		return 0, lp, nil, false, true
	}
	return totalScore, lp, refCoalesceRanges(collected), true, true
}

func validateRangesOnText(text string, terms []string, cs bool, ranges []fuzzy.Range) (valid bool, reason string) {
	if len(terms) == 0 {
		if len(ranges) != 0 {
			return false, "empty query returned non-empty ranges"
		}
		return true, ""
	}
	if len(ranges) == 0 {
		return false, "non-empty matched query returned empty ranges"
	}
	var covered strings.Builder
	for i, r := range ranges {
		if r.Start < 0 || r.End <= r.Start || r.End > len(text) {
			return false, fmt.Sprintf("out-of-bounds or empty range[%d]=%+v (len=%d)", i, r, len(text))
		}
		if !utf8.RuneStart(text[r.Start]) {
			return false, fmt.Sprintf("range[%d].Start=%d splits UTF-8 rune", i, r.Start)
		}
		if r.End < len(text) && !utf8.RuneStart(text[r.End]) {
			return false, fmt.Sprintf("range[%d].End=%d splits UTF-8 rune", i, r.End)
		}
		if i > 0 && ranges[i-1].End >= r.Start {
			return false, fmt.Sprintf("uncoalesced or unsorted ranges %+v then %+v", ranges[i-1], r)
		}
		covered.WriteString(text[r.Start:r.End])
	}
	covRunes := []rune(covered.String())
	for _, tm := range terms {
		q := []rune(tm)
		qi := 0
		for _, cr := range covRunes {
			if refRuneEq(cr, q[qi], cs) {
				qi++
				if qi == len(q) {
					break
				}
			}
		}
		if qi < len(q) {
			return false, fmt.Sprintf("highlighted runes %q do not spell term %q", covered.String(), tm)
		}
	}
	return true, ""
}

// =============================================================================
// L-FUZZY-1: ASCII Fastpaths == Unicode DP, Cross-ASCII Folds & UTF-8 Boundaries
// =============================================================================

var fzTokenPool = [...]string{
	"a", "s", "k", "S", "K", "ſ", "K",
	"alpha", "Status", " Kelvin", "/src/pkg/", "_item-2",
	"日本語", "🚀", "é", "CamelCase9",
}

type f1Kind uint8

const (
	f1Generated f1Kind = iota
	f1CrossFoldKelvinLongS
	f1ASCIITrailingEmoji
	f1LargeGreedyWindow
)

var f1KindNames = [...]string{
	"f1Generated", "f1CrossFoldKelvinLongS", "f1ASCIITrailingEmoji", "f1LargeGreedyWindow",
}

type f1Op struct {
	Kind          f1Kind
	Query         string
	Text          string
	CaseSensitive bool
	MultiTerm     bool
}

type f1Obs struct {
	OK               bool
	InDP             bool
	Score            int
	Ranges           []fuzzy.Range
	RangesValid      bool
	RangesInvalidMsg string
	DiffUnicodeOK    bool
}

func eqF1Obs(a, b f1Obs) bool {
	return a.OK == b.OK &&
		a.InDP == b.InDP &&
		a.Score == b.Score &&
		slices.Equal(a.Ranges, b.Ranges) &&
		a.RangesValid == b.RangesValid &&
		a.DiffUnicodeOK == b.DiffUnicodeOK
}

func formatF1Op(op f1Op) string {
	kind := "f1Kind(0)"
	if int(op.Kind) < len(f1KindNames) {
		kind = f1KindNames[op.Kind]
	}
	return fmt.Sprintf("f1Op{Kind: %s, Query: %q, Text: %q, CaseSensitive: %v, MultiTerm: %v}",
		kind, op.Query, op.Text, op.CaseSensitive, op.MultiTerm)
}

func formatF1Obs(o f1Obs) string {
	return fmt.Sprintf("ok=%v inDP=%v score=%d ranges=%v valid=%v(%s) diffUni=%v",
		o.OK, o.InDP, o.Score, o.Ranges, o.RangesValid, o.RangesInvalidMsg, o.DiffUnicodeOK)
}

func decodeFuzzyString(b *oracle.ByteStream, maxParts int) string {
	n := b.Len(0, maxParts)
	var sb strings.Builder
	for range n {
		if b.Bool() {
			sb.WriteString(fzTokenPool[int(b.Byte())%len(fzTokenPool)])
		} else {
			sb.WriteString(b.ASCII(1, 4, "abskSK/_-01 "))
		}
	}
	return sb.String()
}

func decodeF1Ops(b *oracle.ByteStream) []f1Op {
	n := b.Len(4, 18)
	ops := make([]f1Op, n)
	for i := range n {
		roll := b.Byte() % 12
		kind := f1Generated
		var q, txt string
		switch {
		case roll == 9:
			kind = f1CrossFoldKelvinLongS
			q = oracle.Pick(b, "sk", "ks", "s k", "status kelvin")
			txt = oracle.Pick(b, "Kelvin_ſtaff", "ſecret/Key", "ſtaff Kelvin", "a_s_ſ_K")
		case roll == 10:
			kind = f1ASCIITrailingEmoji
			q = oracle.Pick(b, "src", "pk", "a")
			txt = oracle.Pick(b, "/src/pkg/main🚀", "alpha_pkg_日本語", "pkg/src/é🚀")
		case roll == 11:
			kind = f1LargeGreedyWindow
			q = "ak"
			txt = "a" + strings.Repeat("x", 8250) + "/ak_end"
		default:
			q = decodeFuzzyString(b, 3)
			txt = decodeFuzzyString(b, 6)
		}
		ops[i] = f1Op{
			Kind:          kind,
			Query:         q,
			Text:          txt,
			CaseSensitive: b.Byte()%4 == 0,
			MultiTerm:     b.Byte()%4 != 0,
		}
	}
	return ops
}

func shrinkF1Op(op f1Op) []f1Op {
	var out []f1Op
	if op.Kind == f1Generated && len(op.Text) > 4 {
		r := []rune(op.Text)
		if len(r) > 2 {
			c := op
			c.Text = string(r[:len(r)/2])
			out = append(out, c)
		}
	}
	if op.CaseSensitive {
		c := op
		c.CaseSensitive = false
		out = append(out, c)
	}
	return out
}

func isPureASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func modelF1(ops []f1Op) []f1Obs {
	w := fuzzy.DefaultWeights()
	out := make([]f1Obs, len(ops))
	for i, op := range ops {
		align, lp, rgs, inDP, ok := refMatchPatternDP(op.Query, op.Text, op.CaseSensitive, op.MultiTerm, w)
		sc := 0
		if ok && inDP {
			sc = align + lp
		}
		out[i] = f1Obs{
			OK:            ok,
			InDP:          inDP,
			Score:         sc,
			Ranges:        rgs,
			RangesValid:   true,
			DiffUnicodeOK: true,
		}
	}
	return out
}

func driveFuzzyASCIIUnicode(_ *oracle.Env, ops []f1Op, observe func(int, string, f1Obs), corruptScoreMutant bool) {
	w := fuzzy.DefaultWeights()
	wNoLP := w
	wNoLP.LengthPenalty = 0

	for step, op := range ops {
		opts := []fuzzy.Option{
			fuzzy.WithCaseSensitive(op.CaseSensitive),
			fuzzy.WithMultiTerm(op.MultiTerm),
		}
		got, ok := fuzzy.MatchString(op.Query, op.Text, opts...)
		if corruptScoreMutant && ok && op.Kind == f1CrossFoldKelvinLongS {
			got.Score += 7
		}

		terms := refSplitTerms(op.Query, op.MultiTerm)
		valid, msg := true, ""
		if ok {
			valid, msg = validateRangesOnText(op.Text, terms, op.CaseSensitive, got.Ranges)
		} else if len(got.Ranges) != 0 || got.Score != 0 {
			valid, msg = false, "unmatched result returned non-zero Score or Ranges"
		}

		// Differential ASCII vs forced-Unicode check (covers >16384-cell greedyASCII vs greedyUnicode too!).
		diffOK := true
		if isPureASCII(op.Query) && isPureASCII(op.Text) && len(terms) > 0 {
			pASCII := fuzzy.Compile(op.Query, fuzzy.WithCaseSensitive(op.CaseSensitive), fuzzy.WithMultiTerm(op.MultiTerm), fuzzy.WithWeights(wNoLP))
			m1, m2 := fuzzy.NewMatcher(), fuzzy.NewMatcher()
			scA, rgA, okA := m1.Match(pASCII, op.Text)
			// Appending U+03C0 ('π') forces matchTermASCII to delegate to matchTermUnicode on the identical ASCII prefix.
			scU, rgU, okU := m2.Match(pASCII, op.Text+"\u03c0")
			if okA != okU || scA != scU || !slices.Equal(rgA, rgU) {
				diffOK = false
			}
		}

		_, _, _, inDP, _ := refMatchPatternDP(op.Query, op.Text, op.CaseSensitive, op.MultiTerm, w)
		sc := got.Score
		rgs := slices.Clone(got.Ranges)
		if !inDP {
			// Above 16,384 DP cells production intentionally switches to bounded greedy approximation;
			// DiffUnicodeOK + RangesValid verify greedyASCII == greedyUnicode and UTF-8 / subsequence laws.
			sc = 0
			rgs = nil
		}

		observe(step, "match", f1Obs{
			OK:               ok,
			InDP:             inDP,
			Score:            sc,
			Ranges:           rgs,
			RangesValid:      valid,
			RangesInvalidMsg: msg,
			DiffUnicodeOK:    diffOK,
		})
	}
}

func propFuzzyASCIIUnicode() oracle.Property[f1Op, f1Obs, f1Obs] {
	const lawID = "L-FUZZY-1"
	return oracle.Property[f1Op, f1Obs, f1Obs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Across ASCII, multi-byte UTF-8, ASCII prefix + non-ASCII suffix, and cross-ASCII SimpleFold pairs ('s'/'ſ', 'k'/'K'): " +
				"all matchTermASCII fast-paths (mLen==1, winLen==mLen, dpASCII, and greedyASCII) agree 100% with matchTermUnicode and " +
				"with a naive 2D unicode.SimpleFold rune DP below maxDPCells, and every returned Range slice is coalesced, in-bounds, " +
				"aligned to utf8.RuneStart boundaries, and spells every query term as an ordered rune subsequence.",
			Authority: "fuzzy/matcher.go + fuzzy/options.go GoDoc & RFC Section 4.2.10 (L-FUZZY-1)",
			Limits:    "Matcher scratch-buffer reuse across calls and SpansInto clamping are owned by L-FUZZY-2; field weighting is owned by L-FUZZY-3.",
		},
		Owns:       []string{"Compile", "MatchString", "Matcher.Match", "WithCaseSensitive", "WithMultiTerm"},
		Decode:     decodeF1Ops,
		ShrinkOp:   shrinkF1Op,
		FormatOp:   formatF1Op,
		DigestObs:  formatF1Obs,
		FixedSeeds: []uint64{0xf771_1001, 0xf771_1002, 0xf771_1003, 0xf771_1004, 0xf771_1005},
		States: []string{
			"kelvin-and-long-s-unicode-fold",
			"ascii-match-with-trailing-utf8-emoji",
			"window-exceeds-16384-greedy-fallback",
		},
		Constructed: []oracle.Constructed[f1Op]{
			{
				Name: "cross-fold-trailing-utf8-and-greedy-window",
				Enters: []string{
					"kelvin-and-long-s-unicode-fold",
					"ascii-match-with-trailing-utf8-emoji",
					"window-exceeds-16384-greedy-fallback",
				},
				Build: func(base []f1Op) []f1Op {
					prefix := []f1Op{
						{Kind: f1CrossFoldKelvinLongS, Query: "sk", Text: "ſecret/Key", CaseSensitive: false, MultiTerm: true},
						{Kind: f1CrossFoldKelvinLongS, Query: "s k", Text: "a_s_ſ_K", CaseSensitive: false, MultiTerm: true},
						{Kind: f1ASCIITrailingEmoji, Query: "src", Text: "/src/pkg/main🚀", CaseSensitive: false, MultiTerm: true},
						{Kind: f1LargeGreedyWindow, Query: "ak", Text: "a" + strings.Repeat("x", 8250) + "/ak_end", CaseSensitive: false, MultiTerm: true},
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
		},
		Model: modelF1,
		Reached: func(ops []f1Op, trace []oracle.Record[f1Obs], _ []f1Obs) []string {
			var out []string
			sawFold, sawEmoji, sawGreedy := false, false, false
			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				if op.Kind == f1CrossFoldKelvinLongS && v.OK && !sawFold {
					sawFold = true
					out = append(out, "kelvin-and-long-s-unicode-fold")
				}
				if op.Kind == f1ASCIITrailingEmoji && v.OK && !sawEmoji {
					sawEmoji = true
					out = append(out, "ascii-match-with-trailing-utf8-emoji")
				}
				if !v.InDP && v.OK && v.DiffUnicodeOK && !sawGreedy {
					sawGreedy = true
					out = append(out, "window-exceeds-16384-greedy-fallback")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []f1Op, observe func(int, string, f1Obs)) {
			driveFuzzyASCIIUnicode(env, ops, observe, false)
		},
		Check: func(_ []f1Op, trace []oracle.Record[f1Obs], expected []f1Obs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.RangesValid {
					return oracle.Violate(rec.Step, "utf8-ranges-subsequence", lawID, got.RangesInvalidMsg)
				}
				if !got.DiffUnicodeOK {
					return oracle.Violate(rec.Step, "ascii-vs-unicode-fastpath", lawID,
						"matchTermASCII diverged from forced matchTermUnicode: "+formatF1Obs(got))
				}
				if v := oracle.DiffersFunc(rec.Step, "dp-equivalence", lawID, got, want, eqF1Obs, formatF1Obs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[f1Op, f1Obs]{
			{
				Name:            "corrupt-cross-fold-kelvin-score",
				LawID:           lawID,
				ConstructedName: "cross-fold-trailing-utf8-and-greedy-window",
				MutantDriver: func(env *oracle.Env, ops []f1Op, observe func(int, string, f1Obs)) {
					driveFuzzyASCIIUnicode(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleFuzzyASCIIUnicode(t *testing.T) {
	prop := propFuzzyASCIIUnicode()
	prop.RunTest(t)
}

func FuzzOracleFuzzyASCIIUnicode(f *testing.F) {
	prop := propFuzzyASCIIUnicode()
	prop.RunFuzz(f)
}

// =============================================================================
// L-FUZZY-2: Reused Matcher Scratch Independence & Spans Lossless Concatenation
// =============================================================================

type f2OpKind uint8

const (
	f2Match f2OpKind = iota
	f2SearchInto
	f2MatchFields
	f2SearchFieldsInto
	f2SpansAndTextRanges
)

var f2KindNames = [...]string{
	"f2Match", "f2SearchInto", "f2MatchFields", "f2SearchFieldsInto", "f2SpansAndTextRanges",
}

type f2Op struct {
	Kind        f2OpKind
	Query       string
	Items       []string
	FieldCount  int // 1..4
	FieldWeight [4]int
	CrossField  bool
	MaxResults  int
	RawRanges   []fuzzy.Range
}

type f2Obs struct {
	ReusedMatchesFresh bool
	SpansLosslessValid bool
	TextRangesValid    bool
	Summary            string
}

func formatF2Op(op f2Op) string {
	kind := "f2OpKind(0)"
	if int(op.Kind) < len(f2KindNames) {
		kind = f2KindNames[op.Kind]
	}
	var itemsSB strings.Builder
	itemsSB.WriteString("[]string{")
	for i, it := range op.Items {
		if i > 0 {
			itemsSB.WriteString(", ")
		}
		itemsSB.WriteString(fmt.Sprintf("%q", it))
	}
	itemsSB.WriteByte('}')

	var rgsSB strings.Builder
	rgsSB.WriteString("[]fuzzy.Range{")
	for i, rg := range op.RawRanges {
		if i > 0 {
			rgsSB.WriteString(", ")
		}
		rgsSB.WriteString(fmt.Sprintf("{Start: %d, End: %d}", rg.Start, rg.End))
	}
	rgsSB.WriteByte('}')

	return fmt.Sprintf("f2Op{Kind: %s, Query: %q, Items: %s, FieldCount: %d, FieldWeight: [4]int{%d, %d, %d, %d}, CrossField: %v, MaxResults: %d, RawRanges: %s}",
		kind, op.Query, itemsSB.String(), op.FieldCount,
		op.FieldWeight[0], op.FieldWeight[1], op.FieldWeight[2], op.FieldWeight[3],
		op.CrossField, op.MaxResults, rgsSB.String())
}

func formatF2Obs(o f2Obs) string {
	return fmt.Sprintf("reusedEQ=%v spansOK=%v textRgOK=%v sum=%s",
		o.ReusedMatchesFresh, o.SpansLosslessValid, o.TextRangesValid, o.Summary)
}

func decodeF2Ops(b *oracle.ByteStream) []f2Op {
	n := b.Len(6, 22)
	ops := make([]f2Op, n)
	for i := range n {
		kind := f2OpKind(b.Byte() % byte(len(f2KindNames)))
		itemCnt := b.Len(1, 5)
		items := make([]string, itemCnt)
		for k := range itemCnt {
			items[k] = decodeFuzzyString(b, 4)
		}
		var fw [4]int
		for f := range 4 {
			fw[f] = b.IntRange(0, 4)
		}
		rgCnt := b.Len(0, 4)
		rgs := make([]fuzzy.Range, rgCnt)
		for r := range rgCnt {
			rgs[r] = fuzzy.Range{Start: b.IntRange(-2, 18), End: b.IntRange(-1, 20)}
		}
		ops[i] = f2Op{
			Kind:        kind,
			Query:       decodeFuzzyString(b, 3),
			Items:       items,
			FieldCount:  b.IntRange(1, 4),
			FieldWeight: fw,
			CrossField:  b.Bool(),
			MaxResults:  b.IntRange(0, 3),
			RawRanges:   rgs,
		}
	}
	return ops
}

func shrinkF2Op(op f2Op) []f2Op {
	var out []f2Op
	if len(op.Items) > 1 {
		c := op
		c.Items = slices.Clone(op.Items[:1])
		out = append(out, c)
	}
	if op.CrossField {
		c := op
		c.CrossField = false
		out = append(out, c)
	}
	return out
}

func eqMatchSlice(a, b []fuzzy.Match) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Index != b[i].Index || a[i].Score != b[i].Score || !slices.Equal(a[i].Ranges, b[i].Ranges) {
			return false
		}
	}
	return true
}

func eqFieldMatchSlice(a, b []fuzzy.FieldMatch) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Field != b[i].Field || a[i].Index != b[i].Index || a[i].Score != b[i].Score || !slices.Equal(a[i].Ranges, b[i].Ranges) {
			return false
		}
	}
	return true
}

func verifySpansLossless(text string, spans []ui.Span) bool {
	if text == "" {
		return len(spans) == 0
	}
	if len(spans) == 0 {
		return false
	}
	var sb strings.Builder
	for _, sp := range spans {
		if sp.Text == "" || !utf8.ValidString(sp.Text) {
			return false
		}
		sb.WriteString(sp.Text)
	}
	return sb.String() == text
}

func verifyTextRanges(text string, trs []ui.TextRange, requireDisjoint bool, exactByteRanges []fuzzy.Range) bool {
	runes := []rune(text)
	totalRunes := len(runes)
	if requireDisjoint && len(trs) != len(exactByteRanges) {
		return false
	}
	for i, tr := range trs {
		if tr.Start < 0 || tr.End <= tr.Start || tr.End > totalRunes {
			return false
		}
		if requireDisjoint {
			if i > 0 && trs[i-1].End >= tr.Start {
				return false
			}
			if string(runes[tr.Start:tr.End]) != text[exactByteRanges[i].Start:exactByteRanges[i].End] {
				return false
			}
		}
	}
	return true
}

func eqSpanSlice(a, b []ui.Span) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Text != b[i].Text || a[i].Style != b[i].Style {
			return false
		}
	}
	return true
}

func evalF2Step(reused *fuzzy.Matcher, dstM *[]fuzzy.Match, dstFM *[]fuzzy.FieldMatch, dstR *[]fuzzy.Range, dstS *[]ui.Span, dstTR *[]ui.TextRange, op f2Op, staleFieldBleedMutant bool, prevFieldCount int) f2Obs {
	fresh := fuzzy.NewMatcher()
	hl := style.Of(style.FontWeight(style.Bold))
	opts := []fuzzy.Option{
		fuzzy.WithCrossFieldTerms(op.CrossField),
		fuzzy.WithMaxResults(op.MaxResults),
	}
	p := fuzzy.Compile(op.Query, opts...)
	txt0 := ""
	if len(op.Items) > 0 {
		txt0 = op.Items[0]
	}

	reusedEQ := true
	spansOK := true
	trOK := true
	summary := ""

	fieldCell := func(itemIdx, f int) string {
		if len(op.Items) == 0 {
			return ""
		}
		base := op.Items[(itemIdx+f)%len(op.Items)]
		return fmt.Sprintf("f%d_%s", f, base)
	}

	switch op.Kind {
	case f2Match:
		sc1, rg1Raw, ok1 := reused.Match(p, txt0)
		rg1 := slices.Clone(rg1Raw)
		sc2, rg2, ok2 := fresh.Match(p, txt0)
		oneShot, ok3 := fuzzy.MatchString(op.Query, txt0, opts...)
		reusedEQ = ok1 == ok2 && ok1 == ok3 && sc1 == sc2 && sc1 == oneShot.Score &&
			slices.Equal(rg1, rg2) && slices.Equal(rg1, oneShot.Ranges)
		*dstS = fuzzy.HighlightSpansInto(*dstS, txt0, p, hl)
		spansOK = verifySpansLossless(txt0, *dstS)
		summary = fmt.Sprintf("match:%v:%d", ok1, sc1)

	case f2SearchInto:
		*dstM = reused.SearchInto(*dstM, p, len(op.Items), func(i int) string { return op.Items[i] })
		gotReused := make([]fuzzy.Match, len(*dstM))
		for i, m := range *dstM {
			m.Ranges = slices.Clone(m.Ranges)
			gotReused[i] = m
		}
		gotFresh := fresh.SearchInto(nil, p, len(op.Items), func(i int) string { return op.Items[i] })
		gotOneShot := fuzzy.Search(op.Query, op.Items, opts...)
		reusedEQ = eqMatchSlice(gotReused, gotFresh) && eqMatchSlice(gotReused, gotOneShot)
		summary = fmt.Sprintf("search:%d", len(gotReused))

	case f2MatchFields:
		fc := max(op.FieldCount, 1)
		evalFC := fc
		if staleFieldBleedMutant && prevFieldCount > fc {
			// Calibration mutant: simulate failing to slice fieldTotals[:fc] from a wider previous call.
			evalFC = prevFieldCount
		}
		fm1, ok1 := reused.MatchFields(p, evalFC, func(f int) (string, int) {
			w := op.FieldWeight[f%4]
			if f >= fc {
				return "stale_bleed_" + op.Query, 10
			}
			return fieldCell(0, f), w
		})
		fm1.Ranges = slices.Clone(fm1.Ranges)
		fm2, ok2 := fresh.MatchFields(p, fc, func(f int) (string, int) {
			return fieldCell(0, f), op.FieldWeight[f%4]
		})
		reusedEQ = ok1 == ok2 && fm1.Field == fm2.Field && fm1.Score == fm2.Score && slices.Equal(fm1.Ranges, fm2.Ranges)
		summary = fmt.Sprintf("mfields:%v:%d:%d", ok1, fm1.Field, fm1.Score)

	case f2SearchFieldsInto:
		fc := max(op.FieldCount, 1)
		*dstFM = reused.SearchFieldsInto(*dstFM, p, len(op.Items), fc,
			func(f int) int { return op.FieldWeight[f%4] },
			fieldCell,
		)
		gotReused := make([]fuzzy.FieldMatch, len(*dstFM))
		for i, fm := range *dstFM {
			fm.Ranges = slices.Clone(fm.Ranges)
			gotReused[i] = fm
		}
		gotFresh := fresh.SearchFieldsInto(nil, p, len(op.Items), fc,
			func(f int) int { return op.FieldWeight[f%4] },
			fieldCell,
		)
		reusedEQ = eqFieldMatchSlice(gotReused, gotFresh)
		summary = fmt.Sprintf("sfields:%d", len(gotReused))

	case f2SpansAndTextRanges:
		*dstR = reused.FieldRangesInto(*dstR, txt0, p)
		rgReused := slices.Clone(*dstR)
		rgFresh := fresh.FieldRangesInto(nil, txt0, p)
		reusedEQ = slices.Equal(rgReused, rgFresh)

		*dstS = fuzzy.SpansInto(*dstS, txt0, op.RawRanges, hl)
		spDirect := fuzzy.Spans(txt0, op.RawRanges, hl)
		spansOK = verifySpansLossless(txt0, *dstS) && eqSpanSlice(*dstS, spDirect)

		hlInto := fuzzy.HighlightSpansInto(nil, txt0, p, hl)
		hlDirect := fuzzy.HighlightSpans(txt0, p, hl)
		spansOK = spansOK && verifySpansLossless(txt0, hlInto) && eqSpanSlice(hlInto, hlDirect)

		tmpl := ui.TextRange{Weight: style.Semibold}
		*dstTR = fuzzy.TextRangesInto(*dstTR, txt0, op.RawRanges, tmpl)
		trDirect := fuzzy.TextRanges(txt0, op.RawRanges, tmpl)
		trCoalesced := fuzzy.TextRanges(txt0, rgReused, tmpl)
		trOK = verifyTextRanges(txt0, *dstTR, false, nil) &&
			slices.Equal(*dstTR, trDirect) &&
			verifyTextRanges(txt0, trCoalesced, true, rgReused)
		summary = fmt.Sprintf("spans:%d:tr:%d", len(*dstS), len(*dstTR))
	}

	return f2Obs{
		ReusedMatchesFresh: reusedEQ,
		SpansLosslessValid: spansOK,
		TextRangesValid:    trOK,
		Summary:            summary,
	}
}

func modelF2(ops []f2Op) []f2Obs {
	// Independent stateless model: fresh Matcher and fresh nil destination slices on EVERY step!
	out := make([]f2Obs, len(ops))
	for i, op := range ops {
		var m *[]fuzzy.Match = &[]fuzzy.Match{}
		var fm *[]fuzzy.FieldMatch = &[]fuzzy.FieldMatch{}
		var r *[]fuzzy.Range = &[]fuzzy.Range{}
		var s *[]ui.Span = &[]ui.Span{}
		var tr *[]ui.TextRange = &[]ui.TextRange{}
		out[i] = evalF2Step(fuzzy.NewMatcher(), m, fm, r, s, tr, op, false, 0)
	}
	return out
}

func driveFuzzyScratchAndSpans(_ *oracle.Env, ops []f2Op, observe func(int, string, f2Obs), staleFieldBleedMutant bool) {
	reused := fuzzy.NewMatcher()
	dstM := []fuzzy.Match{{Index: 99, Score: -999, Ranges: []fuzzy.Range{{Start: 1, End: 2}}}}
	dstFM := []fuzzy.FieldMatch{{Match: fuzzy.Match{Index: 88, Score: -888}, Field: 7}}
	dstR := []fuzzy.Range{{Start: 5, End: 9}}
	dstS := []ui.Span{{Text: "dirty"}}
	dstTR := []ui.TextRange{{Start: 3, End: 7}}

	prevFC := 0
	for step, op := range ops {
		obs := evalF2Step(reused, &dstM, &dstFM, &dstR, &dstS, &dstTR, op, staleFieldBleedMutant, prevFC)
		if op.Kind == f2MatchFields || op.Kind == f2SearchFieldsInto {
			prevFC = max(op.FieldCount, 1)
		}
		observe(step, "step", obs)
	}
}

func propFuzzyScratchAndSpans() oracle.Property[f2Op, f2Obs, f2Obs] {
	const lawID = "L-FUZZY-2"
	return oracle.Property[f2Op, f2Obs, f2Obs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Executing arbitrary sequences of Match, SearchInto, MatchFields, SearchFieldsInto, and FieldRangesInto " +
				"on a single long-lived *Matcher with reused dirty destination slices produces identical scores, winning fields, " +
				"and ranges to a fresh NewMatcher() per step; SpansInto and HighlightSpansInto emit zero empty spans, never split " +
				"multi-byte UTF-8 runes, and concatenate byte-for-byte back to text.",
			Authority: "fuzzy/matcher.go + fuzzy/highlight.go GoDoc & RFC Section 4.2.10 (L-FUZZY-2)",
			Limits:    "Single-term DP optimality is owned by L-FUZZY-1; field weight monotonicity is owned by L-FUZZY-3.",
		},
		Owns:       []string{"NewMatcher", "Matcher.SearchInto", "Matcher.MatchFields", "Matcher.SearchFieldsInto", "Matcher.FieldRangesInto", "Search", "Spans", "SpansInto", "HighlightSpans", "HighlightSpansInto", "TextRanges", "TextRangesInto"},
		Decode:     decodeF2Ops,
		ShrinkOp:   shrinkF2Op,
		FormatOp:   formatF2Op,
		DigestObs:  formatF2Obs,
		FixedSeeds: []uint64{0xf772_2001, 0xf772_2002, 0xf772_2003, 0xf772_2004, 0xf772_2005},
		States: []string{
			"reused-matcher-shrinking-field-count",
			"spans-clamp-mid-utf8-rune-losslessly",
		},
		Constructed: []oracle.Constructed[f2Op]{
			{
				Name:   "four-fields-then-two-fields-and-mid-rune-spans",
				Enters: []string{"reused-matcher-shrinking-field-count", "spans-clamp-mid-utf8-rune-losslessly"},
				Build: func(base []f2Op) []f2Op {
					prefix := []f2Op{
						{
							Kind:        f2MatchFields,
							Query:       "alpha pkg",
							Items:       []string{"alpha", "pkg", "src", "end"},
							FieldCount:  4,
							FieldWeight: [4]int{2, 2, 3, 1},
							CrossField:  true,
						},
						{
							Kind:        f2MatchFields,
							Query:       "alpha src",
							Items:       []string{"alpha", "other"},
							FieldCount:  2,
							FieldWeight: [4]int{1, 1, 4, 4},
							CrossField:  true,
						},
						{
							Kind:  f2SpansAndTextRanges,
							Query: "日",
							Items: []string{"ab日本語🚀cd"},
							RawRanges: []fuzzy.Range{
								{Start: -3, End: 1},
								{Start: 3, End: 7},  // mid-UTF-8 rune boundaries inside "日本語"
								{Start: 6, End: 13}, // overlapping & mid-4-byte emoji "🚀"
								{Start: 99, End: 120},
							},
						},
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
		},
		Model: modelF2,
		Reached: func(ops []f2Op, trace []oracle.Record[f2Obs], _ []f2Obs) []string {
			var out []string
			sawShrinkFields, sawMidUTF8 := false, false
			prevFields := 0
			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				if (op.Kind == f2MatchFields || op.Kind == f2SearchFieldsInto) && op.CrossField {
					if prevFields >= 3 && op.FieldCount < prevFields && !sawShrinkFields {
						sawShrinkFields = true
						out = append(out, "reused-matcher-shrinking-field-count")
					}
					prevFields = op.FieldCount
				}
				if op.Kind == f2SpansAndTextRanges && len(op.Items) > 0 && !isPureASCII(op.Items[0]) &&
					len(op.RawRanges) > 0 && v.SpansLosslessValid && !sawMidUTF8 {
					sawMidUTF8 = true
					out = append(out, "spans-clamp-mid-utf8-rune-losslessly")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []f2Op, observe func(int, string, f2Obs)) {
			driveFuzzyScratchAndSpans(env, ops, observe, false)
		},
		Check: func(_ []f2Op, trace []oracle.Record[f2Obs], expected []f2Obs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.ReusedMatchesFresh {
					return oracle.Violate(rec.Step, "reused-matcher-slab-bleed", lawID,
						"reused Matcher diverged from fresh NewMatcher(): "+formatF2Obs(got))
				}
				if !got.SpansLosslessValid {
					return oracle.Violate(rec.Step, "spans-lossless-utf8", lawID,
						"SpansInto / HighlightSpansInto emitted empty/invalid UTF-8 span or lost bytes: "+formatF2Obs(got))
				}
				if !got.TextRangesValid {
					return oracle.Violate(rec.Step, "textranges-bounds", lawID,
						"TextRangesInto emitted out-of-bounds or overlapping rune intervals: "+formatF2Obs(got))
				}
				if v := oracle.Differs(rec.Step, "scratch-summary", lawID, got, want, formatF2Obs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[f2Op, f2Obs]{
			{
				Name:            "stale-fieldtotals-bleed-from-4-fields-into-2-fields",
				LawID:           lawID,
				ConstructedName: "four-fields-then-two-fields-and-mid-rune-spans",
				MutantDriver: func(env *oracle.Env, ops []f2Op, observe func(int, string, f2Obs)) {
					driveFuzzyScratchAndSpans(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleFuzzyScratchAndSpans(t *testing.T) {
	prop := propFuzzyScratchAndSpans()
	prop.RunTest(t)
}

func FuzzOracleFuzzyScratchAndSpans(f *testing.F) {
	prop := propFuzzyScratchAndSpans()
	prop.RunFuzz(f)
}

// =============================================================================
// L-FUZZY-3: Field Weight Monotonicity & WithCrossFieldTerms Iff Law
// =============================================================================

type f3Op struct {
	Query       string
	Fields      [3]string
	Weights     [3]int // -1..5
	BoostDelta  int    // 1..4 positive weight increase on winning/target field
	CrossField  bool
	MinScore    int
	HasMinScore bool
}

type f3Obs struct {
	OK               bool
	WinningField     int
	Score            int
	MonotonicBoostOK bool
}

func formatF3Op(op f3Op) string {
	return fmt.Sprintf("f3Op{Query: %q, Fields: [3]string{%q, %q, %q}, Weights: [3]int{%d, %d, %d}, BoostDelta: %d, CrossField: %v, MinScore: %d, HasMinScore: %v}",
		op.Query, op.Fields[0], op.Fields[1], op.Fields[2], op.Weights[0], op.Weights[1], op.Weights[2],
		op.BoostDelta, op.CrossField, op.MinScore, op.HasMinScore)
}

func formatF3Obs(o f3Obs) string {
	return fmt.Sprintf("ok=%v field=%d score=%d mono=%v", o.OK, o.WinningField, o.Score, o.MonotonicBoostOK)
}

func decodeF3Ops(b *oracle.ByteStream) []f3Op {
	n := b.Len(5, 20)
	ops := make([]f3Op, n)
	pool := [...]string{"", "alpha", "beta", "alpha_beta_long_tail", "gamma", "src/alpha", "pkg/beta"}
	for i := range n {
		var flds [3]string
		var wts [3]int
		for f := range 3 {
			flds[f] = pool[int(b.Byte())%len(pool)]
			wts[f] = b.IntRange(-1, 5)
		}
		q := oracle.Pick(b, "", "alpha", "alpha beta", "beta gamma", "src pkg", "zzz")
		ops[i] = f3Op{
			Query:       q,
			Fields:      flds,
			Weights:     wts,
			BoostDelta:  b.IntRange(1, 4),
			CrossField:  b.Bool(),
			MinScore:    b.IntRange(-50, 250),
			HasMinScore: b.Byte()%4 == 0,
		}
	}
	return ops
}

func shrinkF3Op(op f3Op) []f3Op {
	var out []f3Op
	if op.HasMinScore {
		c := op
		c.HasMinScore = false
		out = append(out, c)
	}
	if op.CrossField {
		c := op
		c.CrossField = false
		out = append(out, c)
	}
	return out
}

func refWeightAlign(align, w int) int {
	if align > 0 {
		return align*w + (w - 1)
	}
	return align + (w - 1)
}

func evalRefF3(op f3Op) (score, field int, ok bool) {
	w := fuzzy.DefaultWeights()
	terms := strings.Fields(op.Query)
	if len(terms) == 0 {
		bestF, bestW := -1, 0
		for f := range 3 {
			if op.Weights[f] > bestW {
				bestW = op.Weights[f]
				bestF = f
			}
		}
		if bestF < 0 {
			return 0, -1, false
		}
		return 0, bestF, true
	}

	minSc := math.MinInt
	if op.HasMinScore {
		minSc = op.MinScore
	}

	if !op.CrossField || len(terms) == 1 {
		bestF := -1
		bestSc := 0
		for f := range 3 {
			fw := op.Weights[f]
			if fw <= 0 {
				continue
			}
			align, lp, _, _, matched := refMatchPatternDP(op.Query, op.Fields[f], false, true, w)
			if !matched {
				continue
			}
			sc := refWeightAlign(align, fw) + lp
			if bestF < 0 || sc > bestSc {
				bestSc = sc
				bestF = f
			}
		}
		if bestF < 0 || bestSc < minSc {
			return 0, -1, false
		}
		return bestSc, bestF, true
	}

	var fTotals [3]int
	var fContrib [3]bool
	total := 0
	for _, tm := range terms {
		bestF := -1
		bestSc := 0
		for f := range 3 {
			fw := op.Weights[f]
			if fw <= 0 {
				continue
			}
			align, lp, _, _, matched := refMatchPatternDP(tm, op.Fields[f], false, false, w)
			if !matched {
				continue
			}
			sc := refWeightAlign(align, fw) + lp
			if bestF < 0 || sc > bestSc {
				bestSc = sc
				bestF = f
			}
		}
		if bestF < 0 {
			return 0, -1, false
		}
		total += bestSc
		fTotals[bestF] += bestSc
		fContrib[bestF] = true
	}
	winF := -1
	for f := range 3 {
		if fContrib[f] && (winF < 0 || fTotals[f] > fTotals[winF]) {
			winF = f
		}
	}
	if winF < 0 || total < minSc {
		return 0, -1, false
	}
	return total, winF, true
}

func modelF3(ops []f3Op) []f3Obs {
	out := make([]f3Obs, len(ops))
	for i, op := range ops {
		sc, fld, ok := evalRefF3(op)
		out[i] = f3Obs{
			OK:               ok,
			WinningField:     fld,
			Score:            sc,
			MonotonicBoostOK: true,
		}
	}
	return out
}

func driveFuzzyFieldWeights(_ *oracle.Env, ops []f3Op, observe func(int, string, f3Obs), admitZeroWeightMutant bool) {
	m := fuzzy.NewMatcher()
	for step, op := range ops {
		var opts []fuzzy.Option
		if op.CrossField {
			opts = append(opts, fuzzy.WithCrossFieldTerms(true))
		}
		if op.HasMinScore {
			opts = append(opts, fuzzy.WithMinScore(op.MinScore))
		}
		p := fuzzy.Compile(op.Query, opts...)

		fm, ok := m.MatchFields(p, 3, func(f int) (string, int) {
			w := op.Weights[f]
			if admitZeroWeightMutant && w <= 0 {
				w = 1
			}
			return op.Fields[f], w
		})
		winF := -1
		sc := 0
		if ok {
			winF = fm.Field
			sc = fm.Score
		}

		// Monotonicity check: boosting the winning field's positive weight by BoostDelta >= 1
		// must strictly increase Score on non-empty queries (and never lose the match or winning field).
		monoOK := true
		if ok && winF >= 0 {
			boost := max(op.BoostDelta, 1)
			fmBoost, okBoost := m.MatchFields(p, 3, func(f int) (string, int) {
				w := op.Weights[f]
				if admitZeroWeightMutant && w <= 0 {
					w = 1
				}
				if f == winF {
					w += boost
				}
				return op.Fields[f], w
			})
			if !okBoost || fmBoost.Field != winF {
				monoOK = false
			} else if !p.Empty() && fmBoost.Score <= sc {
				monoOK = false
			} else if p.Empty() && fmBoost.Score < sc {
				monoOK = false
			}
		}

		observe(step, "fields", f3Obs{
			OK:               ok,
			WinningField:     winF,
			Score:            sc,
			MonotonicBoostOK: monoOK,
		})
	}
}

func propFuzzyFieldWeights() oracle.Property[f3Op, f3Obs, f3Obs] {
	const lawID = "L-FUZZY-3"
	return oracle.Property[f3Op, f3Obs, f3Obs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Scaling a winning field's positive weight w1 < w2 strictly increases its weighted score on non-empty queries " +
				"and scales alignment before LengthPenalty; WithCrossFieldTerms(true) matches iff every compiled query term matches " +
				"at least one field with weight > 0 (ignoring fields with weight <= 0).",
			Authority: "fuzzy/matcher.go (MatchFields, SearchFieldsInto) GoDoc & RFC Section 4.2.10 (L-FUZZY-3)",
			Limits:    "Single-string alignment is owned by L-FUZZY-1; reusable Matcher scratch buffers are owned by L-FUZZY-2.",
		},
		Owns:       []string{"WithCrossFieldTerms", "WithMinScore", "Matcher.MatchFields", "Matcher.SearchFieldsInto"},
		Decode:     decodeF3Ops,
		ShrinkOp:   shrinkF3Op,
		FormatOp:   formatF3Op,
		DigestObs:  formatF3Obs,
		FixedSeeds: []uint64{0xf773_3001, 0xf773_3002, 0xf773_3003, 0xf773_3004, 0xf773_3005},
		States: []string{
			"cross-field-terms-split-across-positive-fields",
			"zero-weight-field-excluded-from-cross-field",
			"positive-weight-increase-strictly-monotonic",
		},
		Constructed: []oracle.Constructed[f3Op]{
			{
				Name: "split-terms-zero-weight-exclusion-and-monotonic-boost",
				Enters: []string{
					"cross-field-terms-split-across-positive-fields",
					"zero-weight-field-excluded-from-cross-field",
					"positive-weight-increase-strictly-monotonic",
				},
				Build: func(base []f3Op) []f3Op {
					prefix := []f3Op{
						{
							Query:      "alpha beta",
							Fields:     [3]string{"src/alpha", "pkg/beta", ""},
							Weights:    [3]int{2, 3, 1},
							BoostDelta: 2,
							CrossField: true,
						},
						{
							Query:      "alpha beta",
							Fields:     [3]string{"src/alpha", "pkg/beta", ""},
							Weights:    [3]int{2, 0, 1}, // "beta" only in weight==0 field -> must reject!
							BoostDelta: 1,
							CrossField: true,
						},
						{
							Query:      "alpha",
							Fields:     [3]string{"alpha_beta_long_tail", "alpha", ""},
							Weights:    [3]int{3, 1, 0}, // higher weight beats shorter lower-weight field despite LengthPenalty
							BoostDelta: 2,
							CrossField: false,
						},
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
		},
		Model: modelF3,
		Reached: func(ops []f3Op, trace []oracle.Record[f3Obs], _ []f3Obs) []string {
			var out []string
			sawSplit, sawZeroExcluded, sawMono := false, false, false
			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				terms := strings.Fields(op.Query)
				if op.CrossField && len(terms) >= 2 && v.OK {
					_, _, singleOK := evalRefF3(f3Op{Query: op.Query, Fields: op.Fields, Weights: op.Weights, CrossField: false})
					if !singleOK && !sawSplit {
						sawSplit = true
						out = append(out, "cross-field-terms-split-across-positive-fields")
					}
				}
				if op.CrossField && len(terms) >= 2 && !v.OK {
					_, _, allPositiveOK := evalRefF3(f3Op{Query: op.Query, Fields: op.Fields, Weights: [3]int{1, 1, 1}, CrossField: true})
					if allPositiveOK && !sawZeroExcluded {
						sawZeroExcluded = true
						out = append(out, "zero-weight-field-excluded-from-cross-field")
					}
				}
				if len(terms) > 0 && v.OK && v.MonotonicBoostOK && !sawMono {
					sawMono = true
					out = append(out, "positive-weight-increase-strictly-monotonic")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []f3Op, observe func(int, string, f3Obs)) {
			driveFuzzyFieldWeights(env, ops, observe, false)
		},
		Check: func(_ []f3Op, trace []oracle.Record[f3Obs], expected []f3Obs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.MonotonicBoostOK {
					return oracle.Violate(rec.Step, "weight-monotonicity", lawID,
						"increasing winning field's positive weight failed to strictly increase score: "+formatF3Obs(got))
				}
				if v := oracle.Differs(rec.Step, "field-match-iff", lawID, got, want, formatF3Obs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[f3Op, f3Obs]{
			{
				Name:            "admit-zero-weight-field-in-cross-field-terms",
				LawID:           lawID,
				ConstructedName: "split-terms-zero-weight-exclusion-and-monotonic-boost",
				MutantDriver: func(env *oracle.Env, ops []f3Op, observe func(int, string, f3Obs)) {
					driveFuzzyFieldWeights(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleFuzzyFieldWeights(t *testing.T) {
	prop := propFuzzyFieldWeights()
	prop.RunTest(t)
}

func FuzzOracleFuzzyFieldWeights(f *testing.F) {
	prop := propFuzzyFieldWeights()
	prop.RunFuzz(f)
}
