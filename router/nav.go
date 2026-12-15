package router

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
)

const (
	maxRedirects = 8
	maxHistory   = 100
)

// ErrTooManyRedirects is returned when route guards redirect more than maxRedirects times.
var ErrTooManyRedirects = errors.New("router: exceeded maximum redirect limit")

// ErrNavigationDenied is returned when a guard denies navigation without a specific error.
var ErrNavigationDenied = errors.New("router: navigation denied")

// NavPhase represents the explicit navigation lifecycle state machine.
type NavPhase uint8

const (
	NavIdle NavPhase = iota
	NavBlocking
	NavCheckingGuards
	NavCommitting
)

func (p NavPhase) String() string {
	switch p {
	case NavIdle:
		return "Idle"
	case NavBlocking:
		return "Blocking"
	case NavCheckingGuards:
		return "CheckingGuards"
	case NavCommitting:
		return "Committing"
	default:
		return "Unknown"
	}
}

type navKind uint8

const (
	navPush navKind = iota
	navReplace
	navReplaceForward
	navGo
)

// NavOption configures a single navigation call.
type NavOption func(*navCallConfig)

type navCallConfig struct {
	kind navKind
}

// Replace performs history replacement instead of pushing a new history entry.
func Replace() NavOption {
	return func(c *navCallConfig) { c.kind = navReplace }
}

// ReplaceForward replaces the current entry using a forward slide transition.
func ReplaceForward() NavOption {
	return func(c *navCallConfig) { c.kind = navReplaceForward }
}

// Transition describes an attempted navigation passed to UseBlocker predicates.
type Transition struct {
	FromLocation string
	FromPath     string
	ToLocation   string
	ToPath       string
	Delta        int
	IsReplace    bool
}

// GuardAction represents the explicit outcome of a route guard.
type GuardAction uint8

const (
	GuardAllow GuardAction = iota
	GuardRedirect
	GuardDeny
)

// GuardResult is the explicit value returned by GuardFunc (never panic for control flow).
type GuardResult struct {
	Action  GuardAction
	Target  Target
	NavOpts []NavOption
	Err     error
}

// Allow permits navigation to proceed.
func Allow() GuardResult { return GuardResult{Action: GuardAllow} }

// Redirect redirects navigation to target, inheriting Push/Replace mode from the
// intercepted navigation (converting Back/Forward to Push) unless opts specify Replace()
// or ReplaceForward().
func Redirect(target Target, opts ...NavOption) GuardResult {
	return GuardResult{
		Action:  GuardRedirect,
		Target:  target,
		NavOpts: opts,
	}
}

// Deny aborts navigation with an explicit error.
func Deny(err error) GuardResult {
	if err == nil {
		err = ErrNavigationDenied
	}
	return GuardResult{Action: GuardDeny, Err: err}
}

// GuardContext carries request metadata during guard evaluation.
type GuardContext struct {
	FromLocation string
	FromPath     string
	ToLocation   string
	ToPath       string
	RouteID      string
	Values       map[any]any
}

// GuardFunc evaluates synchronously before navigation commits.
type GuardFunc func(ctx context.Context, gc *GuardContext) GuardResult

// AsyncGuardFunc evaluates asynchronously before navigation commits, protected by
// navGen cancellation and context cancellation.
type AsyncGuardFunc func(ctx context.Context, gc *GuardContext) GuardResult

// PageContext is satisfied by *Context[P, S] for decoupling helpers such as UseBlocker.
type PageContext interface {
	navigator() *Navigator
	pageID() uint64
	Active() ui.Reader[bool]
}

// Context provides typed parameters, memoized search params, fine-grained Select,
// and page-scoped active state to a route or layout component.
type Context[P, S any] struct {
	Params     P
	Nav        *Navigator
	UIRoute    *ui.Route
	routeID    string
	instID     uint64
	active     ui.Reader[bool]
	pageLocSig *ui.Signal[string]
	search     *ui.Memo[S]
	codec      SearchCodec[S]
	hasSearch  bool
}

