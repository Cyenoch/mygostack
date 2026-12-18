package query

import (
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
)

// Option configures a subscription independently of its value type.
type Option func(*useConfig)

type useConfig struct {
	keepPreviousData bool
	refetchInterval  time.Duration
	refetchOnFocus   bool
	refetchReconnect bool
	pauseOnMetered   bool
}

// KeepPreviousData shows the previous key's data until the new key loads.
func KeepPreviousData() Option {
	return func(c *useConfig) { c.keepPreviousData = true }
}

// Placeholder binds a fallback to queries with the same value type.
type Placeholder[V any] func() V

// WithPlaceholder supplies a UI-thread fallback for a subscription.
// For example, WithPlaceholder(fn).UseKey(client, def, key, KeepPreviousData()).
func WithPlaceholder[V any](fn func() V) Placeholder[V] { return fn }

// WithRefetchInterval polls every d while the subscription is active.
func WithRefetchInterval(d time.Duration) Option {
	return func(c *useConfig) { c.refetchInterval = d }
}

// WithRefetchOnFocus controls stale refresh on focus. It defaults to true.
func WithRefetchOnFocus(on bool) Option {
	return func(c *useConfig) { c.refetchOnFocus = on }
}

// WithRefetchOnReconnect controls stale refresh on reconnect. It defaults to true.
func WithRefetchOnReconnect(on bool) Option {
	return func(c *useConfig) { c.refetchReconnect = on }
}

// WithPauseOnMetered suspends polling on metered connections.
func WithPauseOnMetered(on bool) Option {
	return func(c *useConfig) { c.pauseOnMetered = on }
}

// Result exposes fine-grained reactive signals and explicit lifecycle states for a query.
type Result[V any] struct {
	dataSig        *ui.Signal[V]
	hasDataSig     *ui.Signal[bool]
	statusSig      *ui.Signal[Status]
	fetchSig       *ui.Signal[FetchStatus]
	errSig         *ui.Signal[error]
	placeholderSig *ui.Signal[bool]
	phaseSig       *ui.Signal[Phase]

	dataVer   uint64
	refetchFn func()
}

// Data tracks the shared, read-only cache or placeholder value.
func (r *Result[V]) Data() V { return r.dataSig.Get() }

// PeekData returns the cached value without subscribing.
func (r *Result[V]) PeekData() V { return r.dataSig.Peek() }

// DataOk returns (data, hasData) reactively, ideal for Go comma-ok dependent queries.
func (r *Result[V]) DataOk() (V, bool) {
	if !r.hasDataSig.Get() {
		var zero V
		return zero, false
	}
	return r.dataSig.Get(), true
}

// HasData reports whether data (real or placeholder) is available.
func (r *Result[V]) HasData() bool { return r.hasDataSig.Get() }

// Status returns the coarse Status axis reactively.
func (r *Result[V]) Status() Status { return r.statusSig.Get() }

// FetchStatus returns the background FetchStatus axis reactively.
func (r *Result[V]) FetchStatus() FetchStatus { return r.fetchSig.Get() }

// Err returns the latest error reactively.
func (r *Result[V]) Err() error { return r.errSig.Get() }

// PeekErr returns the latest error without subscribing.
func (r *Result[V]) PeekErr() error { return r.errSig.Peek() }

// IsPlaceholder reports whether Data currently reflects previous/placeholder data.
func (r *Result[V]) IsPlaceholder() bool { return r.placeholderSig.Get() }

// Phase returns the exhaustive 6-state lifecycle Phase reactively.
func (r *Result[V]) Phase() Phase { return r.phaseSig.Get() }

// Refetch on the UI thread cancels the current flight and forces a refresh.
func (r *Result[V]) Refetch() {
	if r.refetchFn != nil {
		r.refetchFn()
	}
}

type pubKind uint8

const (
	pubNone pubKind = iota
	pubEntry
	pubKeepPrev
	pubPlaceholder
)

type dataPubState[K comparable, V any] struct {
	kind    pubKind
	entry   *entry[K, V]
	dataVer uint64
}

func (a dataPubState[K, V]) sameValueSource(b dataPubState[K, V]) bool {
	if a.kind == pubNone && b.kind == pubNone {
		return true
	}
	if (a.kind == pubEntry || a.kind == pubKeepPrev) && (b.kind == pubEntry || b.kind == pubKeepPrev) {
		return a.entry != nil && a.entry == b.entry && a.dataVer == b.dataVer
	}
	return false
}

