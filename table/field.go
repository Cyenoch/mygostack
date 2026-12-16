package table

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

// ColumnRef identifies a column by ID across row types.
type ColumnRef interface {
	ID() string
	columnRef()
}

// ID references a known column by its string ID.
type ID string

func (id ID) ID() string { return string(id) }
func (ID) columnRef()    {}

func columnID(column ColumnRef) string {
	if column == nil {
		panic("table: nil column reference")
	}
	return column.ID()
}

// Field keeps the projected value type available to predicates and cells.
type Field[T, V any] struct {
	id      string
	get     func(T) V
	compare func(V, V) int
}

func (f Field[T, V]) ID() string { return f.id }
func (Field[T, V]) columnRef()   {}

// Ordered projects a column with cmp.Compare ordering, including its NaN rules.
func Ordered[T any, V cmp.Ordered](id string, get func(T) V) Field[T, V] {
	return By(id, get, cmp.Compare[V])
}

// By uses compare for sorting, equality and range bounds. It must define a
// strict weak ordering and handle any nullable values the getter returns.
func By[T, V any](id string, get func(T) V, compare func(V, V) int) Field[T, V] {
	if get == nil || compare == nil {
		panic("table: missing accessor or comparator for " + id)
	}
	return Field[T, V]{id, get, compare}
}

// Column holds row operations compiled from a field and its native header.
type Column[T any] struct {
	header       ui.TableColumn
	compare      func(T, T) int
	search       func(T, string) bool
	group        func(T) string
	groupCompare func(*model[T]) func(int, int) int
}

func (c Column[T]) ID() string { return c.header.ID }
func (Column[T]) columnRef()   {}

// ColumnOption adds search, grouping or aggregate ordering to a field's column.
type ColumnOption[T any] interface {
	apply(*Column[T])
}

type columnOption[T any] func(*Column[T])

func (opt columnOption[T]) apply(c *Column[T]) { opt(c) }

// Searchable includes a text field in global search.
func Searchable[T any, V ~string](f Field[T, V]) ColumnOption[T] {
	return SearchText(f, func(v V) string { return string(v) })
}

// SearchText includes the formatted field value in global search.
func SearchText[T, V any](f Field[T, V], text func(V) string) ColumnOption[T] {
	if text == nil {
		panic("table: missing search text for " + f.id)
	}
	return columnOption[T](func(c *Column[T]) {
		c.checkOption(f.id, "search", c.search != nil)
		c.search = func(v T, q string) bool { return strings.Contains(strings.ToLower(text(f.get(v))), q) }
	})
}

func (c Column[T]) checkOption(id, slot string, duplicate bool) {
	if id != c.ID() {
		panic("table: " + slot + " for " + id + " applied to column " + c.ID())
	}
	if duplicate {
		panic("table: duplicate " + slot + " for " + id)
	}
}

// Contains performs a literal substring match on a text field.
func Contains[T any, V ~string](f Field[T, V], text string) Filter[T] {
	return f.FilterFunc(func(v V) bool { return strings.Contains(string(v), text) })
}

// Display makes an action or checkbox column.
func Display[T any](id string) Column[T] {
	return Column[T]{header: ui.TableColumn{ID: id, Title: id}}
}

// Column compiles the typed comparison once for heterogeneous column lists.
func (f Field[T, V]) Column(opts ...ColumnOption[T]) Column[T] {
	c := Display[T](f.id)
	c.header.Sortable = true
	c.compare = func(a, b T) int { return f.compare(f.get(a), f.get(b)) }
	for _, opt := range opts {
		if opt == nil {
			panic("table: nil column option for " + f.id)
		}
		opt.apply(&c)
	}
	return c
}

// Value returns the projected cell value for an original row.
func (f Field[T, V]) Value(row Row[T]) (V, bool) {
	if v, ok := row.Original(); ok {
		return f.get(v), true
	}
	var zero V
	return zero, false
}

// Filter is a column predicate bound to its getter.
type Filter[T any] struct {
	id    string
	match func(T) bool
}

// FilterFunc matches rows by their projected value.
func (f Field[T, V]) FilterFunc(match func(V) bool) Filter[T] {
	if match == nil {
		panic("table: missing filter for " + f.id)
	}
	return Filter[T]{f.id, func(v T) bool { return match(f.get(v)) }}
}

// Equals matches values equivalent under the field's ordering.
func (f Field[T, V]) Equals(value V) Filter[T] {
	return f.FilterFunc(func(v V) bool { return f.compare(v, value) == 0 })
}

// Range matches both endpoints and the values between them.
func (f Field[T, V]) Range(low, high V) Filter[T] {
	return f.FilterFunc(func(v V) bool { return f.compare(v, low) >= 0 && f.compare(v, high) <= 0 })
}

// In matches any of the given values under the field's ordering.
func (f Field[T, V]) In(values ...V) Filter[T] {
	keys := slices.Clone(values)
	slices.SortFunc(keys, f.compare)
	return f.FilterFunc(func(v V) bool { _, ok := slices.BinarySearchFunc(keys, v, f.compare); return ok })
}
