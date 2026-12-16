package table_test

import (
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Cyenoch/mygostack/table"
	"github.com/egoist/mygo/ui"
)

type item struct {
	id, team string
	cost     int
}

func (r item) key() string { return r.id }

func TestFacets(t *testing.T) {
	rows := []item{{"Anna", "A", 1}, {"Ben", "B", 2}, {"Amy", "B", 3}, {"Anna2", "A", 4}}
	name := table.Ordered("name", item.key)
	g := table.New(func() []item { return rows }, item.key, append(columns, name.Column(table.Searchable(name))), table.Filtering(), table.GlobalFilter(), table.Faceting(), table.Pagination(1))
	g.SetGlobalFilter(" A ")
	g.SetFilters(table.Contains(team, "A"), cost.Range(1, 3))
	facet := table.Facet(g, team)
	if values := facet.FacetedValues(); !maps.Equal(values, map[string]int{"A": 1, "B": 1}) {
		t.Fatal(values)
	}
	lo, hi, ok := table.Facet(g, cost).MinMax()
	if !ok || lo != 1 || hi != 4 {
		t.Fatal(lo, hi, ok)
	}
	if g.Total() != 1 || g.Rows()[0].ID() != "Anna" {
		t.Fatal(g.Rows())
	}
	g.SetFilters(team.Equals("B"))
	if !maps.Equal(facet.FacetedValues(), map[string]int{"A": 2, "B": 1}) {
		t.Fatal("stale facet")
	}
}

func TestManualAndSearch(t *testing.T) {
	rows := []item{{"a", "B", 1}, {"b", "A", 2}}
	g := table.New(func() []item { return rows }, item.key, columns, table.ManualFiltering(), table.ManualSorting(), table.ManualPagination(2, func() int { return math.MaxInt }))
	specs := []string{"-cost", "team"}
	orders, err := table.ParseSortSpecs(specs, []string{"cost", "team"})
	if got := table.FormatSortSpecs(append(orders, ui.SortOrder{Column: "cost"})); !slices.Equal(got, specs) {
		t.Fatal("duplicate priority", got)
	}
	if err != nil || !orders[0].Descending || !slices.Equal(table.FormatSortSpecs(orders), specs) {
		t.Fatal(orders, err)
	}
	for _, bad := range [][]string{{"--team"}, {"team", "-team"}, {"private"}, {""}} {
		if _, err := table.ParseSortSpecs(bad, []string{"team"}); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	g.SortBy().Set(orders)
	g.SetFilters(team.Equals("C"))
	g.SetGlobalFilter("unmatched")
	g.SetPageIndex(math.MaxInt)
	if g.PageIndex() != math.MaxInt/2 || len(g.Rows()) != 2 || g.Rows()[0].ID() != "a" {
		t.Fatal("manual page processed twice")
	}
	g.SetGlobalFilter("new")
	if g.PageIndex() != 0 {
		t.Fatal("manual query page not reset")
	}
}

var team = table.Ordered("team", func(r item) string { return r.team })
var cost = table.Ordered("cost", func(r item) int { return r.cost })
var columns = []table.Column[item]{team.Column(), cost.Column()}

func TestInvalidColumnOptions(t *testing.T) {
	for name, build := range map[string]func(){
		"wrong search field":   func() { team.Column(table.SearchText(cost, strconv.Itoa)) },
		"wrong grouping field": func() { team.Column(table.GroupKey(cost, strconv.Itoa)) },
		"wrong aggregate":      func() { team.Column(table.Sum(cost)) },
		"nil search":           func() { team.Column(table.SearchText(team, nil)) },
		"nil grouping":         func() { team.Column(table.GroupKey(team, nil)) },
		"duplicate search":     func() { team.Column(table.Searchable(team), table.SearchText(team, strings.ToUpper)) },
		"duplicate grouping":   func() { team.Column(table.GroupKey(team, strings.ToLower), table.GroupKey(team, strings.ToUpper)) },
		"duplicate aggregate":  func() { team.Column(table.Count(team), table.Min(team)) },
		"missing group key": func() {
			cols := []table.Column[item]{team.Column(table.Searchable(team))}
			table.New(func() []item { return nil }, item.key, cols, table.Grouping(team))
		},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if msg, _ := recover().(string); !strings.Contains(msg, "team") {
					t.Fatalf("expected panic identifying team column, got %q", msg)
				}
			}()
			build()
		})
	}
}

func records(n int) []item {
	rows := make([]item, n)
	for i := range rows {
		rows[i] = item{strconv.Itoa(i), string(rune('A' + i%10)), i % 101}
	}
	return rows
}

