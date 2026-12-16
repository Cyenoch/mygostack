package query

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	defaultGCTime        = 5 * time.Minute
	defaultFocusThrottle = 2 * time.Second
)

// ErrOffline is returned by Ensure when the client is offline.
var ErrOffline = errors.New("query: offline")

// ClientOptions sets shared defaults. Non-positive DefaultStaleTime makes
// data immediately stale. DefaultGCTime defaults to five minutes when zero.
// A negative default evicts unused entries immediately.
type ClientOptions struct {
	DefaultStaleTime    time.Duration
	DefaultGCTime       time.Duration
	DefaultRetry        RetryPolicy
	FocusThrottle       time.Duration
	Clock               Clock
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
	collectMetered(*[]entryObserver)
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
	res           V
	err           error
	retryAttempt  int
	retryStop     func() bool
}

// Only the attached flight can settle, under Client.mu.
func (e *entry[K, V]) finishFlight(val V, err error) {
	f := e.activeFlight
	e.activeFlight = nil
	e.fetch = FetchIdle
	if f == nil {
		return
	}
	if f.retryStop != nil {
		f.retryStop()
	}
	f.res, f.err = val, err
	f.cancel()
	close(f.done)
}

func (e *entry[K, V]) cancelFlight() {
	var zero V
	e.finishFlight(zero, context.Canceled)
}

type entryObserver interface {
	scheduleSync()
	isActiveObserver() bool
	wantsReconnectRefetch() bool
	syncPollState()
	pausesOnMetered() bool
}

type cachedValue[V any] struct {
	hasData     bool
	data        V
	err         error
	updatedAt   time.Time
	invalidated bool
}

