package table

import "github.com/egoist/mygo/ui"

// Facets exposes read-only typed counts and extrema for one field.
type Facets[V comparable] struct {
	values *ui.Memo[map[V]int]
	bounds *ui.Memo[limits[V]]
}

type limits[V any] struct {
	low, high V
	ok        bool
}

// Facet creates a reusable, lazy facet in the current owner. It keeps every
// other column predicate and global search. Manual data covers loaded rows only.
func Facet[T any, V comparable](g *Table[T], f Field[T, V]) *Facets[V] {
	if !g.config.facets || g.columns[f.id].compare == nil {
		panic("table: facet unavailable for " + f.id)
	}
	rows := ui.NewMemo(func() *model[T] { return g.filter(f.id) })
	values := ui.NewMemoFunc(func() map[V]int {
		m := rows.Get()
		counts := make(map[V]int)
		for _, i := range m.indices {
			v := f.get(m.data[i])
			if v != v {
				panic("table: normalize NaN facet keys for " + f.id)
			}
			counts[v]++
		}
		return counts
	}, nil)
	bounds := ui.NewMemoFunc(func() limits[V] {
		m := rows.Get()
		var l limits[V]
		for _, i := range m.indices {
			v := f.get(m.data[i])
			if !l.ok || f.compare(v, l.low) < 0 {
				l.low = v
			}
			if !l.ok || f.compare(v, l.high) > 0 {
				l.high = v
			}
			l.ok = true
		}
		return l
	}, nil)
	return &Facets[V]{values, bounds}
}

// FacetedValues uses Go key equality. Normalize non-reflexive keys before use.
func (f *Facets[V]) FacetedValues() map[V]int { return f.values.Get() }

// MinMax uses the field's ordering and reports false for empty results.
func (f *Facets[V]) MinMax() (low, high V, ok bool) {
	l := f.bounds.Get()
	return l.low, l.high, l.ok
}