func newPageContext[P, S any](
	nav *Navigator,
	r *ui.Route,
	routeID string,
	params P,
	hasSearch bool,
	codec SearchCodec[S],
	instID uint64,
	pageLocSig *ui.Signal[string],
	active ui.Reader[bool],
) *Context[P, S] {
	equal := codec.Equal
	if equal == nil {
		equal = func(_, _ S) bool { return false }
	}
	parsed := ui.NewMemoFunc(func() S {
		loc := pageLocSig.Get()
		return decodeSearchFromLocation(loc, hasSearch, codec)
	}, equal)

	return &Context[P, S]{
		Params:     params,
		Nav:        nav,
		UIRoute:    r,
		routeID:    routeID,
		instID:     instID,
		active:     active,
		pageLocSig: pageLocSig,
		search:     parsed,
		codec:      codec,
		hasSearch:  hasSearch,
	}
}

func (c *Context[P, S]) navigator() *Navigator   { return c.Nav }
func (c *Context[P, S]) pageID() uint64          { return c.instID }
func (c *Context[P, S]) Active() ui.Reader[bool] { return c.active }

// Search returns the per-page single-parse memo for typed search parameters.
func (c *Context[P, S]) Search() ui.Reader[S] {
	return c.search
}

// Select returns a fine-grained memo projecting a comparable slice of S.
// It wakes downstream readers only when the selected value changes (==).
func (c *Context[P, S]) Select[V comparable](fn func(S) V) *ui.Memo[V] {
	return ui.NewMemo(func() V {
		return fn(c.search.Get())
	})
}

// SelectFunc returns a fine-grained memo for non-comparable projections using equal.
func (c *Context[P, S]) SelectFunc[V any](fn func(S) V, equal func(a, b V) bool) *ui.Memo[V] {
	return ui.NewMemoFunc(func() V {
		return fn(c.search.Get())
	}, equal)
}

// UpdateSearch functionally updates search params on the current path using an
// independent decoded copy so rejected navigations never mutate cached Search slices.
func (c *Context[P, S]) UpdateSearch(fn func(*S), opts ...NavOption) {
	if fn == nil || !c.hasSearch || c.codec.Encode == nil {
		return
	}
	cur := decodeSearchFromLocation(c.pageLocSig.Peek(), c.hasSearch, c.codec)
	fn(&cur)
	w := NewQueryWriter()
	c.codec.Encode(cur, w)
	curPath := pathOfLocation(c.pageLocSig.Peek())
	loc := curPath
	if enc := w.Encode(); enc != "" {
		loc += "?" + enc
	}
	c.Nav.navigateRaw(loc, navPush, nil, opts...)
}

type mountedPageKey struct {
	routeID   string
	matchPath string
}

type mountedPage struct {
	instID     uint64
	key        mountedPageKey
	activeSig  *ui.Signal[bool]
	pageLocSig *ui.Signal[string]
}

type blockerEntry struct {
	id          uint64
	pageID      uint64
	active      ui.Reader[bool]
	shouldBlock func(Transition) bool
	blocker     *Blocker
}

// Blocker represents an active leave-prevention guard registered via UseBlocker.
type Blocker struct {
	nav     *Navigator
	id      uint64
	blocked *ui.Signal[bool]
}

// IsBlocked reports whether this blocker is currently holding a pending navigation.
func (b *Blocker) IsBlocked() bool {
	return b.blocked.Get()
}

// BlockedReader returns the underlying reactive reader for dialog/UI binding.
func (b *Blocker) BlockedReader() ui.Reader[bool] {
	return b.blocked
}

// Proceed confirms and continues the blocked pending navigation.
func (b *Blocker) Proceed() {
	b.nav.proceedBlocked(b.id)
}

// Reset cancels the blocked pending navigation and returns the navigator to NavIdle.
func (b *Blocker) Reset() {
	b.nav.resetBlocked(b.id)
}

// UseBlocker registers a leave-prevention predicate tied to the mounted page's Owner.
// It only triggers when this page instance is active and unregisters automatically on eviction.
func UseBlocker(rc PageContext, shouldBlock func(Transition) bool) *Blocker {
	nav := rc.navigator()
	id := nav.nextSeq.Add(1)
	sig := ui.NewSignal(false)
	b := &Blocker{
		nav:     nav,
		id:      id,
		blocked: sig,
	}
	entry := &blockerEntry{
		id:          id,
		pageID:      rc.pageID(),
		active:      rc.Active(),
		shouldBlock: shouldBlock,
		blocker:     b,
	}
	nav.addBlocker(entry)
	ui.OnCleanup(func() {
		nav.removeBlocker(id)
	})
	return b
}

