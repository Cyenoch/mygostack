package query_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"weak"

	"github.com/Cyenoch/mygostack/query"
	"github.com/egoist/mygo/apptest"
	"github.com/egoist/mygo/ui"
)

var beforeReady, detachedBeforeReady *query.Client

func TestMain(m *testing.M) {
	if runtime.GOOS == "js" {
		os.Exit(m.Run())
	}
	beforeReady = query.NewClient()
	first := beforeReady.AttachApp()
	beforeReady.AttachApp()
	first()
	first()
	detachedBeforeReady = query.NewClient()
	detach := detachedBeforeReady.AttachApp()
	detach()
	code := apptest.Run(m)
	beforeReady.Close()
	detachedBeforeReady.Close()
	os.Exit(code)
}

func TestAttachAppNetworkAtStartup(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("requires the MyGo fake desktop event loop")
	}
	// The fake desktop starts offline. A detached client stays online.
	def := query.Define(query.Spec[int, int]{
		Name:  "connectivity",
		Fetch: func(context.Context, int) (int, error) { return 1, nil },
	})
	if _, err := beforeReady.Ensure(t.Context(), def, 1); !errors.Is(err, query.ErrOffline) {
		t.Fatalf("second pre-run owner lost its attachment: %v", err)
	}
	if _, err := detachedBeforeReady.Ensure(t.Context(), def, 1); err != nil {
		t.Fatalf("detached before ready: %v", err)
	}
	c := query.NewClient()
	defer c.Close()
	detach := c.AttachApp()
	defer detach()
	if _, err := c.Ensure(t.Context(), def, 1); !errors.Is(err, query.ErrOffline) {
		t.Fatalf("attachment after ready: %v", err)
	}
}

func TestAttachAppNilClient(t *testing.T) {
	var c *query.Client
	detach := c.AttachApp()
	detach()
}

func TestAttachAppCloseReleasesClient(t *testing.T) {
	ref := func() weak.Pointer[query.Client] {
		c := query.NewClient()
		c.AttachApp()
		c.Close()
		return weak.Make(c)
	}()
	runtime.GC()
	if ref.Value() != nil {
		t.Fatal("app listeners retained a closed client")
	}
}

