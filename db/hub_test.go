package db_test

import (
	"strings"
	"testing"

	"github.com/Cyenoch/mygostack/db"
)

func TestHubKeyBindingOrder(t *testing.T) {
	var first, second db.Hub
	ints := db.NewTable[int]("todos")
	longs := db.NewTable[int64]("todos")
	first.Subscribe(ints.All(), func() {})()
	var changes db.Changes
	changes.Touch(longs.Row(1))
	requirePanic(t, func() { first.Publish(&changes) }, "todos", "[int]", "[int64]")
	second.Publish(&changes)
	requirePanic(t, func() { second.Subscribe(ints.All(), func() {}) }, "todos", "[int]", "[int64]")

	// Both locks remain usable and the original bindings survive the panics.
	type alias = int64
	first.Subscribe(ints.Row(1), func() {})()
	var calls int
	defer second.Subscribe(db.NewTable[alias]("todos").All(), func() {
		calls++
		second.Subscribe(longs.Row(1), func() {})()
	})()
	second.Publish(&changes)
	if calls != 1 {
		t.Fatal(calls)
	}
	type todoID int64
	requirePanic(t, func() { second.Subscribe(db.NewTable[todoID]("todos").Row(1), func() {}) }, "todos", "todoID")
}

func TestHubRejectsMixedBatchAtomically(t *testing.T) {
	var h db.Hub
	var sent int
	defer h.Subscribe(db.NewTable[int]("existing").All(), func() { sent++ })()
	var batch db.Changes
	batch.TouchAll()
	h.Publish(&batch)
	batch.Touch(db.NewTable[int]("new").Row(1), db.NewTable[int]("mixed").All(), db.NewTable[int64]("mixed").All())
	if err := h.BindKeys(&batch); err == nil || !strings.Contains(err.Error(), "mixed") {
		t.Fatalf("mixed batch: %v", err)
	}
	requirePanic(t, func() { h.Publish(&batch) }, "mixed", "[int]", "[int64]")
	if sent != 1 {
		t.Fatal(sent)
	}
	var valid db.Changes
	valid.Touch(db.NewTable[string]("new").Row("one"), db.NewTable[string]("mixed").All())
	if err := h.BindKeys(&valid); err != nil {
		t.Fatal(err)
	}
	requirePanic(t, func() { h.Subscribe(db.NewTable[int]("new").All(), func() {}) }, "new", "[string]", "[int]")
}

func TestHubConcurrentFirstBinding(t *testing.T) {
	var h db.Hub
	var a, b db.Changes
	a.Touch(db.NewTable[int]("todos").Row(1))
	b.Touch(db.NewTable[int64]("todos").All())
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, changes := range []*db.Changes{&a, &b} {
		go func() {
			<-start
			results <- h.BindKeys(changes)
		}()
	}
	close(start)
	if first, second := <-results, <-results; (first == nil) == (second == nil) {
		t.Fatalf("expected exactly one successful binding, got %v and %v", first, second)
	}
}

func TestHubCollectionAndZeroDependency(t *testing.T) {
	c := db.NewCollection(func(i int) int { return i })
	h := c.Hub()
	requirePanic(t, func() { h.Subscribe(db.Table[int64]{}.All(), func() {}) }, `""`, "[int]", "[int64]")
	requirePanic(t, func() { h.Subscribe(db.Dependency{}, func() {}) }, "Dependency")
	var invalid db.Changes
	invalid.Touch(db.Dependency{})
	requirePanic(t, func() { h.Publish(&invalid) }, "Dependency")
	var calls int
	defer h.Subscribe(c.Table().All(), func() { calls++ })()
	if err := c.Tx(func(b *db.Batch[int, int]) error {
		b.Upsert(7)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if v, ok := c.Get(7); !ok || v != 7 || calls != 1 {
		t.Fatal(v, ok, calls)
	}
	c.Upsert(1)
	var changes db.Changes
	changes.Touch(db.Table[int64]{}.Row(1))
	requirePanic(t, func() { h.Publish(&changes) }, `""`, "[int]", "[int64]")
	c.Delete(1)
	if calls != 3 {
		t.Fatal(calls)
	}
}
