package query

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	defaultStaleTime     = 0
	defaultGCTime        = 5 * time.Minute
	defaultFocusThrottle = 2 * time.Second
)

// ClientOptions configures a shared QueryClient.
type ClientOptions struct {
	DefaultStaleTime  time.Duration
	DefaultGCTime     time.Duration
	DefaultRetry      RetryPolicy
	FocusThrottle     time.Duration
	Clock             Clock
	SkipPrefetchMetered bool
}

// Handle is implemented by *Client and ActiveScope for explicit, stackless visibility scoping.
type Handle interface {
	resolveHandle() (*Client, ui.Reader[bool])
	WithActive(active ui.Reader[bool]) Handle
}

// ActiveScope binds an explicit active reader (such as router.Context.Active()) to a *Client.
type ActiveScope struct {
	client *Client
	active ui.Reader[bool]
}

func (s ActiveScope) resolveHandle() (*Client, ui.Reader[bool]) {
	return s.client, s.active
}

// WithActive narrows the scope further by combining outer and inner active signals with &&.
func (s ActiveScope) WithActive(inner ui.Reader[bool]) Handle {
	if inner == nil {
		return s
	}
	if s.active == nil {
		return ActiveScope{client: s.client, active: inner}
	}
	outer := s.active
	combined := ui.NewMemo(func() bool {
		return outer.Get() && inner.Get()
	})
	return ActiveScope{client: s.client, active: combined}
}

type anyTable interface {
	invalidateAll(c *Client)
	evictUnused(c *Client)
	onOnline(c *Client)
	clearAll(c *Client)
}

type anyEntry interface {
	invalidateFromTag(c *Client)
}

type flight[V any] struct {
	ctx           context.Context
	cancel        context.CancelFunc
	waiters       int
	keepAlive     bool
	startWriteGen uint64
	done          chan struct{}
	doneOnce      sync.Once
	res           V
	err           error
	retryAttempt  int
	retryStop     func() bool
}

func (f *flight[V]) finish() {
	f.doneOnce.Do(func() {
		close(f.done)
	})
}

type entryObserver interface {
	scheduleSync()
	isActiveObserver() bool
}

type entry[K comparable, V any] struct {
	table *table[K, V]
	key   K

	hasData     bool
	data        V
	err         error
	updatedAt   time.Time
	invalidated bool
	fetching    bool
	paused      bool

	writeGen     uint64
	activeFlight *flight[V]
	gcStop       func() bool
	observers    map[entryObserver]struct{}
	tags         []Tag
}

func (e *entry[K, V]) isStale(now time.Time, staleTime time.Duration) bool {
	if !e.hasData || e.invalidated {
		return true
	}
	if staleTime <= 0 {
		return true
	}
	return now.Sub(e.updatedAt) >= staleTime
}

func (e *entry[K, V]) hasActiveObserver() bool {
	for obs := range e.observers {
		if obs.isActiveObserver() {
			return true
		}
	}
	return false
}

func (e *entry[K, V]) enqueueObservers(c *Client) {
	for obs := range e.observers {
		c.enqueueNotifyLocked(obs)
	}
}

func (e *entry[K, V]) invalidateFromTag(c *Client) {
	e.table.invalidateEntryLocked(c, e)
}

type table[K comparable, V any] struct {
	def     *QueryDef[K, V]
	entries map[K]*entry[K, V]
}

func newTable[K comparable, V any](def *QueryDef[K, V]) *table[K, V] {
	return &table[K, V]{
		def:     def,
		entries: make(map[K]*entry[K, V]),
	}
}

func (t *table[K, V]) getOrCreateLocked(c *Client, k K) *entry[K, V] {
	if e, ok := t.entries[k]; ok {
		return e
	}
	e := &entry[K, V]{
		table:     t,
		key:       k,
		observers: make(map[entryObserver]struct{}),
	}
	if t.def.spec.Tags != nil {
		e.tags = t.def.spec.Tags(k)
		for _, tag := range e.tags {
			set := c.byTag[tag]
			if set == nil {
				set = make(map[anyEntry]struct{})
				c.byTag[tag] = set
			}
			set[e] = struct{}{}
		}
	}
	t.entries[k] = e
	return e
}

