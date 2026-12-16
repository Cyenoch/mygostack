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
	g.SetPin(cost, table.Left)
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
		for i, h := range g.UIColumns() {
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

func TestFlexWidth(t *testing.T) {
	cols := []table.Column[item]{
		team.Column().Header(ui.TableColumn{MinWidth: 150, MaxWidth: 300}),
		cost.Column().Header(ui.TableColumn{Width: 400, MaxWidth: 300}),
	}
	g := table.New(func() []item { return nil }, item.key, cols, table.ColumnLayout())
	if h := g.UIColumns()[0]; h.Width != 0 || h.MinWidth != 150 || h.MaxWidth != 300 {
		t.Errorf("flex header: %+v", h)
	}
	if w := g.UIColumns()[1].Width; w != 300 {
		t.Errorf("declared width clamped to %v, want 300", w)
	}
	for _, tc := range []struct{ width, want float32 }{{100, 150}, {400, 300}, {0, 0}} {
		g.SetWidth(team, tc.width)
		w := g.Layout().Peek().Widths["team"]
		if w != tc.want || g.UIColumns()[0].Width != tc.want || g.VisibleColumns().Center[0].Width != tc.want {
			t.Errorf("SetWidth(%v): saved %v, visible %+v, want %v", tc.width, w, g.VisibleColumns(), tc.want)
		}
	}
}

func TestNativeFlexLayout(t *testing.T) {
	cols := []table.Column[item]{
		team.Column().Header(ui.TableColumn{MinWidth: 150}),
		cost.Column().Header(ui.TableColumn{Width: 100, Fixed: true}),
	}
	g := table.New(func() []item { return records(1) }, item.key, cols, table.ColumnLayout())
	headers := g.UIColumns()
	tt := ui.NewTester(func() {
		ui.Table(g.Rows, table.Row[item].ID, headers, func(r table.Row[item], col int) { ui.Text(r.ID()) }).Columns(g.Layout()).Scrollbars(false)
	}, 390, 300)
	defer tt.Close()
	assertWidths := func(want float32) {
		t.Helper()
		tt.Frame()
		flex, _ := tt.AccessByRole(ui.RoleColumnHeader, "team")
		fixed, _ := tt.AccessByRole(ui.RoleColumnHeader, "cost")
		if flex.Bounds.W != want || fixed.Bounds.W != 100 || fixed.Bounds.X != want {
			t.Fatalf("headers %+v and %+v, want widths %v and 100", flex.Bounds, fixed.Bounds, want)
		}
	}
	assertWidths(290)
	tt.Press(ui.Point{X: 288, Y: 15}, 0)
	tt.MoveTo(ui.Point{X: 248, Y: 15})
	tt.Release(ui.Point{X: 248, Y: 15})
	assertWidths(250)
	tt.Resize(1024, 300)
	assertWidths(250)
	if w := g.Layout().Peek().Widths["team"]; w != 250 || g.UIColumns()[0].Width != w {
		t.Fatalf("dragged width %v, want 250", w)
	}
	g.SetWidth(team, 0)
	assertWidths(924)
	tt.Resize(1440, 300)
	assertWidths(1340)
}

func TestPinnedFlexWidths(t *testing.T) {
	cols := []table.Column[item]{
		team.Column().Header(ui.TableColumn{MinWidth: 150}),
		cost.Column().Header(ui.TableColumn{Width: 10, Frozen: true}),
		table.Display[item]("action"),
		table.Display[item]("more").Header(ui.TableColumn{MaxWidth: 40}),
	}
	g := table.New(func() []item { return nil }, item.key, cols, table.ColumnLayout())
	g.SetPin(team, table.Left)
	g.SetPin(table.ID("action"), table.Right)
	g.SetPin(table.ID("more"), table.Right)
	l := g.VisibleColumns()
	if l.Left[0].Width != 150 || l.Left[1].Offset != 150 || l.Left[1].Width != 16 {
		t.Fatalf("left widths and offsets: %+v", l.Left)
	}
	if l.Right[1].Width != 40 || l.Right[0].Offset != 40 || l.Right[0].Width != 60 {
		t.Fatalf("right widths and offsets: %+v", l.Right)
	}
	g.SetPin(team, table.Unpinned)
	if w := g.VisibleColumns().Center[0].Width; w != 0 {
		t.Fatalf("unpinned width %v, want flex", w)
	}
	g.SetWidth(team, 210)
	g.SetVisible(team, false)
	g.SetPin(team, table.Left)
	g.SetVisible(team, true)
	if left := g.VisibleColumns().Left; left[0].Width != 210 || left[1].Offset != 210 {
		t.Fatalf("restored columns: %+v", left)
	}
	g.SetWidth(team, 0)
	if w := g.UIColumns()[0].Width; w != 150 || g.VisibleColumns().Left[1].Offset != w {
		t.Fatalf("reset pinned width %v, want 150 and matching offset", w)
	}
	g.SetPin(team, table.Unpinned)
	if w := g.VisibleColumns().Center[0].Width; w != 0 {
		t.Fatalf("reset while pinned left width %v, want flex", w)
	}
	g.SetPin(team, table.Left)
	g.SetWidth(team, 150)
	g.SetPin(team, table.Unpinned)
	if w := g.VisibleColumns().Center[0].Width; w != 150 {
		t.Fatalf("explicit minimum width %v, want 150", w)
	}
}

func TestPinnedLayoutOverridesFlexReset(t *testing.T) {
	cols := []table.Column[item]{team.Column().Header(ui.TableColumn{Width: 180, MinWidth: 150})}
	g := table.New(func() []item { return records(1) }, item.key, cols, table.ColumnLayout())
	g.SetWidth(team, 0)
	if w := g.UIColumns()[0].Width; w != 0 {
		t.Fatalf("reset explicit width %v, want flex", w)
	}
	g.SetPin(team, table.Left)
	headers := g.UIColumns()
	tt := ui.NewTester(func() {
		ui.Table(g.Rows, table.Row[item].ID, headers, func(r table.Row[item], col int) { ui.Text(r.ID()) }).Columns(g.Layout())
	}, 390, 300)
	defer tt.Close()
	tt.Frame()
	h, _ := tt.AccessByRole(ui.RoleColumnHeader, "team")
	if h.Bounds.W != 180 || h.Bounds.W != headers[0].Width {
		t.Fatalf("pinned header %v, exported %v, want 180", h.Bounds.W, headers[0].Width)
	}
	g.SetWidth(team, 230)
	saved := ui.TableLayout{Order: []string{"team"}, Widths: map[string]float32{"team": 0}}
	g.Layout().Set(saved)
	tt.Frame()
	h, _ = tt.AccessByRole(ui.RoleColumnHeader, "team")
	if h.Bounds.W != 180 || saved.Widths["team"] != 0 {
		t.Fatalf("restored header %v, original snapshot %+v", h.Bounds.W, saved)
	}
	g.SetPin(team, table.Unpinned)
	if w := g.UIColumns()[0].Width; w != 0 {
		t.Fatalf("unpinned width %v, want explicit flex", w)
	}
}

func TestExplicitFlexRoundTrip(t *testing.T) {
	cols := []table.Column[item]{
		team.Column().Header(ui.TableColumn{MinWidth: 150}),
		cost.Column().Header(ui.TableColumn{Width: 100}),
	}
	g := table.New(func() []item { return records(1) }, item.key, cols, table.ColumnLayout())
	g.SetWidth(team, 250)
	g.SetWidth(team, 0)
	g.SetPin(team, table.Left)
	g.SetPin(team, table.Unpinned)
	if w := g.UIColumns()[0].Width; w != 0 {
		t.Errorf("width after temporary pin %v, want flex", w)
	}
	g.SetVisible(team, false)
	g.SetPin(team, table.Right)
	g.Layout().Set(ui.TableLayout{Widths: map[string]float32{"team": 0}})
	g.SetVisible(team, true)
	g.SetPin(team, table.Unpinned)
	tt := ui.NewTester(func() {
		ui.Table(g.Rows, table.Row[item].ID, g.UIColumns(), func(r table.Row[item], col int) { ui.Text(r.ID()) }).Columns(g.Layout()).Scrollbars(false)
	}, 600, 240)
	defer tt.Close()
	tt.Frame()
	if h, _ := tt.AccessByRole(ui.RoleColumnHeader, "team"); h.Bounds.W != 500 {
		t.Fatalf("restored width after unpin %v, want 500", h.Bounds.W)
	}
}

func TestRestorePositiveAtPinnedMinimum(t *testing.T) {
	cols := []table.Column[item]{team.Column().Header(ui.TableColumn{MinWidth: 150}), cost.Column()}
	g := table.New(func() []item { return nil }, item.key, cols, table.ColumnLayout())
	g.SetWidth(team, 150)
	g.SetWidth(cost, 120)
	saved := g.Layout().Peek()
	g.SetWidth(team, 0)
	g.SetWidth(cost, 100)
	g.SetPin(team, table.Left)
	g.Layout().Set(saved)
	g.SetPin(team, table.Unpinned)
	if got := g.Layout().Peek(); !got.Equal(saved) || g.UIColumns()[0].Width != 150 {
		t.Fatalf("unpin changed the restored widths from %v to %v", saved.Widths, got.Widths)
	}
}

func TestRestoreDeclaredDefault(t *testing.T) {
	cols := []table.Column[item]{team.Column().Header(ui.TableColumn{Width: 180}), cost.Column()}
	g := table.New(func() []item { return nil }, item.key, cols, table.ColumnLayout())
	original := g.Layout().Peek()
	g.SetWidth(team, 0)
	g.SetWidth(cost, 120)
	g.SetPin(team, table.Left)
	g.Layout().Set(original)
	g.SetPin(team, table.Unpinned)
	if got := g.Layout().Peek(); !got.Equal(original) || g.UIColumns()[0].Width != 180 {
		t.Fatalf("unpin changed declared defaults: %+v", got)
	}
}

func TestRestoreMountedWidth(t *testing.T) {
	for _, tc := range []struct{ declared, want float32 }{{0, 500}, {180, 180}} {
		cols := []table.Column[item]{team.Column().Header(ui.TableColumn{Width: tc.declared}), cost.Column().Header(ui.TableColumn{Width: 100})}
		g := table.New(func() []item { return records(1) }, item.key, cols, table.ColumnLayout())
		saved := g.Layout().Peek()
		g.SetWidth(team, 230)
		tt := ui.NewTester(func() {
			ui.Table(g.Rows, table.Row[item].ID, g.UIColumns(), func(r table.Row[item], col int) { ui.Text(r.ID()) }).Columns(g.Layout()).Scrollbars(false)
		}, 600, 240)
		tt.Frame()
		g.RestoreLayout(saved)
		tt.Frame()
		h, _ := tt.AccessByRole(ui.RoleColumnHeader, "team")
		tt.Close()
		if h.Bounds.W != tc.want {
			t.Errorf("declared %v, restored native width %v, want %v", tc.declared, h.Bounds.W, tc.want)
		}
	}
}

func TestRestoreOrderMatchingPinnedPartition(t *testing.T) {
	g := table.New(func() []item { return nil }, item.key, columns, table.ColumnLayout())
	g.SetPin(cost, table.Left)
	saved := ui.TableLayout{Order: []string{"cost", "team"}}
	g.RestoreLayout(saved)
	g.SetPin(cost, table.Unpinned)
	if got := g.Layout().Peek().Order; !slices.Equal(got, saved.Order) {
		t.Fatalf("order after unpin %v, want %v", got, saved.Order)
	}
}

func TestRestoreHeadersInClickHandler(t *testing.T) {
	g := table.New(func() []item { return nil }, item.key, columns, table.ColumnLayout())
	var headers []ui.TableColumn
	tt := ui.NewTester(func() {
		ui.Button("Restore").OnClick(func() {
			g.RestoreLayout(ui.TableLayout{Widths: map[string]float32{"team": 150}})
			headers = g.UIColumns()
		})
	}, 600, 240)
	defer tt.Close()
	tt.Frame()
	if err := tt.Click("Restore"); err != nil {
		t.Fatal(err)
	}
	if len(headers) != 2 || headers[0].ID != "team" || headers[0].Width != 150 || headers[1].ID != "cost" {
		t.Fatalf("headers inside restore handler: %+v", headers)
	}
}

func TestRestoreMatchingPinnedLayout(t *testing.T) {
	cols := []table.Column[item]{team.Column().Header(ui.TableColumn{Width: 180}), cost.Column()}
	g := table.New(func() []item { return nil }, item.key, cols, table.ColumnLayout())
	g.SetWidth(cost, 120)
	saved := g.Layout().Peek()
	g.SetWidth(team, 0)
	g.SetPin(team, table.Left)
	g.RestoreLayout(saved)
	g.SetPin(team, table.Unpinned)
	if w := g.UIColumns()[0].Width; w != 180 {
		t.Fatalf("width after restoring a matching snapshot: %v, want 180", w)
	}
}

func TestSiblingDragPreservesPinnedFlex(t *testing.T) {
	cols := []table.Column[item]{team.Column().Header(ui.TableColumn{Width: 180}), cost.Column().Header(ui.TableColumn{Width: 100})}
	g := table.New(func() []item { return records(1) }, item.key, cols, table.ColumnLayout())
	g.SetWidth(team, 0)
	g.SetPin(team, table.Left)
	tt := ui.NewTester(func() {
		ui.Table(g.Rows, table.Row[item].ID, g.UIColumns(), func(r table.Row[item], col int) { ui.Text(r.ID()) }).Columns(g.Layout())
	}, 600, 240)
	defer tt.Close()
	tt.Frame()
	tt.Press(ui.Point{X: 278, Y: 15}, 0)
	tt.MoveTo(ui.Point{X: 298, Y: 15})
	tt.Release(ui.Point{X: 298, Y: 15})
	g.SetPin(team, table.Unpinned)
	if headers := g.UIColumns(); headers[0].Width != 0 || headers[1].Width != 120 {
		t.Fatalf("widths after sibling drag and unpin: %+v", headers)
	}
}

func TestPinnedDragReplacesFlex(t *testing.T) {
	cols := []table.Column[item]{team.Column().Header(ui.TableColumn{MinWidth: 150}), cost.Column().Header(ui.TableColumn{Width: 100})}
	g := table.New(func() []item { return records(1) }, item.key, cols, table.ColumnLayout())
	g.SetWidth(team, 0)
	g.SetPin(team, table.Left)
	tt := ui.NewTester(func() {
		ui.Table(g.Rows, table.Row[item].ID, g.UIColumns(), func(r table.Row[item], col int) { ui.Text(r.ID()) }).Columns(g.Layout())
	}, 600, 240)
	defer tt.Close()
	tt.Frame()
	tt.Press(ui.Point{X: 148, Y: 15}, 0)
	tt.MoveTo(ui.Point{X: 248, Y: 15})
	tt.Release(ui.Point{X: 248, Y: 15})
	g.SetPin(team, table.Unpinned)
	if w := g.UIColumns()[0].Width; w != 250 {
		t.Fatalf("dragged width after unpin %v, want 250", w)
	}
}

func TestLayout(t *testing.T) {
	cols := make([]table.Column[item], 0, 5)
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		cols = append(cols, table.Display[item](id).Header(ui.TableColumn{Width: 40, MinWidth: 20, MaxWidth: 80}))
	}
	g := table.New(func() []item { return nil }, item.key, cols, table.ColumnLayout())
	g.Layout().Set(ui.TableLayout{Order: []string{"d", "c", "gone", "a", "a", "b"}, Widths: map[string]float32{"c": 130, "e": 1}})
	g.SetPin(table.ID("a"), table.Left)
	g.SetPin(table.ID("c"), table.Left)
	g.SetPin(table.ID("b"), table.Right)
	g.SetPin(table.ID("e"), table.Right)
	l := g.VisibleColumns()
	if len(l.Center) != 1 || l.Center[0].ID != "d" || l.Left[0].ID != "c" || l.Left[1].Offset != 80 || l.Right[0].Offset != 20 {
		t.Fatal(l)
	}
	g.SetVisible(table.ID("c"), false)
	if g.VisibleColumns().Left[0].Offset != 0 || len(g.UIColumns()) != 4 || !g.UIColumns()[0].Frozen {
		t.Fatal(g.UIColumns())
	}
}