func TestAttachAppConcurrentDetachAndClose(t *testing.T) {
	c := query.NewClient()
	detach := c.AttachApp()
	done := make(chan struct{})
	go func() {
		detach()
		close(done)
	}()
	c.Close()
	<-done
	detach()
	c.AttachApp()()
}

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

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for worker")
		panic("unreachable")
	}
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

	defer cancel1()
	defer cancel2()
	first, second := make(chan error, 1), make(chan error, 1)
	var res2Val string
	go func() {
		_, err := c.Ensure(ctx1, def, 10)
		first <- err
	}()
	go func() {
		var err error
		res2Val, err = c.Ensure(ctx2, def, 10)
		second <- err
	}()

	receive(t, started)
	waitUntil(t, func() bool { return c.WaiterCount(def, 10) == 2 })
	cancel1()
	res1Err := receive(t, first)
	if c.WaiterCount(def, 10) != 1 || ctxCancelled.Load() {
		t.Fatal("canceling one waiter killed the shared flight")
	}
	close(release)
	res2Err := receive(t, second)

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
	overwritten := make(chan string, 1)
	go func() {
		v, _ := c.Ensure(t.Context(), defRace, 1)
		overwritten <- v
	}()
	receive(t, started2)
	c.SetData(defRace, 1, "optimistic-local")
	close(release2)
	if v := receive(t, overwritten); v != "optimistic-local" {
		t.Fatalf("waiter received %q", v)
	}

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
	receive(t, started3)
	cancel3()
	if err := receive(t, done3); !errors.Is(err, context.Canceled) {
		t.Fatalf("last waiter: %v", err)
	}
	waitUntil(t, allCancelled.Load)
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
		qRes = query.Use(c, def, page.Get, query.KeepPreviousData())
		query.View(qRes, query.Render[string]{
			Loading: func() {
				loadingMounts.Add(1)
				ui.Text("Loading...")
			},
			Error: func(err error, retry func()) {
				errMounts.Add(1)
				ui.Text("Err:" + err.Error())
			},
			Content: func(data ui.Reader[string]) ui.Element {
				contentMounts.Add(1)
				return ui.Text(data.Get)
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
	if qRes.Phase() != query.PhaseReady || qRes.PeekData() != "page-2" || !tt.HasText("page-2") || contentMounts.Load() != 1 {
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
				query.WithRefetchInterval(time.Second),
				query.WithRefetchOnFocus(true),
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
		receive(t, done)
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
		receive(t, started)
		c.Invalidate(d, 1)
		close(rel)
		receive(t, done)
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
			query.Use(c, d2, func() int { return 1 }, query.WithRefetchOnReconnect(false))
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
			res = query.WithPlaceholder(func() int {
				v, _ := c.GetData(d, 2)
				return v
			}).UseKey(c, d2, 1)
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
		ctx := receive(t, start)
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
			res = query.UseConditional(c, d, func() (int, bool) { return 1, show.Get() }, query.WithRefetchInterval(time.Minute))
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
			query.Use(c2, d2, func() int { return 1 }, query.WithRefetchInterval(time.Second))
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
			query.Use(c, d, func() int { return 1 }, query.WithRefetchInterval(time.Second))
			ui.Text("poll")
		}, 300, 200)
		defer assertTesterClean(t, tt)

		ctx := receive(t, started)
		ensureCh := make(chan error, 1)
		go func() { _, err := c.Ensure(t.Context(), d, 1); ensureCh <- err }()
		waitUntil(t, func() bool { tt.Frame(); return c.WaiterCount(d, 1) == 1 })

		tt.Advance(time.Second)
		if ctx.Err() != nil {
			t.Fatalf("poll cancelled active slow flight: %v", ctx.Err())
		}
		close(release)
		if err := receive(t, ensureCh); err != nil {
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
		receive(t, entered)

		c.EvictUnused()
		c.SetData(d, 1, 20)
		ensureVal := make(chan int, 1)
		go func() {
			v, _ := c.Ensure(t.Context(), d, 1)
			ensureVal <- v
		}()
		receive(t, started)

		close(release)
		receive(t, done)
		gotWaiter := receive(t, ensureVal)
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
		receive(t, entered)
		c.SetOnline(false)
		close(release)
		receive(t, done)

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

func TestBackoffSaturates(t *testing.T) {
	for _, limit := range []time.Duration{time.Minute, 0} {
		d, retry := query.ExponentialBackoff(31, 10*time.Second, limit)(31, nil)
		if limit == 0 {
			limit = 1<<63 - 1
		}
		if !retry || d != limit {
			t.Fatalf("delay = %v, retry = %v, want %v", d, retry, limit)
		}
	}
}

func TestManualClockNeverRewinds(t *testing.T) {
	start := time.Unix(0, 0)
	clock := query.NewManualClock(start)
	clock.AfterFunc(-time.Hour, func() {
		if clock.Now().Before(start) {
			t.Error("negative timer ran in the past")
		}
	})
	clock.AfterFunc(time.Second, func() { clock.Advance(4 * time.Second) })
	clock.Advance(2 * time.Second)
	if elapsed := clock.Now().Sub(start); elapsed != 5*time.Second {
		t.Fatalf("elapsed = %v", elapsed)
	}
}

func TestZeroDefinitionsAreIndependent(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	var a, b query.QueryDef[int, int]
	var other query.QueryDef[int, string]
	c.SetData(&a, 1, 17)
	if _, ok := c.GetData(&b, 1); ok {
		t.Fatal("independent definitions shared a value")
	}
	if _, ok := c.GetData(&other, 1); ok {
		t.Fatal("unrelated value types shared a bucket")
	}
}

func TestNewClientRejectsAmbiguousOptions(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("extra config silently ignored")
		}
	}()
	query.NewClient(query.ClientOptions{}, query.ClientOptions{DefaultRetry: query.NoRetry()})
}

func TestOfflineEnsureSkipsPausedRetry(t *testing.T) {
	clock := query.NewManualClock(time.Unix(0, 0))
	c := query.NewClient(query.ClientOptions{Clock: clock})
	defer c.Close()
	var calls atomic.Int32
	d := query.Define(query.Spec[int, int]{StaleTime: time.Hour, Fetch: func(context.Context, int) (int, error) {
		if calls.Add(1) == 1 {
			return 0, errors.New("transient")
		}
		return 7, nil
	}})
	c.Prefetch(nil, d, 1)
	waitUntil(t, func() bool { return clock.Pending() == 1 })
	c.SetOnline(false)
	clock.Advance(time.Second)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := c.Ensure(ctx, d, 1); !errors.Is(err, query.ErrOffline) {
		t.Fatalf("paused retry: %v", err)
	}
	c.SetData(d, 2, 22)
	if v, err := c.Ensure(ctx, d, 2); err != nil || v != 22 {
		t.Fatalf("offline hit: %d, %v", v, err)
	}
	c.SetOnline(true)
	waitUntil(t, func() bool { v, _ := c.GetData(d, 1); return v == 7 })
}

func TestCanceledPrefetchSkipsWork(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var tagged []int
	d := query.Define(query.Spec[int, int]{Tags: func(k int) []query.Tag {
		tagged = append(tagged, k)
		cancel()
		return nil
	}})
	c.Prefetch(ctx, d, 1)
	c.Prefetch(ctx, d, 2)
	if len(tagged) != 1 || tagged[0] != 1 {
		t.Errorf("Tags called for %v", tagged)
	}
	c.InvalidateWhere(d, func(k int) bool { t.Errorf("canceled key %d entered cache", k); return false })
}

func TestFetchProgrammingErrorsAreTerminal(t *testing.T) {
	cause := errors.New("bad fetch")
	for name, spec := range map[string]query.Spec[int, int]{
		"missing": {},
		"fetch":   {Fetch: func(context.Context, int) (int, error) { panic(cause) }},
		"retry":   {Fetch: func(context.Context, int) (int, error) { return 0, cause }, Retry: func(int, error) (time.Duration, bool) { panic(cause) }},
		"equal":   {Fetch: func(context.Context, int) (int, error) { return 2, nil }, Equal: func(int, int) bool { panic(cause) }},
	} {
		t.Run(name, func(t *testing.T) {
			var retries atomic.Int32
			c := query.NewClient(query.ClientOptions{DefaultRetry: func(int, error) (time.Duration, bool) {
				retries.Add(1)
				return 0, false
			}})
			defer c.Close()
			d := query.Define(spec)
			c.SetData(d, 1, 1)
			_, err := c.Ensure(t.Context(), d, 1)
			if err == nil || retries.Load() != 0 {
				t.Fatalf("err = %v, retries = %d", err, retries.Load())
			}
			var p *ui.PanicError
			if name != "missing" && (!errors.As(err, &p) || !errors.Is(err, cause) || len(p.Stack) == 0) {
				t.Fatalf("lost panic context: %v", err)
			}
			if v, ok := c.GetData(d, 1); !ok || v != 1 {
				t.Fatal("failed fetch replaced stale data")
			}
		})
	}
}

func TestViewTracksLatestFailure(t *testing.T) {
	c := query.NewClient(query.ClientOptions{DefaultRetry: query.NoRetry()})
	defer c.Close()
	var n atomic.Int32
	d := query.Define(query.Spec[int, int]{Fetch: func(context.Context, int) (int, error) {
		return 0, fmt.Errorf("failure-%d", n.Add(1))
	}})
	var q *query.Result[int]
	tt := ui.NewTester(func() {
		q = query.Use(c, d, nil)
		query.View(q, query.Render[int]{Error: func(err error, _ func()) { ui.Text(err.Error()) }})
	}, 300, 200)
	defer assertTesterClean(t, tt)
	waitUntil(t, func() bool { tt.Frame(); return tt.HasText("failure-1") })
	if _, err := c.Ensure(t.Context(), d, 0); err == nil || err.Error() != "failure-2" {
		t.Fatalf("second failure = %v", err)
	}
	tt.Frame()
	if !tt.HasText("failure-2") {
		t.Fatalf("error = %v, rendered %v", q.PeekErr(), tt.Texts())
	}
}

func TestViewHidesIdleLoading(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	d := query.Define(query.Spec[int, int]{Fetch: func(ctx context.Context, _ int) (int, error) {
		<-ctx.Done()
		return 0, ctx.Err()
	}})
	enabled := ui.NewSignal(false)
	var q *query.Result[int]
	tt := ui.NewTester(func() {
		q = query.UseConditional(c, d, func() (int, bool) { return 1, enabled.Get() }, query.WithRefetchOnReconnect(false))
		query.View(q, query.Render[int]{Loading: func() { ui.Text("loading") }})
	}, 300, 200)
	defer assertTesterClean(t, tt)
	check := func(status query.FetchStatus) {
		t.Helper()
		tt.Frame()
		if q.FetchStatus() != status || tt.HasText("loading") != (status != query.FetchIdle) {
			t.Fatalf("fetch = %v, want %v, texts = %v", q.FetchStatus(), status, tt.Texts())
		}
	}
	check(query.FetchIdle)
	c.SetOnline(false)
	enabled.Set(true)
	check(query.FetchPaused)
	c.SetOnline(true)
	check(query.FetchIdle)
	q.Refetch()
	check(query.FetchFetching)
	c.Cancel(d, 1)
	check(query.FetchIdle)
}

func TestPlaceholderMountAndSameKeyRefresh(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	c.SetOnline(false)
	d := query.Define(query.Spec[int, int]{})
	keys, placeholders, value := 0, 0, 1
	var q *query.Result[int]
	tt := ui.NewTester(func() {
		q = query.WithPlaceholder(func() int {
			placeholders++
			return value
		}).Use(c, d, func() int { keys++; return 1 })
		ui.Text(func() string { return fmt.Sprint(q.Data()) })
	}, 300, 200)
	defer assertTesterClean(t, tt)
	tt.Frame()
	if keys != 1 || placeholders != 1 || q.PeekData() != 1 {
		t.Errorf("mount evaluated key %d times and placeholder %d times", keys, placeholders)
	}
	value = 2
	q.Refetch()
	tt.Frame()
	if q.PeekData() != 2 || !q.IsPlaceholder() {
		t.Fatalf("same-key placeholder = %v", q.PeekData())
	}
}

func TestDefinitionPlaceholderAndOverrides(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	c.SetOnline(false)
	base := query.Define(query.Spec[int, string]{})
	d := base.WithPlaceholder(func() string { return "default" })
	override := query.WithPlaceholder(func() string { return "local" })
	key := func() int { return 1 }
	enabled := func() (int, bool) { return 1, true }
	var defaults, overrides, pending []*query.Result[string]
	tt := ui.NewTester(func() {
		defaults = []*query.Result[string]{query.UseKey(c, d, 1), query.Use(c, d, key), query.UseConditional(c, d, enabled)}
		overrides = []*query.Result[string]{override.UseKey(c, d, 1), override.Use(c, d, key), override.UseConditional(c, d, enabled)}
		pending = []*query.Result[string]{query.UseKey(c, base, 1), query.UseConditional(c, d, nil), query.WithPlaceholder[string](nil).UseKey(c, d, 1)}
	}, 300, 200)
	defer assertTesterClean(t, tt)
	for want, group := range map[string][]*query.Result[string]{"default": defaults, "local": overrides} {
		for i, q := range group {
			if q.Phase() != query.PhasePlaceholder || q.PeekData() != want {
				t.Errorf("subscription %d: got %q (%v), want %q", i, q.PeekData(), q.Phase(), want)
			}
		}
	}
	for _, q := range pending {
		if q.HasData() || q.Phase() != query.PhaseLoading {
			t.Errorf("unexpected fallback %q (%v)", q.PeekData(), q.Phase())
		}
	}
	if _, ok := c.GetData(d, 1); ok {
		t.Fatal("placeholder entered the shared cache")
	}
}

func TestPollingStopsOnMeteredAndHiddenWindows(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	d := query.Define(query.Spec[int, string]{StaleTime: time.Hour})
	c.SetData(d, 1, "warm")
	tt := ui.NewTester(func() {
		q := query.UseKey(c, d, 1, query.WithRefetchInterval(time.Second), query.WithPauseOnMetered(true))
		ui.Text(q.Data)
	}, 300, 200)
	defer assertTesterClean(t, tt)
	check := func(want int) {
		t.Helper()
		tt.Frame()
		if tt.Timers() != want || !tt.HasText("warm") {
			t.Fatalf("timers = %d, want %d, texts = %v", tt.Timers(), want, tt.Texts())
		}
	}
	check(1)
	c.SetMetered(true)
	check(0)
	tt.Advance(time.Minute)
	check(0)
	c.SetMetered(false)
	check(1)
	tt.SetWindowHidden(true)
	check(0)
	tt.SetWindowHidden(false)
	check(1)
}

func TestSeedIfAbsentPreservesFreshness(t *testing.T) {
	clock := query.NewManualClock(time.Unix(1000, 0))
	c := query.NewClient(query.ClientOptions{Clock: clock})
	defer c.Close()
	var calls atomic.Int32
	d := query.Define(query.Spec[int, string]{
		StaleTime: time.Minute,
		Fetch: func(context.Context, int) (string, error) {
			calls.Add(1)
			return "server", nil
		},
	})
	if !c.SeedIfAbsent(d, 1, "disk", clock.Now().Add(-45*time.Second)) {
		t.Fatal("fresh snapshot rejected")
	}
	var q *query.Result[string]
	tt := ui.NewTester(func() { q = query.UseKey(c, d, 1) }, 300, 200)
	defer assertTesterClean(t, tt)
	if q.Phase() != query.PhaseReady || q.PeekData() != "disk" {
		t.Fatalf("mount: %q (%s)", q.PeekData(), q.Phase())
	}
	clock.Advance(14 * time.Second)
	if c.SeedIfAbsent(d, 1, "replacement", clock.Now()) {
		t.Fatal("second seed replaced existing data")
	}
	if v, err := c.Ensure(t.Context(), d, 1); err != nil || v != "disk" || calls.Load() != 0 {
		t.Fatalf("fresh: %q, %v, fetches=%d", v, err, calls.Load())
	}
	clock.Advance(time.Second)
	if v, err := c.Ensure(t.Context(), d, 1); err != nil || v != "server" || calls.Load() != 1 {
		t.Fatalf("expired: %q, %v, fetches=%d", v, err, calls.Load())
	}
}

func TestSeedIfAbsentStaleRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		cause := errors.New("refresh failed")
		release := make(chan struct{})
		var calls atomic.Int32
		d := query.Define(query.Spec[int, string]{
			StaleTime: time.Minute,
			Retry:     query.NoRetry(),
			Fetch: func(context.Context, int) (string, error) {
				calls.Add(1)
				<-release
				return "", cause
			},
		})
		if !c.SeedIfAbsent(d, 1, "disk", time.Now().Add(-2*time.Minute)) {
			t.Fatal("stale snapshot rejected")
		}
		synctest.Wait()
		if calls.Load() != 0 {
			t.Error("seeding started a fetch before subscription")
		}
		var results [2]*query.Result[string]
		tt := ui.NewTester(func() {
			for i := range results {
				results[i] = query.UseKey(c, d, 1)
			}
		}, 300, 200)
		defer assertTesterClean(t, tt)
		for _, q := range results {
			if q.Phase() != query.PhaseRefreshing || q.PeekData() != "disk" {
				t.Errorf("mount: %q (%s)", q.PeekData(), q.Phase())
			}
		}
		close(release)
		synctest.Wait()
		tt.Frame()
		if calls.Load() != 1 {
			t.Fatalf("expected one shared refresh, got %d", calls.Load())
		}
		for _, q := range results {
			if q.Phase() != query.PhaseStaleError || q.PeekData() != "disk" || q.PeekErr() != cause {
				t.Fatalf("after failure: %q (%s), %v", q.PeekData(), q.Phase(), q.PeekErr())
			}
		}
	})
}

