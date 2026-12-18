package db_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/Cyenoch/mygostack/db"
	"github.com/egoist/mygo/ui"
)

func checkUI(t *testing.T, w *ui.Tester) {
	t.Helper()
	if len(w.Untracked())+len(w.OwnedWrites())+len(w.StaticEffects()) != 0 {
		t.Fatalf("untracked %v, writes %v, static %v", w.Untracked(), w.OwnedWrites(), w.StaticEffects())
	}
}

func TestUseLiveChecksOptionsBeforeReadingKey(t *testing.T) {
	var foreign *ui.Context
	other := ui.NewTester(func() { foreign = ui.Current() }, 100, 100)
	defer other.Close()
	w := ui.NewTester(func() {
		use := func(opts ...db.LiveOptions) {
			db.UseLive(new(db.Hub), func() int { panic("read key") }, db.Table[int]{}.Row,
				func(context.Context, int) (int, error) { return 0, nil }, opts...)
		}
		requirePanic(t, func() { use(db.LiveOptions{}, db.LiveOptions{}) }, "at most one LiveOptions")
		requirePanic(t, func() { use(db.LiveOptions{UIContext: foreign}) }, "UIContext")
	}, 100, 100)
	w.Close()
	checkUI(t, w)
	checkUI(t, other)
}

func TestUseLiveRechecksBeforePosting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := db.NewCollection(func(v item) int { return v.ID })
		key, active := ui.NewSignal(1), ui.NewSignal(true)
		var live *db.Live[item]
		reads := 0
		w := ui.NewTester(func() {
			live = db.UseLive(c.Hub(), key.Get, c.Table().Row, func(ctx context.Context, k int) (item, error) {
				reads++
				v, _ := c.Get(k)
				return v, nil
			}, db.LiveOptions{Active: active})
		}, 100, 100)
		step := func() { synctest.Wait(); w.Frame() }
		synctest.Wait()
		c.Upsert(item{1, "a"})
		c.Upsert(item{1, "b"})
		step()
		step()
		if live.Peek().Value.Name != "b" || reads != 2 {
			t.Fatal(live.Peek(), reads)
		}
		active.Set(false)
		step()
		c.Upsert(item{1, "c"})
		step()
		if live.Peek().State != db.Paused || reads != 2 {
			t.Fatal(live.Peek(), reads)
		}
		active.Set(true)
		step()
		step()
		finish, err := live.Optimistic(func(v item) item { v.Name = "pending"; return v })
		if err != nil {
			t.Fatal(err)
		}
		c.Upsert(item{1, "newer"})
		step()
		step()
		if live.Peek().Value.Name != "pending" {
			t.Fatal(live.Peek())
		}
		finish(errors.New("rollback"))
		if live.Peek().Value.Name != "newer" {
			t.Fatal(live.Peek())
		}
		checkUI(t, w)
		w.Close()
		c.Upsert(item{1, "stale"})
		if live.Peek().State != db.Closed {
			t.Fatal(live.Peek())
		}
	})
}

func TestUseLiveSwitchBackDropsFirstGeneration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := ui.NewSignal(1)
		hub := new(db.Hub)
		table := db.NewTable[int]("items")
		var live *db.Live[int]
		release := make(chan struct{})
		calls := 0
		w := ui.NewTester(func() {
			live = db.UseLive(hub, key.Get, table.Row, func(ctx context.Context, k int) (int, error) {
				calls++
				if calls == 1 {
					<-release
					return 1, nil
				}
				return 10 * k, nil
			}, db.LiveOptions{UIContext: ui.Current()})
		}, 100, 100)
		synctest.Wait()
		key.Set(2)
		w.Frame()
		synctest.Wait()
		key.Set(1)
		w.Frame()
		synctest.Wait()
		w.Frame()
		close(release)
		synctest.Wait()
		w.Frame()
		if v := live.Peek(); v.Value != 10 || v.State != db.Idle {
			t.Fatal(v)
		}
		checkUI(t, w)
		w.Close()
	})
}

func TestUseLiveRefreshRetriesCommittedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := ui.NewSignal(1)
		c := db.NewCollection(func(int) int { return 1 })
		c.Upsert(10)
		fail := errors.New("read failed")
		var live *db.Live[int]
		var readErr error
		w := ui.NewTester(func() {
			live = db.UseLive(c.Hub(), key.Get, c.Table().Row, func(_ context.Context, k int) (int, error) {
				v, _ := c.Get(k)
				return v, readErr
			})
		}, 100, 100)
		defer w.Close()
		step := func() { synctest.Wait(); w.Frame() }
		step()
		finish, err := live.Optimistic(func(n int) int { return n + 1 })
		if err != nil {
			t.Fatal(err)
		}
		c.Upsert(11)
		step()
		step()
		if v := live.Peek(); v.Value != 11 {
			t.Error(v)
		}
		readErr = fail
		finish(nil)
		step()
		if v := live.Peek(); v.Value != 11 || !errors.Is(v.Err, fail) {
			t.Fatal(v)
		}
		readErr = nil
		c.Upsert(13)
		live.Refresh()
		step()
		if v := live.Peek(); v.Value != 13 || v.Err != nil {
			t.Fatal(v)
		}
		checkUI(t, w)
	})
}

