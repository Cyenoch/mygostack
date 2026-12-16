package table

import (
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
)

// GroupKey defines a stable, unique representation of each grouping value.
func GroupKey[T, V any](f Field[T, V], encode func(V) string) ColumnOption[T] {
	if encode == nil {
		panic("table: missing grouping key for " + f.id)
	}
	return columnOption[T](func(c *Column[T]) {
		c.checkOption(f.id, "grouping key", c.group != nil)
		c.group = func(v T) string { return encode(f.get(v)) }
	})
}

// Grouping groups leaves in encounter order, from outermost column to innermost.
// Row IDs starting with "\x00group:" are reserved for group paths.
func Grouping(first ColumnRef, rest ...ColumnRef) Feature {
	ids := make([]string, 1+len(rest))
	ids[0] = columnID(first)
	for i, column := range rest {
		ids[i+1] = columnID(column)
	}
	return func(c *config) { c.groups = ids }
}

// Grouped reports whether [Grouping] is configured, even on an empty table.
func (g *Table[T]) Grouped() bool { return g != nil && len(g.config.groups) > 0 }

// GroupThenSort orders sibling groups by aggregate, falling back to the
// grouping field when it has no aggregate. Leaves sort within their parents.
// Equal groups keep encounter order.
func GroupThenSort() Feature { return func(c *config) { c.groupFirst = true } }

// Tree connects a flat snapshot by parent ID. Roots have an empty parent ID.
// A matching descendant keeps its ancestors visible through filtering.
func Tree(parent func(id string) string) Feature {
	if parent == nil {
		panic("table: missing parent lookup")
	}
	return func(c *config) { c.parent = parent }
}

// Expanding enables keyed expansion. Without it all levels are visible.
func Expanding() Feature { return func(c *config) { c.expand = true } }

// Expanded is the set of open parent and group IDs.
func (g *Table[T]) Expanded() *ui.Set[string] { return g.expanded }

const groupPrefix = "\x00group:"

// Nonnegative indices address original rows. The complement of a negative
// index addresses a synthetic group in the same hierarchy.
type forest struct {
	roots    []int
	children map[int][]int
	groups   []group
	depth    []int
}

type group struct {
	id, key string
	depth   int
	leaves  []int
}

func (m *model[T]) id(i int) string {
	if i < 0 {
		return m.forest.groups[^i].id
	}
	return m.keys[i]
}

// IsGroup identifies synthetic rows for ui.Table.Header and custom renderers.
func (r Row[T]) IsGroup() bool { return r.index < 0 }

// GroupKey returns the encoded key for a synthetic group, or empty for a leaf.
func (r Row[T]) GroupKey() string {
	if r.index < 0 {
		return r.source.forest.groups[^r.index].key
	}
	return ""
}

// Depth is zero at the root level.
func (r Row[T]) Depth() int {
	f := r.source.forest
	if f == nil {
		return 0
	}
	if r.index < 0 {
		return f.groups[^r.index].depth
	}
	return f.depth[r.index]
}

// CanExpand reports whether this row has children in the filtered model.
func (r Row[T]) CanExpand() bool {
	return r.source.forest != nil && len(r.source.forest.children[r.index]) > 0
}

func (g *Table[T]) installHierarchy() {
	c := g.config
	if c.groupFirst && (len(c.groups) == 0 || c.sorting != local) {
		panic("table: GroupThenSort requires grouping and local sorting")
	}
	if len(c.groups) > 0 && c.parent != nil {
		panic("table: choose grouping or a parent tree")
	}
	if len(c.groups) == 0 && c.parent == nil {
		if c.expand {
			panic("table: expansion requires grouping or a parent tree")
		}
		return
	}
	for _, id := range c.groups {
		if g.columns[id].group == nil {
			panic("table: missing GroupKey for " + id)
		}
	}
	if c.expand {
		g.expanded = ui.NewSet[string]()
	}
	input := g.visible
	hierarchy := ui.NewMemo(func() *model[T] {
		m := input.Get()
		f := &forest{children: make(map[int][]int), depth: make([]int, len(m.data))}
		if c.parent != nil {
			f.buildTree(m.indices, m.parents)
		} else {
			f.roots = g.partition(f, m, m.indices, 0, groupPrefix)
		}
		return &model[T]{snapshot: m.snapshot, forest: f}
	})
	ordered := hierarchy
	if c.groupFirst || c.parent != nil && c.sorting == local {
		ordered = ui.NewMemo(func() *model[T] { return g.sortSiblings(hierarchy.Get()) })
	}
	g.visible = ui.NewMemo(func() *model[T] {
		m := ordered.Get()
		if g.expanded != nil {
			g.expanded.Len()
		}
		stack := slices.Clone(m.forest.roots)
		slices.Reverse(stack)
		var indices []int
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			indices = append(indices, i)
			children := m.forest.children[i]
			if len(children) > 0 && (g.expanded == nil || g.expanded.PeekHas(m.id(i))) {
				for _, child := range slices.Backward(children) {
					stack = append(stack, child)
				}
			}
		}
		return &model[T]{snapshot: m.snapshot, indices: indices, forest: m.forest}
	})
}

