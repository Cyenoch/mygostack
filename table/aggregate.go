package table

import "cmp"

// Number includes named integer and floating-point types.
type Number interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr | ~float32 | ~float64
}

// Aggregate summarizes a group's original leaves. Pass one to Field.Column
// to order groups by that result, or call Value independently.
type Aggregate[T, R any] struct {
	id      string
	reduce  func([]T, []int) R
	compare func(R, R) int
}

// Value summarizes a synthetic group and reports false for data rows.
func (a Aggregate[T, R]) Value(row Row[T]) (R, bool) {
	if row.index >= 0 {
		var zero R
		return zero, false
	}
	return a.reduce(row.source.data, row.source.forest.groups[^row.index].leaves), true
}

// Each sort computes one result per group and compares the typed results directly.
func (a Aggregate[T, R]) apply(c *Column[T]) {
	c.checkOption(a.id, "aggregate", c.groupCompare != nil)
	c.groupCompare = func(m *model[T]) func(int, int) int {
		values := make([]R, len(m.forest.groups))
		for i, bucket := range m.forest.groups {
			values[i] = a.reduce(m.data, bucket.leaves)
		}
		return func(i, j int) int { return a.compare(values[i], values[j]) }
	}
}

// Count counts all original rows in the group.
func Count[T, V any](f Field[T, V]) Aggregate[T, int] {
	return Aggregate[T, int]{f.id, func(_ []T, indices []int) int { return len(indices) }, cmp.Compare[int]}
}

// Sum accumulates in the field's type and panics on integer overflow.
func Sum[T any, V Number](f Field[T, V]) Aggregate[T, V] {
	return Aggregate[T, V]{f.id, func(data []T, indices []int) V {
		var sum V
		for _, i := range indices {
			v := f.get(data[i])
			next := sum + v
			if (v > 0 && next < sum) || (v < 0 && next > sum) {
				panic("table: sum overflow for " + f.id)
			}
			sum = next
		}
		return sum
	}, cmp.Compare[V]}
}

// Avg averages original values in float64, weighting each leaf equally.
func Avg[T any, V Number](f Field[T, V]) Aggregate[T, float64] {
	return Aggregate[T, float64]{f.id, func(data []T, indices []int) float64 {
		var sum float64
		for _, i := range indices {
			sum += float64(f.get(data[i]))
		}
		return sum / float64(len(indices))
	}, cmp.Compare[float64]}
}

// Min returns the least value under the field's ordering.
func Min[T, V any](f Field[T, V]) Aggregate[T, V] { return extreme(f, false) }

// Max returns the greatest value under the field's ordering.
func Max[T, V any](f Field[T, V]) Aggregate[T, V] { return extreme(f, true) }

func extreme[T, V any](f Field[T, V], maximum bool) Aggregate[T, V] {
	return Aggregate[T, V]{f.id, func(data []T, indices []int) V {
		result := f.get(data[indices[0]])
		for _, i := range indices[1:] {
			v := f.get(data[i])
			d := f.compare(v, result)
			if maximum && d > 0 || !maximum && d < 0 {
				result = v
			}
		}
		return result
	}, f.compare}
}
