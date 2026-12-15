package query_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/query"
	"github.com/egoist/mygo/ui"
)

func assertTesterClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", got)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", got)
	}
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}

func TestBucketsFourLevelInvalidationAndGC(t *testing.T) {
	clk := query.NewManualClock(time.Unix(1000, 0))
	orgTag := query.NewTag[int64]("org")

	var userFetches, orderFetches, listFetches atomic.Int32
	userDef := query.Define(query.Spec[int64, string]{
		Name:      "user",
		StaleTime: time.Minute,
		GCTime:    2 * time.Minute,
		Tags:      func(id int64) []query.Tag { return []query.Tag{orgTag.Of(id)} },
		Fetch: func(_ context.Context, id int64) (string, error) {
			userFetches.Add(1)
			return fmt.Sprintf("user:%d", id), nil
		},
	})
	orderDef := query.Define(query.Spec[int64, string]{
		Name:      "order",
		StaleTime: time.Minute,
		GCTime:    2 * time.Minute,
		Fetch: func(_ context.Context, id int64) (string, error) {
			orderFetches.Add(1)
			return fmt.Sprintf("order:%d", id), nil
		},
	})
	type listKey struct {
		OrgID  int64
		Status string
	}
	listDef := query.Define(query.Spec[listKey, []string]{
		Name:      "list",
		StaleTime: time.Minute,
		GCTime:    2 * time.Minute,
		Tags:      func(k listKey) []query.Tag { return []query.Tag{orgTag.Of(k.OrgID)} },
		Fetch: func(_ context.Context, k listKey) ([]string, error) {
			listFetches.Add(1)
			return []string{k.Status}, nil
		},
	})

	c := query.NewClient(query.ClientOptions{Clock: clk})
	defer c.Close()

	// Same int64 key=1 in userDef vs orderDef must remain isolated.
	u1, err := c.Ensure(context.Background(), userDef, 1)
	if err != nil || u1 != "user:1" {
		t.Fatalf("unexpected user Ensure: %q %v", u1, err)
	}
	o1, err := c.Ensure(context.Background(), orderDef, 1)
	if err != nil || o1 != "order:1" {
		t.Fatalf("unexpected order Ensure: %q %v", o1, err)
	}
	_, _ = c.Ensure(context.Background(), listDef, listKey{OrgID: 1, Status: "open"})
	_, _ = c.Ensure(context.Background(), listDef, listKey{OrgID: 1, Status: "closed"})
	_, _ = c.Ensure(context.Background(), listDef, listKey{OrgID: 2, Status: "open"})

	// Hot Ensure hits cache synchronously with zero extra Fetch calls.
	_, _ = c.Ensure(context.Background(), userDef, 1)
	if userFetches.Load() != 1 {
		t.Fatalf("expected hot Ensure cache hit, fetches=%d", userFetches.Load())
	}

	// Level 1: Exact Invalidate
	c.Invalidate(orderDef, 1)
	_, _ = c.Ensure(context.Background(), orderDef, 1)
	if orderFetches.Load() != 2 {
		t.Fatalf("expected order refetch after Exact Invalidate, got %d", orderFetches.Load())
	}

	// Level 2: InvalidateWhere typed predicate
	c.InvalidateWhere(listDef, func(k listKey) bool { return k.OrgID == 1 && k.Status == "open" })
	_, _ = c.Ensure(context.Background(), listDef, listKey{OrgID: 1, Status: "open"})
	_, _ = c.Ensure(context.Background(), listDef, listKey{OrgID: 1, Status: "closed"})
	if listFetches.Load() != 4 {
		t.Fatalf("expected only OrgID=1 open invalidated, got listFetches=%d", listFetches.Load())
	}

	// Level 3: InvalidateTag across userDef + listDef for org=1
	c.InvalidateTag(orgTag.Of(1))
	_, _ = c.Ensure(context.Background(), userDef, 1)
	_, _ = c.Ensure(context.Background(), listDef, listKey{OrgID: 1, Status: "closed"})
	if userFetches.Load() != 2 || listFetches.Load() != 5 {
		t.Fatalf("expected cross-family tag invalidation, user=%d list=%d", userFetches.Load(), listFetches.Load())
	}

	// Level 4: InvalidateFamily
	c.InvalidateFamily(listDef)
	_, _ = c.Ensure(context.Background(), listDef, listKey{OrgID: 2, Status: "open"})
	if listFetches.Load() != 6 {
		t.Fatalf("expected InvalidateFamily refetch, listFetches=%d", listFetches.Load())
	}

	// GCTime eviction removes unobserved entries.
	clk.Advance(2 * time.Minute)
	if _, ok := c.GetData(userDef, 1); ok {
		t.Fatal("expected user:1 evicted after GCTime")
	}
}

