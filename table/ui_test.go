package table_test

import (
	"cmp"
	"slices"
	"testing"

	"github.com/Cyenoch/mygostack/table"
	"github.com/egoist/mygo/ui"
)

func TestNativePinnedLayout(t *testing.T) {
	header := ui.TableColumn{Width: 100}
	cols := []table.Column[item]{team.Column().Header(header), cost.Column().Header(header), table.Display[item]("action").Header(header)}
	g := table.New(func() []item { return records(2) }, item.key, cols, table.ColumnLayout(), table.Sorting())
	g.Layout().Set(ui.TableLayout{Order: []string{"team", "cost", "action"}})
	g.SetPin("cost", table.Left)
	headers := g.UIColumns()
	tt := ui.NewTester(func() {
		ui.Table(g.Rows, table.Row[item].ID, headers, func(r table.Row[item], col int) { ui.Text(headers[col].ID + r.ID()) }).Columns(g.Layout()).SortBy(g.SortBy())
	}, 600, 400)
	defer tt.Close()
	assertOrder := func(want ...string) {
		t.Helper()
		tt.Frame()
		if got := g.Layout().Peek().Order; !slices.Equal(got, want) {
			t.Fatalf("saved order %v, want %v", got, want)
		}
		for i, h := range ui.Untrack(g.UIColumns) {
			if h.ID != want[i] || h.Frozen != (i == 0) || tt.Texts()[i] != want[i] {
				t.Fatal("headers", h, tt.Texts())
			}
		}
	}
	assertOrder("cost", "team", "action")
	drag := func(x, dx float32) {
		tt.Press(ui.Point{X: x, Y: 15}, 0)
		tt.MoveTo(ui.Point{X: x + dx/2, Y: 15})
		tt.MoveTo(ui.Point{X: x + dx, Y: 15})
		tt.Release(ui.Point{X: x + dx, Y: 15})
	}
	drag(120, 65)
	assertOrder("cost", "action", "team")
	drag(20, 65)
	assertOrder("cost", "action", "team")
	drag(98, 30)
	assertOrder("cost", "action", "team")
	if w := g.Layout().Peek().Widths["cost"]; w != 130 {
		t.Fatal("frozen width", w)
	}
	tt.ClickAt(ui.Point{X: 115, Y: 15})
	tt.Frame()
	if order := g.SortBy().Peek(); len(order) != 1 || order[0].Column != "cost" {
		t.Fatal("wrong column sorted", order)
	}
	if len(tt.Untracked())+len(tt.OwnedWrites())+len(tt.StaticEffects()) != 0 {
		t.Fatal(tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}
}

func TestLayout(t *testing.T) {
	cols := make([]table.Column[item], 0, 5)
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		cols = append(cols, table.Display[item](id).Header(ui.TableColumn{Width: 40, MinWidth: 20, MaxWidth: 80}))
	}
	g := table.New(func() []item { return nil }, item.key, cols, table.ColumnLayout())
	g.Layout().Set(ui.TableLayout{Order: []string{"d", "c", "gone", "a", "a", "b"}, Widths: map[string]float32{"c": 130, "e": 1}})
	g.SetPin("a", table.Left)
	g.SetPin("c", table.Left)
	g.SetPin("b", table.Right)
	g.SetPin("e", table.Right)
	l := g.VisibleColumns()
	if len(l.Center) != 1 || l.Center[0].ID != "d" || l.Left[0].ID != "c" || l.Left[1].Offset != 80 || l.Right[0].Offset != 20 {
		t.Fatal(l)
	}
	g.SetVisible("c", false)
	if g.VisibleColumns().Left[0].Offset != 0 || len(g.UIColumns()) != 4 || !g.UIColumns()[0].Frozen {
		t.Fatal(g.UIColumns())
	}
}

