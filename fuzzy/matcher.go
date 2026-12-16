package fuzzy

import (
	"cmp"
	"math"
	"slices"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	maxDPCells       = 16384
	maxGreedyStarts  = 32
	negInfScore      = math.MinInt / 4
)

// Matcher reuses internal DP scratch buffers and a flat [Range] slab across
// calls so hot-path searches run with zero heap allocations after warmup.
//
// Matcher is not safe for concurrent use; keep one per UI search surface or
// acquire one per operation via a sync.Pool.
type Matcher struct {
	prevScore    []int
	currScore    []int
	prevBonus    []int
	currBonus    []int
	bonusBuf     []int
	trace        []int16
	posBuf       []int
	greedyPosBuf []int
	runeBuf      []rune
	byteOffBuf   []int
	rangeSlab    []Range
	termRanges   []Range
	fieldBest    []Range
	fieldCand    []Range
	fieldTotals  []fieldTotal
	fieldConfig  config
}

type fieldTotal struct {
	score       int
	contributed bool
	ranges      []Range
}

// NewMatcher allocates a reusable [Matcher].
func NewMatcher() *Matcher {
	return &Matcher{}
}

var matcherPool = sync.Pool{
	New: func() any {
		return NewMatcher()
	},
}

// Match evaluates p against a single text string.
//
// The returned ranges slice aliases m's internal slab and remains valid until
// the next call on m.
func (m *Matcher) Match(p Pattern, text string) (score int, ranges []Range, ok bool) {
	m.rangeSlab = m.rangeSlab[:0]
	if p.Empty() {
		return 0, nil, true
	}
	align, lp, ok := m.matchPatternParts(&p, text, &m.rangeSlab)
	if !ok || align+lp < p.cfg.minScore {
		m.rangeSlab = m.rangeSlab[:0]
		return 0, nil, false
	}
	return align + lp, m.rangeSlab[:len(m.rangeSlab):len(m.rangeSlab)], true
}

// FieldRangesInto writes the merged UTF-8 byte ranges of every matching term
// into dst[:0], even if other terms only match in another field. The result
// belongs to the caller and can be reused with [SpansInto] or [TextRangesInto].
func (m *Matcher) FieldRangesInto(dst []Range, text string, pattern *Pattern) []Range {
	dst = dst[:0]
	if pattern == nil || text == "" {
		return dst
	}
	m.termRanges = m.termRanges[:0]
	for i := range pattern.terms {
		m.matchTerm(&pattern.terms[i], text, &pattern.cfg, &m.termRanges)
	}
	coalesceRangeSlice(m.termRanges, &dst)
	return dst
}

// SearchInto appends matches for p across n items (accessed by text(i)) into
// dst[:0], sorted by descending Score and ascending Index on ties.
//
// Each returned Match.Ranges slice points into m's reusable internal slab and
// remains valid until the next call on m.
func (m *Matcher) SearchInto(dst []Match, p Pattern, n int, text func(i int) string) []Match {
	dst = dst[:0]
	m.rangeSlab = m.rangeSlab[:0]
	if n <= 0 {
		return dst
	}
	if p.Empty() {
		limit := n
		if p.cfg.maxResults > 0 && p.cfg.maxResults < limit {
			limit = p.cfg.maxResults
		}
		for i := 0; i < limit; i++ {
			dst = append(dst, Match{Index: i})
		}
		return dst
	}

	for i := 0; i < n; i++ {
		s := text(i)
		startSlab := len(m.rangeSlab)
		align, lp, ok := m.matchPatternParts(&p, s, &m.rangeSlab)
		if !ok || align+lp < p.cfg.minScore {
			m.rangeSlab = m.rangeSlab[:startSlab]
			continue
		}
		endSlab := len(m.rangeSlab)
		dst = append(dst, Match{
			Index:  i,
			Score:  align + lp,
			Ranges: m.rangeSlab[startSlab:endSlab:endSlab],
		})
	}

	slices.SortFunc(dst, cmpMatch)
	if p.cfg.maxResults > 0 && len(dst) > p.cfg.maxResults {
		dst = dst[:p.cfg.maxResults]
	}
	return dst
}