func TestSeedIfAbsentRecoversObservedError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		d := query.Define(query.Spec[int, string]{
			StaleTime: time.Minute,
			Retry:     query.NoRetry(),
			Fetch:     func(context.Context, int) (string, error) { return "", errors.New("unavailable") },
		})
		var q *query.Result[string]
		tt := ui.NewTester(func() { q = query.UseKey(c, d, 1) }, 300, 200)
		defer assertTesterClean(t, tt)
		synctest.Wait()
		tt.Frame()
		if q.Phase() != query.PhaseError || !c.SeedIfAbsent(d, 1, "disk", time.Now()) {
			t.Fatalf("failed to seed after initial error, phase=%s", q.Phase())
		}
		tt.Frame()
		if q.Phase() != query.PhaseReady || q.PeekData() != "disk" || q.PeekErr() != nil {
			t.Fatalf("after seed: %q (%s), %v", q.PeekData(), q.Phase(), q.PeekErr())
		}
	})
}

func TestSeedIfAbsentRejectsInvalidInput(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	d := query.Define(query.Spec[int, int]{})
	if c.SeedIfAbsent(d, 1, 1, time.Time{}) {
		t.Fatal("accepted zero timestamp")
	}
	if (*query.Client)(nil).SeedIfAbsent(d, 1, 1, time.Now()) || c.SeedIfAbsent(nil, 1, 1, time.Now()) {
		t.Fatal("accepted nil client or definition")
	}
	if _, ok := c.GetData(d, 1); ok {
		t.Fatal("invalid snapshot entered cache")
	}
	c.Close()
	if c.SeedIfAbsent(d, 1, 1, time.Now()) {
		t.Fatal("closed client accepted seed")
	}
}

func TestSeedIfAbsentClampsFutureTimestamp(t *testing.T) {
	clock := query.NewManualClock(time.Unix(1000, 0))
	c := query.NewClient(query.ClientOptions{Clock: clock, DefaultStaleTime: time.Minute})
	defer c.Close()
	c.SetOnline(false)
	d := query.Define(query.Spec[int, int]{})
	if !c.SeedIfAbsent(d, 1, 0, clock.Now().Add(time.Hour)) {
		t.Fatal("future snapshot rejected")
	}
	clock.Advance(59 * time.Second)
	if v, err := c.Ensure(t.Context(), d, 1); err != nil || v != 0 {
		t.Fatalf("fresh zero value: %d, %v", v, err)
	}
	clock.Advance(time.Second)
	if _, err := c.Ensure(t.Context(), d, 1); err != query.ErrOffline {
		t.Fatalf("expected offline miss at expiry, got %v", err)
	}
}

func TestSeedIfAbsentDuringFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		release := make(chan struct{})
		d := query.Define(query.Spec[int, string]{
			Fetch: func(ctx context.Context, _ int) (string, error) {
				<-release
				return "server", ctx.Err()
			},
		})
		go func() {
			if v, err := c.Ensure(t.Context(), d, 1); err != nil || v != "server" {
				t.Errorf("fetch interrupted: %q, %v", v, err)
			}
		}()
		synctest.Wait()
		if c.SeedIfAbsent(d, 1, "disk", time.Now()) {
			t.Error("seed accepted during fetch")
		}
		close(release)
		synctest.Wait()
		if v, ok := c.GetData(d, 1); !ok || v != "server" {
			t.Fatalf("cached after fetch: %q, %v", v, ok)
		}
	})
}

func TestSeedIfAbsentNetworkWinsDuringTags(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	entered, release := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	d := query.Define(query.Spec[int, string]{
		Tags: func(int) []query.Tag {
			if !first.Swap(true) {
				close(entered)
				<-release
			}
			return nil
		},
		Fetch: func(context.Context, int) (string, error) { return "server", nil },
	})
	seeded := make(chan bool, 1)
	go func() { seeded <- c.SeedIfAbsent(d, 1, "disk", time.Now()) }()
	receive(t, entered)
	v, err := c.Ensure(t.Context(), d, 1)
	close(release)
	if err != nil || v != "server" || receive(t, seeded) {
		t.Fatalf("network write lost during tag lookup: %q, %v", v, err)
	}
	if got, ok := c.GetData(d, 1); !ok || got != "server" {
		t.Fatalf("cached after late seed: %q, %v", got, ok)
	}
}

func TestSeedIfAbsentTagsAndGC(t *testing.T) {
	clock := query.NewManualClock(time.Unix(1000, 0))
	c := query.NewClient(query.ClientOptions{Clock: clock})
	defer c.Close()
	tag := query.NewTag[int]("org")
	d := query.Define(query.Spec[int, int]{
		StaleTime: time.Hour,
		GCTime:    time.Minute,
		Tags:      func(k int) []query.Tag { return []query.Tag{tag.Of(k)} },
		Fetch:     func(context.Context, int) (int, error) { return 10, nil },
	})
	if !c.SeedIfAbsent(d, 1, 1, clock.Now()) || !c.SeedIfAbsent(d, 2, 2, clock.Now()) {
		t.Fatal("seed rejected")
	}
	clock.Advance(30 * time.Second)
	c.InvalidateTag(tag.Of(1))
	if v, err := c.Ensure(t.Context(), d, 1); err != nil || v != 10 {
		t.Fatalf("tagged seed after invalidation: %d, %v", v, err)
	}
	clock.Advance(30 * time.Second)
	if _, ok := c.GetData(d, 2); ok {
		t.Fatal("unobserved seed survived GCTime")
	}
	if !c.SeedIfAbsent(d, 2, 3, clock.Now()) {
		t.Fatal("could not reseed evicted key")
	}
	c.EvictUnused()
	if _, ok := c.GetData(d, 2); ok {
		t.Fatal("unobserved seed survived EvictUnused")
	}
}

