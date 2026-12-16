# table

`table` derives immutable row windows from typed projections on the MyGo UI goroutine. Replace the input slice to publish new data. Use unique, stable string IDs for rows and columns.

```go
team := table.Ordered("team", func(r Record) string { return r.Team })
cost := table.Ordered("cost", func(r Record) int64 { return r.Cents })
count := table.Count(team)
total := table.Sum(cost)
teamCol := team.Column(table.Searchable(team), table.GroupKey(team, strings.ToUpper), count).
    Header(ui.TableColumn{Title: "Team"})
costCol := cost.Column(table.SearchText(cost, formatCents), total)
grid := table.New(records.Get, Record.Key,
    []table.Column[Record]{teamCol, costCol},
    table.Filtering(), table.GlobalFilter(), table.Sorting(), table.Faceting(),
    table.Grouping(team), table.GroupThenSort(),
    table.Pagination(50), table.ColumnLayout(), table.RowSelection())
teams := table.Facet(grid, team)
```

Each field accepts one search projection (`Searchable` for text or `SearchText` for a formatter such as `formatCents`), one `GroupKey` and one aggregate for sorting. Each option must match the field ID. Give every grouped field an explicit `GroupKey`, including searchable text. Read any number of summaries from a group row with `total.Value(row)`, `table.Avg(cost).Value(row)` and other aggregates.

Create each facet once per owner. Read `teams.FacetedValues()` in a reactive binding. Counts include global search and other fields' filters. Normalize NaN keys before counting. `MinMax` and range filters use the field comparator.

## Native mounting and layout

`ColumnLayout()` enables the shared layout. `grid.UIColumns()` borrows a read-only header snapshot without subscribing the mount to changes. `Columns(grid.Layout())` handles native drag and resize. Read `grid.VisibleColumns()` in a reactive binding to track live widths and offsets.

Bind `SelectMany(grid.Selected())` for data rows. With grouping, mark synthetic rows as native section headers so pointer and keyboard selection skip them. Section headers span all columns and render through column zero. Both scope clear actions also remove stale synthetic keys from restored selections.

```go
ui.Table(grid.Rows, table.Row[Record].ID, grid.UIColumns(), renderCell).
    Header(table.Row[Record].IsGroup).
    SelectMany(grid.Selected()).
    Columns(grid.Layout()).
    SortBy(grid.SortBy())
```

`Width == 0` lets unpinned columns share the remaining space. `grid.SetWidth(cost, 140)` clamps to the column limits. `grid.SetWidth(cost, 0)` requests flex even with a declared width. While pinned, a flex column uses its declared width, minimum width or 60 DIPs in that order, subject to column limits and the native 16-DIP floor. Unpinning restores flex unless the user resized the column.

`grid.RestoreLayout(saved)` records the preferred order even when it matches the current pinned order. Missing columns follow in their previous relative order. You can read `grid.UIColumns()` immediately in the same event handler. Omitted widths reset to declared defaults. For resizable unpinned columns, `grid.Layout()` publishes the reset as an explicit width so mounted headers update too.

Drag to reorder within the visible left, center and right partitions. Use `grid.SetPin(team, table.Left)` to move between them, and `grid.SetOrder(...)` to change preferred column order. Native freezing supports the leading edge only. Custom renderers can use `grid.VisibleColumns().Right` and its suffix offsets. Remount the table subtree (for example via `ui.DynamicOn(grid.ColumnsVersion().Get, ...)`) when `ColumnsVersion()` increments on visibility, pin, or visible column-order changes, when changing the width of a native `Fixed` header, or when resetting a pinned width that was overridden at mount; plain width changes never increment `ColumnsVersion()`.

## Grouping and column references

`Grouping(team)` preserves the first occurrence after leaf sorting. With `GroupThenSort()`, sorting by `team.ID()` orders groups by count in the example, and sorting by `cost.ID()` orders them by total. An aggregate takes priority even on its own grouping level. A grouping column without an aggregate uses its field comparator at that level. Equal groups retain encounter order. Leaves sort within each parent.