// MatchFields matches one item using the scoring rules of [Matcher.SearchFieldsInto].
// A nil pattern matches like an empty query. Field identifies the winning
// field and Index is zero. Ranges remain valid until the next call on m.
// Options apply to this call only. Changing case sensitivity or term splitting
// after [Compile] panics.
func (m *Matcher) MatchFields(pattern *Pattern, nFields int, field func(fieldIdx int) (text string, weight int), opts ...Option) (FieldMatch, bool) {
	var p Pattern
	if pattern != nil {
		p = *pattern
	} else {
		p.cfg = defaultConfig()
	}
	if len(opts) > 0 {
		m.fieldConfig = p.cfg
		m.fieldConfig.apply(opts)
		if p.cfg.caseSensitive != m.fieldConfig.caseSensitive || p.cfg.multiTerm != m.fieldConfig.multiTerm {
			panic("fuzzy: set WithCaseSensitive and WithMultiTerm when compiling the pattern")
		}
		p.cfg = m.fieldConfig
	}
	if nFields <= 0 {
		return FieldMatch{}, false
	}
	if p.Empty() {
		best := highestWeight(nFields, func(i int) int { _, w := field(i); return w })
		if best < 0 {
			return FieldMatch{}, false
		}
		return FieldMatch{Field: best}, true
	}
	score, best := m.matchFields(&p, nFields, field)
	if best < 0 {
		return FieldMatch{}, false
	}
	return FieldMatch{
		Match: Match{Score: score, Ranges: m.fieldBest[:len(m.fieldBest):len(m.fieldBest)]},
		Field: best,
	}, true
}

func highestWeight(fields int, weight func(int) int) int {
	if weight == nil {
		return 0
	}
	best, bestWeight := -1, 0
	for f := range fields {
		if w := weight(f); w > bestWeight {
			best, bestWeight = f, w
		}
	}
	return best
}

// SearchFieldsInto searches n items using text(i, field). By default, the
// best field matching the entire pattern wins. Its alignment score is scaled
// monotonically by weight(field) (or 1 if weight is nil; fields with
// weight <= 0 are skipped) before adding length penalty, preventing negative
// length penalties on long strings from inverting field priority.
//
// With [WithCrossFieldTerms] enabled, every term must match. Each term adds
// its best weighted score, including its own length penalty, to the item and
// to the winning field. Field identifies the highest-scoring contributor and
// Ranges highlights all terms found in that field. Ties between fields favor
// the lower index. An empty query selects the highest positive weight.
//
// Matches are appended into dst[:0], sorted by descending Score (ascending
// Index on ties).
// Each Match.Ranges slice points into m's reusable internal slab and remains
// valid until the next call on m.
func (m *Matcher) SearchFieldsInto(
	dst []FieldMatch,
	p Pattern,
	n int,
	fields int,
	weight func(field int) int,
	text func(i, field int) string,
) []FieldMatch {
	dst = dst[:0]
	m.rangeSlab = m.rangeSlab[:0]
	if n <= 0 || fields <= 0 {
		return dst
	}
	if p.Empty() {
		bestField := highestWeight(fields, weight)
		if bestField < 0 {
			return dst
		}
		limit := n
		if p.cfg.maxResults > 0 && p.cfg.maxResults < limit {
			limit = p.cfg.maxResults
		}
		for i := 0; i < limit; i++ {
			dst = append(dst, FieldMatch{Match: Match{Index: i}, Field: bestField})
		}
		return dst
	}

	for i := 0; i < n; i++ {
		bestScore, bestField := m.matchFields(&p, fields, func(f int) (string, int) {
			w := 1
			if weight != nil {
				w = weight(f)
			}
			if w <= 0 {
				return "", w
			}
			return text(i, f), w
		})
		if bestField < 0 {
			continue
		}
		startSlab := len(m.rangeSlab)
		m.rangeSlab = append(m.rangeSlab, m.fieldBest...)
		endSlab := len(m.rangeSlab)
		dst = append(dst, FieldMatch{
			Match: Match{
				Index:  i,
				Score:  bestScore,
				Ranges: m.rangeSlab[startSlab:endSlab:endSlab],
			},
			Field: bestField,
		})
	}

	slices.SortFunc(dst, cmpFieldMatch)
	if p.cfg.maxResults > 0 && len(dst) > p.cfg.maxResults {
		dst = dst[:p.cfg.maxResults]
	}
	return dst
}

func (m *Matcher) matchFields(p *Pattern, fields int, field func(int) (string, int)) (score, best int) {
	if p.cfg.crossFieldTerms && len(p.terms) > 1 {
		if cap(m.fieldTotals) < fields {
			m.fieldTotals = make([]fieldTotal, fields)
		}
		m.fieldTotals = m.fieldTotals[:fields]
		score, best = m.matchAcrossFields(*p, field)
	} else {
		score, best = m.matchBestField(p, fields, field, nil)
	}
	if score < p.cfg.minScore {
		return 0, -1
	}
	return score, best
}

func (m *Matcher) matchBestField(p *Pattern, fields int, field func(int) (string, int), totals []fieldTotal) (bestScore, bestField int) {
	bestField = -1
	for f := 0; f < fields; f++ {
		text, w := field(f)
		if w <= 0 {
			continue
		}
		out := &m.fieldCand
		if totals != nil {
			// Any field may win on aggregate, so keep all its matching terms.
			out = &totals[f].ranges
		} else {
			m.fieldCand = m.fieldCand[:0]
		}
		alignScore, lenPenalty, ok := m.matchPatternParts(p, text, out)
		if !ok {
			continue
		}
		weighted := weightAlignScore(alignScore, w) + lenPenalty
		if bestField < 0 || weighted > bestScore {
			bestScore = weighted
			bestField = f
			if totals == nil {
				m.fieldBest, m.fieldCand = m.fieldCand, m.fieldBest
			}
		}
	}
	return bestScore, bestField
}