func TestSetDataRollbackRestoresFreshness(t *testing.T) {
	clock := query.NewManualClock(time.Time{})
	c := query.NewClient(query.ClientOptions{Clock: clock})
	defer c.Close()
	d := query.Define(query.Spec[int, int]{StaleTime: time.Minute})
	c.SetOnline(false)
	c.SetData(d, 1, 0)
	clock.Advance(45 * time.Second)
	undo := c.SetDataRollback(d, 1, 2)
	undo()
	if v, err := c.Ensure(t.Context(), d, 1); err != nil || v != 0 {
		t.Fatalf("expected fresh zero value, got %d, %v", v, err)
	}
	clock.Advance(15 * time.Second)
	if _, err := c.Ensure(t.Context(), d, 1); err != query.ErrOffline {
		t.Fatalf("rollback extended freshness: %v", err)
	}
	c.SetData(d, 1, 3)
	c.Invalidate(d, 1)
	c.SetDataRollback(d, 1, 4)()
	if _, err := c.Ensure(t.Context(), d, 1); err != query.ErrOffline {
		t.Fatalf("rollback lost invalidation: %v", err)
	}
}

func TestSetDataRollbackMissing(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	d := query.Define(query.Spec[int, string]{})
	undo := c.SetDataRollback(d, 1, "new")
	undo()
	c.InvalidateWhere(d, func(k int) bool {
		t.Fatalf("synthetic key %d survived rollback", k)
		return false
	})
	c.SetOnline(false)
	key := ui.NewSignal(1)
	var q *query.Result[string]
	tt := ui.NewTester(func() { q = query.Use(c, d, key.Get, query.KeepPreviousData()) }, 300, 200)
	defer assertTesterClean(t, tt)
	undo = c.SetDataRollback(d, 1, "draft")
	tt.Frame()
	if q.PeekData() != "draft" || q.Phase() != query.PhaseReady {
		t.Fatalf("optimistic result = %q (%v)", q.PeekData(), q.Phase())
	}
	undo()
	tt.Frame()
	if _, ok := c.GetData(d, 1); ok || q.HasData() || q.Phase() != query.PhaseLoading {
		t.Fatalf("missing key after rollback: cached=%v, result=%q (%v)", ok, q.PeekData(), q.Phase())
	}
	if q.FetchStatus() != query.FetchPaused {
		t.Fatalf("offline rollback: %v", q.FetchStatus())
	}
	key.Set(2)
	tt.Frame()
	c.SetData(d, 1, "published")
	key.Set(3)
	tt.Frame()
	if q.HasData() {
		t.Fatalf("rolled-back value resurfaced on key change: %q", q.PeekData())
	}
	key.Set(1)
	tt.Frame()
	if q.PeekData() != "published" {
		t.Fatal("rollback detached the subscriber")
	}
}

func TestSetDataRollbackRestartsObservedLoad(t *testing.T) {
	for _, mode := range []string{"initial", "equal refresh", "mount after write"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := query.NewClient()
				defer c.Close()
				var calls int
				d := query.Define(query.Spec[int, string]{
					StaleTime: time.Hour,
					Equal:     func(a, b string) bool { return a == b },
					Fetch: func(ctx context.Context, _ int) (string, error) {
						calls++
						if calls == 1 && mode != "mount after write" {
							<-ctx.Done()
							return "", ctx.Err()
						}
						return "server", nil
					},
				})
				var undo func()
				if mode == "mount after write" {
					undo = c.SetDataRollback(d, 1, "draft")
				} else if mode == "equal refresh" {
					c.SetData(d, 1, "draft")
				}
				var q *query.Result[string]
				tt := ui.NewTester(func() { q = query.UseKey(c, d, 1) }, 300, 200)
				defer assertTesterClean(t, tt)
				if mode == "equal refresh" {
					q.Refetch()
					tt.Frame()
				}
				synctest.Wait()
				if undo == nil {
					undo = c.SetDataRollback(d, 1, "draft")
				}
				undo()
				synctest.Wait()
				tt.Frame()
				if q.PeekData() != "server" || q.Phase() != query.PhaseReady {
					t.Fatalf("after rollback: %q (%s), fetches=%d", q.PeekData(), q.Phase(), calls)
				}
			})
		})
	}
}

func TestSetDataRollbackRefreshesStaleLateMount(t *testing.T) {
	for _, mode := range []string{"invalidated", "expired"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := query.NewClient()
				defer c.Close()
				var calls int
				d := query.Define(query.Spec[int, string]{
					StaleTime: time.Minute,
					Fetch: func(context.Context, int) (string, error) {
						calls++
						return "server", nil
					},
				})
				c.SetData(d, 1, "original")
				if mode == "invalidated" {
					c.Invalidate(d, 1)
				} else {
					time.Sleep(time.Minute)
				}
				undo := c.SetDataRollback(d, 1, "draft")
				var q *query.Result[string]
				tt := ui.NewTester(func() { q = query.UseKey(c, d, 1) }, 300, 200)
				defer assertTesterClean(t, tt)
				if q.PeekData() != "draft" || q.Phase() != query.PhaseReady {
					t.Fatalf("mounted on %q (%s)", q.PeekData(), q.Phase())
				}
				undo()
				synctest.Wait()
				tt.Frame()
				if calls != 1 || q.PeekData() != "server" || q.Phase() != query.PhaseReady {
					t.Fatalf("after rollback: %q (%s), fetches=%d", q.PeekData(), q.Phase(), calls)
				}
			})
		})
	}
}

func TestSetDataRollbackKeepsAlreadyPublishedPreviousKey(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	c.SetOnline(false)
	d := query.Define(query.Spec[int, string]{Equal: func(a, b string) bool { return a == b }})
	c.SetData(d, 1, "original")
	key := ui.NewSignal(1)
	var q *query.Result[string]
	tt := ui.NewTester(func() { q = query.Use(c, d, key.Get, query.KeepPreviousData()) }, 300, 200)
	defer assertTesterClean(t, tt)
	key.Set(2)
	tt.Frame()
	c.SetDataRollback(d, 1, "original")()
	tt.Frame()
	if q.PeekData() != "original" || !q.IsPlaceholder() {
		t.Fatalf("lost previous value after equal write: %q (%s)", q.PeekData(), q.Phase())
	}
}

func TestSetDataRollbackWhileShowingPreviousKey(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	c.SetOnline(false)
	d := query.Define(query.Spec[int, string]{}).WithPlaceholder(func() string { return "waiting" })
	c.SetData(d, 1, "original")
	key := ui.NewSignal(1)
	var q *query.Result[string]
	tt := ui.NewTester(func() { q = query.Use(c, d, key.Get, query.KeepPreviousData()) }, 300, 200)
	defer assertTesterClean(t, tt)
	undo := c.SetDataRollback(d, 1, "draft")
	tt.Frame()
	key.Set(2)
	tt.Frame()
	if q.PeekData() != "draft" || !q.IsPlaceholder() {
		t.Fatalf("previous key: %q (%s)", q.PeekData(), q.Phase())
	}
	undo()
	tt.Frame()
	if q.PeekData() != "waiting" || !q.IsPlaceholder() {
		t.Fatalf("after rollback: %q (%s)", q.PeekData(), q.Phase())
	}
}

func TestSetDataRollbackUnobservedError(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	cause := errors.New("unavailable")
	d := query.Define(query.Spec[int, int]{
		Retry: query.NoRetry(),
		Fetch: func(context.Context, int) (int, error) { return 0, cause },
	})
	if _, err := c.Ensure(t.Context(), d, 1); err != cause {
		t.Fatal(err)
	}
	c.SetDataRollback(d, 1, 42)()
	var q *query.Result[int]
	tt := ui.NewTester(func() { q = query.UseKey(c.WithActive(ui.NewSignal(false)), d, 1) }, 300, 200)
	defer assertTesterClean(t, tt)
	if q.PeekErr() != cause || q.HasData() || q.Phase() != query.PhaseError {
		t.Fatalf("after rollback: %v (%s)", q.PeekErr(), q.Phase())
	}
}

