package table_test

import (
	"strconv"
	"testing"

	"github.com/Cyenoch/mygostack/table"
	"github.com/egoist/mygo/ui"
)

func BenchmarkTable(b *testing.B) {
	for _, n := range []int{10_000, 100_000} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			data := records(n)
			newTable := func() *table.Table[item] {
				g := table.New(func() []item { return data }, item.key, columns, table.Filtering(), table.Sorting(), table.Pagination(50), table.ColumnLayout(), table.RowSelection())
				g.Rows()
				return g
			}
			b.Run("Filter", func(b *testing.B) {
				g := newTable()
				filters := []table.Filter[item]{cost.Range(20, 80), cost.Range(10, 90)}
				i := 0
				for b.Loop() {
					g.SetFilters(filters[i])
					g.Rows()
					i ^= 1
				}
			})
			b.Run("GlobalFilter", func(b *testing.B) {
				idCol := table.Ordered("id", item.key)
				searchCols := []table.Column[item]{
					idCol.Column(table.Searchable(idCol)),
					team.Column(table.Searchable(team)),
					cost.Column(),
				}
				g := table.New(func() []item { return data }, item.key, searchCols, table.GlobalFilter(), table.Pagination(50))
				queries := []string{"a 10", "b 20"}
				g.SetGlobalFilter(queries[1])
				g.Rows()
				i := 0
				for b.Loop() {
					g.SetGlobalFilter(queries[i])
					g.Rows()
					i ^= 1
				}
			})
			orders := [][]ui.SortOrder{
				{{Column: "team"}, {Column: "cost", Descending: true}},
				{{Column: "team", Descending: true}, {Column: "cost"}},
			}
			b.Run("MultiSort", func(b *testing.B) {
				g := newTable()
				i := 0
				for b.Loop() {
					g.SortBy().Set(orders[i])
					g.Rows()
					i ^= 1
				}
			})
			prepared := func() *table.Table[item] {
				g := newTable()
				g.SetFilters(cost.Range(10, 90))
				g.SortBy().Set(orders[0])
				g.Rows()
				return g
			}
			b.Run("Page", func(b *testing.B) {
				g := prepared()
				i := 1
				for b.Loop() {
					g.SetPageIndex(i)
					g.Rows()
					i ^= 1
				}
			})
			b.Run("Layout", func(b *testing.B) {
				g := prepared()
				i := 0
				for b.Loop() {
					g.SetWidth(cost, float32(100+i))
					g.UIColumns()
					g.Rows()
					i ^= 1
				}
			})
			b.Run("Select", func(b *testing.B) {
				g := prepared()
				key := g.Rows()[0].ID()
				for b.Loop() {
					g.Selected().Toggle(key)
					g.Selected().Has(key)
					g.Rows()
				}
			})
		})
	}
}