type observer[K comparable, V any] struct {
	client      *Client
	def         *QueryDef[K, V]
	table       *table[K, V]
	cfg         useConfig
	placeholder func() V
	win         *ui.Context
	result      *Result[V]

	keyTick       *ui.Signal[uint64]
	winActive     ui.Reader[bool]
	effectiveAct  atomic.Bool
	nextFocusAt   time.Time
	pollCancel    func()
	disposed      atomic.Bool
	syncScheduled atomic.Bool

	// Binding changes run on the UI thread under client.mu.
	curEntry    *entry[K, V]
	prevData    V
	prevEntry   *entry[K, V]
	prevDataVer uint64

	// Owned by UI thread.
	pub dataPubState[K, V]
}

func (o *observer[K, V]) isActiveObserver() bool {
	return !o.disposed.Load() && o.effectiveAct.Load()
}

func (o *observer[K, V]) wantsReconnectRefetch() bool {
	return o.cfg.refetchReconnect
}

func (o *observer[K, V]) scheduleSync() {
	if o.disposed.Load() || o.client.closed.Load() {
		return
	}
	if !o.syncScheduled.CompareAndSwap(false, true) {
		return
	}
	o.client.dispatchUI(func() {
		if !o.syncScheduled.Swap(false) || o.disposed.Load() || o.client.closed.Load() {
			return
		}
		o.syncFromEntry()
	})
}

func (o *observer[K, V]) clearPreviousLocked() {
	if o.prevEntry != nil {
		delete(o.prevEntry.previousFor, o)
		o.prevEntry = nil
		o.prevDataVer = 0
		var zero V
		o.prevData = zero
	}
}

func (o *observer[K, V]) syncFromEntry() {
	o.client.mu.Lock()
	if o.client.closed.Load() {
		o.client.mu.Unlock()
		return
	}
	o.syncScheduled.Store(false)
	var (
		hasData       bool
		data          V
		err           error
		fetch         FetchStatus
		isPlaceholder bool
		tryPlacehold  bool
		desired       dataPubState[K, V]
	)
	if o.curEntry != nil {
		e := o.curEntry
		if e.hasData {
			hasData = true
			data = e.data
			if o.cfg.keepPreviousData {
				if o.prevEntry != e {
					o.clearPreviousLocked()
					if e.previousFor == nil {
						e.previousFor = make(map[*observer[K, V]]struct{})
					}
					e.previousFor[o] = struct{}{}
					o.prevEntry = e
				}
				o.prevData = e.data
				o.prevDataVer = e.dataVer
			}
			desired = dataPubState[K, V]{kind: pubEntry, entry: e, dataVer: e.dataVer}
		} else if o.prevEntry != nil {
			hasData = true
			data = o.prevData
			isPlaceholder = true
			desired = dataPubState[K, V]{kind: pubKeepPrev, entry: o.prevEntry, dataVer: o.prevDataVer}
		} else if o.placeholder != nil {
			tryPlacehold = true
		}
		err = e.err
		fetch = e.fetch
	}
	o.client.mu.Unlock()

	// Call user placeholder callback strictly outside Client.mu to allow re-entrant Client reads.
	if tryPlacehold {
		hasData = true
		data = o.placeholder()
		isPlaceholder = true
		desired = dataPubState[K, V]{kind: pubPlaceholder}
	}

	o.applySignals(hasData, isPlaceholder, data, desired, err, fetch)
}

func (o *observer[K, V]) applySignals(hasData, isPlaceholder bool, data V, desired dataPubState[K, V], err error, fetch FetchStatus) {
	status := StatusPending
	if hasData && !isPlaceholder {
		status = StatusSuccess
	} else if err != nil && fetch == FetchIdle {
		status = StatusError
	}

	phase := computePhase(hasData, isPlaceholder, fetch, err)

	if !o.pub.sameValueSource(desired) {
		equal := o.def.spec.Equal
		if !hasData || o.pub.kind == pubNone || equal == nil || !equal(o.result.PeekData(), data) {
			o.result.dataVer++
			o.result.dataSig.Set(data)
		}
	}
	o.pub = desired
	o.result.hasDataSig.Set(hasData)
	o.result.errSig.Set(err)
	o.result.placeholderSig.Set(isPlaceholder)
	o.result.fetchSig.Set(fetch)
	o.result.statusSig.Set(status)
	o.result.phaseSig.Set(phase)
}