func TestSingleflightRefCountCancelAndWriteGenGuard(t *testing.T) {
	c := query.NewClient(query.ClientOptions{DefaultRetry: query.NoRetry()})
	defer c.Close()

	started := make(chan struct{})
	release := make(chan struct{})
	var ctxCancelled atomic.Bool
	var fetches atomic.Int32

	def := query.Define(query.Spec[int, string]{
		Name:      "sf",
		StaleTime: time.Minute,
		Fetch: func(ctx context.Context, k int) (string, error) {
			if fetches.Add(1) == 1 {
				close(started)
			}
			select {
			case <-ctx.Done():
				ctxCancelled.Store(true)
				return "", ctx.Err()
			case <-release:
				return fmt.Sprintf("val:%d", k), nil
			}
		},
	})

	ctx1, cancel1 := context.WithCancel(context.Background())
	ctx2, cancel2 := context.WithCancel(context.Background())

	var wg sync.WaitGroup
	var res1Err, res2Err error
	var res2Val string
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, res1Err = c.Ensure(ctx1, def, 10)
	}()
	go func() {
		defer wg.Done()
		res2Val, res2Err = c.Ensure(ctx2, def, 10)
	}()

	<-started
	// Wait deterministically until both waiters have joined the shared flight before cancelling waiter 1.
	for c.WaiterCount(def, 10) < 2 {
		runtime.Gosched()
	}
	// Cancelling waiter 1 must NOT cancel shared flight while waiter 2 is still waiting!
	cancel1()
	time.Sleep(10 * time.Millisecond)
	if ctxCancelled.Load() {
		t.Fatal("cancelling 1 of 2 waiters must not kill shared flight")
	}

	close(release)
	wg.Wait()
	cancel2()

	if !errors.Is(res1Err, context.Canceled) {
		t.Fatalf("expected waiter 1 canceled, got %v", res1Err)
	}
	if res2Err != nil || res2Val != "val:10" || fetches.Load() != 1 {
		t.Fatalf("expected waiter 2 to receive singleflight val:10, got val=%q err=%v fetches=%d", res2Val, res2Err, fetches.Load())
	}

	// Test writeGen stale write protection: start fetch, overwrite via SetData, then let old fetch return.
	started2 := make(chan struct{})
	release2 := make(chan struct{})
	defRace := query.Define(query.Spec[int, string]{
		Name:      "race",
		StaleTime: time.Minute,
		Fetch: func(_ context.Context, _ int) (string, error) {
			close(started2)
			<-release2
			return "stale-server", nil
		},
	})
	var wg2 sync.WaitGroup
	wg2.Add(1)
	go func() {
		defer wg2.Done()
		_, _ = c.Ensure(context.Background(), defRace, 1)
	}()
	<-started2
	c.SetData(defRace, 1, "optimistic-local")
	close(release2)
	wg2.Wait()

	got, ok := c.GetData(defRace, 1)
	if !ok || got != "optimistic-local" {
		t.Fatalf("expected writeGen guard to preserve optimistic-local, got %q (%v)", got, ok)
	}

	// Verify cancelling ALL waiters cancels underlying flightCtx.
	started3 := make(chan struct{})
	var allCancelled atomic.Bool
	defCancelAll := query.Define(query.Spec[int, string]{
		Name: "cancel-all",
		Fetch: func(ctx context.Context, _ int) (string, error) {
			close(started3)
			<-ctx.Done()
			allCancelled.Store(true)
			return "", ctx.Err()
		},
	})
	ctx3, cancel3 := context.WithCancel(context.Background())
	done3 := make(chan error, 1)
	go func() {
		_, err := c.Ensure(ctx3, defCancelAll, 99)
		done3 <- err
	}()
	<-started3
	cancel3()
	<-done3
	deadline := time.Now().Add(200 * time.Millisecond)
	for !allCancelled.Load() && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if !allCancelled.Load() {
		t.Fatal("expected underlying flightCtx cancellation when last waiter left")
	}
}

