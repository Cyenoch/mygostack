package fuzzy_test

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Cyenoch/mygostack/fuzzy"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func assertRangeInvariants(t *testing.T, text string, ranges []fuzzy.Range) {
	t.Helper()
	prevEnd := -1
	for i, r := range ranges {
		if r.Start < 0 || r.End <= r.Start || r.End > len(text) {
			t.Fatalf("range[%d] = %+v out of bounds for len=%d text=%q", i, r, len(text), text)
		}
		if prevEnd >= 0 && r.Start <= prevEnd {
			t.Fatalf("ranges not strictly sorted/coalesced: prevEnd=%d, cur=%+v in %+v", prevEnd, r, ranges)
		}
		if !utf8.ValidString(text[r.Start:r.End]) {
			t.Fatalf("range[%d] = %+v slices invalid UTF-8 in %q", i, r, text)
		}
		prevEnd = r.End
	}
}

func highlightedText(text string, ranges []fuzzy.Range) string {
	var b strings.Builder
	for _, r := range ranges {
		b.WriteString(text[r.Start:r.End])
	}
	return b.String()
}

func TestEmptyPatternAndEdgeInputs(t *testing.T) {
	p := fuzzy.Compile("")
	if !p.Empty() {
		t.Fatal("expected empty pattern for empty query")
	}
	pWS := fuzzy.Compile("   \t\n  ")
	if !pWS.Empty() {
		t.Fatal("expected empty pattern for whitespace-only query in multi-term mode")
	}
	pLit := fuzzy.Compile("   ", fuzzy.WithMultiTerm(false))
	if pLit.Empty() {
		t.Fatal("expected non-empty pattern when WithMultiTerm(false)")
	}

	m := fuzzy.NewMatcher()
	sc, ranges, ok := m.Match(p, "anything")
	if !ok || sc != 0 || len(ranges) != 0 {
		t.Fatalf("empty pattern match = (%d, %v, %v), want (0, nil, true)", sc, ranges, ok)
	}

	if _, ok := fuzzy.MatchString("abc", ""); ok {
		t.Fatal("expected non-empty query not to match empty string")
	}
	if _, ok := fuzzy.MatchString("abcd", "abc"); ok {
		t.Fatal("expected longer query not to match shorter string")
	}
	if got := fuzzy.Search("abc", nil); len(got) != 0 {
		t.Fatalf("expected no matches for nil slice, got %v", got)
	}

	// Empty pattern SearchInto preserves index order and respects MaxResults.
	items := []string{"alpha", "beta", "gamma"}
	res := m.SearchInto(nil, fuzzy.Compile("", fuzzy.WithMaxResults(2)), len(items), func(i int) string { return items[i] })
	if len(res) != 2 || res[0].Index != 0 || res[1].Index != 1 {
		t.Fatalf("empty search with maxResults=2 got %+v", res)
	}
}

func TestASCIIScoringAndRanking(t *testing.T) {
	// Exact prefix beats path separator, which beats word boundary, which beats mid-word.
	candidates := []string{
		"xxnavxx",
		"foo_nav",
		"src/nav",
		"navbar",
	}
	matches := fuzzy.Search("nav", candidates)
	if len(matches) != 4 {
		t.Fatalf("got %d matches, want 4", len(matches))
	}
	// Expected order: "navbar" (idx 3), "src/nav" (idx 2), "foo_nav" (idx 1), "xxnavxx" (idx 0)
	wantOrder := []int{3, 2, 1, 0}
	for i, want := range wantOrder {
		if matches[i].Index != want {
			t.Fatalf("rank %d = index %d (%q, score=%d), want index %d (%q); full=%+v",
				i, matches[i].Index, candidates[matches[i].Index], matches[i].Score,
				want, candidates[want], matches)
		}
		assertRangeInvariants(t, candidates[matches[i].Index], matches[i].Ranges)
		if len(matches[i].Ranges) != 1 {
			t.Fatalf("expected 1 coalesced range for contiguous match %q, got %+v",
				candidates[matches[i].Index], matches[i].Ranges)
		}
	}

	// Shorter candidate wins on LengthPenalty tie-breaker.
	shortVsLong := fuzzy.Search("btn", []string{"button_component_very_long", "btn_short"})
	if len(shortVsLong) != 2 || shortVsLong[0].Index != 1 {
		t.Fatalf("expected shorter string to rank first, got %+v", shortVsLong)
	}
}

func TestCaseSensitivityAndUnicodeSimpleFold(t *testing.T) {
	// Default case-insensitive ASCII.
	m, ok := fuzzy.MatchString("navbtn", "NavButton")
	if !ok {
		t.Fatal("expected case-insensitive match")
	}
	assertRangeInvariants(t, "NavButton", m.Ranges)

	// Case-sensitive mode rejects wrong case and accepts exact case.
	if _, ok := fuzzy.MatchString("navbtn", "NavButton", fuzzy.WithCaseSensitive(true)); ok {
		t.Fatal("expected case-sensitive mismatch")
	}
	m2, ok := fuzzy.MatchString("NavB", "NavButton", fuzzy.WithCaseSensitive(true))
	if !ok {
		t.Fatal("expected case-sensitive match for NavB")
	}
	if got := highlightedText("NavButton", m2.Ranges); got != "NavB" {
		t.Fatalf("highlightedText = %q, want NavB", got)
	}

	// Unicode SimpleFold: Kelvin sign '\u212A' folds with 'k'/'K'; 'ſ' folds with 's'; accented Latin 'É'/'é'.
	for _, tc := range []struct {
		query string
		text  string
	}{
		{"kelvin", "\u212Aelvin"},
		{"\u212Aelvin", "Kelvin"},
		{"set", "\u017Fet"},
		{"école", "ÉCOLE_test"},
		{"привет", "ПриветМир"},
	} {
		match, ok := fuzzy.MatchString(tc.query, tc.text)
		if !ok {
			t.Fatalf("expected Unicode SimpleFold match for query=%q text=%q", tc.query, tc.text)
		}
		assertRangeInvariants(t, tc.text, match.Ranges)
	}
}

