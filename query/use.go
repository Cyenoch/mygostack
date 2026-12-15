package query

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
)

// UseOption configures a reactive query subscription created by Use or UseConditional.
type UseOption[V any] func(*useConfig[V])

type useConfig[V any] struct {
	keepPreviousData bool
	placeholder      func() (V, bool)
	refetchInterval  time.Duration
	refetchOnFocus   bool
	refetchReconnect bool
	pauseOnMetered   bool
	hasFocusOpt      bool
	hasReconnectOpt  bool
}

// KeepPreviousData retains the previous key's data as placeholder data while a new key loads,
// transitioning Phase to PhasePlaceholder instead of PhaseLoading.
func KeepPreviousData[V any]() UseOption[V] {
	return func(c *useConfig[V]) {
		c.keepPreviousData = true
	}
}

// WithPlaceholder provides fallback placeholder data while a key has no cached value yet.
func WithPlaceholder[V any](fn func() (V, bool)) UseOption[V] {
	return func(c *useConfig[V]) {
		c.placeholder = fn
	}
}

// WithRefetchInterval enables recursive polling every d while the subscription is bound,
// active, and the client is open.
func WithRefetchInterval[V any](d time.Duration) UseOption[V] {
	return func(c *useConfig[V]) {
		c.refetchInterval = d
	}
}

// WithRefetchOnFocus enables/disables refetching stale entries when the window becomes active.
func WithRefetchOnFocus[V any](on bool) UseOption[V] {
	return func(c *useConfig[V]) {
		c.refetchOnFocus = on
		c.hasFocusOpt = true
	}
}

// WithRefetchOnReconnect enables/disables refetching when network connectivity returns.
func WithRefetchOnReconnect[V any](on bool) UseOption[V] {
	return func(c *useConfig[V]) {
		c.refetchReconnect = on
		c.hasReconnectOpt = true
	}
}

// WithPauseOnMetered pauses interval polling when the OS reports a metered connection.
func WithPauseOnMetered[V any](on bool) UseOption[V] {
	return func(c *useConfig[V]) {
		c.pauseOnMetered = on
	}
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

	refetchFn func()
}

// Data returns the cached (or placeholder) value reactively.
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

// Refetch forces a background refresh of the currently bound key.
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
	if a.kind == pubPlaceholder && b.kind == pubPlaceholder {
		return a.entry == b.entry
	}
	if (a.kind == pubEntry || a.kind == pubKeepPrev) && (b.kind == pubEntry || b.kind == pubKeepPrev) {
		return a.entry != nil && a.entry == b.entry && a.dataVer == b.dataVer
	}
	return false
}

type observer[K comparable, V any] struct {
	client *Client
	def    *QueryDef[K, V]
	table  *table[K, V]
	cfg    useConfig[V]
	win    *ui.Context
	result *Result[V]

	keyTick       *ui.Signal[uint64]
	activeGate    ui.Reader[bool]
	winHidden     ui.Reader[bool]
	winActive     ui.Reader[bool]
	effectiveAct  atomic.Bool
	lastFocusAt   time.Time
	pollCancel    func()
	disposed      atomic.Bool
	syncScheduled atomic.Bool

	// Guarded by client.mu (bound also mirrored for UI-thread poll check).
	bound       bool
	boundAt     atomic.Bool
	curKey      K
	curEntry    *entry[K, V]
	hasPrev     bool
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
		o.syncScheduled.Store(false)
		if o.disposed.Load() || o.client.closed.Load() {
			return
		}
		o.syncFromEntry()
	})
}