func TestLookupColumn(t *testing.T) {
	g := table.New(func() []item { return nil }, item.key, columns, table.ColumnLayout())
	if _, ok := g.LookupColumn("gone"); ok {
		t.Fatal("accepted unknown saved column")
	}
	c, ok := g.LookupColumn("cost")
	if !ok || c.ID() != cost.ID() {
		t.Fatal("missing cost column")
	}
	g.SetWidth(c, 140)
	if got := g.Layout().Peek().Widths["cost"]; got != 140 {
		t.Fatalf("saved cost width %v, want 140", got)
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
	col := team.Column(table.GroupKey(team, func(v string) string { return v }))
	g := table.New(func() []item { return records(2) }, item.key, []table.Column[item]{col}, table.ColumnLayout(), table.Grouping(team), table.Expanding(), table.RowSelection())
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

func TestResizeKeepsTrackedMount(t *testing.T) {
	header := ui.TableColumn{Width: 100}
	cols := []table.Column[item]{team.Column().Header(header), cost.Column().Header(header)}
	g := table.New(func() []item { return records(1) }, item.key, cols, table.ColumnLayout())
	show := ui.NewSignal(true)
	var mounts int
	var width float32
	tt := ui.NewTester(func() {
		ui.Dynamic(func() {
			if show.Get() {
				mounts++
				ui.Table(g.Rows, table.Row[item].ID, g.UIColumns(), func(r table.Row[item], col int) { ui.Text(r.ID()) }).Columns(g.Layout())
			}
		})
		ui.Effect(func() { width = g.VisibleColumns().Center[1].Width })
	}, 600, 240)
	defer tt.Close()
	tt.Frame()
	tt.Press(ui.Point{X: 198, Y: 15}, 0)
	tt.MoveTo(ui.Point{X: 228, Y: 15})
	tt.Release(ui.Point{X: 228, Y: 15})
	tt.Frame()
	if mounts != 1 || width != 130 {
		t.Fatalf("mounts %d, live width %v, want 1 and 130", mounts, width)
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
		cols := g.UIColumns()
		ui.Table(g.Rows, table.Row[item].ID, cols, func(row table.Row[item], col int) { ui.Text(row.ID()) }).SortBy(g.SortBy()).Columns(g.Layout()).SelectMany(g.Selected())
		ui.Effect(func() { width = g.VisibleColumns().Center[1].Width; state = g.PageSelection() })
	}, 600, 400)
	defer tt.Close()
	g.SetFilters(price.FilterFunc(func(v int) bool { filters++; return v > 10 }))
	g.SortBy().Set([]ui.SortOrder{{Column: "cost"}})
	tt.Frame()
	if compares == 0 || filters != len(rows) {
		t.Fatal("inactive model", compares, filters)
	}
	compares, filters = 0, 0
	g.SetWidth(price, 120)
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

func TestColumnsVersion(t *testing.T) {
	noLayout := table.New(func() []item { return nil }, item.key, columns)
	if noLayout.ColumnsVersion() != nil {
		t.Fatal("expected nil ColumnsVersion when ColumnLayout is disabled")
	}

	cols := []table.Column[item]{
		team.Column().Header(ui.TableColumn{Width: 100}),
		cost.Column().Header(ui.TableColumn{Width: 100, Frozen: true}),
		table.Display[item]("action").Header(ui.TableColumn{Width: 80}),
	}
	g := table.New(func() []item { return nil }, item.key, cols, table.ColumnLayout())
	ver := g.ColumnsVersion()
	if ver == nil {
		t.Fatal("expected non-nil ColumnsVersion with ColumnLayout")
	}
	if _, writable := any(ver).(*ui.Signal[uint64]); writable {
		t.Fatal("ColumnsVersion must be read-only ui.Reader[uint64]")
	}
	if got := ver.Peek(); got != 0 {
		t.Fatalf("initial ColumnsVersion = %d, want 0", got)
	}

	// Width changes and width-only RestoreLayout must not bump.
	g.SetWidth(team, 140)
	g.SetWidth(cost, 0)
	g.RestoreLayout(ui.TableLayout{Widths: map[string]float32{"team": 160}})
	if got := ver.Peek(); got != 0 {
		t.Fatalf("width changes bumped ColumnsVersion to %d, want 0", got)
	}

	// Visibility toggle + no-op.
	g.SetVisible(table.ID("action"), false)
	if got := ver.Peek(); got != 1 {
		t.Fatalf("after hide action, ColumnsVersion = %d, want 1", got)
	}
	g.SetVisible(table.ID("action"), false)
	if got := ver.Peek(); got != 1 {
		t.Fatalf("duplicate hide bumped ColumnsVersion to %d, want 1", got)
	}
	// Pinning a hidden column must not trigger a remount while hidden.
	g.SetPin(table.ID("action"), table.Right)
	if got := ver.Peek(); got != 1 {
		t.Fatalf("pinning hidden column bumped ColumnsVersion to %d, want 1", got)
	}
	g.SetVisible(table.ID("action"), true)
	if got := ver.Peek(); got != 2 {
		t.Fatalf("after show action, ColumnsVersion = %d, want 2", got)
	}

	// Pin/unpin + no-op.
	g.SetPin(cost, table.Left) // already Left
	if got := ver.Peek(); got != 2 {
		t.Fatalf("no-op SetPin bumped ColumnsVersion to %d, want 2", got)
	}
	g.SetPin(cost, table.Unpinned)
	if got := ver.Peek(); got != 3 {
		t.Fatalf("after unpin cost, ColumnsVersion = %d, want 3", got)
	}

	// SetOrder: reordering within unpinned partition vs no-op.
	g.SetOrder(cost, team, table.ID("action"))
	if got := ver.Peek(); got != 4 {
		t.Fatalf("after SetOrder, ColumnsVersion = %d, want 4", got)
	}
	g.SetOrder(cost, team, table.ID("action"))
	if got := ver.Peek(); got != 4 {
		t.Fatalf("no-op SetOrder bumped ColumnsVersion to %d, want 4", got)
	}

	// RestoreLayout: width-only vs structural order change.
	g.RestoreLayout(ui.TableLayout{
		Order:  []string{"cost", "team", "action"},
		Widths: map[string]float32{"team": 180},
	})
	if got := ver.Peek(); got != 4 {
		t.Fatalf("matching RestoreLayout bumped ColumnsVersion to %d, want 4", got)
	}
	g.RestoreLayout(ui.TableLayout{
		Order:  []string{"team", "cost", "action"},
		Widths: map[string]float32{"team": 180},
	})
	if got := ver.Peek(); got != 5 {
		t.Fatalf("structural RestoreLayout ColumnsVersion = %d, want 5", got)
	}

	// Pin masks preferred order until unpinned.
	g.SetPin(cost, table.Left) // ver = 6, visible = [cost, team, action]
	g.SetOrder(team, cost, table.ID("action"))
	if got := ver.Peek(); got != 6 {
		t.Fatalf("masked SetOrder bumped ColumnsVersion to %d, want 6", got)
	}
	g.SetPin(cost, table.Unpinned) // ver = 7, visible = [team, cost, action]
	if got := ver.Peek(); got != 7 {
		t.Fatalf("after unpin, ColumnsVersion = %d, want 7", got)
	}

	// Partial SetOrder and duplicate ColumnRef preserve omitted relative order.
	g.SetOrder(cost, cost) // ver = 8 -> [cost, team, action]
	if got, order := ver.Peek(), g.Layout().Peek().Order; got != 8 || !slices.Equal(order, []string{"cost", "team", "action"}) {
		t.Fatalf("partial/duplicate SetOrder: ver=%d order=%v, want 8 and [cost team action]", got, order)
	}

	// Unknown column ID panics without changing ColumnsVersion.
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected SetOrder with unknown ID to panic")
			}
		}()
		g.SetOrder(table.ID("unknown"))
	}()
	if got := ver.Peek(); got != 8 {
		t.Fatalf("panicking SetOrder changed ColumnsVersion to %d, want 8", got)
	}
}

