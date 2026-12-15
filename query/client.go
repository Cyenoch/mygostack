package query

import (
	"context"
	"errors"
	"fmt"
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

// ClientOptions configures a shared QueryClient.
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
	clearAll(c *Client)
}

type anyEntry interface {
	invalidateFromTag(c *Client)
}

type flightState uint8

const (
	flightRunning flightState = iota
	flightBackoff
	flightPaused
	flightSettled
)

type flight[V any] struct {
	state         flightState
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

func (f *flight[V]) settle(err error) {
	if f.retryStop != nil {
		f.retryStop()
		f.retryStop = nil
	}
	f.state = flightSettled
	if f.err == nil && err != nil {
		f.err = err
	}
	f.cancel()
	f.doneOnce.Do(func() {
		close(f.done)
	})
}

func (f *flight[V]) settleSuccess(val V) {
	if f.retryStop != nil {
		f.retryStop()
		f.retryStop = nil
	}
	f.state = flightSettled
	f.res = val
	f.err = nil
	f.cancel()
	f.doneOnce.Do(func() {
		close(f.done)
	})
}

type entryObserver interface {
	scheduleSync()
	isActiveObserver() bool
	wantsReconnectRefetch() bool
	syncPollState()
}

type entry[K comparable, V any] struct {
	table *table[K, V]
	key   K

	hasData     bool
	data        V
	dataVer     uint64
	err         error
	updatedAt   time.Time
	invalidated bool
	fetching    bool
	paused      bool

	writeGen     uint64
	gcGen        uint64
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

func getOrCreateEntryLocked[K comparable, V any](c *Client, t *table[K, V], k K, shouldAbort func() bool) (*entry[K, V], bool) {
	if e, ok := t.entries[k]; ok {
		return e, true
	}
	if t.def.spec.Tags == nil {
		e := &entry[K, V]{
			table:     t,
			key:       k,
			observers: make(map[entryObserver]struct{}),
		}
		t.entries[k] = e
		return e, true
	}

	tagsFn := t.def.spec.Tags
	c.mu.Unlock()
	tags := tagsFn(k)
	c.mu.Lock()
	if c.closed.Load() || (shouldAbort != nil && shouldAbort()) {
		return nil, false
	}
	if e, ok := t.entries[k]; ok {
		return e, true
	}
	e := &entry[K, V]{
		table:     t,
		key:       k,
		observers: make(map[entryObserver]struct{}),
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
	if f := e.activeFlight; f != nil {
		f.settle(context.Canceled)
		e.activeFlight = nil
		e.fetching = false
		e.paused = false
	}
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

func (t *table[K, V]) onOnline(c *Client) {
	for _, e := range t.entries {
		if f := e.activeFlight; f != nil && f.state == flightPaused {
			if f.waiters > 0 || f.keepAlive || e.hasReconnectObserver() {
				f.state = flightRunning
				e.paused = false
				e.fetching = true
				e.enqueueObservers(c)
				c.launchFetchAttempt(t, e, f)
			} else {
				f.settle(ErrOffline)
				e.activeFlight = nil
				e.paused = false
				e.fetching = false
				e.enqueueObservers(c)
				if len(e.observers) == 0 {
					c.scheduleGCLocked(t, e)
				}
			}
			continue
		}
		if e.activeFlight == nil && e.paused {
			e.paused = false
			if e.hasReconnectObserver() && e.isStale(c.clock.Now(), c.staleTimeOf(t.def.spec.StaleTime)) {
				c.startOrJoinFlightLocked(t, e, false)
			} else {
				e.enqueueObservers(c)
				if len(e.observers) == 0 {
					c.scheduleGCLocked(t, e)
				}
			}
			continue
		}
		if e.activeFlight == nil && e.hasReconnectObserver() && e.isStale(c.clock.Now(), c.staleTimeOf(t.def.spec.StaleTime)) {
			c.startOrJoinFlightLocked(t, e, false)
		}
	}
}

func (t *table[K, V]) clearAll(c *Client) {
	for _, e := range t.entries {
		c.cancelGCLocked(e)
		if f := e.activeFlight; f != nil {
			f.settle(context.Canceled)
			e.activeFlight = nil
			e.fetching = false
			e.paused = false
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

	winMu        sync.Mutex
	windowCounts map[*ui.Context]int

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
		opts:         cfg,
		clock:        clk,
		buckets:      make(map[uint64]anyTable),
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
		if f.state == flightPaused && c.online {
			f.state = flightRunning
			e.paused = false
			e.fetching = true
			e.enqueueObservers(c)
			c.launchFetchAttempt(t, e, f)
		}
		return f
	}
	if !c.online {
		e.paused = true
		e.fetching = false
		e.enqueueObservers(c)
		if len(e.observers) == 0 {
			c.scheduleGCLocked(t, e)
		}
		return nil
	}
	ctx, cancel := context.WithCancel(c.baseCtx)
	f := &flight[V]{
		state:         flightRunning,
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
	if c.closed.Load() || f.ctx.Err() != nil {
		return
	}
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

		retireIfStale := func() bool {
			if !c.closed.Load() && e.activeFlight == f && f.startWriteGen == e.writeGen && f.ctx.Err() == nil {
				return false
			}
			if e.activeFlight == f {
				f.settle(f.ctx.Err())
				e.activeFlight = nil
				e.fetching = false
				e.paused = false
				if len(e.observers) == 0 {
					c.scheduleGCLocked(t, e)
				}
			}
			c.unlockAndFlush()
			return true
		}

		c.mu.Lock()
		if retireIfStale() {
			return
		}

		if err == nil {
			same := false
			if e.hasData && t.def.equal != nil {
				prevData := e.data
				equalFn := t.def.equal
				c.mu.Unlock()
				same = equalFn(prevData, val)
				c.mu.Lock()
				if retireIfStale() {
					return
				}
			}
			if !e.hasData || !same {
				e.data = val
				e.dataVer++
			}
			e.hasData = true
			e.err = nil
			e.updatedAt = c.clock.Now()
			e.invalidated = false
			e.fetching = false
			e.paused = false
			e.activeFlight = nil
			f.settleSuccess(val)
			e.enqueueObservers(c)
			if len(e.observers) == 0 {
				c.scheduleGCLocked(t, e)
			}
			c.unlockAndFlush()
			return
		}

		// Failure path: invoke Retry policy strictly outside Client.mu to avoid re-entrant deadlocks.
		nextAttempt := f.retryAttempt + 1
		policy := c.retryPolicyOf(t.def.spec.Retry)
		c.mu.Unlock()
		delay, shouldRetry := policy(nextAttempt, err)
		c.mu.Lock()
		if retireIfStale() {
			return
		}
		f.retryAttempt = nextAttempt
		if shouldRetry {
			if !c.online {
				f.state = flightPaused
				e.paused = true
				e.fetching = false
				e.enqueueObservers(c)
				c.unlockAndFlush()
				return
			}
			f.state = flightBackoff
			gen := f.startWriteGen
			f.retryStop = c.clock.AfterFunc(delay, func() {
				c.mu.Lock()
				if c.closed.Load() || e.activeFlight != f || e.writeGen != gen || f.ctx.Err() != nil || f.state != flightBackoff {
					c.mu.Unlock()
					return
				}
				f.retryStop = nil
				if !c.online {
					f.state = flightPaused
					e.paused = true
					e.fetching = false
					e.enqueueObservers(c)
					c.unlockAndFlush()
					return
				}
				f.state = flightRunning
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
		f.settle(err)
		e.enqueueObservers(c)
		if len(e.observers) == 0 {
			c.scheduleGCLocked(t, e)
		}
		c.unlockAndFlush()
	}()
}

func (c *Client) cancelFlightIfUnneededLocked[K comparable, V any](t *table[K, V], e *entry[K, V], f *flight[V]) {
	if f == nil || e.activeFlight != f {
		return
	}
	if f.waiters == 0 && !f.keepAlive && len(e.observers) == 0 {
		f.settle(context.Canceled)
		e.activeFlight = nil
		e.fetching = false
		e.paused = false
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
	tbl := bucketOf(c, def)
	if e, ok := tbl.entries[key]; ok && e.activeFlight != nil {
		return e.activeFlight.waiters
	}
	return 0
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
	e, ok := getOrCreateEntryLocked(c, tbl, key, nil)
	if !ok {
		c.mu.Unlock()
		return
	}
	same := false
	for e.hasData && def.equal != nil {
		origEntry := e
		snapVer := e.dataVer
		snapData := e.data
		c.mu.Unlock()
		eq := def.equal(snapData, val)
		c.mu.Lock()
		if c.closed.Load() {
			c.mu.Unlock()
			return
		}
		e, ok = getOrCreateEntryLocked(c, tbl, key, nil)
		if !ok {
			c.mu.Unlock()
			return
		}
		if e == origEntry && (!e.hasData || e.dataVer == snapVer) {
			same = eq
			break
		}
	}
	c.cancelGCLocked(e)
	e.writeGen++
	if f := e.activeFlight; f != nil {
		f.settleSuccess(val)
		e.activeFlight = nil
	}
	if !e.hasData || !same {
		e.data = val
		e.dataVer++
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

// Invalidate marks (def, key) stale in O(1), retires any in-flight stale fetch, and
// triggers a background refetch if actively observed.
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
	tbl := bucketOf(c, def)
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
	tbl := bucketOf(c, def)
	if e, ok := tbl.entries[key]; ok {
		e.writeGen++
		if f := e.activeFlight; f != nil {
			f.settle(context.Canceled)
			e.activeFlight = nil
			e.fetching = false
			e.paused = false
			e.enqueueObservers(c)
		}
		if len(e.observers) == 0 {
			c.scheduleGCLocked(tbl, e)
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
	e, ok := getOrCreateEntryLocked(c, tbl, key, func() bool {
		return !c.online || (c.opts.SkipPrefetchMetered && c.metered)
	})
	if !ok {
		c.mu.Unlock()
		return
	}
	if !c.online || (c.opts.SkipPrefetchMetered && c.metered) {
		if len(e.observers) == 0 && e.activeFlight == nil {
			c.scheduleGCLocked(tbl, e)
		}
		c.mu.Unlock()
		return
	}
	if !e.isStale(c.clock.Now(), c.staleTimeOf(def.spec.StaleTime)) {
		if len(e.observers) == 0 && e.activeFlight == nil {
			c.scheduleGCLocked(tbl, e)
		}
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
	e, ok := getOrCreateEntryLocked(c, tbl, key, nil)
	if !ok {
		c.mu.Unlock()
		var zero V
		return zero, context.Canceled
	}
	if !e.isStale(c.clock.Now(), c.staleTimeOf(def.spec.StaleTime)) {
		val := e.data
		c.mu.Unlock()
		return val, nil
	}
	f := c.startOrJoinFlightLocked(tbl, e, false)
	if f == nil {
		c.unlockAndFlush()
		var zero V
		return zero, ErrOffline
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
