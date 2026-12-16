package fuzzy

import (
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Spans splits text by UTF-8 byte ranges into alternating plain and
// highlighted [ui.Span] values suitable for [ui.Spans] or [ui.RichText].
//
// Input ranges are expected to be sorted non-overlapping byte intervals, as
// returned by [Match] and [Matcher]. Out-of-bounds, inverted, overlapping, or
// mid-rune intervals are clamped or skipped safely without panicking.
func Spans(text string, ranges []Range, highlight style.Attr) []ui.Span {
	return SpansInto(nil, text, ranges, highlight)
}

// SpansInto appends alternating plain and highlighted [ui.Span] values into
// dst[:0] and returns the resulting slice. Reuse dst across frames or list rows
// to avoid heap allocations.
func SpansInto(dst []ui.Span, text string, ranges []Range, highlight style.Attr) []ui.Span {
	dst = dst[:0]
	n := len(text)
	if n == 0 {
		return dst
	}
	if len(ranges) == 0 {
		return append(dst, ui.Span{Text: text})
	}

	cursor := 0
	for i := range ranges {
		r := ranges[i]
		if r.End <= r.Start || r.End <= cursor || r.Start >= n {
			continue
		}
		s := r.Start
		if s < cursor {
			s = cursor
		}
		e := r.End
		if e > n {
			e = n
		}
		for s > cursor && !utf8.RuneStart(text[s]) {
			s--
		}
		for e < n && !utf8.RuneStart(text[e]) {
			e++
		}
		if e <= s {
			continue
		}
		if s > cursor {
			dst = append(dst, ui.Span{Text: text[cursor:s]})
		}
		dst = append(dst, ui.Span{Text: text[s:e], Style: highlight})
		cursor = e
	}

	if cursor < n {
		dst = append(dst, ui.Span{Text: text[cursor:]})
	}
	return dst
}

// HighlightSpans matches every term in p against text and splits text into
// alternating plain and highlighted [ui.Span] values for routine UI rendering.
//
// Like [Matcher.FieldRangesInto], terms that match in text are highlighted even
// when other terms in p only match elsewhere. Unmatched or empty queries
// return a single plain span (or nil for empty text).
func HighlightSpans(text string, p Pattern, highlight style.Attr) []ui.Span {
	return HighlightSpansInto(nil, text, p, highlight)
}

// HighlightSpansInto matches every term in p against text and appends
// alternating plain and highlighted [ui.Span] values into dst[:0], reusing dst
// across renders to minimize allocations.
func HighlightSpansInto(dst []ui.Span, text string, p Pattern, highlight style.Attr) []ui.Span {
	if text == "" || p.Empty() {
		return SpansInto(dst, text, nil, highlight)
	}
	m := matcherPool.Get().(*Matcher)
	m.rangeSlab = m.FieldRangesInto(m.rangeSlab, text, p)
	out := SpansInto(dst, text, m.rangeSlab, highlight)
	matcherPool.Put(m)
	return out
}

// TextRanges converts UTF-8 byte ranges in text into rune-indexed
// [ui.TextRange] values based on tmpl for use with [ui.TextInputElement.TextRanges]
// and [ui.TextAreaElement.TextRanges].
//
// Out-of-bounds, inverted, or mid-rune byte intervals are clamped to valid rune
// boundaries or skipped safely.
func TextRanges(text string, ranges []Range, tmpl ui.TextRange) []ui.TextRange {
	return TextRangesInto(nil, text, ranges, tmpl)
}

// TextRangesInto converts UTF-8 byte ranges in text into rune-indexed
// [ui.TextRange] values appended into dst[:0].
func TextRangesInto(dst []ui.TextRange, text string, ranges []Range, tmpl ui.TextRange) []ui.TextRange {
	dst = dst[:0]
	n := len(text)
	if n == 0 || len(ranges) == 0 {
		return dst
	}

	bytePos := 0
	runePos := 0
	for i := range ranges {
		r := ranges[i]
		if r.End <= r.Start || r.End <= 0 || r.Start >= n {
			continue
		}
		bs := r.Start
		if bs < 0 {
			bs = 0
		}
		be := r.End
		if be > n {
			be = n
		}
		for bs > 0 && !utf8.RuneStart(text[bs]) {
			bs--
		}
		for be < n && !utf8.RuneStart(text[be]) {
			be++
		}
		if be <= bs {
			continue
		}

		if bs < bytePos {
			bytePos = 0
			runePos = 0
		}
		rs := runePos + utf8.RuneCountInString(text[bytePos:bs])
		re := rs + utf8.RuneCountInString(text[bs:be])
		bytePos = be
		runePos = re

		tr := tmpl
		tr.Start = rs
		tr.End = re
		dst = append(dst, tr)
	}
	return dst
}