type entry[K comparable, V any] struct {
	table *table[K, V]
	key   K

	cachedValue[V]
	dataVer      uint64
	fetch        FetchStatus
	writeGen     uint64
	gcGen        uint64
	activeFlight *flight[V]
	gcStop       func() bool
	observers    map[entryObserver]uint64 // Write generation accepted as fresh on binding.
	previousFor  map[*observer[K, V]]struct{}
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

func (e *entry[K, V]) hasReconnectObserver() bool {
	for obs := range e.observers {
		if obs.isActiveObserver() && obs.wantsReconnectRefetch() {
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

// getOrCreateEntryLocked returns the entry and whether this call created it.
// A nil entry signals that the operation was aborted while computing tags.
func getOrCreateEntryLocked[K comparable, V any](c *Client, t *table[K, V], k K, shouldAbort func() bool) (*entry[K, V], bool) {
	if e, ok := t.entries[k]; ok {
		return e, false
	}
	var tags []Tag
	if tagsFn := t.def.spec.Tags; tagsFn != nil {
		c.mu.Unlock()
		tags = tagsFn(k)
		c.mu.Lock()
		if c.closed.Load() || (shouldAbort != nil && shouldAbort()) {
			return nil, false
		}
		if e, ok := t.entries[k]; ok {
			return e, false
		}
	}
	e := &entry[K, V]{
		table:     t,
		key:       k,
		observers: make(map[entryObserver]uint64),
		tags:      tags,
	}
	for _, tag := range tags {
		set := c.byTag[tag]
		if set == nil {
			set = make(map[anyEntry]struct{})
			c.byTag[tag] = set
		}
		set[e] = struct{}{}
	}
	t.entries[k] = e
	return e, true
}

func (t *table[K, V]) deleteEntryLocked(c *Client, e *entry[K, V]) {
	c.cancelGCLocked(e)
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
	e.writeGen++
	e.cancelFlight()
	if e.hasActiveObserver() {
		c.startOrJoinFlightLocked(t, e, false)
	} else {
		e.enqueueObservers(c)
		if len(e.observers) == 0 {
			c.scheduleGCLocked(t, e)
		}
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

func (t *table[K, V]) collectMetered(out *[]entryObserver) {
	for _, e := range t.entries {
		for obs := range e.observers {
			if obs.pausesOnMetered() {
				*out = append(*out, obs)
			}
		}
	}
}

func (t *table[K, V]) onOnline(c *Client) {
	for _, e := range t.entries {
		if f := e.activeFlight; f != nil {
			if e.fetch != FetchPaused {
				continue
			}
			if f.waiters > 0 || f.keepAlive || e.hasReconnectObserver() {
				c.launchFetchAttempt(t, e, f)
			} else {
				var zero V
				e.finishFlight(zero, ErrOffline)
				e.enqueueObservers(c)
				c.scheduleGCLocked(t, e)
			}
		} else if e.hasReconnectObserver() && e.isStale(c.clock.Now(), c.staleTimeOf(t.def.spec.StaleTime)) {
			c.startOrJoinFlightLocked(t, e, false)
		} else if e.fetch == FetchPaused {
			e.fetch = FetchIdle
			e.enqueueObservers(c)
			c.scheduleGCLocked(t, e)
		}
	}
}

func (t *table[K, V]) clearAll(c *Client) {
	for _, e := range t.entries {
		c.cancelGCLocked(e)
		e.cancelFlight()
	}
	clear(t.entries)
}

// Client is the shared query cache, singleflight deduplicator, and lifecycle coordinator.
type Client struct {
	mu          sync.Mutex
	opts        ClientOptions
	clock       Clock
	buckets     map[any]anyTable
	byTag       map[Tag]map[anyEntry]struct{}
	notifyQueue []entryObserver

	winMu        sync.Mutex
	windowCounts map[*ui.Context]int

	online  bool
	metered atomic.Bool
	closed  atomic.Bool
	app     *appBinding
	baseCtx context.Context
	cancel  context.CancelFunc
}

// NewClient creates a cache and panics if given more than one configuration.
func NewClient(opts ...ClientOptions) *Client {
	var cfg ClientOptions
	if len(opts) > 1 {
		panic("query: NewClient accepts at most one ClientOptions")
	}
	if len(opts) == 1 {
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
		opts:         cfg,
		clock:        clk,
		buckets:      make(map[any]anyTable),
		byTag:        make(map[Tag]map[anyEntry]struct{}),
		windowCounts: make(map[*ui.Context]int),
		online:       true,
		baseCtx:      baseCtx,
		cancel:       cancel,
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

// AttachApp binds network monitoring and memory pressure eviction on the UI
// thread. Before App.Run, binding waits for App.OnReady. Each call returns
// an idempotent release function. The last release or Close detaches the
// binding. A nil or closed client returns a no-op.
func (c *Client) AttachApp() func() {
	if c == nil {
		return func() {}
	}
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return func() {}
	}
	if b := c.app; b != nil {
		b.owners++
		c.mu.Unlock()
		return sync.OnceFunc(b.release)
	}
	b := &appBinding{owners: 1}
	b.client.Store(c)
	c.app = b
	if !mygo.App.IsReady() {
		start := sync.OnceFunc(b.start)
		b.off = mygo.App.OnReady(start)
		c.mu.Unlock()
		if mygo.App.IsReady() { // Ready raced with registration.
			mygo.App.WhenReady(start)
		}
	} else {
		c.mu.Unlock()
		b.start()
	}
	return sync.OnceFunc(b.release)
}

// MyGo can retain removed listeners or already have snapshotted them.
// Clearing client releases the cache and disables those callbacks.
type appBinding struct {
	client atomic.Pointer[Client]
	// Client.mu guards owners and off.
	owners int
	off    func()
}

func (b *appBinding) start() {
	c := b.client.Load()
	if c == nil {
		return
	}
	status := mygo.Network.Status()
	c.mu.Lock()
	if c.app != b {
		c.mu.Unlock()
		return
	}
	if b.off != nil {
		b.off()
	}
	offNet := mygo.Network.OnChanged(b.networkChanged)
	offMem := mygo.App.OnMemoryWarning(func() {
		if c := b.client.Load(); c != nil {
			c.EvictUnused()
		}
	})
	b.off = func() { offNet(); offMem() }
	c.mu.Unlock()
	b.networkChanged(status)
}

func (b *appBinding) networkChanged(s mygo.NetworkStatus) {
	if c := b.client.Load(); c != nil {
		c.SetOnline(s.Online)
		c.SetMetered(s.Metered)
	}
}

func (b *appBinding) release() {
	if c := b.client.Load(); c != nil {
		c.mu.Lock()
		b.owners--
		if b.owners == 0 && c.app == b {
			c.detachAppLocked()
		}
		c.mu.Unlock()
	}
}

func (c *Client) detachAppLocked() {
	if b := c.app; b != nil {
		c.app = nil
		b.client.Store(nil)
		if b.off != nil {
			b.off()
			b.off = nil
		}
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
	var affected []entryObserver
	if c.metered.Swap(metered) != metered {
		for _, tbl := range c.buckets {
			tbl.collectMetered(&affected)
		}
	}
	c.mu.Unlock()
	if len(affected) > 0 {
		c.dispatchUI(func() {
			for _, obs := range affected {
				obs.syncPollState()
			}
		})
	}
}

// EvictUnused immediately removes all entries with no observers and no active flight.
func (c *Client) EvictUnused() {
	c.mu.Lock()
	for _, tbl := range c.buckets {
		tbl.evictUnused(c)
	}
	c.mu.Unlock()
}

// Close detaches app hooks, cancels in-flight fetches, stops timers and clears caches.
func (c *Client) Close() {
	c.mu.Lock()
	if !c.closed.CompareAndSwap(false, true) {
		c.mu.Unlock()
		return
	}
	c.detachAppLocked()
	c.cancel()
	for _, tbl := range c.buckets {
		tbl.clearAll(c)
	}
	clear(c.buckets)
	clear(c.byTag)
	c.notifyQueue = nil
	c.mu.Unlock()
}

func (c *Client) registerWindow(win *ui.Context) {
	if win == nil {
		return
	}
	c.winMu.Lock()
	c.windowCounts[win]++
	c.winMu.Unlock()
}

func (c *Client) unregisterWindow(win *ui.Context) {
	if win == nil {
		return
	}
	c.winMu.Lock()
	if n := c.windowCounts[win]; n <= 1 {
		delete(c.windowCounts, win)
	} else {
		c.windowCounts[win] = n - 1
	}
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
// Never invokes fn synchronously on non-UI worker threads when no windows are registered.
func (c *Client) dispatchUI(fn func()) {
	if c.closed.Load() {
		return
	}
	c.winMu.Lock()
	if len(c.windowCounts) == 0 {
		c.winMu.Unlock()
		return
	}
	wins := make([]*ui.Context, 0, len(c.windowCounts))
	for w := range c.windowCounts {
		wins = append(wins, w)
	}
	c.winMu.Unlock()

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

func lookupBucket[K comparable, V any](c *Client, def *QueryDef[K, V]) *table[K, V] {
	if raw, ok := c.buckets[def]; ok {
		return raw.(*table[K, V])
	}
	return nil
}

func bucketOf[K comparable, V any](c *Client, def *QueryDef[K, V]) *table[K, V] {
	if tbl := lookupBucket(c, def); tbl != nil {
		return tbl
	}
	tbl := newTable(def)
	c.buckets[def] = tbl
	return tbl
}

func lookupEntry[K comparable, V any](c *Client, def *QueryDef[K, V], key K) *entry[K, V] {
	if tbl := lookupBucket(c, def); tbl != nil {
		return tbl.entries[key]
	}
	return nil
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
		// Preserve the existing idle expiration deadline across repeated invalidations.
		return
	}
	gcTime := c.gcTimeOf(t.def.spec.GCTime)
	if gcTime <= 0 {
		t.deleteEntryLocked(c, e)
		return
	}
	e.gcGen++
	token := e.gcGen
	e.gcStop = c.clock.AfterFunc(gcTime, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.closed.Load() || e.gcGen != token || len(e.observers) > 0 || e.activeFlight != nil {
			return
		}
		e.gcStop = nil
		if cur, ok := t.entries[e.key]; ok && cur == e {
			t.deleteEntryLocked(c, e)
		}
	})
}

func (c *Client) cancelGCLocked[K comparable, V any](e *entry[K, V]) {
	e.gcGen++
	if e.gcStop != nil {
		e.gcStop()
		e.gcStop = nil
	}
}

func (c *Client) startOrJoinFlightLocked[K comparable, V any](t *table[K, V], e *entry[K, V], keepAlive bool) *flight[V] {
	if c.closed.Load() {
		return nil
	}
	c.cancelGCLocked(e)
	if f := e.activeFlight; f != nil {
		if keepAlive {
			f.keepAlive = true
		}
		return f
	}
	if !c.online {
		e.fetch = FetchPaused
		e.enqueueObservers(c)
		if len(e.observers) == 0 {
			c.scheduleGCLocked(t, e)
		}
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
	c.launchFetchAttempt(t, e, f)
	return f
}

// catchPanic preserves the failing callback's stack at a worker boundary.
func catchPanic(err *error) {
	if r := recover(); r != nil {
		*err = &ui.PanicError{Value: r, Stack: debug.Stack()}
	}
}

func (c *Client) launchFetchAttempt[K comparable, V any](t *table[K, V], e *entry[K, V], f *flight[V]) {
	if !c.online {
		e.fetch = FetchPaused
		e.enqueueObservers(c)
		return
	}
	if e.fetch != FetchFetching {
		e.fetch = FetchFetching
		e.enqueueObservers(c)
	}
	spec := t.def.spec
	prev, hasData := e.data, e.hasData
	go func() {
		var val V
		var err error
		var same, retry bool
		var delay time.Duration
		func() {
			defer catchPanic(&err)
			if spec.Fetch == nil {
				err = fmt.Errorf("query: nil Fetch function on %q", spec.Name)
				return
			}
			val, err = spec.Fetch(f.ctx, e.key)
			if f.ctx.Err() != nil {
				return
			}
			if err != nil {
				var p *ui.PanicError
				if !errors.As(err, &p) {
					delay, retry = c.retryPolicyOf(spec.Retry)(f.retryAttempt+1, err)
				}
			} else if hasData && spec.Equal != nil {
				same = spec.Equal(prev, val)
			}
		}()

		c.mu.Lock()
		defer c.unlockAndFlush()
		if e.activeFlight != f {
			return
		}
		if retry {
			f.retryAttempt++
			if !c.online {
				e.fetch = FetchPaused
				e.enqueueObservers(c)
				return
			}
			f.retryStop = c.clock.AfterFunc(delay, func() {
				c.mu.Lock()
				defer c.unlockAndFlush()
				if e.activeFlight == f {
					f.retryStop = nil
					c.launchFetchAttempt(t, e, f)
				}
			})
			return
		}
		if err == nil {
			// A rollback can restore different data while this fetch is running.
			e.store(val, same && e.writeGen == f.startWriteGen, c.clock.Now())
		} else {
			var zero V
			e.err = err
			e.finishFlight(zero, err)
		}
		e.enqueueObservers(c)
		c.scheduleGCLocked(t, e)
	}()
}

func (e *entry[K, V]) store(val V, same bool, now time.Time) {
	e.writeGen++
	if !same {
		e.data = val
		e.dataVer++
	}
	e.hasData = true
	e.err = nil
	e.invalidated = false
	e.updatedAt = now
	e.finishFlight(val, nil)
}

func (c *Client) cancelFlightIfUnneededLocked[K comparable, V any](t *table[K, V], e *entry[K, V], f *flight[V]) {
	if f == nil || e.activeFlight != f {
		return
	}
	if f.waiters == 0 && !f.keepAlive && len(e.observers) == 0 {
		e.cancelFlight()
		c.scheduleGCLocked(t, e)
	}
}

func (c *Client) releaseWaiterLocked[K comparable, V any](t *table[K, V], e *entry[K, V], f *flight[V]) {
	if f == nil {
		return
	}
	if f.waiters > 0 {
		f.waiters--
	}
	c.cancelFlightIfUnneededLocked(t, e, f)
}

// WaiterCount returns the number of active Ensure/Prefetch waiters on (def, key).
func (c *Client) WaiterCount[K comparable, V any](def *QueryDef[K, V], key K) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := lookupEntry(c, def, key); e != nil && e.activeFlight != nil {
		return e.activeFlight.waiters
	}
	return 0
}

// GetData returns the cached value for (def, key) if present, O(1).
func (c *Client) GetData[K comparable, V any](def *QueryDef[K, V], key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := lookupEntry(c, def, key); e != nil && e.hasData {
		return e.data, true
	}
	var zero V
	return zero, false
}

// SetData writes val directly into cache for (def, key), increments writeGen to guard
// against stale in-flight fetches, and notifies UI observers. Clone mutable
// storage before updating it. Values are shared by all readers.
func (c *Client) SetData[K comparable, V any](def *QueryDef[K, V], key K, val V) {
	c.setData(def, key, val, false)
}

// SeedIfAbsent stores a snapshot only if the key has neither data nor an
// in-flight fetch. A successful seed clears any prior error and notifies observers.
// Freshness starts at updatedAt, with future times clamped to the client's
// clock. A stale snapshot refreshes on the next active subscription.
// It reports whether it wrote the snapshot. A nil or closed client, nil
// definition, invalid key or zero timestamp always returns false.
func (c *Client) SeedIfAbsent[K comparable, V any](d *QueryDef[K, V], key K, value V, updatedAt time.Time) bool {
	if c == nil || d == nil || updatedAt.IsZero() || !validKey(key) {
		return false
	}
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return false
	}
	e, _ := getOrCreateEntryLocked(c, bucketOf(c, d), key, nil)
	if e == nil || e.hasData || e.activeFlight != nil {
		c.mu.Unlock()
		return false
	}
	if now := c.clock.Now(); updatedAt.After(now) {
		updatedAt = now
	}
	e.setDataLocked(c, value, false, updatedAt)
	c.unlockAndFlush()
	return true
}

// SetDataRollback writes val like SetData and returns an idempotent undo for
// Mutation.OnMutate. Undo restores the prior value and freshness, or clears
// missing data. A later write, successful fetch, invalidation, cancellation or
// eviction supersedes it. Closed clients and invalid map keys return a no-op.
func (c *Client) SetDataRollback[K comparable, V any](def *QueryDef[K, V], key K, val V) func() {
	if c != nil && def != nil && validKey(key) {
		if undo := c.setData(def, key, val, true); undo != nil {
			return undo
		}
	}
	return func() {}
}

// Interface keys can hold incomparable values. Test only the comparison here,
// before taking Client.mu, so invalid keys cannot mask callback panics.
func validKey[K comparable](key K) (valid bool) {
	defer func() {
		if recover() != nil {
			valid = false
		}
	}()
	return key == key
}

func (c *Client) setData[K comparable, V any](def *QueryDef[K, V], key K, val V, optimistic bool) func() {
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return nil
	}
	tbl := bucketOf(c, def)
	e, created := getOrCreateEntryLocked(c, tbl, key, nil)
	if e == nil {
		c.mu.Unlock()
		return nil
	}
	same := false
	for e.hasData && def.spec.Equal != nil {
		origEntry := e
		snapVer := e.dataVer
		snapData := e.data
		c.mu.Unlock()
		eq := def.spec.Equal(snapData, val)
		c.mu.Lock()
		if c.closed.Load() {
			c.mu.Unlock()
			return nil
		}
		e, created = getOrCreateEntryLocked(c, tbl, key, nil)
		if e == nil {
			c.mu.Unlock()
			return nil
		}
		if e == origEntry && e.dataVer == snapVer {
			same = eq
			break
		}
	}
	var before rollbackSnapshot[V]
	if optimistic {
		before = rollbackSnapshot[V]{value: e.cachedValue, dataVer: e.dataVer, created: created, interrupted: e.fetch != FetchIdle}
	}
	e.setDataLocked(c, val, same, c.clock.Now())
	gen := e.writeGen
	c.unlockAndFlush()
	if optimistic {
		return e.rollback(c, gen, before)
	}
	return nil
}

func (e *entry[K, V]) setDataLocked(c *Client, val V, same bool, updatedAt time.Time) {
	c.cancelGCLocked(e)
	e.store(val, same, updatedAt)
	e.enqueueObservers(c)
	c.scheduleGCLocked(e.table, e)
}

type rollbackSnapshot[V any] struct {
	value       cachedValue[V]
	dataVer     uint64
	created     bool
	interrupted bool
}

func (e *entry[K, V]) needsRollbackFetch(c *Client, gen uint64, interrupted bool) bool {
	if e.activeFlight != nil || len(e.observers) == 0 {
		return false
	}
	if interrupted || !e.hasData {
		return (interrupted || e.err == nil) && e.hasActiveObserver()
	}
	// A fresh draft can suppress the refresh normally triggered on binding.
	for obs, freshGen := range e.observers {
		if freshGen == gen && obs.isActiveObserver() {
			return e.isStale(c.clock.Now(), c.staleTimeOf(e.table.def.spec.StaleTime))
		}
	}
	return false
}

func (e *entry[K, V]) rollback(c *Client, gen uint64, before rollbackSnapshot[V]) func() {
	return func() {
		c.mu.Lock()
		defer c.unlockAndFlush()
		if c.closed.Load() || e.table.entries[e.key] != e || e.writeGen != gen {
			return
		}
		// Equal writes share the previous version, including its placeholders.
		if e.dataVer != before.dataVer {
			for o := range e.previousFor {
				if o.prevDataVer == e.dataVer {
					o.clearPreviousLocked()
					if o.curEntry != e {
						c.enqueueNotifyLocked(o)
					}
				}
			}
			e.dataVer++
		}
		e.writeGen++
		e.cachedValue = before.value
		if before.created && len(e.observers) == 0 && e.activeFlight == nil {
			e.table.deleteEntryLocked(c, e)
			return
		}
		if e.needsRollbackFetch(c, gen, before.interrupted) {
			c.startOrJoinFlightLocked(e.table, e, false)
			return
		}
		e.enqueueObservers(c)
	}
}

// Invalidate marks (def, key) stale in O(1), retires any in-flight stale fetch, and
// triggers a background refetch if actively observed.
func (c *Client) Invalidate[K comparable, V any](def *QueryDef[K, V], key K) {
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return
	}
	if e := lookupEntry(c, def, key); e != nil {
		e.table.invalidateEntryLocked(c, e)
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
	if tbl := lookupBucket(c, def); tbl != nil {
		tbl.invalidateAll(c)
	}
	c.unlockAndFlush()
}

// InvalidateWhere marks entries matching the typed predicate pred(K) stale.
// Evaluates pred strictly outside Client.mu to avoid re-entrant deadlocks.
func (c *Client) InvalidateWhere[K comparable, V any](def *QueryDef[K, V], pred func(K) bool) {
	if pred == nil {
		return
	}
	type candidate struct {
		key   K
		entry *entry[K, V]
	}

	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return
	}
	tbl := lookupBucket(c, def)
	if tbl == nil {
		c.mu.Unlock()
		return
	}
	cands := make([]candidate, 0, len(tbl.entries))
	for k, e := range tbl.entries {
		cands = append(cands, candidate{key: k, entry: e})
	}
	c.mu.Unlock()

	var matched []candidate
	for _, cand := range cands {
		if pred(cand.key) {
			matched = append(matched, cand)
		}
	}
	if len(matched) == 0 {
		return
	}

	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return
	}
	for _, cand := range matched {
		if cur, ok := tbl.entries[cand.key]; ok && cur == cand.entry {
			tbl.invalidateEntryLocked(c, cur)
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

// Cancel cancels any in-flight fetch for (def, key), advances writeGen, and reschedules GC if idle.
func (c *Client) Cancel[K comparable, V any](def *QueryDef[K, V], key K) {
	c.mu.Lock()
	if e := lookupEntry(c, def, key); e != nil {
		e.writeGen++
		if f := e.activeFlight; f != nil {
			e.cancelFlight()
			e.enqueueObservers(c)
		}
		if len(e.observers) == 0 {
			c.scheduleGCLocked(e.table, e)
		}
	}
	c.unlockAndFlush()
}

// Prefetch warms the cache for (def, key) if missing or stale without returning errors.
// Respects SkipPrefetchMetered and joins any in-flight singleflight request.
func (c *Client) Prefetch[K comparable, V any](ctx context.Context, def *QueryDef[K, V], key K) {
	abort := func() bool {
		return (ctx != nil && ctx.Err() != nil) || !c.online || (c.opts.SkipPrefetchMetered && c.metered.Load())
	}
	c.mu.Lock()
	if c.closed.Load() || abort() {
		c.mu.Unlock()
		return
	}
	tbl := bucketOf(c, def)
	e, _ := getOrCreateEntryLocked(c, tbl, key, abort)
	if e == nil {
		c.mu.Unlock()
		return
	}
	if !e.isStale(c.clock.Now(), c.staleTimeOf(def.spec.StaleTime)) || abort() {
		c.scheduleGCLocked(tbl, e)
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
			case <-ctx.Done():
			}
			c.mu.Lock()
			c.releaseWaiterLocked(tbl, e, f)
			c.unlockAndFlush()
		}()
		return
	}
	c.unlockAndFlush()
}

// Ensure returns fresh cached data synchronously (zero goroutines), or joins/starts
// a reference-counted fetch. Call off the UI thread. Offline misses return ErrOffline.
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
	e, _ := getOrCreateEntryLocked(c, tbl, key, func() bool { return ctx.Err() != nil })
	if e == nil {
		c.mu.Unlock()
		var zero V
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		return zero, context.Canceled
	}
	if !e.isStale(c.clock.Now(), c.staleTimeOf(def.spec.StaleTime)) {
		val := e.data
		c.mu.Unlock()
		return val, nil
	}
	if err := ctx.Err(); err != nil {
		c.scheduleGCLocked(tbl, e)
		c.mu.Unlock()
		var zero V
		return zero, err
	}
	if !c.online {
		c.scheduleGCLocked(tbl, e)
		c.mu.Unlock()
		var zero V
		return zero, ErrOffline
	}
	f := c.startOrJoinFlightLocked(tbl, e, false)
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
