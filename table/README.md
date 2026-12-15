# table

`table` derives immutable row windows from typed projections on the MyGo UI goroutine. Replace the input slice to publish new data. Use unique, stable string IDs for rows and columns.

```go
team := table.Ordered("team", func(r Record) string { return r.Team })
cost := table.Ordered("cost", func(r Record) int64 { return r.Cents })
grid := table.New(records.Get, Record.Key,
    []table.Column[Record]{table.Searchable(team), table.Sum(cost).Column()},
    table.Filtering(), table.GlobalFilter(), table.Sorting(), table.Faceting(),
    table.Pagination(50), table.ColumnLayout(), table.RowSelection())
teams := table.Facet(grid, team)
```

Create each facet once per owner. Read `teams.FacetedValues()` in a reactive binding. Counts include global search and other fields' filters. Normalize NaN keys before counting. `MinMax` and range filters use the field comparator.

Pass `grid.Rows` and `table.Row[Record].ID` to `ui.Table`. Bind `SortBy(grid.SortBy())` and `Columns(grid.Layout())`. The shared order follows the visible left, center and right partitions. Dragging changes order within a partition. Use `SetPin` to change sides. Native headers copy `grid.UIColumns()` at mount. Rebuild that subtree for visibility and pin changes. Use explicit widths for pinned headers. Native freezing supports leading columns only. Custom renderers can use `grid.VisibleColumns().Right` and its suffix offsets for right pinning.

Bind `SelectMany(grid.Selected())` for data rows. With grouping, mark synthetic rows as native section headers so pointer and keyboard selection skip them. Section headers span all columns and render through column zero. Both scope clear actions also remove stale synthetic keys from restored selections.

```go
ui.Table(grid.Rows, table.Row[Record].ID, ui.Untrack(grid.UIColumns), renderCell).
    Header(table.Row[Record].IsGroup).
    SelectMany(grid.Selected()).
    Columns(grid.Layout()).
    SortBy(grid.SortBy())
```

`Grouping("team")` preserves the first occurrence after leaf sorting. Add `GroupThenSort()` to order sibling groups by aggregate and sort leaves within each parent. `Tree` instead links original IDs to parent IDs and retains ancestors of matches. With `Expanding()`, parents start closed. Expansion precedes pagination. Bulk selection skips synthetic groups.

For URL state, parse `values["sort"]` with `ParseSortSpecs` and an explicit allowlist, then set `grid.SortBy()` and finally the requested page. Persist `FormatSortSpecs(grid.SortBy().Get())` as repeated query parameters. Manual sorting and filtering delegate execution to the data source. Keep serializable filter inputs in application state. `ManualPagination` reads the server total and displays the supplied page. Facets and filtered selection cover loaded rows.

## Verification

All four commands passed on Go 1.27.5, darwin/arm64, Apple M5 Pro.

```sh
go test -count=1 -race -v ./table
go vet ./table
GOOS=js GOARCH=wasm go build ./table
go test -bench=. -benchmem ./table
```

Twelve tests passed, including native drag, resize, header sorting and grouped selection. The native `ui.Tester` binding test observed zero extra filter or comparator calls after resizing and selecting a page, with zero `Untracked`, `OwnedWrites` and `StaticEffects` reports. The Wasm check covers compilation. The following headless measurements use warmed snapshots and 50-row pages. Layout and selection read the cached page after each change.

| Rows | Operation | ns/op | B/op | allocs/op |
| ---: | --- | ---: | ---: | ---: |
| 10,000 | Filter | 63,063 | 82,890 | 4 |
| 10,000 | MultiSort | 1,859,354 | 82,864 | 3 |
| 10,000 | Page | 182.9 | 896 | 1 |
| 10,000 | Layout | 273.8 | 656 | 6 |
| 10,000 | Select | 35.79 | 0 | 0 |
| 100,000 | Filter | 580,500 | 803,786 | 4 |
| 100,000 | MultiSort | 23,770,129 | 803,760 | 3 |
| 100,000 | Page | 124.2 | 896 | 1 |
| 100,000 | Layout | 234.4 | 656 | 6 |
| 100,000 | Select | 36.06 | 0 | 0 |

## Package files

- `table.go`, `field.go`, `facet.go`, `aggregate.go`, `hierarchy.go`, `layout.go`, `selection.go`, `search.go`
- `table_test.go`, `group_test.go`, `ui_test.go`, `bench_test.go`, `README.md`

## Public API

Run `go doc -all ./table` for the full documentation.

```go
type Field[T, V any] struct { /* private */ }
type Column[T any] struct { /* private */ }
type Filter[T any] struct { /* private */ }
func Ordered[T any, V cmp.Ordered](id string, get func(T) V) Field[T, V]
func By[T, V any](id string, get func(T) V, compare func(V, V) int) Field[T, V]
func Display[T any](id string) Column[T]
func GroupKey[T, V any](f Field[T, V], encode func(V) string) Column[T]
func Searchable[T any, V ~string](f Field[T, V]) Column[T]
func (c Column[T]) Header(header ui.TableColumn) Column[T]
func (f Field[T, V]) Column() Column[T]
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
func (a Aggregate[T, R]) Column() Column[T]
func (a Aggregate[T, R]) Value(row Row[T]) (R, bool)

type Feature func(*config)
func ColumnLayout() Feature
func Expanding() Feature
func Faceting() Feature
func Filtering() Feature
func GlobalFilter() Feature
func GroupThenSort() Feature
func Grouping(first string, rest ...string) Feature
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
func (g *Table[T]) Rows() []Row[T]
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
func (g *Table[T]) Layout() *ui.Signal[ui.TableLayout]
func (g *Table[T]) SetPin(id string, pin Pin)
func (g *Table[T]) SetVisible(id string, visible bool)
func (g *Table[T]) SetWidth(id string, width float32)
func (g *Table[T]) UIColumns() []ui.TableColumn
func (g *Table[T]) VisibleColumns() *Layout

func FormatSortSpecs(orders []ui.SortOrder) []string
func ParseSortSpecs(specs, allowed []string) ([]ui.SortOrder, error)
```