func TestViewAntiRebuildAndKeepPreviousData(t *testing.T) {
	c := query.NewClient(query.ClientOptions{DefaultRetry: query.NoRetry()})
	defer c.Close()

	type reply struct {
		val string
		err error
	}
	gate := make(chan reply, 4)
	def := query.Define(query.Spec[int, string]{
		Name:      "items",
		StaleTime: time.Minute,
		Fetch: func(_ context.Context, k int) (string, error) {
			r := <-gate
			return r.val, r.err
		},
	})

	page := ui.NewSignal(1)
	var contentMounts atomic.Int32
	var loadingMounts atomic.Int32
	var errMounts atomic.Int32
	var qRes *query.Result[string]

	tt := ui.NewTester(func() {
		qRes = query.Use(c, def, page.Get, query.KeepPreviousData[string]())
		query.View(qRes, query.Render[string]{
			Loading: func() {
				loadingMounts.Add(1)
				ui.Text("Loading...")
			},
			Error: func(err error, retry func()) {
				errMounts.Add(1)
				ui.Text("Err:" + err.Error())
			},
			Content: func() {
				contentMounts.Add(1)
				ui.Text(qRes.Data)
			},
		})
	}, 400, 300)
	defer assertTesterClean(t, tt)

	if qRes.Phase() != query.PhaseLoading || loadingMounts.Load() != 1 || contentMounts.Load() != 0 {
		t.Fatalf("expected initial Loading, phase=%v loading=%d content=%d", qRes.Phase(), loadingMounts.Load(), contentMounts.Load())
	}

	// Resolve page 1 -> Content mounts once.
	gate <- reply{val: "page-1"}
	deadline := time.Now().Add(300 * time.Millisecond)
	for qRes.Phase() != query.PhaseReady && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	tt.Frame()
	if qRes.Phase() != query.PhaseReady || contentMounts.Load() != 1 {
		t.Fatalf("expected Ready with 1 content mount, phase=%v mounts=%d", qRes.Phase(), contentMounts.Load())
	}
	remakesAfterReady := len(tt.Remakes())

	// Background SWR refresh on page 1 -> PhaseRefreshing, then fails -> PhaseStaleError, then succeeds -> PhaseReady.
	// Content MUST NEVER rebuild (contentMounts remains 1, Remakes must not grow!).
	c.Invalidate(def, 1)
	tt.Frame()
	if qRes.Phase() != query.PhaseRefreshing || contentMounts.Load() != 1 {
		t.Fatalf("expected PhaseRefreshing without content rebuild, phase=%v mounts=%d", qRes.Phase(), contentMounts.Load())
	}
	gate <- reply{err: errors.New("boom")}
	deadline = time.Now().Add(300 * time.Millisecond)
	for qRes.Phase() != query.PhaseStaleError && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	tt.Frame()
	if qRes.Phase() != query.PhaseStaleError || contentMounts.Load() != 1 || errMounts.Load() != 0 {
		t.Fatalf("expected PhaseStaleError preserving content, phase=%v mounts=%d errMounts=%d", qRes.Phase(), contentMounts.Load(), errMounts.Load())
	}

	// Switch to page 2 with KeepPreviousData -> PhasePlaceholder, STILL keeping content mounted!
	page.Set(2)
	tt.Frame()
	if qRes.Phase() != query.PhasePlaceholder || !qRes.IsPlaceholder() || qRes.PeekData() != "page-1" || contentMounts.Load() != 1 {
		t.Fatalf("expected PhasePlaceholder keeping page-1 & no rebuild, phase=%v data=%q mounts=%d", qRes.Phase(), qRes.PeekData(), contentMounts.Load())
	}

	gate <- reply{val: "page-2"}
	deadline = time.Now().Add(300 * time.Millisecond)
	for qRes.Phase() != query.PhaseReady && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	tt.Frame()
	if qRes.Phase() != query.PhaseReady || qRes.PeekData() != "page-2" || contentMounts.Load() != 1 {
		t.Fatalf("expected Ready page-2 with 1 total content mount, phase=%v data=%q mounts=%d", qRes.Phase(), qRes.PeekData(), contentMounts.Load())
	}
	for _, r := range tt.Remakes()[remakesAfterReady:] {
		if r.Remade() {
			t.Fatalf("unexpected DynamicOn remake during SWR/placeholder: %+v", r)
		}
	}
}

func TestPrefetchMeteredAndEvictUnused(t *testing.T) {
	c := query.NewClient(query.ClientOptions{
		SkipPrefetchMetered: true,
		DefaultGCTime:       time.Minute,
	})
	defer c.Close()

	var fetches atomic.Int32
	def := query.Define(query.Spec[int, string]{
		Name:      "pre",
		StaleTime: time.Minute,
		Fetch: func(_ context.Context, id int) (string, error) {
			fetches.Add(1)
			return fmt.Sprintf("pre:%d", id), nil
		},
	})

	// Metered network skips Prefetch.
	c.SetMetered(true)
	c.Prefetch(context.Background(), def, 1)
	if fetches.Load() != 0 {
		t.Fatalf("expected SkipPrefetchMetered to skip fetch, got %d", fetches.Load())
	}

	// Unmetered Prefetch warms cache, and hot Ensure returns synchronously.
	c.SetMetered(false)
	c.Prefetch(context.Background(), def, 1)
	deadline := time.Now().Add(200 * time.Millisecond)
	for fetches.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	v, err := c.Ensure(context.Background(), def, 1)
	if err != nil || v != "pre:1" || fetches.Load() != 1 {
		t.Fatalf("expected hot Ensure after Prefetch, v=%q err=%v fetches=%d", v, err, fetches.Load())
	}

	c.EvictUnused()
	if _, ok := c.GetData(def, 1); ok {
		t.Fatal("expected EvictUnused to drop unobserved entry")
	}
}