func TestSetDataRollbackRestoresFailedRefreshOnce(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	cause := errors.New("refresh failed")
	d := query.Define(query.Spec[int, int]{
		Retry: query.NoRetry(),
		Fetch: func(context.Context, int) (int, error) { return 0, cause },
	})
	c.SetData(d, 1, 1)
	if _, err := c.Ensure(t.Context(), d, 1); err != cause {
		t.Fatal(err)
	}
	var q *query.Result[int]
	var seen []int
	tt := ui.NewTester(func() {
		q = query.UseKey(c.WithActive(ui.NewSignal(false)), d, 1)
		ui.Effect(func() { seen = append(seen, q.Data()) })
	}, 300, 200)
	defer assertTesterClean(t, tt)
	undo := c.SetDataRollback(d, 1, 2)
	tt.Frame()
	undo()
	tt.Frame()
	undo()
	tt.Frame()
	if q.PeekErr() != cause || q.Phase() != query.PhaseStaleError || fmt.Sprint(seen) != "[1 2 1]" {
		t.Fatalf("published %v, phase=%v, err=%v", seen, q.Phase(), q.PeekErr())
	}
}

func TestSetDataRollbackPreservesNewerWrites(t *testing.T) {
	d := query.Define(query.Spec[int, int]{
		Equal: func(a, b int) bool { return a == b },
		Fetch: func(_ context.Context, k int) (int, error) { return k, nil },
	})
	for _, op := range []string{"SetData", "Fetch", "EqualFetch", "Invalidate", "EvictUnused", "GC", "Close"} {
		t.Run(op, func(t *testing.T) {
			clock := query.NewManualClock(time.Time{})
			c := query.NewClient(query.ClientOptions{Clock: clock, DefaultGCTime: time.Minute})
			defer c.Close()
			key := 3
			if op == "EqualFetch" {
				key = 2
			}
			c.SetData(d, key, 1)
			undo := c.SetDataRollback(d, key, 2)
			want := key
			switch op {
			case "SetData":
				c.SetData(d, key, want)
			case "Fetch", "EqualFetch":
				if _, err := c.Ensure(t.Context(), d, key); err != nil {
					t.Fatal(err)
				}
			case "Invalidate":
				c.Invalidate(d, key)
				want = 2
			case "EvictUnused", "GC":
				if op == "GC" {
					clock.Advance(time.Minute)
				} else {
					c.EvictUnused()
				}
				c.SetData(d, key, 1)
				c.SetData(d, key, want)
			case "Close":
				c.Close()
				c.SetDataRollback(d, key, 4)()
				undo()
				if _, ok := c.GetData(d, key); ok {
					t.Fatal("closed client retained data")
				}
				return
			}
			undo()
			if v, ok := c.GetData(d, key); !ok || v != want {
				t.Fatalf("after rollback: %d, %v", v, ok)
			}
		})
	}
}

func TestSetDataRollbackConcurrentUndoDuringFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		release := make(chan struct{})
		d := query.Define(query.Spec[int, int]{
			Fetch: func(context.Context, int) (int, error) { <-release; return 2, nil },
			Equal: func(a, b int) bool { return a == b },
		})
		c.SetData(d, 1, 1)
		undo := c.SetDataRollback(d, 1, 2)
		done := make(chan error, 1)
		go func() { _, err := c.Ensure(t.Context(), d, 1); done <- err }()
		synctest.Wait()
		go undo()
		go undo()
		synctest.Wait()
		if v, ok := c.GetData(d, 1); !ok || v != 1 {
			t.Fatalf("while refreshing: %d, %v", v, ok)
		}
		close(release)
		if err := receive(t, done); err != nil {
			t.Fatal(err)
		}
		undo()
		if v, ok := c.GetData(d, 1); !ok || v != 2 {
			t.Fatalf("lost successful fetch: %d, %v", v, ok)
		}
	})
}

func TestSetDataRollbackSnapshotsAtCommit(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	entered, release := make(chan struct{}), make(chan struct{})
	d := query.Define(query.Spec[int, int]{Equal: func(a, b int) bool {
		if a == 1 && b == 3 {
			close(entered)
			<-release
		}
		return a == b
	}})
	c.SetData(d, 1, 1)
	ready := make(chan func(), 1)
	go func() { ready <- c.SetDataRollback(d, 1, 3) }()
	receive(t, entered)
	c.SetData(d, 1, 2)
	close(release)
	undo := receive(t, ready)
	undo()
	if v, ok := c.GetData(d, 1); !ok || v != 2 {
		t.Fatalf("lost write during Equal: %d, %v", v, ok)
	}
}

func TestSetDataRollbackInvalidKey(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	d := query.Define(query.Spec[any, int]{})
	(*query.Client)(nil).SetDataRollback(d, any(1), 1)()
	c.SetDataRollback(d, any(math.NaN()), 1)()
	c.SetDataRollback(d, any([]int{1}), 1)()
	c.InvalidateWhere(d, func(k any) bool {
		t.Fatalf("invalid key entered cache: %v", k)
		return false
	})
}