func TestCamelCaseAndPathSeparators(t *testing.T) {
	// Equal-length/equal-gap comparison: Boundary ("foo_bar") > CamelCase ("fooxBar") > non-boundary ("fooxbar").
	items := []string{"fooxbar", "fooxBar", "foo_bar"}
	res := fuzzy.Search("fb", items)
	if len(res) != 3 {
		t.Fatalf("got %d matches, want 3", len(res))
	}
	if res[0].Index != 2 || res[1].Index != 1 || res[2].Index != 0 {
		t.Fatalf("unexpected ranking for boundary vs camel vs plain: %+v", res)
	}

	// Alpha -> digit hump in "http2Client" with query "h2c".
	m, ok := fuzzy.MatchString("h2c", "http2Client")
	if !ok {
		t.Fatal("expected match for h2c in http2Client")
	}
	assertRangeInvariants(t, "http2Client", m.Ranges)
	if got := highlightedText("http2Client", m.Ranges); got != "h2C" {
		t.Fatalf("highlightedText = %q, want h2C", got)
	}

	// PathSep ('/') scores higher than generic delimiter ('_').
	pathRes := fuzzy.Search("cfg", []string{"app_cfg", "app/cfg"})
	if len(pathRes) != 2 || pathRes[0].Index != 1 {
		t.Fatalf("expected '/' path separator to beat '_', got %+v", pathRes)
	}
}

func TestMultiTermANDAndRangeCoalescing(t *testing.T) {
	items := []string{
		"ui/button.go",
		"ui/nav_button.go",
		"nav_only.go",
	}
	// Both "btn" and "nav" must match.
	res := fuzzy.Search("btn nav", items)
	if len(res) != 1 || res[0].Index != 1 {
		t.Fatalf("expected only ui/nav_button.go to match multi-term, got %+v", res)
	}
	assertRangeInvariants(t, items[1], res[0].Ranges)

	// Adjacent/overlapping term ranges must coalesce cleanly.
	m, ok := fuzzy.MatchString("nav btn", "NavBtn")
	if !ok {
		t.Fatal("expected match for 'nav btn' in 'NavBtn'")
	}
	assertRangeInvariants(t, "NavBtn", m.Ranges)
	if len(m.Ranges) != 1 || m.Ranges[0] != (fuzzy.Range{Start: 0, End: 6}) {
		t.Fatalf("expected adjacent terms to coalesce to [0,6), got %+v", m.Ranges)
	}

	// Overlapping terms ("ab bc" in "abc").
	m2, ok := fuzzy.MatchString("ab bc", "abc")
	if !ok {
		t.Fatal("expected match for 'ab bc' in 'abc'")
	}
	assertRangeInvariants(t, "abc", m2.Ranges)
	if len(m2.Ranges) != 1 || m2.Ranges[0] != (fuzzy.Range{Start: 0, End: 3}) {
		t.Fatalf("expected overlapping terms to coalesce to [0,3), got %+v", m2.Ranges)
	}

	// Disabling multi-term treats space as literal character.
	if _, ok := fuzzy.MatchString("nav btn", "NavBtn", fuzzy.WithMultiTerm(false)); ok {
		t.Fatal("expected literal space mismatch when WithMultiTerm(false)")
	}
	if _, ok := fuzzy.MatchString("nav btn", "nav btn", fuzzy.WithMultiTerm(false)); !ok {
		t.Fatal("expected literal space match when WithMultiTerm(false)")
	}
}

func TestCJKAndEmojiBilingual(t *testing.T) {
	items := []string{
		"应用设置 / 深色主题",
		"深色模式颜色配置",
		"设置页面ThemeDark",
		"随机文本设x置x深x色",
	}
	res := fuzzy.Search("设置深色", items)
	if len(res) != 2 {
		t.Fatalf("got %d matches, want 2: %+v", len(res), res)
	}
	// Contiguous/boundary "应用设置 / 深色主题" must easily beat scattered "随机文本设x置x深x色".
	if res[0].Index != 0 {
		t.Fatalf("expected '应用设置 / 深色主题' to rank first, got %+v", res)
	}
	assertRangeInvariants(t, items[0], res[0].Ranges)
	if got := highlightedText(items[0], res[0].Ranges); got != "设置深色" {
		t.Fatalf("highlighted = %q, want 设置深色", got)
	}

	// Mixed CJK + ASCII query.
	m, ok := fuzzy.MatchString("设置theme", "设置页面ThemeDark")
	if !ok {
		t.Fatal("expected mixed CJK+ASCII match")
	}
	assertRangeInvariants(t, "设置页面ThemeDark", m.Ranges)
	if got := highlightedText("设置页面ThemeDark", m.Ranges); got != "设置Theme" {
		t.Fatalf("highlighted = %q, want 设置Theme", got)
	}

	// Emoji and 4-byte UTF-8 runes.
	emojiText := "deploy_🚀_prod"
	em, ok := fuzzy.MatchString("🚀p", emojiText)
	if !ok {
		t.Fatal("expected emoji match")
	}
	assertRangeInvariants(t, emojiText, em.Ranges)
	if got := highlightedText(emojiText, em.Ranges); got != "🚀p" {
		t.Fatalf("highlighted = %q, want 🚀p", got)
	}
}