`Tree` links original IDs to parent IDs and retains ancestors of matches. With `Expanding()`, parents start closed. Expansion precedes pagination. Bulk selection skips synthetic groups.

Pass a field, a compiled column or an explicit `table.ID("actions")` to grouping and layout setters. References match by ID across row types. For saved layouts, check IDs with `grid.LookupColumn(id)` and report unknown columns before applying changes. For grouping before `New`, resolve IDs against your app's allowlist of groupable columns. `ui.SortOrder{Column: cost.ID()}` and `ui.TableLayout` use string IDs.

For URL state, parse `values["sort"]` with `ParseSortSpecs` and an explicit allowlist such as generated `ItemSortableIDs()`, then set `grid.SortBy()` and finally the requested page. Persist `FormatSortSpecs(grid.SortBy().Get())` as repeated query parameters. Manual sorting and filtering delegate execution to the data source. Keep serializable filter inputs in application state. `ManualPagination` reads the server total and displays the supplied page. Facets and filtered selection cover loaded rows.

## Verification

All four commands passed on Go 1.27.5, darwin/arm64, Apple M5 Pro.

```sh
go test -count=1 -race -v ./table
go vet ./table
GOOS=js GOARCH=wasm go build ./table
go test -run '^$' -bench . -benchmem -count=3 ./table
```

The native `ui.Tester` tests cover resizing inside a tracked mount, header sorting and grouped selection. A resize updates the width observer with zero remounts. The Wasm check covers compilation. The following headless measurements use medians of three runs with warmed snapshots and 50-row pages. Layout and selection read the cached page after each change.

| Rows | Operation | ns/op | B/op | allocs/op |
| ---: | --- | ---: | ---: | ---: |
| 10,000 | Filter | 95,319 | 82,889 | 4 |
| 10,000 | MultiSort | 3,120,398 | 82,864 | 3 |
| 10,000 | Page | 334.8 | 896 | 1 |
| 10,000 | Layout | 506.9 | 688 | 7 |
| 10,000 | Select | 57.09 | 0 | 0 |
| 100,000 | Filter | 877,512 | 803,784 | 4 |
| 100,000 | MultiSort | 66,810,601 | 803,760 | 3 |
| 100,000 | Page | 169.0 | 896 | 1 |
| 100,000 | Layout | 332.6 | 688 | 7 |
| 100,000 | Select | 42.14 | 0 | 0 |

## Package files

- `table.go`, `field.go`, `facet.go`, `aggregate.go`, `hierarchy.go`, `layout.go`, `selection.go`, `search.go`
- `table_test.go`, `group_test.go`, `ui_test.go`, `bench_test.go`, `README.md`

## Public API

Run `go doc -all ./table` for the full documentation.