func (m *Matcher) matchAcrossFields(p Pattern, get func(int) (string, int)) (total, field int) {
	for f := range m.fieldTotals {
		m.fieldTotals[f] = fieldTotal{ranges: m.fieldTotals[f].ranges[:0]}
	}
	terms := p.terms
	for t := range terms {
		p.terms = terms[t : t+1]
		p.totalQueryLen = len(terms[t].runes)
		bestScore, bestField := m.matchBestField(&p, len(m.fieldTotals), get, m.fieldTotals)
		if bestField < 0 {
			return 0, -1
		}
		total += bestScore
		m.fieldTotals[bestField].score += bestScore
		m.fieldTotals[bestField].contributed = true
	}
	field = -1
	for f, result := range m.fieldTotals {
		if result.contributed && (field < 0 || result.score > m.fieldTotals[field].score) {
			field = f
		}
	}
	m.fieldBest = m.fieldBest[:0]
	coalesceRangeSlice(m.fieldTotals[field].ranges, &m.fieldBest)
	return total, field
}

func weightAlignScore(alignScore, w int) int {
	if alignScore > 0 {
		return alignScore*w + (w - 1)
	}
	return alignScore + (w - 1)
}

// MatchString performs a one-shot match of query against text.
func MatchString(query, text string, opts ...Option) (Match, bool) {
	p := Compile(query, opts...)
	m := matcherPool.Get().(*Matcher)
	defer matcherPool.Put(m)

	sc, ranges, ok := m.Match(p, text)
	if !ok {
		return Match{}, false
	}
	var owned []Range
	if len(ranges) > 0 {
		owned = make([]Range, len(ranges))
		copy(owned, ranges)
	}
	return Match{
		Index:  0,
		Score:  sc,
		Ranges: owned,
	}, true
}

// Search performs a one-shot fuzzy search over items.
func Search(query string, items []string, opts ...Option) []Match {
	p := Compile(query, opts...)
	if len(items) == 0 {
		return nil
	}
	m := matcherPool.Get().(*Matcher)
	defer matcherPool.Put(m)

	matches := m.SearchInto(nil, p, len(items), func(i int) string {
		return items[i]
	})
	return cloneMatches(matches)
}

// SearchFunc performs a one-shot fuzzy search over a typed slice using text to
// extract the searchable string for each element.
func SearchFunc[T any](query string, items []T, text func(T) string, opts ...Option) []Match {
	p := Compile(query, opts...)
	if len(items) == 0 {
		return nil
	}
	m := matcherPool.Get().(*Matcher)
	defer matcherPool.Put(m)

	matches := m.SearchInto(nil, p, len(items), func(i int) string {
		return text(items[i])
	})
	return cloneMatches(matches)
}

func cloneMatches(src []Match) []Match {
	if len(src) == 0 {
		return nil
	}
	totalRanges := 0
	for i := range src {
		totalRanges += len(src[i].Ranges)
	}
	var slab []Range
	if totalRanges > 0 {
		slab = make([]Range, 0, totalRanges)
	}
	out := make([]Match, len(src))
	for i := range src {
		out[i] = Match{
			Index: src[i].Index,
			Score: src[i].Score,
		}
		if len(src[i].Ranges) > 0 {
			start := len(slab)
			slab = append(slab, src[i].Ranges...)
			end := len(slab)
			out[i].Ranges = slab[start:end:end]
		}
	}
	return out
}

func cmpMatch(a, b Match) int {
	if a.Score != b.Score {
		return cmp.Compare(b.Score, a.Score)
	}
	return cmp.Compare(a.Index, b.Index)
}

func cmpFieldMatch(a, b FieldMatch) int {
	if a.Score != b.Score {
		return cmp.Compare(b.Score, a.Score)
	}
	return cmp.Compare(a.Index, b.Index)
}

func (m *Matcher) matchPatternParts(p *Pattern, text string, outRanges *[]Range) (alignScore, lenPenalty int, ok bool) {
	if len(p.terms) == 0 {
		return 0, 0, true
	}
	if text == "" {
		return 0, 0, false
	}

	if len(p.terms) == 1 {
		sc, textRunes, matched := m.matchTerm(&p.terms[0], text, &p.cfg, outRanges)
		if !matched {
			return 0, 0, false
		}
		lp := 0
		if extra := textRunes - p.totalQueryLen; extra > 0 {
			lp = extra * p.cfg.weights.LengthPenalty
		}
		return sc, lp, true
	}

	m.termRanges = m.termRanges[:0]
	totalScore := 0
	textRunes := 0
	for i := range p.terms {
		sc, runesLen, matched := m.matchTerm(&p.terms[i], text, &p.cfg, &m.termRanges)
		if !matched {
			return 0, 0, false
		}
		totalScore += sc
		textRunes = runesLen
	}

	coalesceRangeSlice(m.termRanges, outRanges)
	lp := 0
	if extra := textRunes - p.totalQueryLen; extra > 0 {
		lp = extra * p.cfg.weights.LengthPenalty
	}
	return totalScore, lp, true
}

