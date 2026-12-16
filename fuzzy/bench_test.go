package fuzzy_test

import (
	"fmt"
	"testing"

	"github.com/Cyenoch/mygostack/fuzzy"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func makeBenchItems(n int) []string {
	dirs := []string{
		"internal/engine",
		"pkg/router",
		"ui/components",
		"services/auth",
		"cmd/palette",
		"store/cache",
		"layout/grid",
		"render/text",
	}
	names := []string{
		"modal_dialog.go",
		"text_input.go",
		"scroll_view.go",
		"list_item.go",
		"tree_node.go",
		"header_bar.go",
		"status_badge.go",
		"context_menu.go",
		"toolbar_action.go",
		"split_pane.go",
	}
	items := make([]string, n)
	for i := 0; i < n; i++ {
		if i%20 == 0 {
			items[i] = fmt.Sprintf("%s/nav_button_%04d.go", dirs[i%len(dirs)], i)
		} else {
			items[i] = fmt.Sprintf("%s/%s_%04d.go", dirs[i%len(dirs)], names[i%len(names)], i)
		}
	}
	return items
}

func BenchmarkSearchInto10k(b *testing.B) {
	items := makeBenchItems(10000)
	p := fuzzy.Compile("navbtn")
	m := fuzzy.NewMatcher()
	dst := make([]fuzzy.Match, 0, 1024)
	textFn := func(i int) string { return items[i] }

	// Warmup slabs before timed loop.
	dst = m.SearchInto(dst, p, len(items), textFn)
	if len(dst) != 500 {
		b.Fatalf("expected 500 hits, got %d", len(dst))
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		dst = m.SearchInto(dst, p, len(items), textFn)
	}
}

func BenchmarkSearchInto10kSK(b *testing.B) {
	items := makeBenchItems(10000)
	p := fuzzy.Compile("stk")
	m := fuzzy.NewMatcher()
	dst := make([]fuzzy.Match, 0, 1024)
	textFn := func(i int) string { return items[i] }

	dst = m.SearchInto(dst, p, len(items), textFn)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		dst = m.SearchInto(dst, p, len(items), textFn)
	}
}

func BenchmarkFieldRangesInto(b *testing.B) {
	p := fuzzy.Compile("open workspace 置 🚀 设置", fuzzy.WithCrossFieldTerms(true))
	m := fuzzy.NewMatcher()
	dst := m.FieldRangesInto(nil, "设置🚀 Open", p)
	b.ReportAllocs()
	for b.Loop() {
		dst = m.FieldRangesInto(dst, "设置🚀 Open", p)
	}
}

func BenchmarkMatchFields(b *testing.B) {
	p := fuzzy.Compile("open 工作区")
	m := fuzzy.NewMatcher()
	field := func(f int) (string, int) {
		if f == 0 {
			return "Open", 1
		}
		return "工作区🚀", 3
	}
	if _, ok := m.MatchFields(p, 2, field, fuzzy.WithCrossFieldTerms(true)); !ok {
		b.Fatal("expected cross-field match")
	}
	b.ReportAllocs()
	for b.Loop() {
		m.MatchFields(p, 2, field, fuzzy.WithCrossFieldTerms(true))
	}
}

func BenchmarkSearchFieldsInto10k(b *testing.B) {
	benchmarkSearchFieldsInto10k(b, fuzzy.Compile("navbtn"))
}

func BenchmarkSearchFieldsInto10kCrossField(b *testing.B) {
	benchmarkSearchFieldsInto10k(b, fuzzy.Compile("navbtn command", fuzzy.WithCrossFieldTerms(true)))
}

func benchmarkSearchFieldsInto10k(b *testing.B, p fuzzy.Pattern) {
	titles := makeBenchItems(10000)
	keywords := make([]string, 10000)
	for i := range keywords {
		keywords[i] = "action command palette shortcut"
	}
	m := fuzzy.NewMatcher()
	dst := make([]fuzzy.FieldMatch, 0, 1024)
	weightFn := func(f int) int {
		if f == 0 {
			return 2
		}
		return 1
	}
	textFn := func(i, f int) string {
		if f == 0 {
			return titles[i]
		}
		return keywords[i]
	}

	dst = m.SearchFieldsInto(dst, p, len(titles), 2, weightFn, textFn)
	if len(dst) != 500 {
		b.Fatalf("expected 500 hits, got %d", len(dst))
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		dst = m.SearchFieldsInto(dst, p, len(titles), 2, weightFn, textFn)
	}
}

func BenchmarkSearchInto10kUnicode(b *testing.B) {
	items := make([]string, 10000)
	for i := 0; i < 10000; i++ {
		if i%20 == 0 {
			items[i] = fmt.Sprintf("应用设置 / 深色主题_%04d", i)
		} else {
			items[i] = fmt.Sprintf("工作区 / 快捷键绑定配置_%04d", i)
		}
	}
	p := fuzzy.Compile("设置深色")
	m := fuzzy.NewMatcher()
	dst := make([]fuzzy.Match, 0, 1024)
	textFn := func(i int) string { return items[i] }

	dst = m.SearchInto(dst, p, len(items), textFn)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		dst = m.SearchInto(dst, p, len(items), textFn)
	}
}

func BenchmarkSpansInto(b *testing.B) {
	text := "ui/components/nav_button_0040.go"
	m, _ := fuzzy.MatchString("navbtn", text)
	hl := style.Of(style.FontWeight(style.Semibold), style.TextColor(style.Palette.Accent))
	dst := make([]ui.Span, 0, 16)
	dst = fuzzy.SpansInto(dst, text, m.Ranges, hl)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		dst = fuzzy.SpansInto(dst, text, m.Ranges, hl)
	}
}

func BenchmarkHighlightSpansInto(b *testing.B) {
	text := "ui/components/nav_button_0040.go"
	p := fuzzy.Compile("navbtn")
	hl := style.Of(style.FontWeight(style.Semibold), style.TextColor(style.Palette.Accent))
	dst := make([]ui.Span, 0, 16)
	dst = fuzzy.HighlightSpansInto(dst, text, p, hl)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		dst = fuzzy.HighlightSpansInto(dst, text, p, hl)
	}
}

func BenchmarkTextRangesInto(b *testing.B) {
	text := "应用/Nav🚀Btn_测试"
	m, _ := fuzzy.MatchString("navbtn", text)
	tmpl := ui.TextRange{Color: style.Palette.Accent, Weight: style.Semibold}
	dst := make([]ui.TextRange, 0, 8)
	dst = fuzzy.TextRangesInto(dst, text, m.Ranges, tmpl)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		dst = fuzzy.TextRangesInto(dst, text, m.Ranges, tmpl)
	}
}