func (o *observer[K, V]) syncFromEntry() {
	o.client.mu.Lock()
	var (
		hasData       bool
		data          V
		err           error
		fetching      bool
		paused        bool
		isPlaceholder bool
		tryPlacehold  bool
		desired       dataPubState[K, V]
		boundEntry    *entry[K, V]
		hasPrev       = o.hasPrev
		prevData      = o.prevData
		prevEntry     = o.prevEntry
		prevDataVer   = o.prevDataVer
	)
	if o.bound && o.curEntry != nil {
		e := o.curEntry
		boundEntry = e
		if e.hasData {
			hasData = true
			data = e.data
			o.hasPrev = true
			o.prevData = e.data
			o.prevEntry = e
			o.prevDataVer = e.dataVer
			desired = dataPubState[K, V]{kind: pubEntry, entry: e, dataVer: e.dataVer}
		} else if o.cfg.keepPreviousData && hasPrev {
			hasData = true
			data = prevData
			isPlaceholder = true
			desired = dataPubState[K, V]{kind: pubKeepPrev, entry: prevEntry, dataVer: prevDataVer}
		} else if o.cfg.placeholder != nil {
			tryPlacehold = true
		}
		err = e.err
		fetching = e.fetching
		paused = e.paused
	}
	o.client.mu.Unlock()

	// Call user placeholder callback strictly outside Client.mu to allow re-entrant Client reads.
	if tryPlacehold {
		if pv, ok := o.cfg.placeholder(); ok {
			hasData = true
			data = pv
			isPlaceholder = true
			desired = dataPubState[K, V]{kind: pubPlaceholder, entry: boundEntry}
		}
	}

	o.applySignals(hasData, isPlaceholder, data, desired, err, fetching, paused)
}

func (o *observer[K, V]) applySignals(hasData, isPlaceholder bool, data V, desired dataPubState[K, V], err error, fetching, paused bool) {
	fetch := FetchIdle
	if fetching {
		fetch = FetchFetching
	} else if paused {
		fetch = FetchPaused
	}

	status := StatusPending
	if hasData && !isPlaceholder {
		status = StatusSuccess
	} else if err != nil && !fetching && !paused {
		status = StatusError
	}

	phase := computePhase(hasData, isPlaceholder, fetch, err)

	if !o.pub.sameValueSource(desired) {
		o.pub = desired
		o.result.dataSig.Set(data)
	} else {
		o.pub = desired
	}
	o.result.hasDataSig.Set(hasData)
	o.result.errSig.Set(err)
	o.result.placeholderSig.Set(isPlaceholder)
	o.result.fetchSig.Set(fetch)
	o.result.statusSig.Set(status)
	o.result.phaseSig.Set(phase)
}

func (o *observer[K, V]) rebindKey(key K, enabled, force bool) {
	c := o.client
	c.mu.Lock()
	if o.disposed.Load() || c.closed.Load() {
		c.mu.Unlock()
		o.stopPoll()
		return
	}
	if o.bound && o.curEntry != nil && enabled && o.curKey == key {
		if force {
			o.table.invalidateEntryLocked(c, o.curEntry)
		} else if o.effectiveAct.Load() && o.curEntry.isStale(c.clock.Now(), c.staleTimeOf(o.def.spec.StaleTime)) {
			c.startOrJoinFlightLocked(o.table, o.curEntry, false)
		}
		c.unlockAndFlush()
		o.syncPollState()
		o.syncFromEntry()
		return
	}

	o.detachLocked()

	if !enabled {
		o.bound = false
		o.boundAt.Store(false)
		o.hasPrev = false
		o.prevEntry = nil
		o.prevDataVer = 0
		var zero V
		o.prevData = zero
		c.unlockAndFlush()
		o.syncPollState()
		o.applySignals(false, false, zero, dataPubState[K, V]{kind: pubNone}, nil, false, false)
		return
	}

	e, ok := getOrCreateEntryLocked(c, o.table, key, func() bool { return o.disposed.Load() })
	if !ok {
		c.unlockAndFlush()
		o.stopPoll()
		return
	}
	c.cancelGCLocked(e)
	o.bound = true
	o.boundAt.Store(true)
	o.curKey = key
	o.curEntry = e
	e.observers[o] = struct{}{}

	if force {
		if e.hasData || e.activeFlight != nil {
			e.invalidated = true
			e.writeGen++
			if f := e.activeFlight; f != nil {
				f.settle(context.Canceled)
				e.activeFlight = nil
				e.fetching = false
				e.paused = false
			}
		}
		c.startOrJoinFlightLocked(o.table, e, false)
	} else if e.activeFlight == nil && o.effectiveAct.Load() && e.isStale(c.clock.Now(), c.staleTimeOf(o.def.spec.StaleTime)) {
		c.startOrJoinFlightLocked(o.table, e, false)
	}
	c.unlockAndFlush()
	o.syncPollState()
	o.syncFromEntry()
}