func (t *table[K, V]) deleteEntryLocked(c *Client, e *entry[K, V]) {
	if e.gcStop != nil {
		e.gcStop()
		e.gcStop = nil
	}
	for _, tag := range e.tags {
		if set := c.byTag[tag]; set != nil {
			delete(set, e)
			if len(set) == 0 {
				delete(c.byTag, tag)
			}
		}
	}
	delete(t.entries, e.key)
}

func (t *table[K, V]) invalidateEntryLocked(c *Client, e *entry[K, V]) {
	e.invalidated = true
	if e.hasActiveObserver() {
		c.startOrJoinFlightLocked(t, e, false)
	}
}

func (t *table[K, V]) invalidateAll(c *Client) {
	for _, e := range t.entries {
		t.invalidateEntryLocked(c, e)
	}
}

func (t *table[K, V]) evictUnused(c *Client) {
	for _, e := range t.entries {
		if len(e.observers) == 0 && e.activeFlight == nil {
			t.deleteEntryLocked(c, e)
		}
	}
}

func (t *table[K, V]) onOnline(c *Client) {
	for _, e := range t.entries {
		if e.paused && e.hasActiveObserver() {
			e.paused = false
			c.startOrJoinFlightLocked(t, e, false)
		}
	}
}

func (t *table[K, V]) clearAll(c *Client) {
	for _, e := range t.entries {
		if e.gcStop != nil {
			e.gcStop()
			e.gcStop = nil
		}
		if f := e.activeFlight; f != nil {
			if f.retryStop != nil {
				f.retryStop()
				f.retryStop = nil
			}
			f.cancel()
			f.err = context.Canceled
			f.finish()
			e.activeFlight = nil
			e.fetching = false
		}
	}
	clear(t.entries)
}

// Client is the shared query cache, singleflight deduplicator, and lifecycle coordinator.
type Client struct {
	mu          sync.Mutex
	opts        ClientOptions
	clock       Clock
	buckets     map[uint64]anyTable
	byTag       map[Tag]map[anyEntry]struct{}
	notifyQueue []entryObserver

	winMu   sync.Mutex
	windows []*ui.Context

	online  bool
	metered bool
	closed  atomic.Bool
	baseCtx context.Context
	cancel  context.CancelFunc
}

// NewClient creates a new QueryClient. Safe in headless tests and ui.Tester without App.Run.
func NewClient(opts ...ClientOptions) *Client {
	var cfg ClientOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.DefaultGCTime == 0 {
		cfg.DefaultGCTime = defaultGCTime
	}
	if cfg.DefaultRetry == nil {
		cfg.DefaultRetry = ExponentialBackoff(3, 500*time.Millisecond, 10*time.Second)
	}
	if cfg.FocusThrottle == 0 {
		cfg.FocusThrottle = defaultFocusThrottle
	}
	clk := cfg.Clock
	if clk == nil {
		clk = realClock{}
	}
	baseCtx, cancel := context.WithCancel(context.Background())
	return &Client{
		opts:    cfg,
		clock:   clk,
		buckets: make(map[uint64]anyTable),
		byTag:   make(map[Tag]map[anyEntry]struct{}),
		online:  true,
		baseCtx: baseCtx,
		cancel:  cancel,
	}
}

func (c *Client) resolveHandle() (*Client, ui.Reader[bool]) {
	return c, nil
}

// WithActive returns an explicit Handle that gates polling, focus refetch, and reconnect
// refetch by active.Get(). Pass the returned Handle to query.Use / query.UseConditional.
func (c *Client) WithActive(active ui.Reader[bool]) Handle {
	return ActiveScope{client: c, active: active}
}

