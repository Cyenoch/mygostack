package query

import "sync/atomic"

var nextTagKind atomic.Uint64

// Tag is a comparable, type-safe cache invalidation token created by TagKind.Of.
// Do not pass NaN float values as keys, as NaN != NaN breaks map lookup semantics.
type Tag struct {
	kind uint64
	key  any
}

// TagKind represents a strongly-typed family of cache tags (e.g. OrgTag = NewTag[int64]("org")).
type TagKind[T comparable] struct {
	id   uint64
	name string
}

// NewTag creates a new typed TagKind namespace.
func NewTag[T comparable](name string) TagKind[T] {
	return TagKind[T]{
		id:   nextTagKind.Add(1),
		name: name,
	}
}

// Of constructs a Tag for key k within this TagKind.
func (tk TagKind[T]) Of(k T) Tag {
	return Tag{kind: tk.id, key: k}
}

// Name returns the debug name of this TagKind.
func (tk TagKind[T]) Name() string {
	return tk.name
}