func TestMutationRollbackAndInvalidation(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	tag := query.NewTag[int]("note").Of(1)
	d := query.Define(query.Spec[int, string]{
		StaleTime: time.Hour,
		Tags:      func(int) []query.Tag { return []query.Tag{tag} },
		Fetch:     func(context.Context, int) (string, error) { return "server", nil },
	})
	c.SetData(d, 1, "original")
	failure := errors.New("save failed")
	gate := make(chan error, 1)
	var m *query.Mutation[string, int]
	var events []string
	tt := ui.NewTester(func() {
		q := query.UseKey(c, d, 1)
		ui.Text(q.Data)
		m = query.UseMutation(c, func(ctx context.Context, s string) (int, error) {
			select {
			case err := <-gate:
				return len(s), err
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		}).OnMutate(func(s string) (func(), error) {
			return c.SetDataRollback(d, 1, s), nil
		}).OnError(func(err error, s string) {
			v, _ := c.GetData(d, 1)
			events = append(events, fmt.Sprintf("%s/%v/%s", s, err, v))
		}).OnSuccess(func(n int, s string) {
			events = append(events, fmt.Sprintf("%s/%d", s, n))
			c.InvalidateTag(tag)
		}).OnSettled(func(_ int, _ error, s string) { events = append(events, "settled "+s) })
		ui.Show(m.Pending().Get, func() { ui.Text("saving") })
	}, 300, 200)
	defer assertTesterClean(t, tt)
	if m.Phase().Peek() != query.MutationIdle {
		t.Fatal("expected idle mutation")
	}
	m.Mutate("bad")
	tt.Frame()
	if !tt.HasText("bad") || !tt.HasText("saving") || !m.IsPending() || m.Phase().Peek() != query.MutationPending {
		t.Fatalf("optimistic UI: %v", tt.Texts())
	}
	gate <- failure
	waitUntil(t, func() bool { tt.Frame(); return m.Phase().Peek() == query.MutationError && tt.HasText("original") })
	if m.IsPending() || !errors.Is(m.PeekErr(), failure) || m.Err().Peek() != failure {
		t.Fatalf("failed mutation: %v", m.PeekErr())
	}
	m.Reset()
	if m.Phase().Peek() != query.MutationIdle || m.PeekErr() != nil {
		t.Fatal("reset retained the failure")
	}
	gate <- nil
	done := make(chan error, 1)
	go func() {
		n, err := m.MutateAsync(t.Context(), "good")
		if err == nil && n != 4 {
			err = fmt.Errorf("unexpected output %d", n)
		}
		done <- err
	}()
	waitUntil(t, func() bool { tt.Frame(); return len(done) == 1 && tt.HasText("server") })
	if err := <-done; err != nil || m.Phase().Peek() != query.MutationSuccess || m.Data().Peek() != 4 {
		t.Fatalf("unexpected result: %v, %d", err, m.Data().Peek())
	}
	if got := fmt.Sprint(events); got != "[bad/save failed/original settled bad good/4 settled good]" {
		t.Fatalf("events: %s", got)
	}
}

func TestMutationPanicAndRejectedPreparation(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	cause := errors.New("write failed")
	var rollbacks, settled int
	var calls atomic.Int32
	var m *query.Mutation[int, int]
	tt := ui.NewTester(func() {
		m = query.UseMutation(c, func(context.Context, int) (int, error) {
			calls.Add(1)
			panic(cause)
		}).OnMutate(func(i int) (func(), error) {
			undo := func() { rollbacks++ }
			if i == 0 {
				return undo, cause
			}
			return undo, nil
		}).OnSettled(func(int, error, int) { settled++ })
	}, 300, 200)
	defer assertTesterClean(t, tt)
	m.Mutate(0)
	if m.PeekErr() != cause || calls.Load() != 0 || rollbacks != 1 || settled != 1 {
		t.Fatal("rejected optimistic update did not settle immediately")
	}
	m.Mutate(1)
	waitUntil(t, func() bool { tt.Frame(); return !m.IsPending() })
	var p *ui.PanicError
	if !errors.As(m.PeekErr(), &p) || len(p.Stack) == 0 || !errors.Is(p, cause) || rollbacks != 2 || settled != 2 {
		t.Fatalf("panic = %v, rollbacks = %d, settled = %d", m.PeekErr(), rollbacks, settled)
	}
}

func TestMutationOwnerDisposalAndConcurrentSubmission(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	show := ui.NewSignal(true)
	started := make(chan context.Context, 1)
	finished := make(chan struct{})
	var m *query.Mutation[int, int]
	var rollbacks, settled int
	var owner, prepared *ui.Context
	tt := ui.NewTester(func() {
		ui.Show(show.Get, func() {
			owner = ui.Current()
			m = query.UseMutation(c, func(ctx context.Context, i int) (int, error) {
				started <- ctx
				<-ctx.Done()
				close(finished)
				return i, nil
			}).OnMutate(func(int) (func(), error) {
				prepared = ui.Current()
				return func() { rollbacks++ }, nil
			}).OnSettled(func(int, error, int) { settled++ })
		})
	}, 300, 200)
	defer assertTesterClean(t, tt)
	other := ui.NewTester(func() {
		query.UseMutation(c, func(context.Context, int) (int, error) { return 1, nil })
	}, 300, 200)
	defer assertTesterClean(t, other)
	first := make(chan error, 1)
	go func() { _, err := m.MutateAsync(t.Context(), 1); first <- err }()
	waitUntil(t, func() bool { other.Frame(); tt.Frame(); return len(started) == 1 })
	ctx := receive(t, started)
	if prepared != owner {
		t.Fatal("prepared in the wrong window")
	}
	second := make(chan error, 1)
	go func() { _, err := m.MutateAsync(t.Context(), 2); second <- err }()
	waitUntil(t, func() bool { tt.Frame(); return len(second) == 1 })
	if err := receive(t, second); err != query.ErrMutationPending {
		t.Fatalf("concurrent submission: %v", err)
	}
	show.Set(false)
	tt.Frame()
	receive(t, finished)
	if err := receive(t, first); err != context.Canceled || ctx.Err() != context.Canceled {
		t.Fatalf("disposed write: %v, worker: %v", err, ctx.Err())
	}
	other.Frame()
	if rollbacks != 1 || settled != 0 || m.PeekErr() != nil {
		t.Fatalf("owner disposal: rollbacks = %d, settled = %d", rollbacks, settled)
	}
}

func TestActiveWindowFocusThrottle(t *testing.T) {
	clock := query.NewManualClock(time.Time{})
	c := query.NewClient(query.ClientOptions{Clock: clock, FocusThrottle: time.Second})
	defer c.Close()
	var calls atomic.Int32
	d := query.Define(query.Spec[int, int]{Fetch: func(context.Context, int) (int, error) {
		return int(calls.Add(1)), nil
	}})
	var q *query.Result[int]
	tt := ui.NewTester(func() { q = query.UseKey(c, d, 1) }, 300, 200)
	defer assertTesterClean(t, tt)
	focus := func() { tt.SetWindowActive(false); tt.SetWindowActive(true) }
	waitUntil(t, func() bool { tt.Frame(); return q.PeekData() == 1 })
	focus()
	waitUntil(t, func() bool { tt.Frame(); return q.PeekData() == 2 })
	focus()
	if q.FetchStatus() != query.FetchIdle || q.PeekData() != 2 {
		t.Fatal("focus within throttle window refreshed the query")
	}
	clock.Advance(time.Second)
	focus()
	waitUntil(t, func() bool { tt.Frame(); return q.PeekData() == 3 })
}

func TestHotCachePublishesFirstValueWithoutComparingZero(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	d := query.Define(query.Spec[int, *int]{StaleTime: time.Hour, Equal: func(a, b *int) bool { return *a == *b }})
	v := 42
	c.SetData(d, 1, &v)
	tt := ui.NewTester(func() {
		q := query.UseKey(c, d, 1)
		if q.PeekData() != &v {
			t.Fatal("missing first-frame data")
		}
	}, 300, 200)
	defer assertTesterClean(t, tt)
}

func TestInheritedExpiryAndClose(t *testing.T) {
	clock := query.NewManualClock(time.Unix(0, 0))
	c := query.NewClient(query.ClientOptions{Clock: clock, DefaultStaleTime: time.Minute, DefaultGCTime: time.Hour})
	defer c.Close()
	d := query.Define(query.Spec[int, int]{StaleTime: -1, GCTime: -1})
	c.SetData(d, 1, 7)
	if v, err := c.Ensure(t.Context(), d, 1); err != nil || v != 7 {
		t.Fatalf("inherited freshness: %v, %v", v, err)
	}
	clock.Advance(time.Hour)
	if _, ok := c.GetData(d, 1); ok {
		t.Fatal("entry outlived inherited expiry")
	}
	c.SetData(d, 1, 8)
	var q *query.Result[int]
	tt := ui.NewTester(func() { q = query.UseKey(c, d, 1) }, 300, 200)
	defer assertTesterClean(t, tt)
	c.Close()
	c.SetData(d, 1, 9)
	q.Refetch()
	tt.SetWindowHidden(true)
	tt.SetWindowHidden(false)
	if _, ok := c.GetData(d, 1); ok || q.PeekData() != 8 {
		t.Fatal("closed cache retained a write or lost the mounted snapshot")
	}
	if _, err := c.Ensure(t.Context(), d, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("closed Ensure: %v", err)
	}
	closed := ui.NewTester(func() {
		empty := query.UseKey(c, d, 1, query.WithRefetchInterval(time.Second))
		if empty.PeekData() != 0 {
			t.Fatal("closed subscription returned cached data")
		}
	}, 300, 200)
	defer assertTesterClean(t, closed)
	if closed.Timers() != 0 {
		t.Fatal("closed client started polling")
	}
}

func TestMutationHookPanicsSettleOnce(t *testing.T) {
	for _, hook := range []string{"prepare", "rollback", "error", "success", "settled"} {
		t.Run(hook, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := query.NewClient()
				defer c.Close()
				cause, writeErr := errors.New(hook), errors.New("write failed")
				fail := func(at string) {
					if at == hook {
						panic(cause)
					}
				}
				var m *query.Mutation[int, int]
				var calls, rollbacks, settled int
				failedWrite := hook == "rollback" || hook == "error"
				tt := ui.NewTester(func() {
					m = query.UseMutation(c, func(context.Context, int) (int, error) {
						calls++
						if failedWrite {
							return 0, writeErr
						}
						return 42, nil
					}).OnMutate(func(int) (func(), error) {
						fail("prepare")
						return func() { rollbacks++; fail("rollback") }, nil
					}).OnSuccess(func(int, int) { fail("success") }).OnError(func(err error, _ int) {
						if failedWrite && (rollbacks != 1 || !errors.Is(err, writeErr)) {
							t.Error("lost original failure or rollback order")
						}
						fail("error")
					}).OnSettled(func(int, error, int) { settled++; fail("settled") })
				}, 300, 200)
				defer assertTesterClean(t, tt)
				done := make(chan error, 1)
				go func() { _, err := m.MutateAsync(t.Context(), 1); done <- err }()
				synctest.Wait()
				tt.Frame()
				synctest.Wait()
				tt.Frame()
				err := receive(t, done)
				var p *ui.PanicError
				if !errors.As(err, &p) || !errors.Is(err, cause) || len(p.Stack) == 0 || !errors.Is(m.PeekErr(), cause) {
					t.Fatalf("panic = %v, published = %v", err, m.PeekErr())
				}
				if settled != 1 || (calls == 0) != (hook == "prepare") || (rollbacks == 1) != failedWrite || errors.Is(err, writeErr) != failedWrite {
					t.Fatalf("calls = %d, rollbacks = %d, settled = %d, err = %v", calls, rollbacks, settled, err)
				}
				m.Reset()
				if m.Phase().Peek() != query.MutationIdle {
					t.Fatal("still pending after reset")
				}
			})
		})
	}
}