// AttachApp explicitly binds OS network monitoring (mygo.Network) and memory pressure
// eviction (mygo.App.OnMemoryWarning). Call only in real App runs, not under ui.Tester.
func (c *Client) AttachApp() func() {
	st := mygo.Network.Status()
	c.SetOnline(st.Online)
	c.SetMetered(st.Metered)

	offNet := mygo.Network.OnChanged(func(s mygo.NetworkStatus) {
		c.SetOnline(s.Online)
		c.SetMetered(s.Metered)
	})
	offMem := mygo.App.OnMemoryWarning(func() {
		c.EvictUnused()
	})
	return func() {
		offNet()
		offMem()
	}
}

// SetOnline updates the client's online state (driving offline pause & reconnect refetch).
func (c *Client) SetOnline(online bool) {
	c.mu.Lock()
	changed := c.online != online
	c.online = online
	if changed && online && !c.closed.Load() {
		for _, tbl := range c.buckets {
			tbl.onOnline(c)
		}
	}
	c.unlockAndFlush()
}

// SetMetered updates the client's metered network flag.
func (c *Client) SetMetered(metered bool) {
	c.mu.Lock()
	c.metered = metered
	c.mu.Unlock()
}

// EvictUnused immediately removes all entries with zero active observers and no active flight.
func (c *Client) EvictUnused() {
	c.mu.Lock()
	for _, tbl := range c.buckets {
		tbl.evictUnused(c)
	}
	c.mu.Unlock()
}

// Close cancels all in-flight fetches, stops GC and retry timers, and clears caches.
func (c *Client) Close() {
	c.mu.Lock()
	if !c.closed.CompareAndSwap(false, true) {
		c.mu.Unlock()
		return
	}
	c.cancel()
	for _, tbl := range c.buckets {
		tbl.clearAll(c)
	}
	clear(c.byTag)
	c.notifyQueue = nil
	c.mu.Unlock()
}

func (c *Client) registerWindow(win *ui.Context) {
	if win == nil {
		return
	}
	c.winMu.Lock()
	if !slices.Contains(c.windows, win) {
		c.windows = append(c.windows, win)
	}
	c.winMu.Unlock()
}

func (c *Client) unregisterWindow(win *ui.Context) {
	if win == nil {
		return
	}
	c.winMu.Lock()
	c.windows = slices.DeleteFunc(c.windows, func(w *ui.Context) bool { return w == win })
	c.winMu.Unlock()
}

func (c *Client) enqueueNotifyLocked(obs entryObserver) {
	c.notifyQueue = append(c.notifyQueue, obs)
}

func (c *Client) unlockAndFlush() {
	q := c.notifyQueue
	c.notifyQueue = nil
	c.mu.Unlock()
	for _, obs := range q {
		obs.scheduleSync()
	}
}

// dispatchUI posts fn onto a live registered window's main thread without risking
// silent drop when one of multiple open windows closes concurrently.
func (c *Client) dispatchUI(fn func()) {
	if c.closed.Load() {
		return
	}
	c.winMu.Lock()
	wins := slices.Clone(c.windows)
	c.winMu.Unlock()

	if len(wins) == 0 {
		fn()
		return
	}
	if len(wins) == 1 {
		wins[0].Post(fn)
		return
	}
	var ran atomic.Bool
	onceFn := func() {
		if ran.CompareAndSwap(false, true) {
			fn()
		}
	}
	for _, w := range wins {
		w.Post(onceFn)
	}
}

func bucketOf[K comparable, V any](c *Client, def *QueryDef[K, V]) *table[K, V] {
	if raw, ok := c.buckets[def.id]; ok {
		return raw.(*table[K, V])
	}
	tbl := newTable(def)
	c.buckets[def.id] = tbl
	return tbl
}

func (c *Client) staleTimeOf(specStale time.Duration) time.Duration {
	if specStale > 0 {
		return specStale
	}
	return c.opts.DefaultStaleTime
}