func (m *Matcher) matchTerm(t *compiledTerm, text string, cfg *config, outRanges *[]Range) (score int, textRunes int, ok bool) {
	if t.asciiOnly {
		return m.matchTermASCII(t, text, cfg, outRanges)
	}
	return m.matchTermUnicode(t, text, cfg.weights, cfg.caseSensitive, outRanges)
}

func phase1ASCII(q []byte, s string, cs, lettersOnly bool) (first, endFirst int, hasNonASCII, ok bool) {
	mLen := len(q)
	n := len(s)
	qi := 0
	qb := q[0]
	var hi byte
	if cs {
		for i := 0; i < n; i++ {
			b := s[i]
			hi |= b
			if b == qb {
				if qi == 0 {
					first = i
				}
				qi++
				if qi == mLen {
					return first, i, hi >= utf8.RuneSelf, true
				}
				qb = q[qi]
			}
		}
		return 0, 0, hi >= utf8.RuneSelf, false
	}
	if lettersOnly {
		for i := 0; i < n; i++ {
			b := s[i]
			hi |= b
			if (b | 0x20) == qb {
				if qi == 0 {
					first = i
				}
				qi++
				if qi == mLen {
					return first, i, hi >= utf8.RuneSelf, true
				}
				qb = q[qi]
			}
		}
		return 0, 0, hi >= utf8.RuneSelf, false
	}
	for i := 0; i < n; i++ {
		b := s[i]
		hi |= b
		if 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b == qb {
			if qi == 0 {
				first = i
			}
			qi++
			if qi == mLen {
				return first, i, hi >= utf8.RuneSelf, true
			}
			qb = q[qi]
		}
	}
	return 0, 0, hi >= utf8.RuneSelf, false
}

func (m *Matcher) matchTermASCII(t *compiledTerm, s string, cfg *config, outRanges *[]Range) (int, int, bool) {
	cs := cfg.caseSensitive
	q := t.asciiBytes
	mLen := len(q)
	n := len(s)
	if n < mLen {
		return 0, 0, false
	}

	first, endFirst, hasNonASCII, ok := phase1ASCII(q, s, cs, t.asciiLettersOnly)
	if !ok {
		if t.hasNonASCIIFold && hasNonASCII {
			return m.matchTermUnicode(t, s, cfg.weights, cs, outRanges)
		}
		return 0, 0, false
	}
	w := cfg.weights
	if hasNonASCII || !isASCIIString(s[endFirst+1:]) {
		return m.matchTermUnicode(t, s, w, cs, outRanges)
	}

	// Fast path for single-character query: linear scan over [first, n).
	if mLen == 1 {
		qb := q[0]
		bestPos := first
		bestScore := negInfScore
		for i := first; i < n; i++ {
			b := s[i]
			if !cs && 'A' <= b && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b == qb {
				sc := w.Match + asciiBonus(s, i, w)
				if i == 0 {
					sc += w.ExactPrefix
				}
				if sc > bestScore {
					bestScore = sc
					bestPos = i
				}
			}
		}
		*outRanges = append(*outRanges, Range{Start: bestPos, End: bestPos + 1})
		return bestScore, n, true
	}

	// Phase 1 backward endpoint: find the rightmost occurrence of q[mLen-1].
	lastQ := q[mLen-1]
	lastEnd := endFirst
	if cs {
		for i := n - 1; i > endFirst; i-- {
			if s[i] == lastQ {
				lastEnd = i
				break
			}
		}
	} else {
		for i := n - 1; i > endFirst; i-- {
			b := s[i]
			if 'A' <= b && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b == lastQ {
				lastEnd = i
				break
			}
		}
	}

	winLen := lastEnd - first + 1
	if winLen == mLen {
		// Exact contiguous span: only one alignment is possible inside [first, lastEnd].
		sc := scoreExactASCIIRun(s, first, mLen, w)
		*outRanges = append(*outRanges, Range{Start: first, End: lastEnd + 1})
		return sc, n, true
	}

	if winLen > maxDPCells/mLen {
		sc := m.greedyASCII(s, q, first, lastEnd, w, cs, outRanges)
		return sc, n, true
	}

	sc := m.dpASCII(s, q, first, lastEnd, w, cs, outRanges)
	return sc, n, true
}