func TestKeepAliveActiveGatingPollingAndRefocus(t *testing.T) {
	var fetches atomic.Int32
	def := query.Define(query.Spec[int, int]{
		Name:      "metrics",
		StaleTime: 100 * time.Millisecond,
		Fetch: func(_ context.Context, k int) (int, error) {
			return int(fetches.Add(1)), nil
		},
	})

	clk := query.NewManualClock(time.Unix(1000, 0))
	clkClient := query.NewClient(query.ClientOptions{
		Clock:         clk,
		DefaultRetry:  query.NoRetry(),
		FocusThrottle: time.Second,
	})
	defer clkClient.Close()

	active := ui.NewSignal(true)
	mounted := ui.NewSignal(true)
	var res *query.Result[int]

	tt := ui.NewTester(func() {
		ui.Show(mounted.Get, func() {
			res = query.Use(clkClient.WithActive(active), def, func() int { return 1 },
				query.WithRefetchInterval[int](time.Second),
				query.WithRefetchOnFocus[int](true),
			)
			ui.Text(func() string { return fmt.Sprintf("v=%d", res.Data()) })
		})
	}, 400, 300)
	defer assertTesterClean(t, tt)

	// Wait for initial fetch to settle.
	deadline := time.Now().Add(300 * time.Millisecond)
	for fetches.Load() < 1 && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	tt.Frame()
	if fetches.Load() != 1 {
		t.Fatalf("expected 1 initial fetch, got %d", fetches.Load())
	}
	if tt.Timers() != 1 {
		t.Fatalf("expected 1 active interval poll timer, got %d", tt.Timers())
	}

	// Simulate Keep-Alive page going inactive: interval timer MUST stop immediately!
	active.Set(false)
	tt.Frame()
	if tt.Timers() != 0 {
		t.Fatalf("expected 0 poll timers when Keep-Alive page inactive, got %d", tt.Timers())
	}

	// Invalidate while hidden + Advance 5s + Window refocus: MUST NOT fetch while hidden!
	clkClient.Invalidate(def, 1)
	clk.Advance(5 * time.Second)
	tt.Advance(5 * time.Second)
	tt.SetWindowActive(false)
	tt.SetWindowActive(true)
	tt.Frame()
	if fetches.Load() != 1 {
		t.Fatalf("hidden Keep-Alive page fetched in background! fetches=%d", fetches.Load())
	}

	// Return to active page: stale invalidated entry refreshes smoothly and poll timer resumes!
	active.Set(true)
	tt.Frame()
	deadline = time.Now().Add(300 * time.Millisecond)
	for fetches.Load() < 2 && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	tt.Frame()
	if fetches.Load() != 2 || tt.Timers() != 1 {
		t.Fatalf("expected refresh on return & resumed timer, fetches=%d timers=%d", fetches.Load(), tt.Timers())
	}

	// Unmount component: timer cleans up to 0!
	mounted.Set(false)
	tt.Frame()
	if tt.Timers() != 0 {
		t.Fatalf("expected 0 timers after unmount, got %d", tt.Timers())
	}
}