func TestRepeatedCharacterOptimalAlignment(t *testing.T) {
	// Optimal DP must prefer contiguous/boundary alignment over earlier scattered letters.
	cases := []struct {
		query string
		text  string
		want  []fuzzy.Range
	}{
		{
			query: "abc",
			text:  "a_b_c_abc",
			want:  []fuzzy.Range{{Start: 6, End: 9}},
		},
		{
			query: "btn",
			text:  "b_t_n_btn",
			want:  []fuzzy.Range{{Start: 6, End: 9}},
		},
		{
			query: "foo",
			text:  "f_o_o_foo",
			want:  []fuzzy.Range{{Start: 6, End: 9}},
		},
		{
			query: "ab",
			text:  "ab_ab",
			want:  []fuzzy.Range{{Start: 0, End: 2}},
		},
		{
			query: "f",
			text:  "axf_f",
			want:  []fuzzy.Range{{Start: 4, End: 5}},
		},
	}

	for _, tc := range cases {
		m, ok := fuzzy.MatchString(tc.query, tc.text)
		if !ok {
			t.Fatalf("MatchString(%q, %q) failed", tc.query, tc.text)
		}
		assertRangeInvariants(t, tc.text, m.Ranges)
		if !slices.Equal(m.Ranges, tc.want) {
			t.Fatalf("MatchString(%q, %q) ranges = %+v, want %+v", tc.query, tc.text, m.Ranges, tc.want)
		}
	}
}

func TestLargeWindowGreedyFallback(t *testing.T) {
	// windowLen * queryLen > 16384 triggers greedy fallback without OOM or hang.
	largeASCII := "a" + strings.Repeat("x", 20000) + "_abc"
	m, ok := fuzzy.MatchString("abc", largeASCII)
	if !ok {
		t.Fatal("expected large ASCII string to match")
	}
	assertRangeInvariants(t, largeASCII, m.Ranges)
	// Backward greedy / boundary greedy should find the trailing "_abc".
	wantStart := len(largeASCII) - 3
	if len(m.Ranges) != 1 || m.Ranges[0] != (fuzzy.Range{Start: wantStart, End: len(largeASCII)}) {
		t.Fatalf("expected trailing _abc range [%d,%d), got %+v", wantStart, len(largeASCII), m.Ranges)
	}

	// Same fallback on Unicode path.
	largeUni := "设" + strings.Repeat("甲", 10000) + "/设置深色"
	mu, ok := fuzzy.MatchString("设置深色", largeUni)
	if !ok {
		t.Fatal("expected large Unicode string to match")
	}
	assertRangeInvariants(t, largeUni, mu.Ranges)
	if got := highlightedText(largeUni, mu.Ranges); got != "设置深色" {
		t.Fatalf("highlighted = %q, want 设置深色", got)
	}
}

func TestStableTieBreakAndOptions(t *testing.T) {
	items := []string{"alpha", "alpha", "alpha"}
	res := fuzzy.Search("alpha", items)
	if len(res) != 3 {
		t.Fatalf("got %d matches, want 3", len(res))
	}
	for i := range res {
		if res[i].Index != i {
			t.Fatalf("tie-break order broken at %d: got Index=%d, want %d", i, res[i].Index, i)
		}
	}

	// MaxResults caps results.
	top2 := fuzzy.Search("a", []string{"ba", "ca", "ab", "a"}, fuzzy.WithMaxResults(2))
	if len(top2) != 2 || top2[0].Index != 3 || top2[1].Index != 2 {
		t.Fatalf("WithMaxResults(2) got %+v", top2)
	}

	// Custom Weights.
	w := fuzzy.DefaultWeights()
	w.PathSep = 500
	custom := fuzzy.Search("nav", []string{"nav_top", "x/nav"}, fuzzy.WithWeights(w))
	if len(custom) != 2 || custom[0].Index != 1 {
		t.Fatalf("expected boosted PathSep to make x/nav win, got %+v", custom)
	}

	// SearchFunc[T].
	type cmd struct {
		id    string
		title string
	}
	cmds := []cmd{
		{id: "1", title: "Close Window"},
		{id: "2", title: "Open File"},
	}
	funcRes := fuzzy.SearchFunc("opfi", cmds, func(c cmd) string { return c.title })
	if len(funcRes) != 1 || funcRes[0].Index != 1 {
		t.Fatalf("SearchFunc got %+v", funcRes)
	}
}

func TestSearchFieldsInto(t *testing.T) {
	type item struct {
		title    string
		keywords string
	}
	data := []item{
		{title: "Preferences", keywords: "settings dark theme"},
		{title: "Dark Theme", keywords: "appearance colors"},
		{title: "Help", keywords: "about version"},
	}

	m := fuzzy.NewMatcher()
	p := fuzzy.Compile("dark")
	weights := func(field int) int {
		if field == 0 {
			return 2
		}
		return 1
	}
	textFn := func(i, field int) string {
		if field == 0 {
			return data[i].title
		}
		return data[i].keywords
	}

	res := m.SearchFieldsInto(nil, p, len(data), 2, weights, textFn)
	if len(res) != 2 {
		t.Fatalf("got %d field matches, want 2: %+v", len(res), res)
	}
	// Item 1 ("Dark Theme" in Title, weight 2) beats Item 0 ("dark" in Keywords, weight 1).
	if res[0].Index != 1 || res[0].Field != 0 {
		t.Fatalf("rank 0 = %+v, want Index=1 Field=0", res[0])
	}
	if res[1].Index != 0 || res[1].Field != 1 {
		t.Fatalf("rank 1 = %+v, want Index=0 Field=1", res[1])
	}
	assertRangeInvariants(t, data[1].title, res[0].Ranges)
	assertRangeInvariants(t, data[0].keywords, res[1].Ranges)
}