type pendingNav struct {
	loc              string
	kind             navKind
	delta            int
	preloadFn        func(context.Context)
	blockerID        uint64
	approvedBlockers map[uint64]struct{}
	approvedLoc      string
	redirectCount    int
}

// NavigatorOption configures a Navigator instance.
type NavigatorOption func(*Navigator)

// WithUIRouter attaches an existing *ui.Router instead of creating a new one.
func WithUIRouter(r *ui.Router) NavigatorOption {
	return func(n *Navigator) {
		if r != nil {
			n.uiRouter = r
		}
	}
}

// WithInitialLocation sets the initial route location when Navigator creates its own *ui.Router.
func WithInitialLocation(loc string) NavigatorOption {
	return func(n *Navigator) {
		if loc != "" {
			n.initialLoc = loc
		}
	}
}

// Navigator orchestrates typed routing, guards, blockers, preloads, and active tracking
// on top of ui.Router.
type Navigator struct {
	tree       *Tree
	uiRouter   *ui.Router
	initialLoc string

	phaseSig   *ui.Signal[NavPhase]
	pathSig    *ui.Signal[string]
	pathSel    *ui.Selector[string]
	activeIDs  *ui.Signal[[]string]
	lastErrSig *ui.Signal[error]

	history   []string
	historyAt int

	committing bool
	navGen     uint64
	guardCan   context.CancelFunc
	uiCtx      *ui.Context
	preloadMu  sync.Mutex
	preloadCan context.CancelFunc

	nextSeq      atomic.Uint64
	mountedPages map[uint64]*mountedPage
	blockers     []*blockerEntry
	pending      *pendingNav
	unloadStop   func()
}

// NewNavigator constructs a Navigator for the compiled routing Tree.
func NewNavigator(tree *Tree, opts ...NavigatorOption) *Navigator {
	n := &Navigator{
		tree:         tree,
		initialLoc:   "/",
		phaseSig:     ui.NewSignal(NavIdle),
		activeIDs:    ui.NewSignalFunc([]string(nil), slices.Equal),
		lastErrSig:   ui.NewSignalFunc[error](nil, func(a, b error) bool { return a == nil && b == nil }),
		mountedPages: make(map[uint64]*mountedPage),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(n)
		}
	}
	if n.uiRouter == nil {
		n.uiRouter = ui.NewRouter(n.initialLoc)
	}
	initLoc := ui.Untrack(n.uiRouter.Location)
	if initLoc == "" {
		initLoc = "/"
	}
	n.history = []string{initLoc}
	n.historyAt = 0
	initPath := pathOfLocation(initLoc)
	n.pathSig = ui.NewSignal(initPath)
	n.pathSel = ui.NewSelector[string](n.pathSig)
	n.syncActiveIDs(initPath)
	return n
}

// UIRouter returns the underlying *ui.Router for configuring Transition, SystemStack, or ui.BackButton.
func (n *Navigator) UIRouter() *ui.Router { return n.uiRouter }

// Phase returns the current navigation state machine phase.
func (n *Navigator) Phase() NavPhase { return n.phaseSig.Get() }

// PathReader returns a reactive reader of the current path (e.g. "/notes/42").
func (n *Navigator) PathReader() ui.Reader[string] { return n.pathSig }

// PathSelector returns an O(1) ui.Selector for exact path matching (used by router.Link).
func (n *Navigator) PathSelector() *ui.Selector[string] { return n.pathSel }

// ActiveRouteIDs returns the slice of currently active route/layout IDs.
func (n *Navigator) ActiveRouteIDs() []string { return n.activeIDs.Get() }

// LastError returns the most recent guard denial or navigation error, if any.
func (n *Navigator) LastError() error { return n.lastErrSig.Get() }

// Location returns the current location reactively.
func (n *Navigator) Location() string { return n.uiRouter.Location() }

// Push navigates to target by pushing a new history entry.
func (n *Navigator) Push(target Target, opts ...NavOption) {
	n.Navigate(target, opts...)
}