func scoreExactASCIIRun(s string, first, mLen int, w Weights) int {
	b0 := asciiBonus(s, first, w)
	score := w.Match + b0
	chunkBonus := b0
	for i := 1; i < mLen; i++ {
		pos := first + i
		bi := asciiBonus(s, pos, w)
		chunkBonus = nextChunkBonus(chunkBonus, bi, w)
		score += w.Match + chunkBonus
	}
	if first == 0 {
		score += w.ExactPrefix
	}
	return score
}

func (m *Matcher) dpASCII(s string, q []byte, first, lastEnd int, w Weights, cs bool, outRanges *[]Range) int {
	winLen := lastEnd - first + 1
	mLen := len(q)

	bonus := ensureIntSlice(&m.bonusBuf, winLen)
	prevScore := ensureIntSlice(&m.prevScore, winLen)
	currScore := ensureIntSlice(&m.currScore, winLen)
	prevBonus := ensureIntSlice(&m.prevBonus, winLen)
	currBonus := ensureIntSlice(&m.currBonus, winLen)
	trace := ensureInt16Slice(&m.trace, mLen*winLen)
	posBuf := ensureIntSlice(&m.posBuf, mLen)

	for k := 0; k < winLen; k++ {
		bonus[k] = asciiBonus(s, first+k, w)
	}

	q0 := q[0]
	for k := 0; k < winLen; k++ {
		b := s[first+k]
		if !cs && 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b == q0 {
			prevScore[k] = w.Match + bonus[k]
			prevBonus[k] = bonus[k]
			trace[k] = 0
		} else {
			prevScore[k] = negInfScore
			prevBonus[k] = 0
			trace[k] = -1
		}
	}

	for i := 1; i < mLen; i++ {
		qi := q[i]
		rowOff := i * winLen
		bestGap := negInfScore
		bestGapFrom := -1
		for k := 0; k < winLen; k++ {
			if k >= 2 {
				if bestGap > negInfScore {
					bestGap += w.GapExtend
				}
				if prevScore[k-2] > negInfScore {
					cand := prevScore[k-2] + w.GapStart
					if cand > bestGap {
						bestGap = cand
						bestGapFrom = k - 2
					}
				}
			}
			if k < i {
				currScore[k] = negInfScore
				currBonus[k] = 0
				trace[rowOff+k] = -1
				continue
			}
			b := s[first+k]
			if !cs && 'A' <= b && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != qi {
				currScore[k] = negInfScore
				currBonus[k] = 0
				trace[rowOff+k] = -1
				continue
			}

			best := negInfScore
			bestFrom := -1
			bestChunk := 0

			if k > 0 && prevScore[k-1] > negInfScore {
				cb := nextChunkBonus(prevBonus[k-1], bonus[k], w)
				sc := prevScore[k-1] + w.Match + cb
				best = sc
				bestFrom = k - 1
				bestChunk = cb
			}
			if bestGap > negInfScore {
				sc := bestGap + w.Match + bonus[k]
				if sc > best {
					best = sc
					bestFrom = bestGapFrom
					bestChunk = bonus[k]
				}
			}
			if i == mLen-1 && first == 0 && k == mLen-1 && best > negInfScore {
				best += w.ExactPrefix
			}

			currScore[k] = best
			currBonus[k] = bestChunk
			trace[rowOff+k] = int16(bestFrom)
		}
		prevScore, currScore = currScore, prevScore
		prevBonus, currBonus = currBonus, prevBonus
	}

	bestScore := negInfScore
	bestEndK := -1
	for k := mLen - 1; k < winLen; k++ {
		if prevScore[k] > bestScore {
			bestScore = prevScore[k]
			bestEndK = k
		}
	}

	curK := bestEndK
	for i := mLen - 1; i >= 0; i-- {
		posBuf[i] = first + curK
		curK = int(trace[i*winLen+curK])
	}

	appendCoalescedASCIIPositions(posBuf[:mLen], outRanges)
	return bestScore
}

func (m *Matcher) greedyASCII(s string, q []byte, first, lastEnd int, w Weights, cs bool, outRanges *[]Range) int {
	mLen := len(q)
	posBuf := ensureIntSlice(&m.posBuf, mLen)
	bestPos := ensureIntSlice(&m.greedyPosBuf, mLen)
	bestScore := negInfScore

	tryForward := func(start int) {
		qi := 0
		for i := start; i <= lastEnd; i++ {
			b := s[i]
			if !cs && 'A' <= b && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b == q[qi] {
				posBuf[qi] = i
				qi++
				if qi == mLen {
					sc := scoreASCIIPositions(s, posBuf[:mLen], w)
					if sc > bestScore {
						bestScore = sc
						copy(bestPos, posBuf[:mLen])
					}
					return
				}
			}
		}
	}

	// 1. Forward from earliest q[0] match.
	tryForward(first)

	// 2. Backward from rightmost q[mLen-1] match (finds tight trailing runs).
	qi := mLen - 1
	for i := lastEnd; i >= first; i-- {
		b := s[i]
		if !cs && 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b == q[qi] {
			posBuf[qi] = i
			qi--
			if qi < 0 {
				sc := scoreASCIIPositions(s, posBuf[:mLen], w)
				if sc > bestScore {
					bestScore = sc
					copy(bestPos, posBuf[:mLen])
				}
				break
			}
		}
	}

	// 3. Forward from up to maxGreedyStarts word boundaries matching q[0].
	q0 := q[0]
	tries := 0
	for i := first + 1; i <= lastEnd && tries < maxGreedyStarts; i++ {
		b := s[i]
		if !cs && 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != q0 || asciiBonus(s, i, w) == 0 {
			continue
		}
		tries++
		tryForward(i)
	}

	appendCoalescedASCIIPositions(bestPos[:mLen], outRanges)
	return bestScore
}