func TestMultiWindowDispatcherSurvivesWindow1CloseAndRetry(t *testing.T) {
	clk := query.NewManualClock(time.Unix(2000, 0))
	c := query.NewClient(query.ClientOptions{
		Clock:        clk,
		DefaultRetry: query.ExponentialBackoff(2, 100*time.Millisecond, time.Second),
	})
	defer c.Close()

	var attempt atomic.Int32
	def := query.Define(query.Spec[string, string]{
		Name:      "shared",
		StaleTime: time.Minute,
		Fetch: func(_ context.Context, k string) (string, error) {
			if attempt.Add(1) == 1 {
				return "", errors.New("transient")
			}
			return "ok:" + k, nil
		},
	})

	showW1 := ui.NewSignal(true)
	var res2 *query.Result[string]

	tt1 := ui.NewTester(func() {
		ui.Show(showW1.Get, func() {
			r1 := query.Use(c, def, func() string { return "doc" })
			ui.Text(r1.Data)
		})
	}, 300, 200)
	defer assertTesterClean(t, tt1)

	tt2 := ui.NewTester(func() {
		res2 = query.Use(c, def, func() string { return "doc" })
		ui.Text(res2.Data)
	}, 300, 200)
	defer assertTesterClean(t, tt2)

	// Wait for attempt 1 to fail and enter backoff timer on client.Clock.
	deadline := time.Now().Add(300 * time.Millisecond)
	for clk.Pending() == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if clk.Pending() != 1 {
		t.Fatalf("expected 1 client-level retry timer pending, got %d", clk.Pending())
	}

	// Close Window 1 while retry timer is pending!
	showW1.Set(false)
	tt1.Frame()

	// Advance client clock past backoff delay -> attempt 2 runs and succeeds, updating Window 2!
	clk.Advance(150 * time.Millisecond)
	deadline = time.Now().Add(300 * time.Millisecond)
	for res2.Phase() != query.PhaseReady && time.Now().Before(deadline) {
		tt2.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	tt2.Frame()
	if res2.Phase() != query.PhaseReady || res2.PeekData() != "ok:doc" {
		t.Fatalf("expected Window 2 to receive retry result after Window 1 closed, phase=%v data=%q", res2.Phase(), res2.PeekData())
	}
}

func TestConditionalAndOfflinePauseReconnect(t *testing.T) {
	c := query.NewClient(query.ClientOptions{DefaultRetry: query.NoRetry()})
	defer c.Close()

	var fetches atomic.Int32
	def := query.Define(query.Spec[int, string]{
		Name:      "cond",
		StaleTime: time.Minute,
		Fetch: func(_ context.Context, id int) (string, error) {
			fetches.Add(1)
			return fmt.Sprintf("user-%d", id), nil
		},
	})

	ready := ui.NewSignal(false)
	var res *query.Result[string]
	tt := ui.NewTester(func() {
		res = query.UseConditional(c, def, func() (int, bool) {
			if !ready.Get() {
				return 0, false
			}
			return 42, true
		})
		ui.Text(res.Data)
	}, 300, 200)
	defer assertTesterClean(t, tt)

	if fetches.Load() != 0 || res.HasData() {
		t.Fatalf("expected UseConditional(false) to skip fetch, fetches=%d", fetches.Load())
	}

	// Go offline, enable condition -> FetchPaused, zero fetches.
	c.SetOnline(false)
	ready.Set(true)
	tt.Frame()
	if res.FetchStatus() != query.FetchPaused || fetches.Load() != 0 {
		t.Fatalf("expected FetchPaused while offline, status=%v fetches=%d", res.FetchStatus(), fetches.Load())
	}

	// Reconnect -> automatically resumes and fetches!
	c.SetOnline(true)
	deadline := time.Now().Add(300 * time.Millisecond)
	for res.Phase() != query.PhaseReady && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	tt.Frame()
	if res.Phase() != query.PhaseReady || res.PeekData() != "user-42" || fetches.Load() != 1 {
		t.Fatalf("expected reconnect fetch user-42, phase=%v data=%q fetches=%d", res.Phase(), res.PeekData(), fetches.Load())
	}
}

func TestRound1QueryRegressions(t *testing.T) {
	t.Run("SameWindowRefCountAndDispatchRace", func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		d := query.Define(query.Spec[int, int]{StaleTime: time.Hour})
		c.SetData(d, 1, 11)
		show := ui.NewSignal(true)
		var res *query.Result[int]
		tt := ui.NewTester(func() {
			res = query.Use(c, d, func() int { return 1 })
			ui.Show(show.Get, func() { query.Use(c, d, func() int { return 1 }) })
			ui.Text("ok")
		}, 300, 200)
		defer assertTesterClean(t, tt)

		show.Set(false)
		tt.Frame()

		done := make(chan struct{})
		go func() {
			c.SetData(d, 1, 22)
			close(done)
		}()
		_ = res.PeekData()
		<-done
		if res.PeekData() == 22 {
			t.Fatal("worker goroutine wrote UI signal directly instead of posting to surviving window")
		}
		tt.Frame()
		if res.PeekData() != 22 {
			t.Fatalf("expected 22 after Frame, got %d", res.PeekData())
		}
	})

	t.Run("InvalidateDuringFetch", func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		var n atomic.Int32
		started := make(chan struct{})
		rel := make(chan struct{})
		done := make(chan struct{})
		d := query.Define(query.Spec[int, int]{
			StaleTime: time.Hour,
			Fetch: func(context.Context, int) (int, error) {
				i := n.Add(1)
				if i == 1 {
					close(started)
					<-rel
				}
				return int(i), nil
			},
		})
		go func() {
			_, _ = c.Ensure(context.Background(), d, 1)
			close(done)
		}()
		<-started
		c.Invalidate(d, 1)
		close(rel)
		<-done
		if v, err := c.Ensure(context.Background(), d, 1); v != 2 || err != nil {
			t.Fatalf("expected second fetch val=2, got v=%d err=%v calls=%d", v, err, n.Load())
		}
	})

	t.Run("OfflineRetryAndReconnectOption", func(t *testing.T) {
		clk := query.NewManualClock(time.Now())
		c := query.NewClient(query.ClientOptions{Clock: clk})
		defer c.Close()
		var n atomic.Int32
		d := query.Define(query.Spec[int, int]{
			Fetch: func(context.Context, int) (int, error) {
				if n.Add(1) == 1 {
					return 0, errors.New("retry")
				}
				return 2, nil
			},
		})
		var res *query.Result[int]
		tt := ui.NewTester(func() {
			res = query.Use(c, d, func() int { return 1 })
			ui.Text("test")
		}, 300, 200)
		defer assertTesterClean(t, tt)

		deadline := time.Now().Add(300 * time.Millisecond)
		for clk.Pending() == 0 && time.Now().Before(deadline) {
			tt.Frame()
			time.Sleep(time.Millisecond)
		}
		if clk.Pending() != 1 {
			t.Fatal("no retry timer")
		}
		c.SetOnline(false)
		clk.Advance(time.Second)
		tt.Frame()
		c.SetOnline(true)
		deadline = time.Now().Add(300 * time.Millisecond)
		for res.PeekData() != 2 && time.Now().Before(deadline) {
			tt.Frame()
			time.Sleep(time.Millisecond)
		}
		if res.PeekData() != 2 {
			t.Fatalf("stuck %s, pending %d attempts %d", res.FetchStatus(), clk.Pending(), n.Load())
		}

		// Verify WithRefetchOnReconnect(false) suppresses reconnect refetch.
		var calls2 atomic.Int32
		d2 := query.Define(query.Spec[int, int]{
			StaleTime: time.Millisecond,
			Fetch: func(context.Context, int) (int, error) {
				return int(calls2.Add(1)), nil
			},
		})
		c.SetOnline(false)
		tt2 := ui.NewTester(func() {
			query.Use(c, d2, func() int { return 1 }, query.WithRefetchOnReconnect[int](false))
			ui.Text("no-reconn")
		}, 300, 200)
		defer assertTesterClean(t, tt2)
		c.SetOnline(true)
		tt2.Frame()
		if calls2.Load() != 0 {
			t.Fatalf("expected WithRefetchOnReconnect(false) not to fetch, got %d", calls2.Load())
		}
	})

	t.Run("ReentrantInvalidateWhereAndPlaceholder", func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		d := query.Define(query.Spec[int, int]{StaleTime: time.Hour})
		c.SetData(d, 1, 1)
		c.SetData(d, 2, 2)

		c.InvalidateWhere(d, func(k int) bool {
			v, _ := c.GetData(d, k)
			return v == 1
		})

		d2 := query.Define(query.Spec[int, int]{
			StaleTime: time.Hour,
			Fetch: func(context.Context, int) (int, error) {
				return 99, nil
			},
		})
		var res *query.Result[int]
		tt := ui.NewTester(func() {
			res = query.Use(c, d2, func() int { return 1 }, query.WithPlaceholder(func() (int, bool) {
				return c.GetData(d, 2)
			}))
			ui.Text("ph")
		}, 300, 200)
		defer assertTesterClean(t, tt)
		if !res.HasData() {
			t.Fatal("expected placeholder data from re-entrant GetData")
		}
	})

	t.Run("UncomparableAnyAndErrorCompare", func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		d := query.Define(query.Spec[int, any]{})
		c.SetData(d, 1, any([]int{1}))
		c.SetData(d, 1, any([]int{2}))

		var errCalls atomic.Int32
		dErr := query.Define(query.Spec[int, int]{
			Retry: query.NoRetry(),
			Fetch: func(context.Context, int) (int, error) {
				errCalls.Add(1)
				return 0, nonCompMapErr{"k": "v"}
			},
		})
		var res *query.Result[int]
		tt := ui.NewTester(func() {
			res = query.Use(c, dErr, func() int { return 1 })
			ui.Text("err-test")
		}, 300, 200)
		defer assertTesterClean(t, tt)
		waitUntil(t, func() bool { tt.Frame(); return res.Phase() == query.PhaseError })
		res.Refetch()
		waitUntil(t, func() bool { tt.Frame(); return errCalls.Load() >= 2 && res.Phase() == query.PhaseError })
		if errCalls.Load() < 2 {
			t.Fatalf("expected 2 failures with uncomparable error wrapper, got %d", errCalls.Load())
		}
	})

	t.Run("LastObserverAndRetryContextCleanup", func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		start := make(chan context.Context, 1)
		d := query.Define(query.Spec[int, int]{
			StaleTime: time.Hour,
			Fetch: func(ctx context.Context, _ int) (int, error) {
				start <- ctx
				<-ctx.Done()
				return 0, ctx.Err()
			},
		})
		c.SetData(d, 1, 11)
		show := ui.NewSignal(true)
		tt := ui.NewTester(func() {
			ui.Show(show.Get, func() { query.Use(c, d, func() int { return 1 }) })
			ui.Text("test")
		}, 300, 200)
		defer assertTesterClean(t, tt)

		c.Invalidate(d, 1)
		ctx := <-start
		show.Set(false)
		tt.Frame()
		if ctx.Err() == nil {
			t.Fatal("expected last observer unmount to cancel invalidate-triggered refetch")
		}

		var captured context.Context
		d2 := query.Define(query.Spec[int, int]{
			Fetch: func(ctx context.Context, _ int) (int, error) {
				captured = ctx
				return 2, nil
			},
		})
		_, _ = c.Ensure(context.Background(), d2, 1)
		if captured.Err() == nil {
			t.Fatal("expected finished flight context to be cancelled on settlement")
		}
	})

	t.Run("CancelAndOfflineGCRearm", func(t *testing.T) {
		clk := query.NewManualClock(time.Now())
		c := query.NewClient(query.ClientOptions{Clock: clk})
		defer c.Close()
		d := query.Define(query.Spec[int, int]{GCTime: time.Second})
		c.SetData(d, 1, 123)
		c.Cancel(d, 1)
		clk.Advance(time.Hour)
		if v, ok := c.GetData(d, 1); ok {
			t.Fatalf("retained %d after 1h", v)
		}

		c.SetData(d, 2, 456)
		c.SetOnline(false)
		_, _ = c.Ensure(context.Background(), d, 2)
		clk.Advance(time.Hour)
		if v, ok := c.GetData(d, 2); ok {
			t.Fatalf("offline Ensure cancelled GC without re-arming: retained %d", v)
		}
	})

	t.Run("DisabledSameKeyAndClosePoll", func(t *testing.T) {
		c := query.NewClient()
		d := query.Define(query.Spec[int, int]{StaleTime: time.Hour})
		c.SetData(d, 1, 11)
		show := ui.NewSignal(true)
		var res *query.Result[int]
		tt := ui.NewTester(func() {
			res = query.UseConditional(c, d, func() (int, bool) { return 1, show.Get() }, query.WithRefetchInterval[int](time.Minute))
			ui.Text("test")
		}, 300, 200)
		defer assertTesterClean(t, tt)

		show.Set(false)
		tt.Frame()
		if res.HasData() || tt.Timers() != 0 {
			t.Fatalf("disabled same-key leaked data/timers: hasData=%v timers=%d", res.HasData(), tt.Timers())
		}
		show.Set(true)
		tt.Frame()
		if res.PeekData() != 11 || tt.Timers() != 1 {
			t.Fatalf("re-enable expected data=11 timers=1, got %d timers=%d", res.PeekData(), tt.Timers())
		}

		c2 := query.NewClient()
		var count atomic.Int32
		d2 := query.Define(query.Spec[int, int]{
			StaleTime: time.Hour,
			Fetch:     func(context.Context, int) (int, error) { count.Add(1); return 2, nil },
		})
		c2.SetData(d2, 1, 11)
		tt2 := ui.NewTester(func() {
			query.Use(c2, d2, func() int { return 1 }, query.WithRefetchInterval[int](time.Second))
			ui.Text("test2")
		}, 300, 200)
		defer assertTesterClean(t, tt2)
		c2.Close()
		tt2.Advance(2 * time.Second)
		if count.Load() != 0 || tt2.Timers() != 0 {
			t.Fatalf("poll ran or leaked timer after Close: count=%d timers=%d", count.Load(), tt2.Timers())
		}
	})
}

