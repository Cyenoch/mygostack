package main

import "testing"

func TestTable(t *testing.T) {
	dir := module(t)
	write(t, dir, "rows.go", `package demo
import clock "time"
type Price int64
var table, time int
//mygostack:table
type Item struct {
    Name string
    Cents Price `+"`table:\"cost,sort\"`"+`
    Updated clock.Time
    Ready bool
    Stock int `+"`table:\"stock,nosort\"`"+`
    Raw []byte `+"`table:\"-\"`"+`
}`)
	write(t, dir, "rows_test.go", `package demo
import (
    "testing"
    "slices"
    clock "time"
    grid "github.com/Cyenoch/mygostack/table"
)
func TestColumns(t *testing.T) {
    ids := ItemSortableIDs()
    if !slices.Equal(ids, []string{"name","cost","updated","ready"}) { t.Fatal(ids) }
    if _, err := grid.ParseSortSpecs([]string{"stock"}, ids); err == nil { t.Fatal("stock sorted") }
    items := []Item{{Name:"A",Ready:true,Cents:2,Updated:clock.Unix(1,0)}, {Name:"B",Cents:3,Updated:clock.Unix(2,0)}}
    g := grid.New(func() []Item {return items}, func(i Item) string {return i.Name}, ItemColumns(),grid.Sorting(),grid.ColumnLayout())
    g.SetWidth(ItemFields.Cents, 140)
    if w := g.Layout().Peek().Widths["cost"]; w != 140 { t.Fatal(w) }
    if c:=g.UIColumns(); len(c)!=5 || c[4].Sortable { t.Fatal(c) }
    for _, spec := range []string{"-cost","-updated","ready"} {
        order, err := grid.ParseSortSpecs([]string{spec},ids)
        if err!=nil {t.Fatal(err)}
        g.SortBy().Set(order)
        if v,ok:=ItemFields.Cents.Value(g.Rows()[0]); !ok || v!=Price(3) {t.Fatal(spec,v)}
    }
}`)
	testGenerated(t, dir, "rows_mygostack_gen.go")
}

func TestInvalidTable(t *testing.T) {
	for _, tc := range []struct{ fields, want string }{
		{"ID int; Id string", "duplicate"},
		{"A []int", "ordering"},
		{"A int `table:\"-a\"`", "column"},
		{"A int `table:\"a,sort,nosort\"`", "option"},
	} {
		invalid(t, "//mygostack:table\ntype Item struct {"+tc.fields+"}", "3:", tc.want)
	}
	invalid(t, "var ItemFields int\n//mygostack:table\ntype Item struct{ ID int }", "2:", "ItemFields")
}