func TestSearchFieldsIntoCrossFieldTerms(t *testing.T) {
	items := [][2]string{
		{"Open File", "workspace project"},
		{"Open", "workspace"},
		{"Open", "workspace"},
		{"Open", "project"},
	}
	m := fuzzy.NewMatcher()
	weight := func(f int) int { return 2 - f }
	text := func(i, f int) string { return items[i][f] }
	const query = "open workspace"
	if got := m.SearchFieldsInto(nil, fuzzy.Compile(query), len(items), 2, weight, text); len(got) != 0 {
		t.Fatalf("default search accepted split terms: %+v", got)
	}
	p := fuzzy.Compile(query, fuzzy.WithCrossFieldTerms(true))
	got := m.SearchFieldsInto(nil, p, len(items), 2, weight, text)
	if len(got) != 3 || got[0].Index != 1 || got[1].Index != 2 || got[2].Index != 0 {
		t.Fatalf("expected exact hits in input order, then the longer hit: %+v", got)
	}
	for _, hit := range got {
		if hit.Field != 0 || !slices.Equal(hit.Ranges, []fuzzy.Range{{Start: 0, End: 4}}) {
			t.Fatalf("expected highlighted title prefix: %+v", hit)
		}
	}
	// The longer title and keywords add five and eight unmatched runes.
	if got[0].Score != got[1].Score || got[0].Score-got[2].Score != 13 {
		t.Fatalf("expected both fields' length penalties to count once: %+v", got)
	}
}

func TestCrossFieldContributionAndHighlights(t *testing.T) {
	// The first field wins the longest term. The other terms together select
	// the second field, which also contains a lower-scoring match for "abc".
	fields := []string{"abc", "设置🚀 /abc"}
	p := fuzzy.Compile("abc 🚀 / 置 设置", fuzzy.WithCrossFieldTerms(true), fuzzy.WithWeights(fuzzy.Weights{Match: 10, FirstChar: 1}))
	m := fuzzy.NewMatcher()
	text := func(i, f int) string { return fields[f] }
	got := m.SearchFieldsInto(nil, p, 1, 2, nil, text)
	// abc = 31, 🚀 = 10, / = 10, 置 = 10, 设置 = 21.
	if len(got) != 1 || got[0].Field != 1 || got[0].Score != 82 {
		t.Fatalf("expected field 1 to contribute 51 of 82 points: %+v", got)
	}
	s := fields[got[0].Field]
	ranges := got[0].Ranges
	assertRangeInvariants(t, s, ranges)
	if !slices.Equal(ranges, []fuzzy.Range{{Start: 0, End: 10}, {Start: 11, End: len(s)}}) {
		t.Fatalf("expected two merged runs around the space: %+v", ranges)
	}
	hl := style.Of(style.FontWeight(style.Bold))
	spans := fuzzy.SpansInto(nil, s, ranges, hl)
	if len(spans) != 3 || spans[0].Text != "设置🚀" || spans[0].Style != hl || spans[2].Text != "/abc" || spans[2].Style != hl {
		t.Fatalf("unexpected highlighted spans: %+v", spans)
	}
	tr := fuzzy.TextRangesInto(nil, s, ranges, ui.TextRange{})
	if len(tr) != 2 || tr[0].Start != 0 || tr[0].End != 3 || tr[1].Start != 4 || tr[1].End != 8 {
		t.Fatalf("expected rune ranges [0,3) and [4,8): %+v", tr)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		got = m.SearchFieldsInto(got, p, 1, 2, nil, text)
	}); allocs != 0 {
		t.Fatalf("cross-field search allocated %v times per run", allocs)
	}
}

func TestFieldRangesInto(t *testing.T) {
	const title = "设置🚀 Open"
	p := fuzzy.Compile("open workspace 置 🚀 设置", fuzzy.WithCrossFieldTerms(true))
	m := fuzzy.NewMatcher()
	fields := []string{title, "workspace"}
	hits := m.SearchFieldsInto(nil, p, 1, 2, func(f int) int { return 1 + f*10 }, func(_, f int) string { return fields[f] })
	if len(hits) != 1 || hits[0].Field != 1 {
		t.Fatalf("expected keywords to win, got %+v", hits)
	}
	ranges := m.FieldRangesInto([]fuzzy.Range{{Start: 1, End: 2}}, title, p)
	assertRangeInvariants(t, title, ranges)
	hl := style.Of(style.FontWeight(style.Bold))
	spans := fuzzy.SpansInto(nil, title, ranges, hl)
	if len(spans) != 3 || spans[0].Text != "设置🚀" || spans[0].Style != hl || spans[2].Text != "Open" || spans[2].Style != hl {
		t.Fatalf("title highlights = %+v", spans)
	}
	tr := fuzzy.TextRangesInto(nil, title, ranges, ui.TextRange{})
	if len(tr) != 2 || tr[0].Start != 0 || tr[0].End != 3 || tr[1].Start != 4 || tr[1].End != 8 {
		t.Fatalf("title rune ranges = %+v", tr)
	}
	other := m.FieldRangesInto(nil, fields[1], p)
	if highlightedText(title, ranges) != "设置🚀Open" || highlightedText(fields[1], other) != "workspace" {
		t.Fatal("caller-owned highlights changed across fields")
	}
	empty := fuzzy.Compile(" ")
	if len(m.FieldRangesInto(ranges, title, empty)) != 0 || len(m.FieldRangesInto(ranges, "", p)) != 0 || len(m.FieldRangesInto(ranges, "xyz", p)) != 0 {
		t.Fatal("empty or unmatched input retained highlights")
	}
	if len(m.FieldRangesInto(ranges, title, fuzzy.Pattern{})) != 0 {
		t.Fatal("zero-value Pattern retained highlights")
	}
}