func (c *Client) gcTimeOf(specGC time.Duration) time.Duration {
	if specGC > 0 {
		return specGC
	}
	return c.opts.DefaultGCTime
}

func (c *Client) retryPolicyOf(specRetry RetryPolicy) RetryPolicy {
	if specRetry != nil {
		return specRetry
	}
	return c.opts.DefaultRetry
}

func (c *Client) scheduleGCLocked[K comparable, V any](t *table[K, V], e *entry[K, V]) {
	if len(e.observers) > 0 || e.activeFlight != nil || c.closed.Load() {
		return
	}
	if e.gcStop != nil {
		e.gcStop()
		e.gcStop = nil
	}
	gcTime := c.gcTimeOf(t.def.spec.GCTime)
	if gcTime <= 0 {
		t.deleteEntryLocked(c, e)
		return
	}
	gen := e.writeGen
	e.gcStop = c.clock.AfterFunc(gcTime, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.closed.Load() || e.writeGen != gen || len(e.observers) > 0 || e.activeFlight != nil {
			return
		}
		if cur, ok := t.entries[e.key]; ok && cur == e {
			t.deleteEntryLocked(c, e)
		}
	})
}

func (c *Client) cancelGCLocked[K comparable, V any](e *entry[K, V]) {
	if e.gcStop != nil {
		e.gcStop()
		e.gcStop = nil
	}
}

func (c *Client) startOrJoinFlightLocked[K comparable, V any](t *table[K, V], e *entry[K, V], keepAlive bool) *flight[V] {
	c.cancelGCLocked(e)
	if f := e.activeFlight; f != nil {
		if keepAlive {
			f.keepAlive = true
		}
		return f
	}
	if !c.online {
		e.paused = true
		e.fetching = false
		e.enqueueObservers(c)
		return nil
	}
	ctx, cancel := context.WithCancel(c.baseCtx)
	f := &flight[V]{
		ctx:           ctx,
		cancel:        cancel,
		keepAlive:     keepAlive,
		startWriteGen: e.writeGen,
		done:          make(chan struct{}),
	}
	e.activeFlight = f
	e.fetching = true
	e.paused = false
	e.enqueueObservers(c)
	c.launchFetchAttempt(t, e, f)
	return f
}

func (c *Client) launchFetchAttempt[K comparable, V any](t *table[K, V], e *entry[K, V], f *flight[V]) {
	fetchFn := t.def.spec.Fetch
	key := e.key
	go func() {
		var val V
		var err error
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("query: fetch panic: %v", r)
				}
			}()
			if fetchFn == nil {
				err = fmt.Errorf("query: nil Fetch function on %q", t.def.spec.Name)
				return
			}
			val, err = fetchFn(f.ctx, key)
		}()

		c.mu.Lock()
		if c.closed.Load() || e.activeFlight != f || f.startWriteGen != e.writeGen || f.ctx.Err() != nil {
			if e.activeFlight == f {
				e.activeFlight = nil
				e.fetching = false
				if f.err == nil && f.ctx.Err() != nil {
					f.err = f.ctx.Err()
				}
				f.finish()
				if len(e.observers) == 0 {
					c.scheduleGCLocked(t, e)
				}
			}
			c.unlockAndFlush()
			return
		}

		if err == nil {
			if !(e.hasData && t.def.equal != nil && t.def.equal(e.data, val)) {
				e.data = val
			}
			e.hasData = true
			e.err = nil
			e.updatedAt = c.clock.Now()
			e.invalidated = false
			e.fetching = false
			e.paused = false
			e.activeFlight = nil
			f.res = val
			f.err = nil
			f.finish()
			e.enqueueObservers(c)
			if len(e.observers) == 0 {
				c.scheduleGCLocked(t, e)
			}
			c.unlockAndFlush()
			return
		}

		// Failure path: check retry policy.
		f.retryAttempt++
		delay, shouldRetry := c.retryPolicyOf(t.def.spec.Retry)(f.retryAttempt, err)
		if shouldRetry {
			if !c.online {
				e.paused = true
				e.fetching = false
				e.enqueueObservers(c)
				c.unlockAndFlush()
				return
			}
			gen := f.startWriteGen
			f.retryStop = c.clock.AfterFunc(delay, func() {
				c.mu.Lock()
				if c.closed.Load() || e.activeFlight != f || e.writeGen != gen || f.ctx.Err() != nil {
					c.mu.Unlock()
					return
				}
				f.retryStop = nil
				if !c.online {
					e.paused = true
					e.fetching = false
					e.enqueueObservers(c)
					c.unlockAndFlush()
					return
				}
				c.launchFetchAttempt(t, e, f)
				c.unlockAndFlush()
			})
			c.mu.Unlock()
			return
		}

		e.err = err
		e.fetching = false
		e.paused = false
		e.activeFlight = nil
		f.err = err
		f.finish()
		e.enqueueObservers(c)
		if len(e.observers) == 0 {
			c.scheduleGCLocked(t, e)
		}
		c.unlockAndFlush()
	}()
}

