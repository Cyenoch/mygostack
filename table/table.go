// Package table provides typed, reactive row models for headless MyGo tables.
// Use tables on the UI goroutine. Treat inputs and published snapshots as
// immutable and replace the data slice to publish a new generation.
package table

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

// Feature enables an optional state slice or row stage at construction.
type Feature func(*config)

type config struct {
	filtering, sorting mode
	global, facets     bool
	total              func() int
	size               int
	groups             []string
	groupFirst, expand bool
	parent             func(string) string
	layout, selection  bool
}

type mode uint8

const (
	disabled mode = iota
	local
	manual
)

// Filtering enables typed column filters.
func Filtering() Feature { return func(c *config) { c.filtering = local } }

// GlobalFilter enables case-insensitive substring matching across Searchable and SearchText columns.
func GlobalFilter() Feature { return func(c *config) { c.global = true } }

// Faceting enables on-demand counts and bounds over locally loaded rows.
func Faceting() Feature { return func(c *config) { c.facets = true } }

// ManualFiltering keeps query state while accepting already filtered data.
func ManualFiltering() Feature { return func(c *config) { c.filtering = manual } }

// Sorting enables stable multi-column sorting.
func Sorting() Feature { return func(c *config) { c.sorting = local } }

// ManualSorting exposes the native sort signal for server-side sorting.
func ManualSorting() Feature { return func(c *config) { c.sorting = manual } }

// ManualPagination accepts a server page and a reactive total row count.
func ManualPagination(size int, total func() int) Feature {
	return func(c *config) {
		if total == nil {
			panic("table: missing manual total")
		}
		Pagination(size)(c)
		c.total = total
	}
}

// Pagination enables zero-based page windows.
func Pagination(size int) Feature {
	return func(c *config) {
		if size <= 0 {
			panic("table: page size must be positive")
		}
		c.size = size
	}
}

type snapshot[T any] struct {
	data    []T
	keys    []string
	parents []int
}

type model[T any] struct {
	*snapshot[T]
	indices []int
	forest  *forest
}

// Row references the snapshot from which it was produced.
type Row[T any] struct {
	source *model[T]
	index  int
}

// ID is the stable selection and rendering key.
func (r Row[T]) ID() string { return r.source.id(r.index) }

// Original returns the underlying data for a leaf.
func (r Row[T]) Original() (T, bool) {
	if r.index < 0 {
		var zero T
		return zero, false
	}
	return r.source.data[r.index], true
}

// Table owns independent memoized row stages.
type Table[T any] struct {
	config                  config
	columns                 map[string]Column[T]
	core, filtered, visible *ui.Memo[*model[T]]
	filters                 *ui.Signal[[]Filter[T]]
	global                  *ui.Signal[string]
	search                  []func(T, string) bool
	sort                    *ui.Signal[[]ui.SortOrder]
	size                    *ui.Signal[int]
	page                    *ui.Memo[int]
	rows                    *ui.Memo[[]Row[T]]
	expanded                *ui.Set[string]
	selected                *ui.Set[string]
	layout                  *ui.Signal[ui.TableLayout]
	order                   *columnOrder
	pins                    *ui.Signal[map[string]Pin]
	pinnedFlex              map[string]bool
	hidden                  *ui.Set[string]
	positions               *ui.Memo[*Layout]
}

// New constructs a lazy table. Keys and column IDs must be unique and nonempty.
func New[T any](data func() []T, key func(T) string, columns []Column[T], features ...Feature) *Table[T] {
	if data == nil || key == nil {
		panic("table: data source and row key callbacks are required")
	}
	g := &Table[T]{columns: make(map[string]Column[T], len(columns))}
	for _, install := range features {
		if install == nil {
			panic("table: nil feature")
		}
		install(&g.config)
	}
	for _, c := range columns {
		id := c.header.ID
		if _, exists := g.columns[id]; id == "" || exists {
			panic("table: invalid or duplicate column ID: " + id)
		}
		g.columns[id] = c
		if c.search != nil {
			g.search = append(g.search, c.search)
		}
	}
	if g.config.global && g.config.filtering != manual && len(g.search) == 0 {
		panic("table: global filtering requires a searchable column")
	}
	g.core = ui.NewMemo(func() *model[T] {
		values := data()
		s := &snapshot[T]{data: values, keys: make([]string, len(values))}
		seen := make(map[string]int, len(values))
		indices := make([]int, len(values))
		for i, v := range values {
			id := key(v)
			if _, ok := seen[id]; id == "" || ok {
				panic("table: invalid or duplicate row ID: " + id)
			}
			if len(g.config.groups) > 0 && strings.HasPrefix(id, groupPrefix) {
				panic("table: reserved group prefix in row ID: " + id)
			}
			seen[id] = i
			s.keys[i], indices[i] = id, i
		}
		if g.config.parent != nil {
			s.parents = treeParents(s.keys, seen, g.config.parent)
		}
		return &model[T]{snapshot: s, indices: indices}
	})
	g.filtered = g.core
	if g.config.global || g.config.filtering == manual {
		g.global = ui.NewSignal("")
	}
	if g.config.filtering != disabled {
		g.filters = ui.NewSignalFunc[[]Filter[T]](nil, nil)
	}
	if g.config.filtering != manual && (g.config.filtering == local || g.config.global) {
		g.filtered = ui.NewMemo(func() *model[T] { return g.filter("") })
	}
	g.visible = g.filtered
	if g.config.sorting != disabled {
		g.sort = ui.NewSignalFunc[[]ui.SortOrder](nil, slices.Equal[[]ui.SortOrder])
	}
	if g.config.sorting == local && !g.config.groupFirst && g.config.parent == nil {
		g.visible = ui.NewMemo(g.sorted)
	}
	g.installHierarchy()
	if g.config.size > 0 {
		g.size = ui.NewSignal(g.config.size)
		// An editable memo resets even when a native header writes directly.
		g.page = ui.NewMemo(func() int {
			g.size.Get()
			if g.sort != nil {
				g.sort.Get()
			}
			if g.filters != nil {
				g.filters.Get()
			}
			if g.global != nil {
				g.global.Get()
			}
			return 0
		})
	}
	g.rows = ui.NewMemoFunc(g.window, nil)
	if g.config.layout {
		g.installLayout(columns)
	}
	if g.config.selection {
		g.selected = ui.NewSet[string]()
	}
	return g
}