type nonCompMapErr map[string]string

func (e nonCompMapErr) Error() string { return "non-comp" }

func TestRound2QueryRegressions(t *testing.T) {
	t.Run("PollingJoinsSlowFlight", func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		started := make(chan context.Context, 4)
		release := make(chan struct{})
		d := query.Define(query.Spec[int, int]{
			Fetch: func(ctx context.Context, _ int) (int, error) {
				started <- ctx
				select {
				case <-ctx.Done():
					return 0, ctx.Err()
				case <-release:
					return 55, nil
				}
			},
		})
		tt := ui.NewTester(func() {
			query.Use(c, d, func() int { return 1 }, query.WithRefetchInterval[int](time.Second))
			ui.Text("poll")
		}, 300, 200)
		defer assertTesterClean(t, tt)

		ctx := <-started
		ensureCh := make(chan error, 1)
		go func() { _, err := c.Ensure(t.Context(), d, 1); ensureCh <- err }()
		waitUntil(t, func() bool { tt.Frame(); return c.WaiterCount(d, 1) == 1 })

		tt.Advance(time.Second)
		if ctx.Err() != nil {
			t.Fatalf("poll cancelled active slow flight: %v", ctx.Err())
		}
		close(release)
		if err := <-ensureCh; err != nil {
			t.Fatalf("expected Ensure to join & succeed, got %v", err)
		}
	})

	t.Run("CallbacksOutsideClientLock", func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		cfg := query.Define(query.Spec[int, int]{})
		c.SetData(cfg, 1, 42)
		tag := query.NewTag[int]("r2")

		d := query.Define(query.Spec[int, int]{
			Tags: func(k int) []query.Tag {
				_, _ = c.GetData(cfg, 1)
				return []query.Tag{tag.Of(k)}
			},
			Equal: func(a, b int) bool {
				_, _ = c.GetData(cfg, 1)
				return a == b
			},
			Retry: func(_ int, _ error) (time.Duration, bool) {
				v, _ := c.GetData(cfg, 1)
				return 0, v != 42
			},
			Fetch: func(context.Context, int) (int, error) {
				return 0, errors.New("boom")
			},
		})

		done := make(chan error, 1)
		go func() {
			_, err := c.Ensure(t.Context(), d, 1)
			done <- err
		}()
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("re-entrant Tags/Retry deadlocked Client.mu")
		}
		c.SetData(d, 2, 10)
		c.SetData(d, 2, 10)
	})

	t.Run("SameBatchEnableAndRefetch", func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		enabled := ui.NewSignal(false)
		d := query.Define(query.Spec[int, int]{
			Fetch: func(context.Context, int) (int, error) { return 77, nil },
		})
		var res *query.Result[int]
		tt := ui.NewTester(func() {
			res = query.UseConditional(c, d, func() (int, bool) { return 1, enabled.Get() })
			ui.Button("Enable").OnClick(func() {
				enabled.Set(true)
				res.Refetch()
			})
		}, 300, 200)
		defer assertTesterClean(t, tt)

		if err := tt.Click("Enable"); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, func() bool { tt.Frame(); return res.PeekData() == 77 })
		if res.PeekData() != 77 || res.Status() != query.StatusSuccess {
			t.Fatalf("expected enabled+refetch to bind & load 77, got data=%d phase=%s", res.PeekData(), res.Phase())
		}
	})

	t.Run("GCTimePreservedAcrossInvalidations", func(t *testing.T) {
		clk := query.NewManualClock(time.Now())
		c := query.NewClient(query.ClientOptions{Clock: clk})
		defer c.Close()
		d := query.Define(query.Spec[int, int]{GCTime: time.Second})
		c.SetData(d, 1, 1)
		for range 10 {
			clk.Advance(500 * time.Millisecond)
			c.InvalidateFamily(d)
		}
		if _, ok := c.GetData(d, 1); ok {
			t.Fatal("repeated invalidation postponed idle GC deadline indefinitely")
		}
	})

	t.Run("DataOnlySubscriberNotWokenBySWR", func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		release := make(chan struct{})
		defer close(release)
		d := query.Define(query.Spec[int, int]{
			StaleTime: time.Hour,
			Fetch: func(ctx context.Context, _ int) (int, error) {
				select {
				case <-ctx.Done():
					return 0, ctx.Err()
				case <-release:
					return 2, nil
				}
			},
		})
		c.SetData(d, 1, 1)
		runs := 0
		tt := ui.NewTester(func() {
			res := query.Use(c, d, func() int { return 1 })
			ui.Effect(func() {
				_ = res.Data()
				runs++
			})
			ui.Text("swr-data")
		}, 300, 200)
		defer assertTesterClean(t, tt)
		tt.Frame()
		before := runs
		c.Invalidate(d, 1)
		tt.Frame()
		if runs != before {
			t.Fatalf("SWR start woke Data-only subscriber with nil Equal: %d -> %d", before, runs)
		}
	})
}