func TestMutationCommitSurvivesLateCancellationInOwnerWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		var owner, prepared, succeeded *ui.Context
		var m *query.Mutation[int, int]
		var committed, rolledBack bool
		a := ui.NewTester(func() {
			owner = ui.Current()
			m = query.UseMutation(c, func(context.Context, int) (int, error) {
				committed = true
				return 42, nil
			}).OnMutate(func(int) (func(), error) {
				prepared = ui.Current()
				return func() { rolledBack = true }, nil
			}).OnSuccess(func(int, int) { succeeded = ui.Current() })
		}, 300, 200)
		defer assertTesterClean(t, a)
		b := ui.NewTester(func() {
			query.UseMutation(c, func(context.Context, int) (int, error) { return 1, nil })
		}, 300, 200)
		defer assertTesterClean(t, b)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { _, err := m.MutateAsync(ctx, 1); done <- err }()
		synctest.Wait()
		b.Frame()
		a.Frame()
		synctest.Wait()
		if prepared != owner || !committed || !m.Pending().Peek() {
			t.Fatal("unexpected preparation window or worker state")
		}
		cancel()
		if err := receive(t, done); err != context.Canceled {
			t.Fatalf("caller: %v", err)
		}
		b.Frame()
		a.Frame()
		if succeeded != owner || rolledBack || m.Phase().Peek() != query.MutationSuccess || m.Data().Peek() != 42 {
			t.Fatalf("success window = %p, owner = %p, rollback = %v, error = %v", succeeded, owner, rolledBack, m.PeekErr())
		}
	})
}

func TestMutationCloseBeforeSettlementReleasesWorker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		prepared := make(chan struct{})
		var workerCtx context.Context
		var m *query.Mutation[int, int]
		tt := ui.NewTester(func() {
			m = query.UseMutation(c, func(ctx context.Context, v int) (int, error) {
				<-prepared // The first frame drains posts until the queue is empty.
				workerCtx = ctx
				return v, nil
			})
		}, 300, 200)
		defer assertTesterClean(t, tt)
		done := make(chan error, 1)
		go func() { _, err := m.MutateAsync(context.Background(), 1); done <- err }()
		synctest.Wait()
		tt.Frame()
		close(prepared)
		synctest.Wait()
		if workerCtx == nil || !m.Pending().Peek() {
			t.Fatal("expected worker result awaiting UI settlement")
		}
		c.Close()
		tt.Frame()
		if err := receive(t, done); err != context.Canceled {
			t.Fatalf("caller error = %v", err)
		}
		select {
		case <-workerCtx.Done():
		default:
			t.Fatal("worker context survived client close")
		}
	})
}

func TestActivationBindsNewKeyBeforeFetching(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		active := ui.NewSignal(false)
		key := ui.NewSignal(1)
		fetched := make(chan int, 4)
		d := query.Define(query.Spec[int, int]{Fetch: func(_ context.Context, k int) (int, error) {
			fetched <- k
			return k, nil
		}})
		tt := ui.NewTester(func() {
			query.Use(c.WithActive(active), d, key.Get, query.WithRefetchInterval(time.Second))
			query.UseKey(c.WithActive(ui.NewSignal(false)), d, 1)
			ui.Button("Switch").OnClick(func() { active.Set(true); key.Set(2) })
		}, 300, 200)
		defer assertTesterClean(t, tt)
		if err := tt.Click("Switch"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(fetched) != 1 || <-fetched != 2 || tt.Timers() != 1 {
			t.Fatal("activation refreshed the wrong key or lost polling")
		}
	})
}

func TestEnsureCanceledInTagsSkipsFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var fetched bool
		d := query.Define(query.Spec[int, int]{
			Tags:  func(int) []query.Tag { cancel(); return nil },
			Fetch: func(context.Context, int) (int, error) { fetched = true; return 1, nil },
		})
		_, err := c.Ensure(ctx, d, 1)
		synctest.Wait()
		if !errors.Is(err, context.Canceled) || fetched {
			t.Fatalf("Ensure error = %v, fetched = %v", err, fetched)
		}
	})
}

func TestTypedPlaceholdersShareCommonOptions(t *testing.T) {
	c := query.NewClient()
	defer c.Close()
	c.SetOnline(false)
	opts := []query.Option{query.KeepPreviousData(), query.WithRefetchOnFocus(false)}
	count := query.WithPlaceholder(func() int { return 42 })
	label := query.WithPlaceholder(func() string { return "waiting" })
	tt := ui.NewTester(func() {
		n := count.UseKey(c, new(query.QueryDef[int, int]), 1, opts...)
		s := label.UseKey(c, new(query.QueryDef[int, string]), 1, opts...)
		ui.Text(func() string { return fmt.Sprintf("%s %d", s.Data(), n.Data()) })
	}, 300, 200)
	defer assertTesterClean(t, tt)
	if !tt.HasText("waiting 42") {
		t.Fatalf("placeholders: %v", tt.Texts())
	}
}

