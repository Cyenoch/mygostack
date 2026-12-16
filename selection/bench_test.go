package selection_test

import (
	"testing"

	"github.com/Cyenoch/mygostack/selection"
	"github.com/egoist/mygo/ui"
)

func BenchmarkIsSelected(b *testing.B) {
	sel := selection.New[int]()
	keys := make([]int, 1000)
	for i := range keys {
		keys[i] = i
	}
	sel.Sync(keys)
	sel.Select(42)

	b.ReportAllocs()
	b.ResetTimer()
	var sink bool
	for range b.N {
		sink = sel.IsSelected(42)
	}
	_ = sink
}

func BenchmarkIsFocused(b *testing.B) {
	sel := selection.New[int]()
	keys := make([]int, 1000)
	for i := range keys {
		keys[i] = i
	}
	sel.Sync(keys)
	sel.Focus(42)

	b.ReportAllocs()
	b.ResetTimer()
	var sink bool
	for range b.N {
		sink = sel.IsFocused(42)
	}
	_ = sink
}

func BenchmarkReplace(b *testing.B) {
	sel := selection.New[int]()
	sel.Sync([]int{1, 2, 3, 4})
	sel.Replace(1, 2)
	i := 0
	b.ReportAllocs()
	for b.Loop() {
		i ^= 1
		sel.Replace(i+1, i+2)
	}
}

func BenchmarkReplaceAfterNativeEdit(b *testing.B) {
	sel := selection.New[int]()
	sel.Sync([]int{1, 2, 3})
	sel.Replace(1, 2)
	b.ReportAllocs()
	for b.Loop() {
		sel.Set().Add(3)
		sel.Replace(1, 2)
	}
}

func BenchmarkReset(b *testing.B) {
	sel := selection.New[int](selection.Options{DisallowEmpty: true})
	items := [][]int{{1, 2}, {3, 4}}
	sel.Reset(items[0])
	i := 0
	b.ReportAllocs()
	for b.Loop() {
		i ^= 1
		sel.Reset(items[i])
	}
}

func BenchmarkClick(b *testing.B) {
	sel := selection.New[int]()
	keys := make([]int, 1000)
	for i := range keys {
		keys[i] = i
	}
	sel.Sync(keys)
	sel.Click(0, 0)

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		sel.Click(i&1, 0)
	}
}

func BenchmarkMoveFocus(b *testing.B) {
	sel := selection.New[int](selection.Options{Wrap: true})
	keys := make([]int, 1000)
	for i := range keys {
		keys[i] = i
	}
	sel.Sync(keys)
	sel.Focus(0)

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		sel.MoveFocus(1, false)
	}
}

func BenchmarkSync10kSteady(b *testing.B) {
	sel := selection.New[int]()
	keys := make([]int, 10000)
	for i := range keys {
		keys[i] = i
	}
	sel.Sync(keys)

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		sel.Sync(keys)
	}
}

func BenchmarkSync10kUpdated(b *testing.B) {
	sel := selection.New[int]()
	keysA := make([]int, 10000)
	keysB := make([]int, 10000)
	for i := range 10000 {
		keysA[i] = i
		keysB[i] = 10000 - 1 - i
	}
	sel.Sync(keysA)
	sel.Sync(keysB)

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		if i&1 == 0 {
			sel.Sync(keysA)
		} else {
			sel.Sync(keysB)
		}
	}
}

func BenchmarkSyncItems10k(b *testing.B) {
	type item struct {
		id  int
		off bool
	}
	sel := selection.New[int]()
	itemsA := make([]item, 10000)
	itemsB := make([]item, 10000)
	for i := range 10000 {
		itemsA[i] = item{id: i, off: i%10 == 0}
		itemsB[i] = item{id: 10000 - 1 - i, off: i%10 == 0}
	}
	keyOf := func(it item) int { return it.id }
	disOf := func(it item) bool { return it.off }
	selection.SyncItems(sel, itemsA, keyOf, disOf)
	selection.SyncItems(sel, itemsB, keyOf, disOf)

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		if i&1 == 0 {
			selection.SyncItems(sel, itemsA, keyOf, disOf)
		} else {
			selection.SyncItems(sel, itemsB, keyOf, disOf)
		}
	}
}

func BenchmarkSelectAllToggle2kWithWatcher(b *testing.B) {
	const n = 2000
	keys := make([]int, n)
	for i := range n {
		keys[i] = i
	}
	sel := selection.New[int]()
	sel.Sync(keys)

	ui.NewTester(func() {
		ui.Watch(sel.CheckState, func(selection.CheckState, selection.CheckState) {})
	}, 100, 100)

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		sel.SelectAll()
		sel.ToggleAllVisible()
	}
}

func BenchmarkDeselect10kDisallowEmpty(b *testing.B) {
	const n = 10000
	keys := make([]int, n)
	for i := range n {
		keys[i] = i
	}
	sel := selection.New[int](selection.Options{DisallowEmpty: true})
	sel.Sync(keys)

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		sel.SelectAll()
		sel.Deselect(keys...)
	}
}