```go
type Field[T, V any] struct { /* private */ }
type Column[T any] struct { /* private */ }
type ColumnOption[T any] interface { apply(*Column[T]) }
type ColumnRef interface {
    ID() string
    columnRef()
}
type ID string
func (id ID) ID() string
func (f Field[T, V]) ID() string
func (c Column[T]) ID() string
type Filter[T any] struct { /* private */ }
func Ordered[T any, V cmp.Ordered](id string, get func(T) V) Field[T, V]
func By[T, V any](id string, get func(T) V, compare func(V, V) int) Field[T, V]
func Display[T any](id string) Column[T]
func GroupKey[T, V any](f Field[T, V], encode func(V) string) ColumnOption[T]
func Searchable[T any, V ~string](f Field[T, V]) ColumnOption[T]
func SearchText[T, V any](f Field[T, V], text func(V) string) ColumnOption[T]
func (c Column[T]) Header(header ui.TableColumn) Column[T]
func (f Field[T, V]) Column(opts ...ColumnOption[T]) Column[T]
func (f Field[T, V]) Value(row Row[T]) (V, bool)
func (f Field[T, V]) Equals(value V) Filter[T]
func (f Field[T, V]) FilterFunc(match func(V) bool) Filter[T]
func (f Field[T, V]) In(values ...V) Filter[T]
func (f Field[T, V]) Range(low, high V) Filter[T]
func Contains[T any, V ~string](f Field[T, V], text string) Filter[T]

type Facets[V comparable] struct { /* private */ }
func Facet[T any, V comparable](g *Table[T], f Field[T, V]) *Facets[V]
func (f *Facets[V]) FacetedValues() map[V]int
func (f *Facets[V]) MinMax() (low, high V, ok bool)

type Number interface {
    ~int | ~int8 | ~int16 | ~int32 | ~int64 |
        ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr | ~float32 | ~float64
}
type Aggregate[T, R any] struct { /* private */ }
func Avg[T any, V Number](f Field[T, V]) Aggregate[T, float64]
func Count[T, V any](f Field[T, V]) Aggregate[T, int]
func Max[T, V any](f Field[T, V]) Aggregate[T, V]
func Min[T, V any](f Field[T, V]) Aggregate[T, V]
func Sum[T any, V Number](f Field[T, V]) Aggregate[T, V]
func (a Aggregate[T, R]) Value(row Row[T]) (R, bool)

type Feature func(*config)
func ColumnLayout() Feature
func Expanding() Feature
func Faceting() Feature
func Filtering() Feature
func GlobalFilter() Feature
func GroupThenSort() Feature
func Grouping(first ColumnRef, rest ...ColumnRef) Feature
func ManualFiltering() Feature
func ManualPagination(size int, total func() int) Feature
func ManualSorting() Feature
func Pagination(size int) Feature
func RowSelection() Feature
func Sorting() Feature
func Tree(parent func(id string) string) Feature

type Row[T any] struct { /* private */ }
func (r Row[T]) CanExpand() bool
func (r Row[T]) Depth() int
func (r Row[T]) GroupKey() string
func (r Row[T]) IsGroup() bool
func (r Row[T]) ID() string
func (r Row[T]) Original() (T, bool)

type Table[T any] struct { /* private */ }
func New[T any](data func() []T, key func(T) string, columns []Column[T], features ...Feature) *Table[T]
func (g *Table[T]) LookupColumn(id string) (Column[T], bool)
func (g *Table[T]) Rows() []Row[T]
func (g *Table[T]) Grouped() bool
func (g *Table[T]) Expanded() *ui.Set[string]
func (g *Table[T]) GlobalFilter() string
func (g *Table[T]) SetFilters(filters ...Filter[T])
func (g *Table[T]) SetGlobalFilter(text string)
func (g *Table[T]) SortBy() *ui.Signal[[]ui.SortOrder]
func (g *Table[T]) Total() int
func (g *Table[T]) PageCount() int
func (g *Table[T]) PageIndex() int
func (g *Table[T]) PageSize() int
func (g *Table[T]) SetPageIndex(index int)
func (g *Table[T]) SetPageSize(size int)

type Selection uint8 // None, Some, All
func (g *Table[T]) FilteredSelection() Selection
func (g *Table[T]) PageSelection() Selection
func (g *Table[T]) SelectFiltered(selected bool)
func (g *Table[T]) SelectPage(selected bool)
func (g *Table[T]) Selected() *ui.Set[string]

type Pin uint8 // Unpinned, Left, Right
type PositionedColumn struct {
    ui.TableColumn
    Offset float32
}
type Layout struct { Left, Center, Right []PositionedColumn }
func (g *Table[T]) ColumnsVersion() ui.Reader[uint64]
func (g *Table[T]) Layout() *ui.Signal[ui.TableLayout]
func (g *Table[T]) RestoreLayout(saved ui.TableLayout)
func (g *Table[T]) SetOrder(columns ...ColumnRef)
func (g *Table[T]) SetPin(column ColumnRef, pin Pin)
func (g *Table[T]) SetVisible(column ColumnRef, visible bool)
func (g *Table[T]) SetWidth(column ColumnRef, width float32)
func (g *Table[T]) UIColumns() []ui.TableColumn
func (g *Table[T]) VisibleColumns() *Layout

func FormatSortSpecs(orders []ui.SortOrder) []string
func ParseSortSpecs(specs, allowed []string) ([]ui.SortOrder, error)
```