func (o *observer[K, V]) rebindKey(key K, enabled, active, force bool) {
	c := o.client
	c.mu.Lock()
	if o.disposed.Load() || c.closed.Load() {
		c.mu.Unlock()
		o.stopPoll()
		return
	}
	if o.curEntry != nil && (!enabled || o.curEntry.key != key) {
		o.detachLocked()
	}
	o.effectiveAct.Store(active)
	if !enabled {
		o.clearPreviousLocked()
		var zero V
		c.unlockAndFlush()
		o.syncPollState()
		o.applySignals(false, false, zero, dataPubState[K, V]{kind: pubNone}, nil, FetchIdle)
		return
	}

	if o.curEntry == nil {
		o.table = bucketOf(c, o.def)
		e, _ := getOrCreateEntryLocked(c, o.table, key, o.disposed.Load)
		if e == nil {
			c.unlockAndFlush()
			o.stopPoll()
			return
		}
		c.cancelGCLocked(e)
		o.curEntry = e
		e.observers[o] = 0
	}
	e := o.curEntry
	if force {
		o.table.invalidateEntryLocked(c, e)
	} else if active && e.activeFlight == nil {
		if e.isStale(c.clock.Now(), c.staleTimeOf(o.def.spec.StaleTime)) {
			c.startOrJoinFlightLocked(o.table, e, false)
		} else {
			e.observers[o] = e.writeGen
		}
	}
	c.unlockAndFlush()
	o.syncPollState()
	o.syncFromEntry()
}

func (o *observer[K, V]) detachLocked() {
	if o.curEntry == nil {
		return
	}
	e := o.curEntry
	delete(e.observers, o)
	o.curEntry = nil
	o.client.cancelFlightIfUnneededLocked(o.table, e, e.activeFlight)
	if len(e.observers) == 0 && e.activeFlight == nil {
		o.client.scheduleGCLocked(o.table, e)
	}
}

func (o *observer[K, V]) stopPoll() {
	if o.pollCancel != nil {
		o.pollCancel()
		o.pollCancel = nil
	}
}

func (o *observer[K, V]) syncPollState() {
	if o.shouldPoll() {
		if o.pollCancel == nil {
			o.startPoll()
		}
		return
	}
	o.stopPoll()
}

func (o *observer[K, V]) pausesOnMetered() bool {
	return o.cfg.pauseOnMetered && o.cfg.refetchInterval > 0
}

func (o *observer[K, V]) shouldPoll() bool {
	return !o.disposed.Load() &&
		!o.client.closed.Load() &&
		o.curEntry != nil &&
		o.effectiveAct.Load() &&
		o.cfg.refetchInterval > 0 &&
		(!o.cfg.pauseOnMetered || !o.client.metered.Load())
}

func (o *observer[K, V]) pollRefetch() {
	c := o.client
	c.mu.Lock()
	if o.disposed.Load() || c.closed.Load() || o.curEntry == nil {
		c.mu.Unlock()
		return
	}
	c.startOrJoinFlightLocked(o.table, o.curEntry, false)
	c.unlockAndFlush()
	o.syncFromEntry()
}

func (o *observer[K, V]) startPoll() {
	o.stopPoll()
	if !o.shouldPoll() {
		return
	}
	o.pollCancel = o.win.After(o.cfg.refetchInterval, func() {
		o.pollCancel = nil
		if !o.shouldPoll() {
			return
		}
		o.pollRefetch()
		o.startPoll()
	})
}

// UseKey subscribes the current Owner to a fixed key.
func UseKey[K comparable, V any](h Handle, def *QueryDef[K, V], key K, opts ...Option) *Result[V] {
	return def.placeholder.UseKey(h, def, key, opts...)
}

// UseKey subscribes to a fixed key with this fallback.
func (p Placeholder[V]) UseKey[K comparable](h Handle, def *QueryDef[K, V], key K, opts ...Option) *Result[V] {
	return p.Use(h, def, func() K { return key }, opts...)
}