func TestLiveAsyncSourceBridge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := db.NewCollection(func(v item) int { return v.ID })
		c.Upsert(item{1, "initial"})

		gate := make(chan struct{})
		var fail atomic.Bool
		var live *db.Live[item]
		var resetFn func()
		showChild := ui.NewSignal(false)
		childLoadingMounts := 0

		w := ui.NewTester(func() {
			live = db.UseLive(c.Hub(), func() int { return 1 }, c.Table().Row, func(ctx context.Context, k int) (item, error) {
				select {
				case <-gate:
				case <-ctx.Done():
					return item{}, ctx.Err()
				}
				if fail.Load() {
					return item{}, errors.New("sqlite busy")
				}
				v, _ := c.Get(k)
				return v, nil
			})
			a := live.Async()
			ui.Errored(func(err error, reset func()) {
				resetFn = reset
				ui.Text("err:" + err.Error())
			}, func() {
				ui.Loading(func() { ui.Text("loading") }, func() {
					ui.Text(func() string { return a.Get().Name })
					ui.Text("updating").Hidden(func() bool {
						return !ui.IsPending(func() { a.Get() })
					})
				})
			})
			// Already-loaded Live mounted later in a child Show must render with zero Loading flash.
			ui.Show(showChild.Get, func() {
				ca := live.Async()
				ui.Loading(func() {
					childLoadingMounts++
					ui.Text("child-loading")
				}, func() {
					ui.Text(func() string { return "child:" + ca.Get().Name })
				})
			})
		}, 300, 200)
		defer func() {
			w.Close()
			checkUI(t, w)
		}()

		if !w.HasText("loading") {
			t.Fatalf("expected loading before first read completes, got %v", w.Texts())
		}
		close(gate)
		synctest.Wait()
		w.Frame()
		if !w.HasText("initial") || w.HasText("updating") {
			t.Fatalf("expected initial resolved value, got %v", w.Texts())
		}

		// Mounting child Show after load resolves synchronously with zero Loading flash.
		showChild.Set(true)
		w.Frame()
		if childLoadingMounts != 0 || !w.HasText("child:initial") {
			t.Fatalf("expected zero-flash child hit, mounts=%d texts=%v", childLoadingMounts, w.Texts())
		}
		showChild.Set(false)
		w.Frame()

		// Hub invalidation triggers pending state then resolves new value; failure triggers Errored -> reset retries.
		fail.Store(true)
		c.Upsert(item{1, "updated"})
		w.Frame()
		synctest.Wait()
		w.Frame()
		if !w.HasText("err:sqlite busy") || resetFn == nil {
			t.Fatalf("expected Errored state after failed refresh, got %v", w.Texts())
		}

		fail.Store(false)
		resetFn()
		w.Frame()
		synctest.Wait()
		w.Frame()
		if !w.HasText("updated") || w.HasText("updating") {
			t.Fatalf("expected updated value after Errored reset retry, got %v", w.Texts())
		}
		if len(w.DisposedMemos()) > 0 || w.Timers() > 0 {
			t.Fatalf("hygiene violations: disposedMemos=%v timers=%d", w.DisposedMemos(), w.Timers())
		}
	})
}

func TestLiveAsyncSourceSiblingShowIsolation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := db.NewCollection(func(v item) int { return v.ID })
		c.Upsert(item{1, "v1"})

		showA := ui.NewSignal(true)
		showB := ui.NewSignal(true)
		var live *db.Live[item]
		w := ui.NewTester(func() {
			live = db.UseLive(c.Hub(), func() int { return 1 }, c.Table().Row, func(_ context.Context, k int) (item, error) {
				v, _ := c.Get(k)
				return v, nil
			})
			ui.Show(showA.Get, func() {
				a := live.Async()
				ui.Text(func() string { return "A:" + a.Get().Name })
			})
			ui.Show(showB.Get, func() {
				b := live.Async()
				ui.Text(func() string { return "B:" + b.Get().Name })
			})
		}, 300, 200)
		defer func() {
			w.Close()
			checkUI(t, w)
		}()

		synctest.Wait()
		w.Frame()
		if !w.HasText("A:v1") || !w.HasText("B:v1") {
			t.Fatalf("expected both sibling Show branches to resolve v1, got %v", w.Texts())
		}

		// Unmount branch A; branch B must stay alive and receive Upsert("v2").
		showA.Set(false)
		w.Frame()
		c.Upsert(item{1, "v2"})
		w.Frame()
		synctest.Wait()
		w.Frame()
		if !w.HasText("B:v2") || w.HasText("A:v2") {
			t.Fatalf("expected surviving branch B to receive v2 after A unmounted, got %v", w.Texts())
		}
	})
}