func TestColumnsVersionNativeDragAndRemount(t *testing.T) {
	header := ui.TableColumn{Width: 100}
	cols := []table.Column[item]{
		team.Column().Header(header),
		cost.Column().Header(header),
		table.Display[item]("action").Header(header),
	}
	g := table.New(func() []item { return records(2) }, item.key, cols, table.ColumnLayout())
	var mounts int
	var width float32
	tt := ui.NewTester(func() {
		ui.DynamicOn(g.ColumnsVersion().Get, func(_ uint64) {
			mounts++
			headers := g.UIColumns()
			ui.Table(g.Rows, table.Row[item].ID, headers, func(r table.Row[item], col int) {
				ui.Text(headers[col].ID + r.ID())
			}).Columns(g.Layout())
		})
		ui.Effect(func() {
			if c := g.VisibleColumns().Center; len(c) > 1 {
				width = c[1].Width
			}
		})
	}, 600, 240)
	defer tt.Close()
	tt.Frame()
	if mounts != 1 || g.ColumnsVersion().Peek() != 0 {
		t.Fatalf("initial mounts=%d ver=%d, want 1 and 0", mounts, g.ColumnsVersion().Peek())
	}

	// Drag column boundary to resize width -> 0 version bumps, 0 remounts.
	tt.Press(ui.Point{X: 198, Y: 15}, 0)
	tt.MoveTo(ui.Point{X: 228, Y: 15})
	tt.Release(ui.Point{X: 228, Y: 15})
	tt.Frame()
	if mounts != 1 || g.ColumnsVersion().Peek() != 0 || width != 130 {
		t.Fatalf("width drag mounts=%d ver=%d width=%v, want 1, 0, 130", mounts, g.ColumnsVersion().Peek(), width)
	}

	// Programmatic SetWidth & width-only RestoreLayout -> still 0 bumps / 1 mount.
	g.SetWidth(team, 120)
	tt.Frame()
	g.RestoreLayout(ui.TableLayout{Widths: map[string]float32{"team": 110, "cost": 130}})
	tt.Frame()
	if mounts != 1 || g.ColumnsVersion().Peek() != 0 {
		t.Fatalf("width updates mounts=%d ver=%d, want 1 and 0", mounts, g.ColumnsVersion().Peek())
	}

	// Visibility toggle -> remounts once.
	g.SetVisible(table.ID("action"), false)
	tt.Frame()
	if mounts != 2 || g.ColumnsVersion().Peek() != 1 || len(g.UIColumns()) != 2 {
		t.Fatalf("after hide: mounts=%d ver=%d cols=%d", mounts, g.ColumnsVersion().Peek(), len(g.UIColumns()))
	}

	// Pin toggle -> remounts once.
	g.SetPin(cost, table.Left)
	tt.Frame()
	if mounts != 3 || g.ColumnsVersion().Peek() != 2 || !g.UIColumns()[0].Frozen || g.UIColumns()[0].ID != "cost" {
		t.Fatalf("after pin: mounts=%d ver=%d cols=%+v", mounts, g.ColumnsVersion().Peek(), g.UIColumns())
	}

	// Show + unpin -> remounts, then drag-reorder unpinned columns bumps version & remounts.
	g.SetVisible(table.ID("action"), true)
	g.SetPin(cost, table.Unpinned)
	tt.Frame()
	prevVer := g.ColumnsVersion().Peek()
	prevMounts := mounts
	tt.Press(ui.Point{X: 150, Y: 15}, 0)
	tt.MoveTo(ui.Point{X: 220, Y: 15})
	tt.MoveTo(ui.Point{X: 280, Y: 15})
	tt.Release(ui.Point{X: 280, Y: 15})
	tt.Frame()
	if g.ColumnsVersion().Peek() != prevVer+1 || mounts != prevMounts+1 {
		t.Fatalf("drag reorder: ver=%d (prev %d) mounts=%d (prev %d)", g.ColumnsVersion().Peek(), prevVer, mounts, prevMounts)
	}

	if len(tt.Untracked())+len(tt.OwnedWrites())+len(tt.StaticEffects()) != 0 {
		t.Fatal(tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
	}
}
