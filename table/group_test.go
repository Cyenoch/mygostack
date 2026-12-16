package table_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/Cyenoch/mygostack/table"
	"github.com/egoist/mygo/ui"
)

func TestGrouped(t *testing.T) {
	var g *table.Table[item]
	if g.Grouped() {
		t.Fatal("nil table reported grouping")
	}
	data := func() []item { return nil }
	cols := []table.Column[item]{team.Column(table.GroupKey(team, strings.ToUpper))}
	if table.New(data, item.key, cols).Grouped() {
		t.Fatal("a groupable column alone should not enable grouping")
	}
	if !table.New(data, item.key, cols, table.Grouping(team)).Grouped() {
		t.Fatal("grouping should be active even without rows")
	}
}

func TestFormattedSearchAndNumericGroupOrder(t *testing.T) {
	data := []item{{"1", "", 20}, {"2", "", 2}, {"3", "", 3}}
	col := cost.Column(table.GroupKey(cost, strconv.Itoa), table.SearchText(cost, func(v int) string {
		return "USD " + strconv.Itoa(v)
	}))
	g := table.New(func() []item { return data }, item.key, []table.Column[item]{col},
		table.GlobalFilter(), table.Grouping(cost), table.Expanding(), table.Sorting(), table.GroupThenSort())
	g.SetGlobalFilter("usd 2")
	g.SortBy().Set([]ui.SortOrder{{Column: cost.ID()}})
	if rows := g.Rows(); len(rows) != 2 || rows[0].GroupKey() != "2" || rows[1].GroupKey() != "20" {
		t.Fatal("expected numeric group order after formatted search", rows)
	}
}

func TestSearchableGroupOrderedByCount(t *testing.T) {
	data := []item{{"1", "Ax", 0}, {"2", "Cx", 0}, {"3", "AX", 0}, {"4", "Bx", 0}, {"5", "D", 0}}
	col := team.Column(table.Searchable(team), table.GroupKey(team, strings.ToUpper), table.Count(team))
	g := table.New(func() []item { return data }, item.key, []table.Column[item]{col},
		table.GlobalFilter(), table.Grouping(col), table.Sorting(), table.GroupThenSort())
	g.SetGlobalFilter("x")
	g.SortBy().Set([]ui.SortOrder{{Column: team.ID()}})
	rows := g.Rows()
	if len(rows) != 7 || rows[0].GroupKey() != "CX" || rows[2].GroupKey() != "BX" || rows[4].GroupKey() != "AX" {
		t.Fatal("expected singleton groups in encounter order before AX", rows)
	}
	if rows[5].ID() != "3" || rows[6].ID() != "1" {
		t.Fatal("expected leaves ordered by team", rows)
	}
}

func TestGroupOrderAndExpansion(t *testing.T) {
	data := []item{{"1", "A", 100}, {"2", "B", 3}, {"3", "B", 2}, {"4", "A", 1}}
	sum := table.Sum(cost)
	cols := []table.Column[item]{team.Column(table.GroupKey(team, strings.ToUpper)), cost.Column(sum)}
	features := []table.Feature{table.Grouping(team), table.Sorting(), table.Expanding(), table.Pagination(3)}
	for _, aggregateFirst := range []bool{false, true} {
		if aggregateFirst {
			features = append(features, table.GroupThenSort())
		}
		g := table.New(func() []item { return data }, item.key, cols, features...)
		g.SortBy().Set([]ui.SortOrder{{Column: "cost"}})
		groups := g.Rows()
		if len(groups) != 2 || (groups[0].GroupKey() == "B") != aggregateFirst {
			t.Fatal("group order", groups)
		}
		a := groups[0]
		if aggregateFirst {
			a = groups[1]
		}
		if _, ok := a.Original(); ok {
			t.Fatal("synthetic group reported an original")
		}
		s, ok := sum.Value(a)
		avg, _ := table.Avg(cost).Value(a)
		lo, _ := table.Min(cost).Value(a)
		hi, _ := table.Max(cost).Value(a)
		n, _ := table.Count(cost).Value(a)
		if !ok || s != 101 || avg != 50.5 || lo != 1 || hi != 100 || n != 2 {
			t.Fatal(s, avg, lo, hi, n)
		}
		g.Expanded().Add(a.ID())
		page := g.Rows()
		if len(page) != 3 || g.Total() != 4 || g.PageCount() != 2 {
			t.Fatal("pagination before expansion")
		}
		i := 1
		if aggregateFirst {
			i = 2
		}
		if page[i].ID() != "4" || page[i].Depth() != 1 {
			t.Fatal("child order", page)
		}
	}
}

func TestTree(t *testing.T) {
	data := []item{{"leaf", "mid", 3}, {"mid", "root", 2}, {"root", "", 1}, {"other", "", 4}}
	g := table.New(func() []item { return data }, item.key, columns, table.Expanding(), table.Tree(func(id string) string {
		return map[string]string{"leaf": "mid", "mid": "root"}[id]
	}), table.Filtering())
	g.SetFilters(cost.Equals(3))
	if len(g.Rows()) != 1 || g.Rows()[0].ID() != "root" || !g.Rows()[0].CanExpand() {
		t.Fatal(g.Rows())
	}
	g.Expanded().Add("root")
	g.Expanded().Add("mid")
	if rows := g.Rows(); len(rows) != 3 || rows[2].ID() != "leaf" || rows[2].Depth() != 2 {
		t.Fatal(rows)
	}
}

func TestTreeSortsSiblingsByParentValue(t *testing.T) {
	data := []item{{"child", "", 1}, {"parent", "", 9}, {"other", "", 5}}
	g := table.New(func() []item { return data }, item.key, columns, table.Sorting(), table.Tree(func(id string) string {
		if id == "child" {
			return "parent"
		}
		return ""
	}))
	g.SortBy().Set([]ui.SortOrder{{Column: "cost"}})
	rows := g.Rows()
	if rows[0].ID() != "other" || rows[1].ID() != "parent" || rows[2].ID() != "child" {
		t.Fatal("child value reordered parents", rows)
	}
}

func TestSearchWithinGroups(t *testing.T) {
	data := []item{{"1", "North:East", 1}, {"2", "South", 2}, {"3", "North", 3}}
	col := team.Column(table.Searchable(team), table.GroupKey(team, func(v string) string { return v }))
	g := table.New(func() []item { return data }, item.key, []table.Column[item]{col}, table.GlobalFilter(), table.Grouping(team), table.Expanding())
	g.SetGlobalFilter("north")
	if rows := g.Rows(); len(rows) != 2 || rows[0].GroupKey() != "North:East" || rows[1].GroupKey() != "North" {
		t.Fatal(rows)
	}
}