// Replace replaces the current history entry with target.
func (n *Navigator) Replace(target Target, opts ...NavOption) {
	all := append([]NavOption{Replace()}, opts...)
	n.Navigate(target, all...)
}

// Navigate navigates to target through active blockers, guards, and preload hooks.
func (n *Navigator) Navigate(target Target, opts ...NavOption) {
	n.navigateRaw(target.Location(), navPush, target.preload, opts...)
}

// NavigateLocation navigates to a raw internal location (such as from a normalized deep link)
// through active blockers, guards, and preloads.
func (n *Navigator) NavigateLocation(loc string, opts ...NavOption) {
	n.navigateRaw(loc, navPush, nil, opts...)
}

// Back moves one step backward in history through active blockers and guards.
func (n *Navigator) Back() { n.Go(-1) }

// Forward moves one step forward in history through active blockers and guards.
func (n *Navigator) Forward() { n.Go(1) }

// Go moves delta steps in history through active blockers and guards.
func (n *Navigator) Go(delta int) {
	if delta == 0 || len(n.history) == 0 {
		return
	}
	targetAt := max(0, min(n.historyAt+delta, len(n.history)-1))
	if targetAt == n.historyAt {
		return
	}
	actualDelta := targetAt - n.historyAt
	toLoc := n.history[targetAt]
	n.dispatch(pendingNav{
		loc:   toLoc,
		kind:  navGo,
		delta: actualDelta,
	})
}

// Preload cancels any prior preload context and invokes preload hooks across the full
// matched chain (ancestor layouts + leaf) for target, falling back to target.preload.
func (n *Navigator) Preload(target Target) {
	normLoc, ok := resolveLocation(ui.Untrack(n.uiRouter.Location), target.Location())
	if !ok {
		return
	}
	m, err := n.tree.matchSegments(segmentsOfLocation(normLoc))
	if err == nil && m != nil {
		hasChainPreload := false
		for _, s := range m.route.steps {
			if s.preload != nil {
				hasChainPreload = true
				break
			}
		}
		if hasChainPreload {
			n.preloadMatched(m, normLoc, 0, false)
			return
		}
	}
	if target.preload == nil {
		return
	}
	n.runStandalonePreload(target.preload)
}

func (n *Navigator) runStandalonePreload(fn func(context.Context)) {
	n.preloadMu.Lock()
	if n.preloadCan != nil {
		n.preloadCan()
	}
	ctx, cancel := context.WithCancel(context.Background())
	n.preloadCan = cancel
	n.preloadMu.Unlock()

	fn(ctx)
}

// Close cancels any in-flight preload/guard context, pending blocker state, and unload listeners.
func (n *Navigator) Close() {
	n.navGen++
	if n.guardCan != nil {
		n.guardCan()
		n.guardCan = nil
	}
	n.pending = nil
	n.clearBlockedSignals()
	n.phaseSig.Set(NavIdle)

	n.preloadMu.Lock()
	if n.preloadCan != nil {
		n.preloadCan()
		n.preloadCan = nil
	}
	n.preloadMu.Unlock()
	if n.unloadStop != nil {
		n.unloadStop()
		n.unloadStop = nil
	}
}

func (n *Navigator) navigateRaw(loc string, defaultKind navKind, preloadFn func(context.Context), opts ...NavOption) {
	cfg := navCallConfig{kind: defaultKind}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	n.dispatch(pendingNav{
		loc:       loc,
		kind:      cfg.kind,
		preloadFn: preloadFn,
	})
}