func segment(text string) string { return strconv.Itoa(len(text)) + ":" + text }

func (g *Table[T]) partition(f *forest, m *model[T], indices []int, depth int, path string) []int {
	if depth == len(g.config.groups) {
		for _, i := range indices {
			f.depth[i] = depth
		}
		return indices
	}
	id := g.config.groups[depth]
	key := g.columns[id].group
	byKey := make(map[string]int)
	var siblings []int
	for _, i := range indices {
		value := key(m.data[i])
		index, ok := byKey[value]
		if !ok {
			index = len(f.groups)
			byKey[value] = index
			f.groups = append(f.groups, group{id: path + segment(id) + segment(value), key: value, depth: depth})
			siblings = append(siblings, ^index)
		}
		bucket := &f.groups[index]
		bucket.leaves = append(bucket.leaves, i)
	}
	for _, i := range siblings {
		bucket := f.groups[^i]
		f.children[i] = g.partition(f, m, bucket.leaves, depth+1, bucket.id)
	}
	return siblings
}

func (g *Table[T]) sortSiblings(m *model[T]) *model[T] {
	orders := g.sort.Get()
	if len(orders) == 0 {
		return m
	}
	leafCompare := g.compareRows(m, orders)
	comparisons := make([]func(int, int) int, len(orders))
	for i, o := range orders {
		c := g.columns[o.Column]
		if c.groupCompare != nil {
			comparisons[i] = c.groupCompare(m)
		}
	}
	groupCompare := func(a, b int) int {
		for i, o := range orders {
			x, y := ^a, ^b
			if o.Descending {
				x, y = y, x
			}
			left, right := m.forest.groups[x], m.forest.groups[y]
			var d int
			if comparisons[i] != nil {
				d = comparisons[i](x, y)
			} else if g.config.groups[left.depth] == o.Column {
				d = g.columns[o.Column].compare(m.data[left.leaves[0]], m.data[right.leaves[0]])
			}
			if d != 0 {
				return d
			}
		}
		return 0
	}
	sorted := func(indices []int) []int {
		out := slices.Clone(indices)
		if len(out) > 0 && out[0] < 0 {
			slices.SortStableFunc(out, groupCompare)
		} else {
			slices.SortFunc(out, leafCompare)
		}
		return out
	}
	f := *m.forest
	f.roots = sorted(f.roots)
	f.children = make(map[int][]int, len(m.forest.children))
	for i, children := range m.forest.children {
		f.children[i] = sorted(children)
	}
	return &model[T]{snapshot: m.snapshot, forest: &f}
}

func treeParents(keys []string, byID map[string]int, parent func(string) string) []int {
	parents := make([]int, len(keys))
	for i, key := range keys {
		parents[i] = -1
		if id := parent(key); id != "" {
			p, ok := byID[id]
			if !ok {
				panic("table: missing parent for " + key)
			}
			parents[i] = p
		}
	}
	const (
		visiting = 1
		done     = 2
	)
	state := make([]byte, len(keys))
	for i := range keys {
		for j := i; j >= 0 && state[j] != done; j = parents[j] {
			if state[j] == visiting {
				panic("table: parent cycle at " + keys[j])
			}
			state[j] = visiting
		}
		for j := i; j >= 0 && state[j] == visiting; j = parents[j] {
			state[j] = done
		}
	}
	return parents
}

func (f *forest) buildTree(indices, parents []int) {
	seen := make([]bool, len(parents))
	for _, i := range indices {
		for j := i; j >= 0 && !seen[j]; j = parents[j] {
			seen[j] = true
		}
	}
	for i, p := range parents {
		if !seen[i] {
			continue
		}
		if p < 0 {
			f.roots = append(f.roots, i)
		} else {
			f.children[p] = append(f.children[p], i)
		}
	}
	stack := slices.Clone(f.roots)
	for len(stack) > 0 {
		i := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, child := range f.children[i] {
			f.depth[child] = f.depth[i] + 1
			stack = append(stack, child)
		}
	}
}