func TestRound3QueryRegressions(t *testing.T) {
	t.Run("SetDataEqualChecksEntryIdentity", func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		entered := make(chan struct{})
		release := make(chan struct{})
		started := make(chan struct{})
		var first atomic.Bool
		first.Store(true)

		d := query.Define(query.Spec[int, int]{
			Equal: func(a, b int) bool {
				if first.CompareAndSwap(true, false) {
					close(entered)
					<-release
				}
				return a == b
			},
			Fetch: func(ctx context.Context, _ int) (int, error) {
				close(started)
				<-ctx.Done()
				return 0, ctx.Err()
			},
		})

		c.SetData(d, 1, 10)
		done := make(chan struct{})
		go func() {
			c.SetData(d, 1, 10)
			close(done)
		}()
		<-entered

		c.EvictUnused()
		c.SetData(d, 1, 20)
		ensureVal := make(chan int, 1)
		go func() {
			v, _ := c.Ensure(t.Context(), d, 1)
			ensureVal <- v
		}()
		<-started

		close(release)
		<-done
		gotWaiter := <-ensureVal
		gotCached, ok := c.GetData(d, 1)
		if !ok || gotWaiter != gotCached || gotCached != 10 {
			t.Fatalf("SetData reused stale Equal on replaced entry: waiter=%d cached=%d ok=%v", gotWaiter, gotCached, ok)
		}
	})

	t.Run("PrefetchAbortedByOfflineDuringTagsDoesNotLeak", func(t *testing.T) {
		clk := query.NewManualClock(time.Now())
		c := query.NewClient(query.ClientOptions{Clock: clk})
		defer c.Close()

		entered := make(chan struct{})
		release := make(chan struct{})
		done := make(chan struct{})
		tag := query.NewTag[int]("row")

		d := query.Define(query.Spec[int, int]{
			GCTime: time.Second,
			Tags: func(i int) []query.Tag {
				close(entered)
				<-release
				return []query.Tag{tag.Of(i)}
			},
		})

		go func() {
			c.Prefetch(t.Context(), d, 1)
			close(done)
		}()
		<-entered
		c.SetOnline(false)
		close(release)
		<-done

		clk.Advance(time.Minute)
		c.InvalidateWhere(d, func(k int) bool {
			t.Fatalf("aborted offline Prefetch leaked entry key=%d past GCTime", k)
			return false
		})
	})
}