func (n *Navigator) dispatch(p pendingNav) {
	fromLoc := ui.Untrack(n.uiRouter.Location)
	if fromLoc == "" {
		fromLoc = "/"
	}
	normLoc, ok := resolveLocation(fromLoc, p.loc)
	if !ok {
		return
	}
	if p.kind != navGo && normLoc == fromLoc {
		if p.redirectCount > 0 {
			n.phaseSig.Set(NavIdle)
		}
		return
	}
	p.loc = normLoc

	// Any new navigation invalidates prior async/sync guard evaluations immediately,
	// even if this navigation ends up paused at NavBlocking.
	if n.guardCan != nil {
		n.guardCan()
		n.guardCan = nil
	}
	n.navGen++
	myGen := n.navGen

	if n.pending != nil {
		n.clearBlockedSignals()
		n.pending = nil
	}

	if p.redirectCount > maxRedirects {
		n.lastErrSig.Set(ErrTooManyRedirects)
		n.phaseSig.Set(NavIdle)
		return
	}

	fromPath := pathOfLocation(fromLoc)
	toPath := pathOfLocation(p.loc)

	tx := Transition{
		FromLocation: fromLoc,
		FromPath:     fromPath,
		ToLocation:   p.loc,
		ToPath:       toPath,
		Delta:        p.delta,
		IsReplace:    p.kind == navReplace || p.kind == navReplaceForward,
	}
	for _, entry := range n.blockers {
		if p.approvedLoc == p.loc && p.approvedBlockers != nil {
			if _, ok := p.approvedBlockers[entry.id]; ok {
				continue
			}
		}
		if entry.active != nil && !entry.active.Peek() {
			continue
		}
		if entry.shouldBlock != nil && entry.shouldBlock(tx) {
			if n.navGen != myGen {
				return
			}
			p.blockerID = entry.id
			n.pending = &p
			entry.blocker.blocked.Set(true)
			n.phaseSig.Set(NavBlocking)
			return
		}
		if n.navGen != myGen {
			return
		}
	}

	n.phaseSig.Set(NavCheckingGuards)
	n.lastErrSig.Set(nil)

	m, err := n.tree.matchSegments(segmentsOfLocation(p.loc))
	if err != nil {
		// Invalid param: allow committing to render ParamError/NotFound.
		m = nil
	}
	if m == nil {
		n.commitNavigation(myGen, p.loc, p.kind, p.delta, p.preloadFn, nil)
		return
	}

	gc := &GuardContext{
		FromLocation: fromLoc,
		FromPath:     fromPath,
		ToLocation:   p.loc,
		ToPath:       toPath,
		RouteID:      m.route.id,
		Values:       make(map[any]any),
	}
	n.evalStepsFrom(myGen, 0, p, m, gc)
}

func (n *Navigator) evalStepsFrom(
	myGen uint64,
	stepIdx int,
	p pendingNav,
	m *routeMatch,
	gc *GuardContext,
) {
	for ; stepIdx < len(m.route.steps); stepIdx++ {
		if n.navGen != myGen {
			return
		}
		step := m.route.steps[stepIdx]

		// 1. Run synchronous guards of this step in order.
		for _, g := range step.guards {
			res := g(context.Background(), gc)
			if n.navGen != myGen {
				return
			}
			if res.Action != GuardAllow {
				n.handleGuardOutcome(myGen, res, p)
				return
			}
		}

		// 2. Run this step's asynchronous guard BEFORE proceeding to child step guards.
		if len(step.asyncGuards) > 0 {
			if n.uiCtx != nil {
				ctx, cancel := context.WithCancel(context.Background())
				n.guardCan = cancel
				uiCtx := n.uiCtx
				asyncList := step.asyncGuards
				nextStep := stepIdx + 1
				go func() {
					finalRes := Allow()
					for _, ag := range asyncList {
						if ctx.Err() != nil {
							return
						}
						res := ag(ctx, gc)
						if res.Action != GuardAllow {
							finalRes = res
							break
						}
					}
					uiCtx.Post(func() {
						cancel()
						if n.navGen != myGen {
							return
						}
						n.guardCan = nil
						if finalRes.Action != GuardAllow {
							n.handleGuardOutcome(myGen, finalRes, p)
							return
						}
						n.evalStepsFrom(myGen, nextStep, p, m, gc)
					})
				}()
				return
			}

			for _, ag := range step.asyncGuards {
				res := ag(context.Background(), gc)
				if n.navGen != myGen {
					return
				}
				if res.Action != GuardAllow {
					n.handleGuardOutcome(myGen, res, p)
					return
				}
			}
		}
	}

	if n.navGen != myGen {
		return
	}
	n.commitNavigation(myGen, p.loc, p.kind, p.delta, p.preloadFn, m)
}