func TestMatchFields(t *testing.T) {
	m := fuzzy.NewMatcher()
	fields := []string{"Open", "工作区🚀", "Open 工作区🚀"}
	field := func(i int) (string, int) { return fields[i], []int{1, 3, 0}[i] }
	p := fuzzy.Compile("open 工作区")
	if _, ok := m.MatchFields(p, len(fields), field); ok {
		t.Fatal("the only field matching the full query is disabled")
	}
	got, ok := m.MatchFields(p, len(fields), field, fuzzy.WithCrossFieldTerms(true))
	if !ok || got.Index != 0 || got.Field != 1 || highlightedText(fields[1], got.Ranges) != "工作区" {
		t.Fatalf("unexpected winning field: %+v", got)
	}
	cross := fuzzy.Compile("open 工作区", fuzzy.WithCrossFieldTerms(true))
	want := m.SearchFieldsInto(nil, cross, 1, 3, func(i int) int { _, w := field(i); return w }, func(_, i int) string { return fields[i] })
	if len(want) != 1 || got.Score != want[0].Score {
		t.Fatalf("single score %d, batch result %+v", got.Score, want)
	}
	if _, ok := m.MatchFields(p, len(fields), field); ok {
		t.Fatal("call options leaked into the compiled pattern")
	}
	p = fuzzy.Compile("open")
	if got, ok := m.MatchFields(p, 3, field); !ok || got.Field != 0 || highlightedText(fields[0], got.Ranges) != "Open" {
		t.Fatalf("stale field or ranges: %+v", got)
	}
	p = fuzzy.Compile("")
	if got, ok := m.MatchFields(p, 3, field); !ok || got.Field != 1 || len(got.Ranges) != 0 {
		t.Fatalf("empty query should select highest weight: %+v", got)
	}
	if _, ok := m.MatchFields(p, 0, nil); ok {
		t.Fatal("matched without fields")
	}
	if _, ok := m.MatchFields(p, 1, func(int) (string, int) { return "", 0 }); ok {
		t.Fatal("empty query matched a disabled field")
	}
	if got, ok := m.MatchFields(cross, 3, field); !ok || got.Field != 1 || highlightedText(fields[1], got.Ranges) != "工作区" {
		t.Fatalf("reused matcher lost cross-field ranges: %+v", got)
	}
}

func TestMatchFieldsOptions(t *testing.T) {
	m := fuzzy.NewMatcher()
	field := func(i int) (string, int) { return "Open", i + 1 }
	if got, ok := m.MatchFields(fuzzy.Pattern{}, 2, field, fuzzy.WithMultiTerm(true), fuzzy.WithMinScore(1)); !ok || got.Field != 1 || got.Index != 0 || len(got.Ranges) != 0 {
		t.Fatalf("zero-value pattern should match as an empty query: %+v", got)
	}
	p := fuzzy.Compile("Open", fuzzy.WithCaseSensitive(true), fuzzy.WithMultiTerm(false))
	if _, ok := m.MatchFields(p, 2, field, fuzzy.WithCaseSensitive(true), fuzzy.WithMultiTerm(false)); !ok {
		t.Fatal("matching compile-time options should be accepted")
	}
	for name, option := range map[string]fuzzy.Option{
		"case sensitivity": fuzzy.WithCaseSensitive(false),
		"term splitting":   fuzzy.WithMultiTerm(true),
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic when changing a compile-time option")
				}
			}()
			m.MatchFields(p, 2, field, option)
		})
	}
}

func TestCrossFieldWeightsAndTies(t *testing.T) {
	m := fuzzy.NewMatcher()
	fields := []string{"ab", "ba"}
	text := func(i, f int) string { return fields[f] }
	for _, tc := range []struct {
		query     string
		weights   [2]int
		wantField int
	}{
		{"", [2]int{1, 2}, 1},
		{"a", [2]int{1, 10}, 1},
		{"b a", [2]int{1, 1}, 0},
		{"a b", [2]int{0, -1}, -1},
		{"b ba", [2]int{1, 0}, -1},
	} {
		p := fuzzy.Compile(tc.query, fuzzy.WithCrossFieldTerms(true))
		got := m.SearchFieldsInto(nil, p, 1, 2, func(f int) int { return tc.weights[f] }, text)
		if tc.wantField < 0 {
			if len(got) != 0 {
				t.Fatalf("disabled fields matched: %+v", got)
			}
		} else if len(got) != 1 || got[0].Field != tc.wantField {
			t.Fatalf("query %q: want field %d, got %+v", tc.query, tc.wantField, got)
		}
	}
}

func TestMinScore(t *testing.T) {
	long := "a" + strings.Repeat("x", 200)
	hit, ok := fuzzy.MatchString("a", long)
	if !ok || hit.Score >= 0 {
		t.Fatalf("default should include negative scores: %+v", hit)
	}
	if _, ok := fuzzy.MatchString("a", long, fuzzy.WithMinScore(hit.Score)); !ok {
		t.Fatal("the minimum should be inclusive")
	}
	if _, ok := fuzzy.MatchString("a", long, fuzzy.WithMinScore(0)); ok {
		t.Fatal("negative score passed a zero minimum")
	}
	items := []string{long, "a"}
	if got := fuzzy.Search("a", items, fuzzy.WithMinScore(1)); len(got) != 1 || got[0].Index != 1 || !slices.Equal(got[0].Ranges, []fuzzy.Range{{Start: 0, End: 1}}) {
		t.Fatalf("filtered search = %+v", got)
	}
	if got := fuzzy.Search("", items, fuzzy.WithMinScore(1)); len(got) != 2 {
		t.Fatalf("empty query filtered results: %+v", got)
	}
}