func (c *Client) releaseWaiterLocked[K comparable, V any](t *table[K, V], e *entry[K, V], f *flight[V]) {
	if f == nil {
		return
	}
	if f.waiters > 0 {
		f.waiters--
	}
	if f.waiters == 0 && !f.keepAlive && len(e.observers) == 0 && e.activeFlight == f {
		if f.retryStop != nil {
			f.retryStop()
			f.retryStop = nil
		}
		f.cancel()
		f.err = context.Canceled
		f.finish()
		e.activeFlight = nil
		e.fetching = false
		e.paused = false
		c.scheduleGCLocked(t, e)
	}
}

// GetData returns the cached value for (def, key) if present, O(1).
func (c *Client) GetData[K comparable, V any](def *QueryDef[K, V], key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	tbl := bucketOf(c, def)
	if e, ok := tbl.entries[key]; ok && e.hasData {
		return e.data, true
	}
	var zero V
	return zero, false
}

// SetData writes val directly into cache for (def, key), increments writeGen to guard
// against stale in-flight fetches, and notifies UI observers.
func (c *Client) SetData[K comparable, V any](def *QueryDef[K, V], key K, val V) {
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return
	}
	tbl := bucketOf(c, def)
	e := tbl.getOrCreateLocked(c, key)
	c.cancelGCLocked(e)
	e.writeGen++
	if f := e.activeFlight; f != nil {
		if f.retryStop != nil {
			f.retryStop()
			f.retryStop = nil
		}
		f.cancel()
		f.res = val
		f.err = nil
		f.finish()
		e.activeFlight = nil
	}
	if !(e.hasData && def.equal != nil && def.equal(e.data, val)) {
		e.data = val
	}
	e.hasData = true
	e.err = nil
	e.invalidated = false
	e.fetching = false
	e.paused = false
	e.updatedAt = c.clock.Now()
	e.enqueueObservers(c)
	if len(e.observers) == 0 {
		c.scheduleGCLocked(tbl, e)
	}
	c.unlockAndFlush()
}

// Invalidate marks (def, key) stale in O(1) and triggers a background refetch if actively observed.
func (c *Client) Invalidate[K comparable, V any](def *QueryDef[K, V], key K) {
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return
	}
	tbl := bucketOf(c, def)
	if e, ok := tbl.entries[key]; ok {
		tbl.invalidateEntryLocked(c, e)
	}
	c.unlockAndFlush()
}

// InvalidateFamily marks every entry in def's bucket stale without scanning other definitions.
func (c *Client) InvalidateFamily[K comparable, V any](def *QueryDef[K, V]) {
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return
	}
	tbl := bucketOf(c, def)
	tbl.invalidateAll(c)
	c.unlockAndFlush()
}