func (n *Navigator) handleGuardOutcome(myGen uint64, res GuardResult, p pendingNav) {
	if n.navGen != myGen {
		return
	}
	switch res.Action {
	case GuardDeny:
		n.lastErrSig.Set(res.Err)
		n.phaseSig.Set(NavIdle)
	case GuardRedirect:
		nextKind := p.kind
		if nextKind == navGo {
			nextKind = navPush
		}
		for _, opt := range res.NavOpts {
			if opt != nil {
				var c navCallConfig
				c.kind = nextKind
				opt(&c)
				nextKind = c.kind
			}
		}
		n.dispatch(pendingNav{
			loc:           res.Target.Location(),
			kind:          nextKind,
			preloadFn:     res.Target.preload,
			redirectCount: p.redirectCount + 1,
		})
	}
}

func (n *Navigator) commitNavigation(
	myGen uint64,
	curLoc string,
	curKind navKind,
	curDelta int,
	curPreload func(context.Context),
	matched *routeMatch,
) {
	if n.navGen != myGen {
		return
	}
	n.phaseSig.Set(NavCommitting)
	if matched != nil {
		n.preloadMatched(matched, curLoc, myGen, true)
	} else if curPreload != nil {
		n.runStandalonePreload(curPreload)
	}
	if n.navGen != myGen {
		return
	}

	n.committing = true
	switch curKind {
	case navPush:
		n.uiRouter.Push(curLoc)
		n.recordHistoryPush(curLoc)
	case navReplace:
		n.uiRouter.Replace(curLoc)
		n.recordHistoryReplace(curLoc)
	case navReplaceForward:
		n.uiRouter.ReplaceForward(curLoc)
		n.recordHistoryReplace(curLoc)
	case navGo:
		n.uiRouter.Go(curDelta)
		n.recordHistoryGo(curDelta)
	}
	n.committing = false

	finalLoc := ui.Untrack(n.uiRouter.Location)
	finalPath := pathOfLocation(finalLoc)
	n.pathSig.Set(finalPath)
	n.syncActiveIDs(finalPath)
	n.updateMountedActive(finalLoc, finalPath)
	n.phaseSig.Set(NavIdle)
}

func (n *Navigator) preloadMatched(m *routeMatch, loc string, expectedGen uint64, checkGen bool) {
	hasPreload := false
	for _, s := range m.route.steps {
		if s.preload != nil {
			hasPreload = true
			break
		}
	}
	if !hasPreload {
		return
	}
	n.preloadMu.Lock()
	if n.preloadCan != nil {
		n.preloadCan()
	}
	ctx, cancel := context.WithCancel(context.Background())
	n.preloadCan = cancel
	n.preloadMu.Unlock()

	for i, s := range m.route.steps {
		if checkGen && n.navGen != expectedGen {
			return
		}
		if s.preload != nil {
			s.preload(ctx, m.stepParams[i], loc)
			if checkGen && n.navGen != expectedGen {
				return
			}
		}
	}
}

func (n *Navigator) proceedBlocked(blockerID uint64) {
	if n.pending == nil || n.pending.blockerID != blockerID {
		return
	}
	p := *n.pending
	n.pending = nil
	n.clearBlockedSignals()
	if p.approvedLoc != p.loc || p.approvedBlockers == nil {
		p.approvedBlockers = make(map[uint64]struct{})
		p.approvedLoc = p.loc
	}
	p.approvedBlockers[blockerID] = struct{}{}
	n.dispatch(p)
}

func (n *Navigator) resetBlocked(blockerID uint64) {
	if n.pending == nil || n.pending.blockerID != blockerID {
		return
	}
	n.pending = nil
	n.clearBlockedSignals()
	n.phaseSig.Set(NavIdle)
}

func (n *Navigator) clearBlockedSignals() {
	for _, b := range n.blockers {
		if b.blocker.blocked.Peek() {
			b.blocker.blocked.Set(false)
		}
	}
}

func (n *Navigator) addBlocker(b *blockerEntry) {
	n.blockers = append(n.blockers, b)
	n.refreshUnloadHook()
}

func (n *Navigator) removeBlocker(id uint64) {
	n.blockers = slices.DeleteFunc(n.blockers, func(e *blockerEntry) bool {
		return e.id == id
	})
	if n.pending != nil && n.pending.blockerID == id {
		n.pending = nil
		n.phaseSig.Set(NavIdle)
	}
	n.refreshUnloadHook()
}