func TestPipeline(t *testing.T) {
	data := ui.NewSignalFunc(records(10_000), nil)
	g := table.New(data.Get, item.key, columns, table.Filtering(), table.Sorting(), table.Pagination(2))
	g.SetFilters(cost.Range(50, 100), team.In("A", "B"))
	g.SortBy().Set([]ui.SortOrder{{Column: "team"}, {Column: "cost", Descending: true}})
	first := g.Rows()
	if len(first) != 2 || first[0].ID() != "100" || first[1].ID() != "1110" {
		t.Fatal("unstable two-column sort", first)
	}
	g.SetPageIndex(math.MaxInt)
	if g.PageIndex() != g.PageCount()-1 || len(g.Rows()) == 0 {
		t.Fatal("last page", g.PageIndex())
	}
	g.SortBy().Set([]ui.SortOrder{{Column: "cost"}})
	if g.PageIndex() != 0 || g.Rows()[0].ID() != "50" {
		t.Fatal("native sort did not reset page")
	}
	g.SetPageIndex(3)
	g.SetFilters(team.Equals("A"))
	if g.PageIndex() != 0 {
		t.Fatal("filter did not reset page")
	}
	g.SetPageIndex(3)
	g.SetPageSize(10)
	if g.PageIndex() != 0 {
		t.Fatal("size did not reset page")
	}
	g.SetPageIndex(4)
	data.Set([]item{{"100", "A", 22}})
	r, ok := g.Rows()[0].Original()
	if g.PageIndex() != 0 || !ok || r.cost != 22 {
		t.Fatal("stale snapshot", r)
	}
	if old, _ := first[0].Original(); old.cost != 100 {
		t.Fatal("old page mutated")
	}
}

func TestGlobalFilterCrossFieldMultiTerm(t *testing.T) {
	type record struct {
		id, team, region string
		notes            string
	}
	teamF := table.Ordered("team", func(r record) string { return r.team })
	regionF := table.Ordered("region", func(r record) string { return r.region })
	notesF := table.Ordered("notes", func(r record) string { return r.notes })
	cols := []table.Column[record]{
		teamF.Column(table.Searchable(teamF)),
		regionF.Column(table.Searchable(regionF)),
		notesF.Column(), // NOT searchable
	}
	rows := []record{
		{id: "1", team: "Acme Corp", region: "us-east-1", notes: "hidden"},
		{id: "2", team: "Acme Corp", region: "eu-west-1", notes: "east"},
		{id: "3", team: "Beta LLC", region: "us-east-1", notes: "acme"},
		{id: "4", team: "Café Nord", region: "ap-Tokyo", notes: ""},
	}
	g := table.New(func() []record { return rows }, func(r record) string { return r.id }, cols,
		table.Filtering(), table.GlobalFilter(), table.Faceting())

	ids := func() []string {
		got := make([]string, len(g.Rows()))
		for i, r := range g.Rows() {
			got[i] = r.ID()
		}
		return got
	}

	// Empty and whitespace-only queries match all rows.
	for _, q := range []string{"", "   \t\n "} {
		g.SetGlobalFilter(q)
		if got := ids(); !slices.Equal(got, []string{"1", "2", "3", "4"}) {
			t.Fatalf("query %q = %v, want all", q, got)
		}
	}

	// Single-term query matches across searchable columns only (ignores notes).
	g.SetGlobalFilter("acme")
	if got := ids(); !slices.Equal(got, []string{"1", "2"}) {
		t.Fatalf("single term 'acme' = %v, want [1 2]", got)
	}

	// Multi-term cross-field: AND across terms, OR across searchable columns.
	for _, q := range []string{"acme east", "east acme", "  ACME\tEAST  ", "acme us 1"} {
		g.SetGlobalFilter(q)
		if got := ids(); !slices.Equal(got, []string{"1"}) {
			t.Fatalf("query %q = %v, want [1]", q, got)
		}
	}

	// Missing second term rejects row 1 even though notes contains "east" on row 2.
	g.SetGlobalFilter("beta west")
	if got := ids(); len(got) != 0 {
		t.Fatalf("query 'beta west' = %v, want empty", got)
	}

	// Non-ASCII case-insensitive cross-field match.
	g.SetGlobalFilter("CAFÉ tokyo")
	if got := ids(); !slices.Equal(got, []string{"4"}) {
		t.Fatalf("unicode query = %v, want [4]", got)
	}

	// >8 terms exercises heap fallback beyond stack buffer.
	g.SetGlobalFilter("a c m e c o r p us east")
	if got := ids(); !slices.Equal(got, []string{"1"}) {
		t.Fatalf(">8 terms query = %v, want [1]", got)
	}

	// Combined with column filter & faceting.
	g.SetGlobalFilter("acme")
	g.SetFilters(regionF.Equals("us-east-1"))
	if got := ids(); !slices.Equal(got, []string{"1"}) {
		t.Fatalf("combined filter = %v, want [1]", got)
	}
	if fv := table.Facet(g, regionF).FacetedValues(); !maps.Equal(fv, map[string]int{"us-east-1": 1, "eu-west-1": 1}) {
		t.Fatalf("facet with global filter = %v", fv)
	}
}