// InvalidateWhere marks entries matching the typed predicate pred(K) stale.
func (c *Client) InvalidateWhere[K comparable, V any](def *QueryDef[K, V], pred func(K) bool) {
	if pred == nil {
		return
	}
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return
	}
	tbl := bucketOf(c, def)
	for k, e := range tbl.entries {
		if pred(k) {
			tbl.invalidateEntryLocked(c, e)
		}
	}
	c.unlockAndFlush()
}

// InvalidateTag marks every entry tagged with tag stale across all query families in O(k).
func (c *Client) InvalidateTag(tag Tag) {
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return
	}
	for e := range c.byTag[tag] {
		e.invalidateFromTag(c)
	}
	c.unlockAndFlush()
}

// Cancel cancels any in-flight fetch for (def, key) and advances writeGen.
func (c *Client) Cancel[K comparable, V any](def *QueryDef[K, V], key K) {
	c.mu.Lock()
	tbl := bucketOf(c, def)
	if e, ok := tbl.entries[key]; ok {
		e.writeGen++
		if f := e.activeFlight; f != nil {
			if f.retryStop != nil {
				f.retryStop()
				f.retryStop = nil
			}
			f.cancel()
			f.err = context.Canceled
			f.finish()
			e.activeFlight = nil
			e.fetching = false
			e.paused = false
			e.enqueueObservers(c)
		}
	}
	c.unlockAndFlush()
}

// Prefetch warms the cache for (def, key) if missing or stale without returning errors.
// Respects SkipPrefetchMetered and joins any in-flight singleflight request.
func (c *Client) Prefetch[K comparable, V any](ctx context.Context, def *QueryDef[K, V], key K) {
	c.mu.Lock()
	if c.closed.Load() || !c.online || (c.opts.SkipPrefetchMetered && c.metered) {
		c.mu.Unlock()
		return
	}
	tbl := bucketOf(c, def)
	e := tbl.getOrCreateLocked(c, key)
	if !e.isStale(c.clock.Now(), c.staleTimeOf(def.spec.StaleTime)) {
		c.mu.Unlock()
		return
	}
	hasDone := ctx != nil && ctx.Done() != nil
	f := c.startOrJoinFlightLocked(tbl, e, !hasDone)
	if f == nil {
		c.unlockAndFlush()
		return
	}
	if hasDone {
		f.waiters++
		c.unlockAndFlush()
		go func() {
			select {
			case <-f.done:
				c.mu.Lock()
				c.releaseWaiterLocked(tbl, e, f)
				c.unlockAndFlush()
			case <-ctx.Done():
				c.mu.Lock()
				c.releaseWaiterLocked(tbl, e, f)
				c.unlockAndFlush()
			}
		}()
		return
	}
	c.unlockAndFlush()
}

// Ensure returns fresh cached data synchronously (zero goroutines), or joins/starts
// a reference-counted singleflight fetch and awaits completion respecting ctx.
func (c *Client) Ensure[K comparable, V any](ctx context.Context, def *QueryDef[K, V], key K) (V, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		var zero V
		return zero, err
	}

	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		var zero V
		return zero, context.Canceled
	}
	tbl := bucketOf(c, def)
	e := tbl.getOrCreateLocked(c, key)
	if !e.isStale(c.clock.Now(), c.staleTimeOf(def.spec.StaleTime)) {
		val := e.data
		c.mu.Unlock()
		return val, nil
	}
	f := c.startOrJoinFlightLocked(tbl, e, false)
	if f == nil {
		c.unlockAndFlush()
		var zero V
		return zero, fmt.Errorf("query: offline")
	}
	f.waiters++
	c.unlockAndFlush()

	select {
	case <-f.done:
		c.mu.Lock()
		res, err := f.res, f.err
		c.releaseWaiterLocked(tbl, e, f)
		c.unlockAndFlush()
		return res, err
	case <-ctx.Done():
		c.mu.Lock()
		c.releaseWaiterLocked(tbl, e, f)
		c.unlockAndFlush()
		var zero V
		return zero, ctx.Err()
	}
}