func (n *Navigator) shouldPreventUnload() bool {
	curLoc := ui.Untrack(n.uiRouter.Location)
	curPath := pathOfLocation(curLoc)
	tx := Transition{
		FromLocation: curLoc,
		FromPath:     curPath,
	}
	for _, b := range n.blockers {
		if b.active != nil && !b.active.Peek() {
			continue
		}
		if b.shouldBlock != nil && b.shouldBlock(tx) {
			return true
		}
	}
	return false
}

func (n *Navigator) refreshUnloadHook() {
	hasActive := false
	for _, b := range n.blockers {
		if b.active == nil || b.active.Peek() {
			hasActive = true
			break
		}
	}
	if hasActive && n.unloadStop == nil {
		n.unloadStop = syncBeforeUnload(true, n.shouldPreventUnload)
	} else if !hasActive && n.unloadStop != nil {
		n.unloadStop()
		n.unloadStop = nil
	}
}

func (n *Navigator) recordHistoryPush(loc string) {
	if len(n.history) == 0 {
		n.history = []string{loc}
		n.historyAt = 0
		return
	}
	n.history = append(n.history[:n.historyAt+1], loc)
	if extra := len(n.history) - maxHistory; extra > 0 {
		n.history = append([]string(nil), n.history[extra:]...)
	}
	n.historyAt = len(n.history) - 1
}

func (n *Navigator) recordHistoryReplace(loc string) {
	if len(n.history) == 0 {
		n.history = []string{loc}
		n.historyAt = 0
		return
	}
	n.history[n.historyAt] = loc
}

func (n *Navigator) recordHistoryGo(delta int) {
	if len(n.history) == 0 {
		return
	}
	n.historyAt = max(0, min(n.historyAt+delta, len(n.history)-1))
}

func (n *Navigator) syncExternalLocation(loc string) {
	if n.committing {
		return
	}
	externalChanged := true
	if len(n.history) > 0 {
		if n.history[n.historyAt] == loc {
			// Initial mount or no-op location sync.
			externalChanged = false
		} else if n.historyAt > 0 && n.history[n.historyAt-1] == loc {
			n.historyAt--
		} else if n.historyAt+1 < len(n.history) && n.history[n.historyAt+1] == loc {
			n.historyAt++
		} else {
			n.recordHistoryPush(loc)
		}
	}
	if externalChanged {
		// Real external navigation (native Back/Forward/ui.Link) supersedes in-flight guards & pending blockers.
		n.navGen++
		if n.guardCan != nil {
			n.guardCan()
			n.guardCan = nil
		}
		if n.pending != nil {
			n.pending = nil
			n.clearBlockedSignals()
		}
		n.lastErrSig.Set(nil)
		if n.phaseSig.Peek() != NavIdle {
			n.phaseSig.Set(NavIdle)
		}
	}
	p := pathOfLocation(loc)
	n.pathSig.Set(p)
	n.syncActiveIDs(p)
	n.updateMountedActive(loc, p)
}

func (n *Navigator) syncActiveIDs(curPath string) {
	segs := segmentsOfLocation(curPath)
	m, err := n.tree.matchSegments(segs)
	if err != nil || m == nil {
		n.activeIDs.Set(nil)
		return
	}
	ids := make([]string, len(m.route.steps))
	for i, step := range m.route.steps {
		ids[i] = step.routeID
	}
	n.activeIDs.Set(ids)
}

func escapedPrefix(segs []string) string {
	if len(segs) == 0 {
		return "/"
	}
	esc := make([]string, len(segs))
	for i, s := range segs {
		esc[i] = escapeSegment(s)
	}
	return "/" + strings.Join(esc, "/")
}

func (n *Navigator) updateMountedActive(curLoc, curPath string) {
	segs := segmentsOfLocation(curPath)
	m, err := n.tree.matchSegments(segs)
	activeKeys := make(map[mountedPageKey]bool)
	if err == nil && m != nil {
		pos := 0
		for _, step := range m.route.steps {
			if step.hasRest {
				pos = len(segs)
			} else {
				pos = min(pos+step.segCount, len(segs))
			}
			activeKeys[mountedPageKey{
				routeID:   step.routeID,
				matchPath: escapedPrefix(segs[:pos]),
			}] = true
		}
	}
	for _, mp := range n.mountedPages {
		want := activeKeys[mp.key]
		if want {
			mp.pageLocSig.Set(curLoc)
		}
		if mp.activeSig.Peek() != want {
			mp.activeSig.Set(want)
		}
	}
	n.refreshUnloadHook()
}