func TestQueryAsyncSourceBridge(t *testing.T) {
	t.Run("CacheHitZeroLoadingFlash", func(t *testing.T) {
		c := query.NewClient()
		defer c.Close()
		d := query.Define(query.Spec[int, string]{
			StaleTime: time.Hour,
			Fetch: func(context.Context, int) (string, error) {
				t.Fatal("cache hit must not fetch")
				return "", nil
			},
		})
		c.SetData(d, 1, "Ada")

		tt := ui.NewTester(func() {
			q := query.UseKey(c, d, 1)
			a := q.Async()
			ui.Loading(func() {
				t.Error("cache hit flashed Loading fallback")
			}, func() {
				ui.Text(a)
			})
		}, 300, 200)
		defer assertTesterClean(t, tt)
		if !tt.HasText("Ada") {
			t.Fatalf("expected Ada on first frame, got %v", tt.Texts())
		}
	})

	t.Run("ColdLoadPendingErrorAndRetry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := query.NewClient(query.ClientOptions{DefaultRetry: query.NoRetry()})
			defer c.Close()

			gate := make(chan struct{})
			var attempt atomic.Int32
			d := query.Define(query.Spec[int, string]{
				Retry: query.NoRetry(),
				Fetch: func(ctx context.Context, k int) (string, error) {
					n := attempt.Add(1)
					if n == 1 {
						select {
						case <-gate:
						case <-ctx.Done():
							return "", ctx.Err()
						}
						return "", errors.New("network offline")
					}
					return fmt.Sprintf("v%d-%d", k, n), nil
				},
			})

			show := ui.NewSignal(true)
			var resetFn func()
			var q *query.Result[string]
			var asyncVal *ui.Async[string]

			tt := ui.NewTester(func() {
				ui.Show(show.Get, func() {
					q = query.UseKey(c, d, 7)
					asyncVal = q.Async()
					ui.Errored(func(err error, reset func()) {
						resetFn = reset
						ui.Text("err:" + err.Error())
					}, func() {
						ui.Loading(func() { ui.Text("loading") }, func() {
							ui.Text(asyncVal)
							ui.Text("pending").Hidden(func() bool {
								return !ui.IsPending(func() { asyncVal.Get() })
							})
						})
					})
				})
			}, 300, 200)
			defer assertTesterClean(t, tt)

			if !tt.HasText("loading") {
				t.Fatalf("expected loading fallback initially, got %v", tt.Texts())
			}

			// First fetch fails -> Errored fallback shown.
			close(gate)
			synctest.Wait()
			tt.Frame()
			if !tt.HasText("err:network offline") || resetFn == nil {
				t.Fatalf("expected Errored fallback, got %v", tt.Texts())
			}

			// Retry via Errored reset -> OnRetry triggers Refetch -> resolves v7-2.
			resetFn()
			tt.Frame()
			synctest.Wait()
			tt.Frame()
			if !tt.HasText("v7-2") || tt.HasText("pending") {
				t.Fatalf("expected v7-2 after retry, got %v", tt.Texts())
			}

			// Unmount cleans up subscriptions with zero leaks/disposed memo issues.
			show.Set(false)
			tt.Frame()
			if len(tt.DisposedMemos()) > 0 || tt.Timers() > 0 {
				t.Fatalf("unmount hygiene failed: disposedMemos=%v timers=%d", tt.DisposedMemos(), tt.Timers())
			}
		})
	})

	t.Run("BackgroundRefreshReportsIsPendingWithoutLoadingFlash", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := query.NewClient(query.ClientOptions{DefaultRetry: query.NoRetry()})
			defer c.Close()

			gate := make(chan string, 1)
			d := query.Define(query.Spec[int, string]{
				StaleTime: time.Hour,
				Fetch: func(ctx context.Context, _ int) (string, error) {
					select {
					case v := <-gate:
						return v, nil
					case <-ctx.Done():
						return "", ctx.Err()
					}
				},
			})
			c.SetData(d, 1, "cached")

			loadingMounts := 0
			var q *query.Result[string]
			tt := ui.NewTester(func() {
				q = query.UseKey(c, d, 1)
				a := q.Async()
				ui.Loading(func() {
					loadingMounts++
					ui.Text("loading")
				}, func() {
					ui.Text(a)
					ui.Text("updating").Hidden(func() bool {
						return !ui.IsPending(func() { a.Get() })
					})
				})
			}, 300, 200)
			defer assertTesterClean(t, tt)

			if !tt.HasText("cached") || tt.HasText("updating") || loadingMounts != 0 {
				t.Fatalf("expected cached without loading flash, texts=%v mounts=%d", tt.Texts(), loadingMounts)
			}

			c.Invalidate(d, 1)
			tt.Frame()
			if !tt.HasText("cached") || !tt.HasText("updating") || loadingMounts != 0 {
				t.Fatalf("expected IsPending while refreshing, texts=%v mounts=%d", tt.Texts(), loadingMounts)
			}

			gate <- "fresh"
			synctest.Wait()
			tt.Frame()
			if !tt.HasText("fresh") || tt.HasText("updating") || loadingMounts != 0 {
				t.Fatalf("expected fresh without pending/loading, texts=%v mounts=%d", tt.Texts(), loadingMounts)
			}
		})
	})

	t.Run("DynamicOnAndSiblingShowIsolationAndConditionalDisabled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := query.NewClient(query.ClientOptions{DefaultRetry: query.NoRetry()})
			defer c.Close()

			var fetches atomic.Int32
			d := query.Define(query.Spec[int, string]{
				StaleTime: time.Hour,
				Retry:     query.NoRetry(),
				Fetch: func(_ context.Context, k int) (string, error) {
					n := fetches.Add(1)
					if n == 1 {
						return "init", nil
					}
					return fmt.Sprintf("k%d-r%d", k, n), nil
				},
			})
			c.SetData(d, 1, "v1")

			branchKey := ui.NewSignal(0)
			showA := ui.NewSignal(true)
			showB := ui.NewSignal(true)
			enabled := ui.NewSignal(true)
			var dynRetries int
			var dynAsync, condAsync *ui.Async[string]

			tt := ui.NewTester(func() {
				q := query.UseKey(c, d, 1)
				ui.DynamicOn(branchKey.Get, func(b int) {
					dynAsync = q.Async()
					ui.Text(func() string { return fmt.Sprintf("dyn%d:%s", b, dynAsync.Get()) })
				})
				ui.Show(showA.Get, func() {
					a := q.Async()
					ui.Text(func() string { return "A:" + a.Get() })
				})
				ui.Show(showB.Get, func() {
					b := q.Async()
					ui.Text(func() string { return "B:" + b.Get() })
				})
				cq := query.UseConditional(c, d, func() (int, bool) {
					if !enabled.Get() {
						return 0, false
					}
					return 1, true
				})
				condAsync = cq.Async()
				ui.Text(func() string {
					if ui.IsPending(func() { condAsync.Get() }) {
						return "cond:pending"
					}
					return "cond:" + condAsync.Get()
				})
			}, 300, 200)
			defer assertTesterClean(t, tt)

			if !tt.HasText("dyn0:v1") || !tt.HasText("A:v1") || !tt.HasText("B:v1") || !tt.HasText("cond:v1") {
				t.Fatalf("unexpected initial texts: %v", tt.Texts())
			}

			// Swap DynamicOn branch AND unmount Show branch A; surviving branches must still receive updates & Refresh.
			branchKey.Set(1)
			showA.Set(false)
			tt.Frame()
			c.SetData(d, 1, "v2")
			tt.Frame()
			if !tt.HasText("dyn1:v2") || !tt.HasText("B:v2") || tt.HasText("A:v2") {
				t.Fatalf("expected rebuilt dyn1 and surviving B to receive v2, got %v", tt.Texts())
			}

			// Refresh on rebuilt DynamicOn Async must still work (OnRetry not cleared by old branch cleanup).
			fetches.Store(1)
			ui.Refresh(dynAsync)
			dynRetries++
			tt.Frame()
			synctest.Wait()
			tt.Frame()
			if dynRetries != 1 || !tt.HasText("dyn1:k1-r2") || !tt.HasText("B:k1-r2") {
				t.Fatalf("expected Refresh on rebuilt DynamicOn Async to succeed, got %v", tt.Texts())
			}

			// Disabling UseConditional (PhaseLoading + FetchIdle) must NOT stick IsPending() == true.
			enabled.Set(false)
			tt.Frame()
			if tt.HasText("cond:pending") {
				t.Fatalf("disabled UseConditional stuck in IsPending: %v", tt.Texts())
			}
		})
	})

	t.Run("PhaseStaleErrorPreservesDataAndRetries", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := query.NewClient(query.ClientOptions{DefaultRetry: query.NoRetry()})
			defer c.Close()

			var fail atomic.Bool
			d := query.Define(query.Spec[int, string]{
				StaleTime: time.Hour,
				Retry:     query.NoRetry(),
				Fetch: func(context.Context, int) (string, error) {
					if fail.Load() {
						return "", errors.New("stale refresh failed")
					}
					return "fresh", nil
				},
			})
			c.SetData(d, 1, "stale")

			var resetFn func()
			var asyncVal *ui.Async[string]
			tt := ui.NewTester(func() {
				q := query.UseKey(c, d, 1)
				asyncVal = q.Async()
				ui.Errored(func(err error, reset func()) {
					resetFn = reset
					ui.Text("err:" + err.Error() + ";peek:" + asyncVal.Peek())
				}, func() {
					ui.Text(asyncVal)
				})
			}, 300, 200)
			defer assertTesterClean(t, tt)

			if !tt.HasText("stale") {
				t.Fatalf("expected stale initially, got %v", tt.Texts())
			}

			fail.Store(true)
			c.Invalidate(d, 1)
			synctest.Wait()
			tt.Frame()
			if !tt.HasText("err:stale refresh failed;peek:stale") || resetFn == nil {
				t.Fatalf("expected Errored with preserved Peek stale, got %v", tt.Texts())
			}

			fail.Store(false)
			resetFn()
			tt.Frame()
			synctest.Wait()
			tt.Frame()
			if !tt.HasText("fresh") {
				t.Fatalf("expected fresh after StaleError retry, got %v", tt.Texts())
			}
		})
	})

	t.Run("PhaseStaleErrorRecoversWithEqualData", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := query.NewClient(query.ClientOptions{DefaultRetry: query.NoRetry()})
			defer c.Close()

			var fail atomic.Bool
			d := query.Define(query.Spec[int, string]{
				StaleTime: time.Hour,
				Retry:     query.NoRetry(),
				Equal:     func(a, b string) bool { return a == b },
				Fetch: func(context.Context, int) (string, error) {
					if fail.Load() {
						return "", errors.New("stale refresh failed")
					}
					return "same-value", nil
				},
			})
			c.SetData(d, 1, "same-value")

			tt := ui.NewTester(func() {
				q := query.UseKey(c, d, 1)
				a := q.Async()
				ui.Errored(func(err error, _ func()) {
					ui.Text("err:" + err.Error())
				}, func() {
					ui.Text(a)
				})
			}, 300, 200)
			defer assertTesterClean(t, tt)

			if !tt.HasText("same-value") {
				t.Fatalf("expected initial same-value, got %v", tt.Texts())
			}

			fail.Store(true)
			c.Invalidate(d, 1)
			synctest.Wait()
			tt.Frame()
			if !tt.HasText("err:stale refresh failed") {
				t.Fatalf("expected Errored on failed invalidate, got %v", tt.Texts())
			}

			// Recover via SetData with an equal value (unchanged dataVer).
			c.SetData(d, 1, "same-value")
			tt.Frame()
			if !tt.HasText("same-value") || tt.HasText("err:stale refresh failed") {
				t.Fatalf("expected recovery from Errored to same-value, got %v", tt.Texts())
			}
		})
	})
}