// LookupColumn resolves a saved or dynamic ID against the declared columns.
func (g *Table[T]) LookupColumn(id string) (Column[T], bool) {
	c, ok := g.columns[id]
	return c, ok
}

// SetFilters replaces the active predicates. All must match.
func (g *Table[T]) SetFilters(filters ...Filter[T]) {
	if g.filters == nil {
		panic("table: filtering disabled")
	}
	for _, f := range filters {
		if g.columns[f.id].compare == nil || f.match == nil {
			panic("table: invalid filter column: " + f.id)
		}
	}
	g.filters.Set(slices.Clone(filters))
}

// GlobalFilter reads the current search text for a controlled input or query key.
func (g *Table[T]) GlobalFilter() string {
	if g.global == nil {
		return ""
	}
	return g.global.Get()
}

// SetGlobalFilter changes the search text.
func (g *Table[T]) SetGlobalFilter(text string) {
	if g.global == nil {
		panic("table: global filtering disabled")
	}
	g.global.Set(text)
}

func (g *Table[T]) filter(except string) *model[T] {
	m := g.core.Get()
	if g.config.filtering == manual {
		return m
	}
	var filters []Filter[T]
	if g.filters != nil {
		filters = g.filters.Get()
	}
	query := strings.ToLower(strings.TrimSpace(g.GlobalFilter()))
	if len(filters) == 0 && query == "" {
		return m
	}
	indices := make([]int, 0, len(m.indices))
rows:
	for i, v := range m.data {
		for _, f := range filters {
			if f.id != except && !f.match(v) {
				continue rows
			}
		}
		if query != "" && !slices.ContainsFunc(g.search, func(match func(T, string) bool) bool { return match(v, query) }) {
			continue
		}
		indices = append(indices, i)
	}
	return &model[T]{snapshot: m.snapshot, indices: indices}
}

// SortBy is the signal shared with ui.Table.SortBy.
func (g *Table[T]) SortBy() *ui.Signal[[]ui.SortOrder] { return g.sort }

func (g *Table[T]) sorted() *model[T] {
	m := g.filtered.Get()
	orders := g.sort.Get()
	if len(orders) == 0 {
		return m
	}
	indices := slices.Clone(m.indices)
	slices.SortFunc(indices, g.compareRows(m, orders))
	return &model[T]{snapshot: m.snapshot, indices: indices}
}

func (g *Table[T]) compareRows(m *model[T], orders []ui.SortOrder) func(int, int) int {
	comparisons := make([]func(T, T) int, len(orders))
	for i, o := range orders {
		fn := g.columns[o.Column].compare
		if fn == nil {
			panic("table: invalid sort column: " + o.Column)
		}
		comparisons[i] = fn
	}
	return func(i, j int) int {
		for n, compare := range comparisons {
			a, b := i, j
			if orders[n].Descending {
				a, b = b, a
			}
			if d := compare(m.data[a], m.data[b]); d != 0 {
				return d
			}
		}
		return cmp.Compare(i, j)
	}
}

// Rows returns the current read-only page.
func (g *Table[T]) Rows() []Row[T] { return g.rows.Get() }

func (g *Table[T]) window() []Row[T] {
	m := g.visible.Get()
	indices := m.indices
	if g.page != nil && g.config.total == nil {
		size := g.size.Get()
		start := g.PageIndex() * size
		indices = indices[start:][:min(size, len(indices)-start)]
	}
	rows := make([]Row[T], len(indices))
	for i, index := range indices {
		rows[i] = Row[T]{m, index}
	}
	return rows
}

// PageSize returns the configured page length, or zero for an unpaged table.
func (g *Table[T]) PageSize() int {
	if g.size == nil {
		return 0
	}
	return g.size.Get()
}

// SetPageSize resets the page when the size changes.
func (g *Table[T]) SetPageSize(size int) {
	if g.size == nil || size <= 0 {
		panic("table: invalid page size or pagination disabled")
	}
	g.size.Set(size)
}

// Total returns the number of rows before pagination.
func (g *Table[T]) Total() int {
	if g.config.total != nil {
		return max(0, g.config.total())
	}
	return len(g.visible.Get().indices)
}

// PageCount returns zero for an empty table.
func (g *Table[T]) PageCount() int {
	n := g.Total()
	if n == 0 {
		return 0
	}
	if g.size == nil {
		return 1
	}
	return 1 + (n-1)/g.size.Get()
}

// PageIndex returns the effective page, clamped to the current result size.
func (g *Table[T]) PageIndex() int {
	if g.page == nil {
		return 0
	}
	return max(0, min(g.page.Get(), g.PageCount()-1))
}

// SetPageIndex requests a zero-based page.
func (g *Table[T]) SetPageIndex(index int) {
	if g.page == nil {
		panic("table: pagination disabled")
	}
	g.page.Set(max(0, index))
}