func TestSelectionScopes(t *testing.T) {
	rows := records(10)
	g := table.New(func() []item { return rows }, item.key, columns, table.Pagination(2), table.Filtering(), table.RowSelection())
	g.SetFilters(cost.Range(2, 6))
	g.Selected().Add("0")
	g.SelectPage(true)
	if g.PageSelection() != table.All || g.FilteredSelection() != table.Some {
		t.Fatal("page and filtered scopes mixed")
	}
	g.SetPageIndex(2)
	if g.PageSelection() != table.None {
		t.Fatal("selected unloaded page")
	}
	g.SelectFiltered(true)
	if g.PageSelection() != table.All || g.FilteredSelection() != table.All || g.Selected().Len() != 6 {
		t.Fatal(g.Selected().Keys())
	}
	g.SelectFiltered(false)
	if !g.Selected().Has("0") || g.Selected().Len() != 1 {
		t.Fatal("lost unrelated selection")
	}
}

func TestNativeGroupSelection(t *testing.T) {
	g := table.New(func() []item { return records(2) }, item.key, []table.Column[item]{table.Searchable(team)}, table.ColumnLayout(), table.Grouping("team"), table.Expanding(), table.RowSelection())
	headers := g.UIColumns()
	group := g.Rows()[0].ID()
	g.Expanded().Add(group)
	tt := ui.NewTester(func() {
		ui.Table(g.Rows, table.Row[item].ID, headers, func(r table.Row[item], col int) { ui.Text(r.ID()) }).Header(table.Row[item].IsGroup).SelectMany(g.Selected())
	}, 600, 400)
	defer tt.Close()
	tt.Frame()
	tt.ClickAt(ui.Point{X: 30, Y: 79})
	tt.Frame()
	if !g.Selected().PeekHas("0") {
		t.Fatal("leaf click missed")
	}
	tt.ClickAt(ui.Point{X: 30, Y: 47})
	tt.Frame()
	if !g.Selected().PeekHas("0") || g.Selected().PeekLen() != 1 || ui.Untrack(g.PageSelection) != table.All || ui.Untrack(g.FilteredSelection) != table.Some {
		t.Fatal("group click changed selection", g.Selected().PeekKeys())
	}
	g.Expanded().Clear()
	tt.Frame()
	for _, clearScope := range []func(bool){g.SelectPage, g.SelectFiltered} {
		g.Selected().Replace(group, "other")
		clearScope(false)
		if !g.Selected().PeekHas("other") || g.Selected().PeekLen() != 1 {
			t.Fatal("stale group selection", g.Selected().PeekKeys())
		}
	}
	if len(tt.Untracked())+len(tt.OwnedWrites())+len(tt.StaticEffects()) != 0 {
		t.Fatal(tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}
}

func TestNativeBindings(t *testing.T) {
	rows := records(10_000)
	var compares, filters int
	price := table.By("cost", func(r item) int { return r.cost }, func(a, b int) int { compares++; return cmp.Compare(a, b) })
	var g *table.Table[item]
	var width float32
	var state table.Selection
	tt := ui.NewTester(func() {
		g = table.New(func() []item { return rows }, item.key, []table.Column[item]{team.Column(), price.Column()}, table.Filtering(), table.Sorting(), table.Pagination(30), table.ColumnLayout(), table.RowSelection())
		cols := ui.Untrack(g.UIColumns)
		ui.Table(g.Rows, table.Row[item].ID, cols, func(row table.Row[item], col int) { ui.Text(row.ID()) }).SortBy(g.SortBy()).Columns(g.Layout()).SelectMany(g.Selected())
		ui.Effect(func() { width = g.UIColumns()[1].Width; state = g.PageSelection() })
	}, 600, 400)
	defer tt.Close()
	g.SetFilters(price.FilterFunc(func(v int) bool { filters++; return v > 10 }))
	g.SortBy().Set([]ui.SortOrder{{Column: "cost"}})
	tt.Frame()
	if compares == 0 || filters != len(rows) {
		t.Fatal("inactive model", compares, filters)
	}
	compares, filters = 0, 0
	g.SetWidth("cost", 120)
	tt.Frame()
	g.SelectPage(true)
	tt.Frame()
	if width != 120 || state != table.All || filters != 0 || compares != 0 {
		t.Fatal(width, state, filters, compares)
	}
	if len(tt.Untracked())+len(tt.OwnedWrites())+len(tt.StaticEffects()) != 0 {
		t.Fatal(tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}
}
