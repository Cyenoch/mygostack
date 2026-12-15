package db_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/Cyenoch/mygostack/db"
)

type item struct {
	ID   int
	Name string
}

func TestAtomicCollection(t *testing.T) {
	c := db.NewCollection(func(v item) int { return v.ID })
	c.Upsert(item{1, "a"}, item{2, "b"})
	old := c.Rows()
	row, list, other := 0, 0, 0
	defer c.Hub().Subscribe(c.Table().Row(1), func() { row++ })()
	defer c.Hub().Subscribe(c.Table().Row(2), func() { other++ })()
	defer c.Hub().Subscribe(c.Table().All(), func() { list++ })()
	abort := errors.New("abort")
	if err := c.Tx(func(tx *db.Batch[int, item]) error {
		tx.Delete(2)
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if err := c.Tx(func(tx *db.Batch[int, item]) error {
		tx.Upsert(item{1, "c"}, item{3, "d"})
		if v, _ := tx.Get(1); v.Name != "c" {
			t.Fatal(v)
		}
		tx.Delete(1)
		tx.Upsert(item{1, "e"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if row != 1 || list != 1 || other != 0 {
		t.Fatal(row, list, other)
	}
	if !slices.Equal(old, []item{{1, "a"}, {2, "b"}}) || !slices.Equal(c.Rows(), []item{{2, "b"}, {3, "d"}, {1, "e"}}) {
		t.Fatal(old, c.Rows())
	}
}

func TestTransactionRejectsConcurrentWrite(t *testing.T) {
	c := db.NewCollection(func(v item) int { return v.ID })
	err := c.Tx(func(tx *db.Batch[int, item]) error {
		tx.Upsert(item{1, "stale"})
		c.Upsert(item{1, "committed"})
		return nil
	})
	if v, _ := c.Get(1); v.Name != "committed" || !errors.Is(err, db.ErrConflict) {
		t.Fatal(v, err)
	}
}

func TestKeyPanicLeavesBatchUnpublished(t *testing.T) {
	c := db.NewCollection(func(v int) int {
		if v < 0 {
			panic("negative key")
		}
		return v
	})
	c.Upsert(1)
	var notifications int
	defer c.Hub().Subscribe(c.Table().All(), func() { notifications++ })()
	func() {
		defer func() {
			if p := recover(); p != "negative key" {
				t.Fatalf("unexpected panic: %v", p)
			}
		}()
		c.Upsert(2, -1)
	}()
	c.Upsert(3)
	if rows := c.Rows(); !slices.Equal(rows, []int{1, 3}) || notifications != 1 {
		t.Fatal(rows, notifications)
	}
}

func TestInvalidationScope(t *testing.T) {
	var hub db.Hub
	a, b := db.NewTable[int]("a"), db.NewTable[int]("b")
	var aReads, bReads int
	defer hub.Subscribe(a.Row(1), func() { aReads++ })()
	defer hub.Subscribe(b.Row(1), func() { bReads++ })()
	var changes db.Changes
	changes.Touch(a.All(), a.Row(1))
	hub.Publish(&changes)
	if aReads != 1 || bReads != 0 {
		t.Fatal(aReads, bReads)
	}
	changes.TouchAll()
	hub.Publish(&changes)
	if aReads != 2 || bReads != 1 {
		t.Fatal(aReads, bReads)
	}
}

func BenchmarkCollection(b *testing.B) {
	c := db.NewCollection(func(v item) int { return v.ID })
	values := make([]item, 10_000)
	for i := range values {
		values[i] = item{i, "todo"}
	}
	c.Upsert(values...)
	b.Run("Get10k", func(b *testing.B) {
		for b.Loop() {
			c.Get(5000)
		}
	})
	b.Run("Rows10k", func(b *testing.B) {
		for b.Loop() {
			c.Rows()
		}
	})
	b.Run("Upsert10k", func(b *testing.B) {
		for b.Loop() {
			c.Upsert(item{5000, "edit"})
		}
	})
}

func BenchmarkPublishRow(b *testing.B) {
	var hub db.Hub
	table := db.NewTable[int]("todo")
	for i := range 10_000 {
		hub.Subscribe(table.Row(i), func() {})
	}
	var changes db.Changes
	changes.Touch(table.Row(5000))
	for b.Loop() {
		hub.Publish(&changes)
	}
}