func (n *Navigator) registerMountedPage(routeID, matchPath, rawLoc string) (uint64, *ui.Signal[string], *ui.Signal[bool]) {
	id := n.nextSeq.Add(1)
	activeSig := ui.NewSignal(true)
	pageLocSig := ui.NewSignal(rawLoc)
	mp := &mountedPage{
		instID:     id,
		key:        mountedPageKey{routeID: routeID, matchPath: matchPath},
		activeSig:  activeSig,
		pageLocSig: pageLocSig,
	}
	n.mountedPages[id] = mp
	ui.OnCleanup(func() {
		delete(n.mountedPages, id)
		n.refreshUnloadHook()
	})
	return id, pageLocSig, activeSig
}

// View mounts the router into the current MyGo view tree, preserving ui.Router's
// Keep-Alive, transitions, focus restoration, and nested Route.View layouts.
func (n *Navigator) View() ui.Element {
	n.uiCtx = ui.Current()
	ui.OnCleanup(func() {
		n.uiCtx = nil
		n.Close()
	})
	// Single root Watch keeps external navigations (Cmd+[, ui.Link, BackButton)
	// synchronized with Navigator path & active page signals without waking hidden pages.
	ui.Watch(n.uiRouter.Location, func(loc, _ string) {
		n.syncExternalLocation(loc)
	})
	return n.uiRouter.View(func(r *ui.Route) {
		n.renderLevel(r, 0, nil)
	})
}

func (n *Navigator) renderLevel(r *ui.Route, stepIdx int, preMatched *routeMatch) {
	rawLoc := ui.Untrack(n.uiRouter.Location)
	allSegs := segmentsOfLocation(rawLoc)

	m := preMatched
	if m == nil {
		var err error
		m, err = n.tree.matchSegments(allSegs)
		if err != nil {
			if n.tree.paramErr != nil {
				n.tree.paramErr(err)
			} else if n.tree.notFound != nil {
				n.tree.notFound(pathOfLocation(rawLoc))
			} else {
				ui.Text("Not Found")
			}
			return
		}
		if m == nil || stepIdx >= len(m.route.steps) {
			if n.tree.notFound != nil {
				n.tree.notFound(pathOfLocation(rawLoc))
			} else {
				ui.Text("Not Found")
			}
			return
		}
	}

	step := m.route.steps[stepIdx]
	if !r.Match(step.uiPattern) {
		if n.tree.notFound != nil {
			n.tree.notFound(pathOfLocation(rawLoc))
		} else {
			ui.Text("Not Found")
		}
		return
	}

	consumed := 0
	for i := 0; i <= stepIdx; i++ {
		s := m.route.steps[i]
		if s.hasRest {
			consumed = len(allSegs)
		} else {
			consumed = min(consumed+s.segCount, len(allSegs))
		}
	}
	matchPath := escapedPrefix(allSegs[:consumed])
	instID, pageLocSig, activeSig := n.registerMountedPage(step.routeID, matchPath, rawLoc)

	if step.isLayout {
		outlet := func() ui.Element {
			return r.View(func(childR *ui.Route) {
				n.renderLevel(childR, stepIdx+1, nil)
			})
		}
		step.renderShell(n, r, m.stepParams[stepIdx], instID, pageLocSig, activeSig, outlet)
		return
	}

	step.renderLeaf(n, r, m.stepParams[stepIdx], instID, pageLocSig, activeSig)
}

// IsActivePrefix reports whether routeID or targetPath prefix is currently active.
func (n *Navigator) IsActivePrefix(target Target) bool {
	if target.routeID != "" && slices.Contains(n.activeIDs.Get(), target.routeID) {
		return true
	}
	cur := n.pathSig.Get()
	tp := target.Path()
	if tp == "/" {
		return cur == "/"
	}
	return cur == tp || strings.HasPrefix(cur, tp+"/")
}

// ParseLocationQuery is a helper that parses query values from a location string.
func ParseLocationQuery(loc string) url.Values {
	u, err := url.Parse(loc)
	if err != nil {
		return url.Values{}
	}
	return u.Query()
}