func scoreASCIIPositions(s string, pos []int, w Weights) int {
	mLen := len(pos)
	b0 := asciiBonus(s, pos[0], w)
	score := w.Match + b0
	chunkBonus := b0
	for i := 1; i < mLen; i++ {
		p := pos[i]
		bi := asciiBonus(s, p, w)
		if p == pos[i-1]+1 {
			chunkBonus = nextChunkBonus(chunkBonus, bi, w)
			score += w.Match + chunkBonus
		} else {
			gap := p - pos[i-1] - 1
			score += w.GapStart + (gap-1)*w.GapExtend + w.Match + bi
			chunkBonus = bi
		}
	}
	if pos[0] == 0 && pos[mLen-1] == mLen-1 {
		score += w.ExactPrefix
	}
	return score
}

func (m *Matcher) matchTermUnicode(t *compiledTerm, s string, w Weights, cs bool, outRanges *[]Range) (int, int, bool) {
	q := t.runes
	mLen := len(q)
	if len(s) < mLen {
		return 0, 0, false
	}

	// Phase 1: streaming subsequence check without writing rune/offset buffers.
	qi := 0
	qCur := q[0]
	exactOnly := cs || t.noUnicodeFold
	if exactOnly {
		for _, r := range s {
			if r == qCur {
				qi++
				if qi == mLen {
					break
				}
				qCur = q[qi]
			}
		}
	} else {
		for _, r := range s {
			if runeMatch(r, qCur, false) {
				qi++
				if qi == mLen {
					break
				}
				qCur = q[qi]
			}
		}
	}
	if qi < mLen {
		return 0, 0, false
	}

	m.runeBuf = m.runeBuf[:0]
	m.byteOffBuf = m.byteOffBuf[:0]
	for idx, r := range s {
		m.runeBuf = append(m.runeBuf, r)
		m.byteOffBuf = append(m.byteOffBuf, idx)
	}
	m.byteOffBuf = append(m.byteOffBuf, len(s))

	runes := m.runeBuf
	n := len(runes)

	// Locate tight window indices [first, endFirst].
	qi = 0
	first := 0
	endFirst := 0
	for i := 0; i < n; i++ {
		if runeMatch(runes[i], q[qi], cs) {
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

	if mLen == 1 {
		bestPos := first
		bestScore := negInfScore
		q0 := q[0]
		for i := first; i < n; i++ {
			if runeMatch(runes[i], q0, cs) {
				sc := w.Match + unicodeBonus(runes, i, w)
				if i == 0 {
					sc += w.ExactPrefix
				}
				if sc > bestScore {
					bestScore = sc
					bestPos = i
				}
			}
		}
		*outRanges = append(*outRanges, Range{
			Start: m.byteOffBuf[bestPos],
			End:   m.byteOffBuf[bestPos+1],
		})
		return bestScore, n, true
	}

	lastQ := q[mLen-1]
	lastEnd := endFirst
	for i := n - 1; i > endFirst; i-- {
		if runeMatch(runes[i], lastQ, cs) {
			lastEnd = i
			break
		}
	}

	winLen := lastEnd - first + 1
	if winLen == mLen {
		sc := scoreExactUnicodeRun(runes, first, mLen, w)
		*outRanges = append(*outRanges, Range{
			Start: m.byteOffBuf[first],
			End:   m.byteOffBuf[lastEnd+1],
		})
		return sc, n, true
	}

	if winLen > maxDPCells/mLen {
		sc := m.greedyUnicode(runes, q, first, lastEnd, w, cs, outRanges)
		return sc, n, true
	}

	sc := m.dpUnicode(runes, q, first, lastEnd, w, cs, outRanges)
	return sc, n, true
}

func scoreExactUnicodeRun(runes []rune, first, mLen int, w Weights) int {
	b0 := unicodeBonus(runes, first, w)
	score := w.Match + b0
	chunkBonus := b0
	for i := 1; i < mLen; i++ {
		pos := first + i
		bi := unicodeBonus(runes, pos, w)
		chunkBonus = nextChunkBonus(chunkBonus, bi, w)
		score += w.Match + chunkBonus
	}
	if first == 0 {
		score += w.ExactPrefix
	}
	return score
}

func (m *Matcher) dpUnicode(runes, q []rune, first, lastEnd int, w Weights, cs bool, outRanges *[]Range) int {
	winLen := lastEnd - first + 1
	mLen := len(q)

	bonus := ensureIntSlice(&m.bonusBuf, winLen)
	prevScore := ensureIntSlice(&m.prevScore, winLen)
	currScore := ensureIntSlice(&m.currScore, winLen)
	prevBonus := ensureIntSlice(&m.prevBonus, winLen)
	currBonus := ensureIntSlice(&m.currBonus, winLen)
	trace := ensureInt16Slice(&m.trace, mLen*winLen)
	posBuf := ensureIntSlice(&m.posBuf, mLen)

	for k := 0; k < winLen; k++ {
		bonus[k] = unicodeBonus(runes, first+k, w)
	}

	q0 := q[0]
	for k := 0; k < winLen; k++ {
		if runeMatch(runes[first+k], q0, cs) {
			prevScore[k] = w.Match + bonus[k]
			prevBonus[k] = bonus[k]
			trace[k] = 0
		} else {
			prevScore[k] = negInfScore
			prevBonus[k] = 0
			trace[k] = -1
		}
	}

	for i := 1; i < mLen; i++ {
		qi := q[i]
		rowOff := i * winLen
		bestGap := negInfScore
		bestGapFrom := -1
		for k := 0; k < winLen; k++ {
			if k >= 2 {
				if bestGap > negInfScore {
					bestGap += w.GapExtend
				}
				if prevScore[k-2] > negInfScore {
					cand := prevScore[k-2] + w.GapStart
					if cand > bestGap {
						bestGap = cand
						bestGapFrom = k - 2
					}
				}
			}
			if k < i || !runeMatch(runes[first+k], qi, cs) {
				currScore[k] = negInfScore
				currBonus[k] = 0
				trace[rowOff+k] = -1
				continue
			}

			best := negInfScore
			bestFrom := -1
			bestChunk := 0

			if k > 0 && prevScore[k-1] > negInfScore {
				cb := nextChunkBonus(prevBonus[k-1], bonus[k], w)
				sc := prevScore[k-1] + w.Match + cb
				best = sc
				bestFrom = k - 1
				bestChunk = cb
			}
			if bestGap > negInfScore {
				sc := bestGap + w.Match + bonus[k]
				if sc > best {
					best = sc
					bestFrom = bestGapFrom
					bestChunk = bonus[k]
				}
			}
			if i == mLen-1 && first == 0 && k == mLen-1 && best > negInfScore {
				best += w.ExactPrefix
			}

			currScore[k] = best
			currBonus[k] = bestChunk
			trace[rowOff+k] = int16(bestFrom)
		}
		prevScore, currScore = currScore, prevScore
		prevBonus, currBonus = currBonus, prevBonus
	}

	bestScore := negInfScore
	bestEndK := -1
	for k := mLen - 1; k < winLen; k++ {
		if prevScore[k] > bestScore {
			bestScore = prevScore[k]
			bestEndK = k
		}
	}

	curK := bestEndK
	for i := mLen - 1; i >= 0; i-- {
		posBuf[i] = first + curK
		curK = int(trace[i*winLen+curK])
	}

	appendCoalescedRunePositions(posBuf[:mLen], m.byteOffBuf, outRanges)
	return bestScore
}

func (m *Matcher) greedyUnicode(runes, q []rune, first, lastEnd int, w Weights, cs bool, outRanges *[]Range) int {
	mLen := len(q)
	posBuf := ensureIntSlice(&m.posBuf, mLen)
	bestPos := ensureIntSlice(&m.greedyPosBuf, mLen)
	bestScore := negInfScore

	tryForward := func(start int) {
		qi := 0
		for i := start; i <= lastEnd; i++ {
			if runeMatch(runes[i], q[qi], cs) {
				posBuf[qi] = i
				qi++
				if qi == mLen {
					sc := scoreUnicodePositions(runes, posBuf[:mLen], w)
					if sc > bestScore {
						bestScore = sc
						copy(bestPos, posBuf[:mLen])
					}
					return
				}
			}
		}
	}

	tryForward(first)

	qi := mLen - 1
	for i := lastEnd; i >= first; i-- {
		if runeMatch(runes[i], q[qi], cs) {
			posBuf[qi] = i
			qi--
			if qi < 0 {
				sc := scoreUnicodePositions(runes, posBuf[:mLen], w)
				if sc > bestScore {
					bestScore = sc
					copy(bestPos, posBuf[:mLen])
				}
				break
			}
		}
	}

	q0 := q[0]
	tries := 0
	for i := first + 1; i <= lastEnd && tries < maxGreedyStarts; i++ {
		if !runeMatch(runes[i], q0, cs) || unicodeBonus(runes, i, w) == 0 {
			continue
		}
		tries++
		tryForward(i)
	}

	appendCoalescedRunePositions(bestPos[:mLen], m.byteOffBuf, outRanges)
	return bestScore
}

func scoreUnicodePositions(runes []rune, pos []int, w Weights) int {
	mLen := len(pos)
	b0 := unicodeBonus(runes, pos[0], w)
	score := w.Match + b0
	chunkBonus := b0
	for i := 1; i < mLen; i++ {
		p := pos[i]
		bi := unicodeBonus(runes, p, w)
		if p == pos[i-1]+1 {
			chunkBonus = nextChunkBonus(chunkBonus, bi, w)
			score += w.Match + chunkBonus
		} else {
			gap := p - pos[i-1] - 1
			score += w.GapStart + (gap-1)*w.GapExtend + w.Match + bi
			chunkBonus = bi
		}
	}
	if pos[0] == 0 && pos[mLen-1] == mLen-1 {
		score += w.ExactPrefix
	}
	return score
}

func appendCoalescedASCIIPositions(pos []int, out *[]Range) {
	if len(pos) == 0 {
		return
	}
	cur := Range{Start: pos[0], End: pos[0] + 1}
	for i := 1; i < len(pos); i++ {
		p := pos[i]
		if p == cur.End {
			cur.End = p + 1
		} else {
			*out = append(*out, cur)
			cur = Range{Start: p, End: p + 1}
		}
	}
	*out = append(*out, cur)
}

func appendCoalescedRunePositions(pos []int, byteOff []int, out *[]Range) {
	if len(pos) == 0 {
		return
	}
	p0 := pos[0]
	cur := Range{Start: byteOff[p0], End: byteOff[p0+1]}
	for i := 1; i < len(pos); i++ {
		p := pos[i]
		bs, be := byteOff[p], byteOff[p+1]
		if bs == cur.End {
			cur.End = be
		} else {
			*out = append(*out, cur)
			cur = Range{Start: bs, End: be}
		}
	}
	*out = append(*out, cur)
}

func coalesceRangeSlice(src []Range, out *[]Range) {
	if len(src) == 0 {
		return
	}
	// Insertion sort keeps multi-term merges zero-allocation.
	for i := 1; i < len(src); i++ {
		x := src[i]
		j := i - 1
		for j >= 0 && (src[j].Start > x.Start || (src[j].Start == x.Start && src[j].End > x.End)) {
			src[j+1] = src[j]
			j--
		}
		src[j+1] = x
	}
	cur := src[0]
	for i := 1; i < len(src); i++ {
		r := src[i]
		if r.Start <= cur.End {
			if r.End > cur.End {
				cur.End = r.End
			}
		} else {
			*out = append(*out, cur)
			cur = r
		}
	}
	*out = append(*out, cur)
}

func asciiBonus(s string, pos int, w Weights) int {
	if pos == 0 {
		return w.FirstChar
	}
	prev := s[pos-1]
	curr := s[pos]
	if prev == '/' {
		return w.Boundary + w.PathSep
	}
	if !isASCIIAlphaNum(prev) {
		return w.Boundary
	}
	if ('a' <= prev && prev <= 'z' && 'A' <= curr && curr <= 'Z') ||
		(isASCIIAlpha(prev) && '0' <= curr && curr <= '9') {
		return w.CamelCase
	}
	return 0
}

func unicodeBonus(runes []rune, pos int, w Weights) int {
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

func runeMatch(a, b rune, caseSensitive bool) bool {
	if a == b {
		return true
	}
	if caseSensitive {
		return false
	}
	if a < utf8.RuneSelf && b < utf8.RuneSelf {
		if 'A' <= a && a <= 'Z' {
			a += 'a' - 'A'
		}
		if 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		return a == b
	}
	if a >= 0x4E00 && a <= 0x9FFF {
		return false
	}
	if b >= 0x4E00 && b <= 0x9FFF {
		return false
	}
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}

func isASCIIAlpha(b byte) bool {
	return ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
}

func isASCIIAlphaNum(b byte) bool {
	return isASCIIAlpha(b) || ('0' <= b && b <= '9')
}

func nextChunkBonus(prevBonus, currBonus int, w Weights) int {
	capCarry := w.Consecutive
	if w.Boundary > capCarry {
		capCarry = w.Boundary
	}
	carry := prevBonus
	if carry > capCarry {
		carry = capCarry
	}
	return max3(carry, w.Consecutive, currBonus)
}

func max3(a, b, c int) int {
	if b > a {
		a = b
	}
	if c > a {
		a = c
	}
	return a
}

func ensureIntSlice(buf *[]int, n int) []int {
	if cap(*buf) < n {
		*buf = make([]int, n)
	} else {
		*buf = (*buf)[:n]
	}
	return *buf
}

func ensureInt16Slice(buf *[]int16, n int) []int16 {
	if cap(*buf) < n {
		*buf = make([]int16, n)
	} else {
		*buf = (*buf)[:n]
	}
	return *buf
}