func TestMinScoreUsesFinalFieldScore(t *testing.T) {
	m := fuzzy.NewMatcher()
	fields := []string{"a", "b"}
	field := func(f int) (string, int) { return fields[f], 2 }
	// Each weighted term scores 21. Only the sum clears the threshold.
	p := fuzzy.Compile("a b", fuzzy.WithWeights(fuzzy.Weights{Match: 10}), fuzzy.WithCrossFieldTerms(true), fuzzy.WithMinScore(42))
	if got, ok := m.MatchFields(p, 2, field); !ok || got.Score != 42 {
		t.Fatalf("expected aggregate score of 42, got %+v", got)
	}
	if _, ok := m.MatchFields(p, 2, field, fuzzy.WithMinScore(43)); ok {
		t.Fatal("score below minimum passed")
	}
	p = fuzzy.Compile("", fuzzy.WithMinScore(43))
	if _, ok := m.MatchFields(p, 2, field); !ok {
		t.Fatal("empty query filtered by minimum")
	}
}

func TestCrossFieldNegativeScores(t *testing.T) {
	gap := "a" + strings.Repeat("x", 100) + "b"
	long := "z" + strings.Repeat("x", 120)
	items := [][3]string{{"", gap, long}, {gap, gap, long}}
	p := fuzzy.Compile("ab z", fuzzy.WithCrossFieldTerms(true))
	got := fuzzy.NewMatcher().SearchFieldsInto(nil, p, len(items), 3,
		func(f int) int { return 3 - f }, func(i, f int) string { return items[i][f] })
	if len(got) != 2 || got[0].Index != 1 || got[0].Score != got[1].Score+1 || got[0].Score >= 0 {
		t.Fatalf("higher field weight should improve a negative alignment: %+v", got)
	}
	if got[0].Field != 2 || got[1].Field != 2 {
		t.Fatalf("expected the least negative contributor, skipping unused fields: %+v", got)
	}
}

func TestSearchFieldsIntoLongTextMonotonicity(t *testing.T) {
	m := fuzzy.NewMatcher()
	p := fuzzy.Compile("s")
	weights := func(f int) int {
		if f == 0 {
			return 3
		}
		return 1
	}

	// Regression: long 50-60 rune fields make single-rune raw Match scores negative.
	// Higher-weight field (title, weight=3) must still beat lower-weight field (body, weight=1).
	longItems := [][2]string{
		{
			"Configure Workspace Keyboard Shortcuts and Keybind",
			"Configure Workspace Keyboard Shortcuts and Keybindings Extra",
		},
	}
	res := m.SearchFieldsInto(nil, p, len(longItems), 2, weights, func(i, f int) string {
		return longItems[i][f]
	})
	if len(res) != 1 || res[0].Field != 0 {
		t.Fatalf("long text field selection = %+v, want Field=0 (title)", res)
	}

	// Across two items with identical 54-char text, title match (weight 3) outranks body match (weight 1).
	sample := "Configure Workspace Keyboard Shortcuts and Keybindings"
	pair := [][2]string{
		{"unmatched", sample},
		{sample, "unmatched"},
	}
	pairRes := m.SearchFieldsInto(nil, p, len(pair), 2, weights, func(i, f int) string {
		return pair[i][f]
	})
	if len(pairRes) != 2 || pairRes[0].Index != 1 || pairRes[0].Field != 0 || pairRes[1].Index != 0 || pairRes[1].Field != 1 {
		t.Fatalf("cross-item long text ranking = %+v, want Index=1(Field=0) before Index=0(Field=1)", pairRes)
	}

	// Even if alignment score itself is negative via large gap penalty, higher weight remains monotonic.
	negAlign := fuzzy.Compile("ab")
	gapPair := [][2]string{
		{"unmatched", "a" + strings.Repeat("x", 100) + "b"},
		{"a" + strings.Repeat("x", 100) + "b", "unmatched"},
	}
	gapRes := m.SearchFieldsInto(nil, negAlign, len(gapPair), 2, weights, func(i, f int) string {
		return gapPair[i][f]
	})
	if len(gapRes) != 2 || gapRes[0].Index != 1 || gapRes[0].Field != 0 {
		t.Fatalf("negative alignment weighting = %+v, want Index=1(Field=0) first", gapRes)
	}
}

func TestSearchFieldsIntoEmptyPatternWeights(t *testing.T) {
	m := fuzzy.NewMatcher()
	empty := fuzzy.Compile("")

	// Field 0 disabled (<= 0), field 1 active -> must report Field: 1.
	res := m.SearchFieldsInto(nil, empty, 2, 2,
		func(f int) int {
			if f == 0 {
				return 0
			}
			return 5
		},
		func(i, f int) string { return "item" },
	)
	if len(res) != 2 || res[0].Field != 1 || res[1].Field != 1 {
		t.Fatalf("empty pattern skipped field 0 got %+v, want Field=1", res)
	}

	// Higher positive weight field wins on empty pattern.
	resBest := m.SearchFieldsInto(nil, empty, 1, 2,
		func(f int) int {
			if f == 0 {
				return 1
			}
			return 5
		},
		func(i, f int) string { return "item" },
	)
	if len(resBest) != 1 || resBest[0].Field != 1 {
		t.Fatalf("empty pattern highest-weight field got %+v, want Field=1", resBest)
	}

	// All weights <= 0 -> no matches.
	resNone := m.SearchFieldsInto(nil, empty, 3, 2,
		func(int) int { return -1 },
		func(i, f int) string { return "item" },
	)
	if len(resNone) != 0 {
		t.Fatalf("expected 0 matches when all weights <= 0, got %+v", resNone)
	}
}