func BenchmarkQueryGetSet(b *testing.B) {
	c := query.NewClient()
	defer c.Close()
	type key struct{ ID int64 }
	def := query.Define(query.Spec[key, int64]{
		Name:      "bench",
		StaleTime: time.Minute,
	})
	k := key{ID: 7}
	c.SetData(def, k, 123)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		c.SetData(def, k, 123)
		if v, ok := c.GetData(def, k); !ok || v != 123 {
			b.Fatal("unexpected")
		}
	}
}

func BenchmarkQueryInvalidateTag(b *testing.B) {
	c := query.NewClient()
	defer c.Close()
	tag := query.NewTag[int64]("org")
	def := query.Define(query.Spec[int64, int64]{
		Name:      "bench-tag",
		StaleTime: time.Minute,
		Tags:      func(k int64) []query.Tag { return []query.Tag{tag.Of(k % 10)} },
	})
	for i := range int64(200) {
		c.SetData(def, i, i)
	}
	t := tag.Of(3)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		c.InvalidateTag(t)
	}
}

func BenchmarkQueryEnsureHot(b *testing.B) {
	c := query.NewClient()
	defer c.Close()
	def := query.Define(query.Spec[int64, string]{
		Name:      "hot",
		StaleTime: time.Minute,
	})
	c.SetData(def, 1, "hello")
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		v, err := c.Ensure(ctx, def, 1)
		if err != nil || v != "hello" {
			b.Fatal("unexpected")
		}
	}
}