// Use subscribes the current Owner to keyFn on the UI thread. Cached values
// are available synchronously. A nil keyFn selects the zero key.
func Use[K comparable, V any](h Handle, def *QueryDef[K, V], keyFn func() K, opts ...Option) *Result[V] {
	return def.placeholder.Use(h, def, keyFn, opts...)
}

// Use subscribes to a reactive key with this fallback.
func (p Placeholder[V]) Use[K comparable](h Handle, def *QueryDef[K, V], keyFn func() K, opts ...Option) *Result[V] {
	return p.UseConditional(h, def, func() (K, bool) {
		if keyFn == nil {
			var zero K
			return zero, true
		}
		return keyFn(), true
	}, opts...)
}

// UseConditional subscribes to (def, k) when keyFn() returns (k, true), and pauses/clears
// the result when keyFn is nil or returns (_, false).
func UseConditional[K comparable, V any](h Handle, def *QueryDef[K, V], keyFn func() (K, bool), opts ...Option) *Result[V] {
	return def.placeholder.UseConditional(h, def, keyFn, opts...)
}

// UseConditional applies this fallback only while the query is enabled.
func (p Placeholder[V]) UseConditional[K comparable](h Handle, def *QueryDef[K, V], keyFn func() (K, bool), opts ...Option) *Result[V] {
	client, activeGate := h.resolveHandle()
	cfg := useConfig{refetchOnFocus: true, refetchReconnect: true}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	var zero V
	res := &Result[V]{
		dataSig:        ui.NewSignalFunc(zero, nil),
		hasDataSig:     ui.NewSignal(false),
		statusSig:      ui.NewSignal(StatusPending),
		fetchSig:       ui.NewSignal(FetchIdle),
		errSig:         ui.NewSignalFunc[error](nil, func(a, b error) bool { return a == nil && b == nil }),
		placeholderSig: ui.NewSignal(false),
		phaseSig:       ui.NewSignal(PhaseLoading),
	}
	if client.closed.Load() {
		return res
	}
	win := ui.Current()
	client.registerWindow(win)
	obs := &observer[K, V]{
		client:      client,
		def:         def,
		placeholder: p,
		cfg:         cfg,
		win:         win,
		result:      res,
		keyTick:     ui.NewSignal[uint64](0),
		winActive:   win.WindowActive(),
	}
	res.refetchFn = func() {
		obs.keyTick.Set(obs.keyTick.Peek() + 1)
	}

	ui.OnCleanup(func() {
		obs.disposed.Store(true)
		obs.stopPoll()
		client.mu.Lock()
		obs.detachLocked()
		obs.clearPreviousLocked()
		client.unlockAndFlush()
		client.unregisterWindow(win)
	})

	// Read the key and visibility together so activation only refreshes the final key.
	type binding struct {
		key     K
		enabled bool
		active  bool
		tick    uint64
	}
	ui.Watch(func() binding {
		b := binding{tick: obs.keyTick.Get(), active: !win.WindowHidden().Get()}
		if activeGate != nil {
			b.active = b.active && activeGate.Get()
		}
		if keyFn != nil {
			b.key, b.enabled = keyFn()
		}
		return b
	}, func(cur, prev binding) {
		obs.rebindKey(cur.key, cur.enabled, cur.active, cur.tick != prev.tick)
	})

	// Watch window focus for RefetchOnFocus (gated by activeGate and FocusThrottle).
	focusMounted := false
	ui.Watch(
		func() bool { return obs.winActive.Get() },
		func(focused, prev bool) {
			if !focusMounted {
				focusMounted = true
				return
			}
			if !focused || prev || !obs.cfg.refetchOnFocus || !obs.effectiveAct.Load() {
				return
			}
			now := obs.client.clock.Now()
			if now.Before(obs.nextFocusAt) {
				return
			}
			obs.nextFocusAt = now.Add(obs.client.opts.FocusThrottle)
			obs.client.mu.Lock()
			if obs.curEntry != nil && obs.curEntry.isStale(now, obs.client.staleTimeOf(obs.def.spec.StaleTime)) {
				obs.client.startOrJoinFlightLocked(obs.table, obs.curEntry, false)
			}
			obs.client.unlockAndFlush()
			obs.syncFromEntry()
		},
	)

	return res
}