func TestSpansAndTextRangesConversion(t *testing.T) {
	hl := style.Of(style.FontWeight(style.Semibold), style.TextColor(style.Palette.Accent))
	text := "应用/Nav🚀Btn"
	m, ok := fuzzy.MatchString("navbtn", text)
	if !ok {
		t.Fatal("expected match")
	}
	assertRangeInvariants(t, text, m.Ranges)

	spans := fuzzy.Spans(text, m.Ranges, hl)
	// Concatenating span texts must reproduce text exactly.
	var rebuilt strings.Builder
	hlCount := 0
	for _, sp := range spans {
		rebuilt.WriteString(sp.Text)
		if sp.Style != (style.Attr{}) {
			hlCount++
		}
	}
	if rebuilt.String() != text {
		t.Fatalf("rebuilt %q != %q", rebuilt.String(), text)
	}
	if hlCount != 2 {
		t.Fatalf("expected 2 highlighted spans (Nav and Btn), got %d: %+v", hlCount, spans)
	}

	// SpansInto reuse on empty/no-range inputs.
	buf := fuzzy.SpansInto(nil, text, nil, hl)
	if len(buf) != 1 || buf[0].Text != text {
		t.Fatalf("SpansInto no ranges = %+v", buf)
	}
	if got := fuzzy.SpansInto(buf, "", m.Ranges, hl); len(got) != 0 {
		t.Fatalf("SpansInto empty text = %+v", got)
	}

	// TextRanges byte -> rune conversion on multi-byte CJK + Emoji.
	// Runes: '应'(0) '用'(1) '/'(2) 'N'(3) 'a'(4) 'v'(5) '🚀'(6) 'B'(7) 't'(8) 'n'(9)
	tmpl := ui.TextRange{Color: style.RGB(1, 0, 0), Weight: style.Bold, Radius: 4}
	trs := fuzzy.TextRanges(text, m.Ranges, tmpl)
	if len(trs) != 2 {
		t.Fatalf("expected 2 TextRanges, got %+v", trs)
	}
	if trs[0].Start != 3 || trs[0].End != 6 || trs[1].Start != 7 || trs[1].End != 10 {
		t.Fatalf("TextRanges rune offsets = %+v, want [3,6) and [7,10)", trs)
	}
	if trs[0].Color != tmpl.Color || trs[0].Weight != tmpl.Weight || trs[0].Radius != tmpl.Radius {
		t.Fatalf("TextRanges did not preserve template fields: %+v", trs[0])
	}

	// Defensive handling of out-of-bounds, inverted, negative, overlapping, and mid-rune ranges.
	bad := []fuzzy.Range{
		{Start: -5, End: 2},    // mid-rune inside '应' (0..3) -> clamps/snaps to [0,3) => rune [0,1)
		{Start: 5, End: 3},     // inverted -> skipped
		{Start: 100, End: 200}, // out of bounds -> skipped
		{Start: 11, End: 100},  // inside/past '🚀' (10..14) -> snaps to [10,17) => rune [6,10)
	}
	defSpans := fuzzy.Spans(text, bad, hl)
	var defRebuilt strings.Builder
	for _, sp := range defSpans {
		if !utf8.ValidString(sp.Text) {
			t.Fatalf("defensive span contains invalid UTF-8: %q", sp.Text)
		}
		defRebuilt.WriteString(sp.Text)
	}
	if defRebuilt.String() != text {
		t.Fatalf("defensive Spans rebuilt %q != %q", defRebuilt.String(), text)
	}

	defTR := fuzzy.TextRanges(text, bad, tmpl)
	if len(defTR) != 2 || defTR[0].Start != 0 || defTR[0].End != 1 || defTR[1].Start != 6 || defTR[1].End != 10 {
		t.Fatalf("defensive TextRanges = %+v, want [0,1) and [6,10)", defTR)
	}
}

func TestZeroAllocHotPath(t *testing.T) {
	items := []string{
		"cmd/server/main.go",
		"ui/components/nav_button.go",
		"ui/components/modal_dialog.go",
		"fuzzy/matcher.go",
		"router/transition.go",
	}
	m := fuzzy.NewMatcher()
	p := fuzzy.Compile("navbtn")
	dst := make([]fuzzy.Match, 0, len(items))

	// Warmup once so internal scratch slabs reach steady capacity.
	dst = m.SearchInto(dst, p, len(items), func(i int) string { return items[i] })
	if len(dst) != 1 || dst[0].Index != 1 {
		t.Fatalf("unexpected warmup match: %+v", dst)
	}

	allocs := testing.AllocsPerRun(100, func() {
		dst = m.SearchInto(dst, p, len(items), func(i int) string { return items[i] })
	})
	if allocs != 0 {
		t.Fatalf("SearchInto allocs = %v, want 0", allocs)
	}

	hl := style.Of(style.TextColor(style.Palette.Accent))
	spanBuf := make([]ui.Span, 0, 16)
	spanBuf = fuzzy.SpansInto(spanBuf, items[1], dst[0].Ranges, hl)
	spanAllocs := testing.AllocsPerRun(100, func() {
		spanBuf = fuzzy.SpansInto(spanBuf, items[1], dst[0].Ranges, hl)
	})
	if spanAllocs != 0 {
		t.Fatalf("SpansInto allocs = %v, want 0", spanAllocs)
	}

	trBuf := make([]ui.TextRange, 0, 8)
	tmpl := ui.TextRange{Color: style.RGB(1, 0, 0)}
	trBuf = fuzzy.TextRangesInto(trBuf, items[1], dst[0].Ranges, tmpl)
	trAllocs := testing.AllocsPerRun(100, func() {
		trBuf = fuzzy.TextRangesInto(trBuf, items[1], dst[0].Ranges, tmpl)
	})
	if trAllocs != 0 {
		t.Fatalf("TextRangesInto allocs = %v, want 0", trAllocs)
	}
}

