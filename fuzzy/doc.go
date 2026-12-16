// Package fuzzy implements zero-allocation fuzzy subsequence matching with
// coalesced UTF-8 byte highlight ranges and MyGo rich-text rendering helpers.
//
// Compile a query once with [Compile] and reuse a single [Matcher] across
// search passes via [Matcher.SearchInto] or [Matcher.SearchFieldsInto] to
// achieve zero heap allocations in steady state.
//
// For one-off queries, [MatchString], [Search], and [SearchFunc] provide
// single-call entry points that return independent [Match.Ranges] slices.
//
// Matching combines a two-phase tight-window filter (supporting an ASCII
// byte fast path and a Unicode/CJK path using [unicode.SimpleFold]) with
// bounded fzf-v2 style dynamic programming, falling back to word-boundary
// greedy alignment when the candidate window exceeds the DP cell budget.
//
// Highlight ranges can be converted directly into MyGo [ui.Span] slices via
// [Spans] / [SpansInto] or into rune-indexed [ui.TextRange] slices via
// [TextRanges] / [TextRangesInto]. For routine UI rendering against a compiled
// [Pattern], [HighlightSpans] and [HighlightSpansInto] highlight matching terms
// in a single call.
package fuzzy