func (o *observer[K, V]) detachLocked() {
	if !o.bound || o.curEntry == nil {
		return
	}
	e := o.curEntry
	delete(e.observers, o)
	o.curEntry = nil
	o.bound = false
	o.boundAt.Store(false)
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

func (o *observer[K, V]) shouldPoll() bool {
	return !o.disposed.Load() &&
		!o.client.closed.Load() &&
		o.boundAt.Load() &&
		o.effectiveAct.Load() &&
		o.cfg.refetchInterval > 0 &&
		o.win != nil
}

func (o *observer[K, V]) pollRefetch() {
	c := o.client
	c.mu.Lock()
	if o.disposed.Load() || c.closed.Load() || !o.bound || o.curEntry == nil {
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
		o.client.mu.Lock()
		meteredPause := o.cfg.pauseOnMetered && o.client.metered
		o.client.mu.Unlock()
		if !meteredPause {
			o.pollRefetch()
		}
		o.startPoll()
	})
}

// Use subscribes the current component Owner to (def, keyFn()) with fine-grained signals
// and synchronous cache hit initialization (zero loading flash on hot cache).
func Use[K comparable, V any](h Handle, def *QueryDef[K, V], keyFn func() K, opts ...UseOption[V]) *Result[V] {
	return UseConditional(h, def, func() (K, bool) {
		if keyFn == nil {
			var zero K
			return zero, true
		}
		return keyFn(), true
	}, opts...)
}