func TestUITesterRenderSpansAndTextRanges(t *testing.T) {
	items := []string{"ui/nav_button.go", "应用设置 / 深色主题"}
	query := ui.NewSignal("navbtn")
	draft := ui.NewSignal("应用/Nav🚀Btn")
	hl := style.Of(style.FontWeight(style.Semibold), style.TextColor(style.Palette.Accent))

	m := fuzzy.NewMatcher()
	var spanBuf []ui.Span
	var trBuf []ui.TextRange
	tmpl := ui.TextRange{Color: style.Palette.Accent, Weight: style.Semibold}

	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			ui.Spans(func() []ui.Span {
				p := fuzzy.Compile(query.Get())
				_, ranges, ok := m.Match(p, items[0])
				if !ok {
					spanBuf = fuzzy.SpansInto(spanBuf, items[0], nil, hl)
					return spanBuf
				}
				spanBuf = fuzzy.SpansInto(spanBuf, items[0], ranges, hl)
				return spanBuf
			}).Style(style.SingleLine(true))

			ui.TextInput(draft).TextRanges(func() []ui.TextRange {
				text := draft.Get()
				p := fuzzy.Compile(query.Get())
				_, ranges, ok := m.Match(p, text)
				if !ok {
					return nil
				}
				trBuf = fuzzy.TextRangesInto(trBuf, text, ranges, tmpl)
				return trBuf
			})
		})
	}, 400, 200)

	tt.Frame()
	if texts := tt.Texts(); len(texts) == 0 || texts[0] != items[0] {
		t.Fatalf("rendered texts = %v, want %q first", texts, items[0])
	}

	// Reactive update to CJK query.
	query.Set("设置")
	draft.Set(items[1])
	tt.Frame()

	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads: %v", got)
	}
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", got)
	}
	if got := tt.StoreWrites(); len(got) > 0 {
		t.Fatalf("unexpected StoreWrites: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", got)
	}
}

func TestHighlightSpans(t *testing.T) {
	hl := style.Of(style.FontWeight(style.Bold))
	title := "设置🚀 Open"
	p := fuzzy.Compile("open workspace 置 🚀 设置", fuzzy.WithCrossFieldTerms(true))

	spans := fuzzy.HighlightSpans(title, p, hl)
	if len(spans) != 3 || spans[0].Text != "设置🚀" || spans[0].Style != hl || spans[1].Text != " " || spans[1].Style != (style.Attr{}) || spans[2].Text != "Open" || spans[2].Style != hl {
		t.Fatalf("HighlightSpans = %+v", spans)
	}

	// Empty, zero-value, and unmatched patterns return plain text without highlight.
	for _, tc := range []struct {
		name string
		text string
		pat  fuzzy.Pattern
	}{
		{"zero pattern", title, fuzzy.Pattern{}},
		{"empty compile", title, fuzzy.Compile(" ")},
		{"no match", title, fuzzy.Compile("zzz")},
	} {
		got := fuzzy.HighlightSpans(tc.text, tc.pat, hl)
		if len(got) != 1 || got[0].Text != tc.text || got[0].Style != (style.Attr{}) {
			t.Fatalf("%s: got %+v", tc.name, got)
		}
	}
	if got := fuzzy.HighlightSpans("", p, hl); len(got) != 0 {
		t.Fatalf("empty text = %+v", got)
	}

	// HighlightSpansInto reuses dst cleanly across renders.
	buf := make([]ui.Span, 0, 8)
	buf = fuzzy.HighlightSpansInto(buf, title, p, hl)
	if len(buf) != len(spans) {
		t.Fatalf("HighlightSpansInto len = %d, want %d: %+v", len(buf), len(spans), buf)
	}
	for i := range spans {
		if buf[i].Text != spans[i].Text || buf[i].Style != spans[i].Style {
			t.Fatalf("HighlightSpansInto[%d] = %+v, want %+v", i, buf[i], spans[i])
		}
	}
	buf = fuzzy.HighlightSpansInto(buf, title, fuzzy.Pattern{}, hl)
	if len(buf) != 1 || buf[0].Text != title || buf[0].Style != (style.Attr{}) {
		t.Fatalf("HighlightSpansInto zero pattern = %+v", buf)
	}

	// Verify inside ui.Spans with ui.Tester.
	query := ui.NewSignal("open")
	var liveSpans []ui.Span
	tt := ui.NewTester(func() {
		ui.Spans(func() []ui.Span {
			liveSpans = fuzzy.HighlightSpansInto(liveSpans, title, fuzzy.Compile(query.Get()), hl)
			return liveSpans
		})
	}, 300, 100)
	defer tt.Close()
	tt.Frame()
	if texts := tt.Texts(); len(texts) != 1 || texts[0] != title {
		t.Fatalf("ui.Spans rendered = %v, want [%q]", texts, title)
	}
	if len(tt.Untracked())+len(tt.OwnedWrites())+len(tt.StoreWrites())+len(tt.StaticEffects()) != 0 {
		t.Fatal(tt.Untracked(), tt.OwnedWrites(), tt.StoreWrites(), tt.StaticEffects())
	}
}