// UseConditional subscribes to (def, k) when keyFn() returns (k, true), and pauses/clears
// without errors or goroutines when keyFn() returns (_, false) (replacing JS skipToken).
func UseConditional[K comparable, V any](h Handle, def *QueryDef[K, V], keyFn func() (K, bool), opts ...UseOption[V]) *Result[V] {
	client, activeGate := h.resolveHandle()
	var cfg useConfig[V]
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if !cfg.hasFocusOpt {
		cfg.refetchOnFocus = true
	}
	if !cfg.hasReconnectOpt {
		cfg.refetchReconnect = true
	}

	win := ui.Current()
	client.registerWindow(win)

	// Read initial key untracked so cached hits render synchronously on frame 1 without UntrackedRead.
	type initRes struct {
		k  K
		ok bool
	}
	initPair := ui.Untrack(func() initRes {
		if keyFn == nil {
			return initRes{}
		}
		k, ok := keyFn()
		return initRes{k: k, ok: ok}
	})
	initKey, initOK := initPair.k, initPair.ok

	var (
		initHasData bool
		initData    V
		initDataVer uint64
		initEntry   *entry[K, V]
		initErr     error
		initFetch   = FetchIdle
		initStatus  = StatusPending
		initPhase   = PhaseLoading
	)

	client.mu.Lock()
	tbl := bucketOf(client, def)
	if initOK {
		if e, ok := tbl.entries[initKey]; ok {
			initEntry = e
			if e.hasData {
				initHasData = true
				initData = e.data
				initDataVer = e.dataVer
				initStatus = StatusSuccess
			}
			initErr = e.err
			if e.fetching {
				initFetch = FetchFetching
			} else if e.paused {
				initFetch = FetchPaused
			}
		}
	}
	client.mu.Unlock()

	if initHasData {
		initPhase = computePhase(true, false, initFetch, initErr)
	} else if !initOK {
		initPhase = PhaseLoading
	} else {
		initPhase = computePhase(false, false, FetchFetching, initErr)
	}

	res := &Result[V]{
		dataSig:    ui.NewSignalFunc(initData, def.equal),
		hasDataSig: ui.NewSignal(initHasData),
		statusSig:  ui.NewSignal(initStatus),
		fetchSig:   ui.NewSignal(initFetch),
		// Never compare two non-nil error interfaces with == (may hold uncomparable dynamic values).
		errSig:         ui.NewSignalFunc[error](initErr, func(a, b error) bool { return a == nil && b == nil }),
		placeholderSig: ui.NewSignal(false),
		phaseSig:       ui.NewSignal(initPhase),
	}

	var initPub dataPubState[K, V]
	if initHasData {
		initPub = dataPubState[K, V]{kind: pubEntry, entry: initEntry, dataVer: initDataVer}
	}

	obs := &observer[K, V]{
		client:     client,
		def:        def,
		table:      tbl,
		cfg:        cfg,
		win:        win,
		result:     res,
		keyTick:    ui.NewSignal[uint64](0),
		activeGate: activeGate,
		winHidden:  win.WindowHidden(),
		winActive:  win.WindowActive(),
		pub:        initPub,
	}
	res.refetchFn = func() {
		obs.keyTick.Set(obs.keyTick.Peek() + 1)
	}

	initActive := ui.Untrack(func() bool {
		if win.WindowHidden().Get() {
			return false
		}
		return activeGate == nil || activeGate.Get()
	})
	obs.effectiveAct.Store(initActive)

	type keySnap struct {
		key     K
		enabled bool
		tick    uint64
	}

	// Watch key changes and manual Refetch ticks; keyTick ensures Watch is never static.
	keyMounted := false
	ui.WatchFunc(
		func() keySnap {
			tick := obs.keyTick.Get()
			if keyFn == nil {
				var zero K
				return keySnap{key: zero, enabled: false, tick: tick}
			}
			k, ok := keyFn()
			return keySnap{key: k, enabled: ok, tick: tick}
		},
		func(cur, prev keySnap) {
			wasMounted := keyMounted
			keyMounted = true
			force := wasMounted && cur.tick != prev.tick && cur.enabled
			obs.rebindKey(cur.key, cur.enabled, force)
		},
		func(a, b keySnap) bool {
			return a.enabled == b.enabled && a.key == b.key && a.tick == b.tick
		},
	)

	// Watch visibility gate (!WindowHidden && activeGate) to pause/resume Keep-Alive polling & SWR.
	visMounted := false
	ui.Watch(
		func() bool {
			hidden := obs.winHidden.Get()
			act := true
			if obs.activeGate != nil {
				act = obs.activeGate.Get()
			}
			return !hidden && act
		},
		func(active, prev bool) {
			obs.effectiveAct.Store(active)
			if !visMounted {
				visMounted = true
				obs.syncPollState()
				return
			}
			if active && !prev {
				obs.client.mu.Lock()
				if obs.bound && obs.curEntry != nil && obs.curEntry.isStale(obs.client.clock.Now(), obs.client.staleTimeOf(obs.def.spec.StaleTime)) {
					obs.client.startOrJoinFlightLocked(obs.table, obs.curEntry, false)
				}
				obs.client.unlockAndFlush()
				obs.syncFromEntry()
			}
			obs.syncPollState()
		},
	)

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
			if !obs.lastFocusAt.IsZero() && now.Sub(obs.lastFocusAt) < obs.client.opts.FocusThrottle {
				return
			}
			obs.lastFocusAt = now
			obs.client.mu.Lock()
			if obs.bound && obs.curEntry != nil && obs.curEntry.isStale(now, obs.client.staleTimeOf(obs.def.spec.StaleTime)) {
				obs.client.startOrJoinFlightLocked(obs.table, obs.curEntry, false)
			}
			obs.client.unlockAndFlush()
			obs.syncFromEntry()
		},
	)

	ui.OnCleanup(func() {
		obs.disposed.Store(true)
		obs.stopPoll()
		client.mu.Lock()
		obs.detachLocked()
		client.unlockAndFlush()
		client.unregisterWindow(win)
	})

	return res
}
