package router

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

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

// ErrUnknownHistory means the requested entry predates attachment or an external navigation.
var ErrUnknownHistory = errors.New("router: unknown history entry")

// ErrViewRequired indicates an async guard needs a mounted Navigator.View.
var ErrViewRequired = errors.New("router: async guard requires a mounted View")

// ErrInvalidLocation indicates an invalid navigation or redirect target.
var ErrInvalidLocation = errors.New("router: invalid location")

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
	navInitial
)

// NavOption configures a single navigation call.
type NavOption func(*navCallConfig)

type navCallConfig struct {
	motion motionOverride
	kind   navKind
}

// Replace performs history replacement instead of pushing a new history entry.
func Replace() NavOption {
	return func(c *navCallConfig) { c.kind = navReplace }
}

// ReplaceForward replaces the current entry using a forward slide transition.
func ReplaceForward() NavOption {
	return func(c *navCallConfig) { c.kind = navReplaceForward }
}

// Transition describes a navigation. During unload ToPath and ToLocation are empty.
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
	Active() ui.Reader[bool]
}

// Context provides typed parameters, memoized search params, fine-grained Select,
// and page-scoped active state to a route or layout component.
type Context[P, S any] struct {
	Params    P
	Nav       *Navigator
	UIRoute   *ui.Route
	page      *mountedPage
	active    *ui.Signal[bool]
	search    *ui.Memo[S]
	codec     SearchCodec[S]
	hasSearch bool
}

func newPageContext[P, S any](
	nav *Navigator,
	r *ui.Route,
	params P, codec SearchCodec[S], mp *mountedPage,
) *Context[P, S] {
	hasSearch := codec.Decode != nil
	equal := codec.Equal
	if equal == nil {
		equal = func(_, _ S) bool { return false }
	}
	parsed := ui.NewMemoFunc(func() S {
		if !hasSearch {
			var zero S
			return zero
		}
		loc := mp.pageLocSig.Get()
		return decodeSearchFromLocation(loc, codec)
	}, equal)

	return &Context[P, S]{
		Params:    params,
		Nav:       nav,
		UIRoute:   r,
		page:      mp,
		active:    mp.active,
		search:    parsed,
		codec:     codec,
		hasSearch: hasSearch,
	}
}

func (c *Context[P, S]) navigator() *Navigator   { return c.Nav }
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
	if c.page.active != c.active || !c.active.Peek() || fn == nil || !c.hasSearch || c.codec.Encode == nil {
		return
	}
	oldLoc := c.page.pageLocSig.Peek()
	q := ParseLocationQuery(oldLoc)
	cur := c.codec.Decode(NewQueryReader(q))
	if c.codec.fields != nil {
		for _, f := range c.codec.fields {
			q.Del(f.key)
		}
	} else {
		before := NewQueryWriter()
		c.codec.Encode(cur, before)
		for k := range before.values {
			q.Del(k)
		}
	}
	fn(&cur)
	w := NewQueryWriter(c.codec.writerOpts)
	c.codec.Encode(cur, w)
	var enc string
	if c.codec.writerOpts == (QueryWriterOptions{}) {
		for k, v := range w.values {
			q[k] = v
		}
		enc = q.Encode()
	} else {
		for k, v := range q {
			if _, exists := w.values[k]; !exists {
				w.values[k] = v
			}
		}
		enc = w.Encode()
	}
	loc := pathOfLocation(oldLoc)
	if enc != "" {
		loc += "?" + enc
	}
	c.Nav.navigateRaw(loc, navPush, nil, opts...)
}

type mountedPageKey struct {
	routeID   string
	matchPath string
}

type blockerEntry struct {
	id          uint64
	active      ui.Reader[bool]
	shouldBlock func(Transition) bool
	blocker     *Blocker
}

// UseLeaveGuard blocks path changes and unload while dirty returns true.
func UseLeaveGuard(rc PageContext, dirty func() bool) *Blocker {
	return UseBlocker(rc, func(tx Transition) bool { return tx.FromPath != tx.ToPath && dirty() })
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
	motion           motionOverride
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

// WithUIRouter attaches at the current entry. Earlier and later entries are unknown.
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
	defaults    motionOverride
	systemStack *bool
	baseMotion  motion
	keepLimit   int
	cached      []*mountedPage
	clock       *ui.FrameLoop
	remaining   time.Duration

	tree       *Tree
	uiRouter   *ui.Router
	initialLoc string
	ready      *ui.Signal[bool]

	phaseSig   *ui.Signal[NavPhase]
	pathSig    *ui.Signal[string]
	pathSel    *ui.Selector[string]
	activeIDs  *ui.Signal[[]string]
	lastErrSig *ui.Signal[error]

	history                     []historyEntry
	historyAt                   int
	unknownBack, unknownForward bool

	expectedChange bool
	current        locationMatch
	navGen         uint64
	commitGen      uint64
	synced         *ui.Signal[uint64]
	lifecycle      []*activityHook
	guardCan       context.CancelFunc
	uiCtx          *ui.Context
	intentLoc      string
	preloadCan     context.CancelFunc

	nextSeq      atomic.Uint64
	mountedPages map[*mountedPage]struct{}
	blockers     []*blockerEntry
	pending      *pendingNav
	unloadStop   func()
}

// NewNavigator constructs a Navigator for the compiled routing Tree.
func NewNavigator(tree *Tree, opts ...NavigatorOption) *Navigator {
	n := &Navigator{
		tree:         tree,
		keepLimit:    upstreamPageLimit,
		initialLoc:   "/",
		ready:        ui.NewSignal(false),
		phaseSig:     ui.NewSignal(NavIdle),
		activeIDs:    ui.NewSignalFunc([]string(nil), slices.Equal),
		lastErrSig:   ui.NewSignalFunc[error](nil, func(a, b error) bool { return a == nil && b == nil }),
		mountedPages: make(map[*mountedPage]struct{}),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(n)
		}
	}
	if n.uiRouter == nil {
		n.uiRouter = ui.NewRouter(n.initialLoc)
	}
	r := n.uiRouter
	n.baseMotion = motion{r.Transition, r.Animation}.with(n.defaults)
	r.Transition, r.Animation = n.baseMotion.transition, n.baseMotion.animation
	if n.systemStack != nil {
		r.SystemStack = *n.systemStack
	}
	initLoc := ui.Untrack(n.uiRouter.Location)
	if initLoc == "" {
		initLoc = "/"
	}
	n.attachHistory(initLoc)
	initPath := pathOfLocation(initLoc)
	n.pathSig = ui.NewSignal(initPath)
	n.pathSel = ui.NewSelector[string](n.pathSig)
	return n
}

// UIRouter exposes the native router for integration with MyGo controls.
func (n *Navigator) UIRouter() *ui.Router { return n.uiRouter }

// Phase returns the current navigation state machine phase.
func (n *Navigator) Phase() NavPhase { return n.phaseSig.Get() }

// PathReader returns a reactive reader of the current path (e.g. "/notes/42").
func (n *Navigator) PathReader() ui.Reader[string] { return n.pathSig }

// PathSelector returns an O(1) ui.Selector for exact path matching (used by router.Link).
func (n *Navigator) PathSelector() *ui.Selector[string] { return n.pathSel }

// ActiveRouteIDs returns the slice of currently active route/layout IDs.
func (n *Navigator) ActiveRouteIDs() []string { return slices.Clone(n.activeIDs.Get()) }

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
	if target.err != nil {
		n.lastErrSig.Set(target.err)
		return
	}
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

// Go checks only known entries. LastError reports ErrUnknownHistory beyond the trusted range.
func (n *Navigator) Go(delta int) {
	if delta == 0 || len(n.history) == 0 {
		return
	}
	if !n.checkHistory(navGo) {
		return
	}
	if delta < -n.historyAt && n.unknownBack || delta >= len(n.history)-n.historyAt && n.unknownForward {
		n.lastErrSig.Set(ErrUnknownHistory)
		return
	}
	targetAt := n.historyAt + max(-n.historyAt, min(delta, len(n.history)-1-n.historyAt))
	if targetAt == n.historyAt {
		return
	}
	actualDelta := targetAt - n.historyAt
	toLoc := n.history[targetAt].loc
	n.dispatch(pendingNav{
		loc:   toLoc,
		kind:  navGo,
		delta: actualDelta,
	})
}

// Preload invokes the chain synchronously. Use Prefetch directly. Ensure waits.
// A navigation to the same destination adopts the intent context.
func (n *Navigator) Preload(target Target) {
	if target.err != nil {
		return
	}
	loc, ok := resolveLocation(ui.Untrack(n.uiRouter.Location), target.Location())
	if !ok {
		return
	}
	m, _ := n.tree.matchSegments(segmentsOfLocation(loc))
	n.preload(m, loc, target.preload, true)
}

// Close cancels any in-flight preload/guard context, pending blocker state, and unload listeners.
func (n *Navigator) Close() {
	n.cancelNavigation()
	n.stopPreload()
	if n.unloadStop != nil {
		n.unloadStop()
		n.unloadStop = nil
	}
}

func (n *Navigator) cancelNavigation() {
	n.navGen++
	if n.guardCan != nil {
		n.guardCan()
		n.guardCan = nil
	}
	n.pending = nil
	n.clearBlockedSignals()
	n.phaseSig.Set(NavIdle)
}

func (n *Navigator) stopPreload() {
	n.intentLoc = ""
	if n.preloadCan != nil {
		n.preloadCan()
		n.preloadCan = nil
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
		motion:    cfg.motion,
		preloadFn: preloadFn,
	})
}

func (n *Navigator) dispatch(p pendingNav) {
	if !n.checkHistory(p.kind) {
		return
	}
	fromLoc := n.history[n.historyAt].loc
	normLoc, ok := resolveLocation(fromLoc, p.loc)
	if !ok {
		if p.redirectCount > 0 {
			n.cancelNavigation()
		}
		n.lastErrSig.Set(ErrInvalidLocation)
		return
	}
	if p.kind != navGo && p.kind != navInitial && normLoc == fromLoc && (n.ready.Peek() || n.uiCtx == nil) {
		if p.redirectCount > 0 || n.guardCan != nil || n.pending != nil || n.phaseSig.Peek() != NavIdle {
			n.cancelNavigation()
		}
		return
	}
	p.loc = normLoc
	if p.kind == navInitial {
		fromLoc = ""
	} else if !n.ready.Peek() && n.uiCtx != nil && p.kind == navPush {
		p.kind = navReplace
	}

	n.cancelNavigation()
	myGen := n.navGen
	if p.redirectCount > maxRedirects {
		n.lastErrSig.Set(ErrTooManyRedirects)
		n.phaseSig.Set(NavIdle)
		return
	}

	fromPath := pathOfLocation(fromLoc)
	if p.kind == navInitial {
		fromPath = ""
	}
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
	if m == nil {
		n.commitNavigation(myGen, p, nil, err)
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

		if step.asyncGuard != nil {
			if n.uiCtx == nil {
				n.handleGuardOutcome(myGen, Deny(ErrViewRequired), p)
				return
			}
			ctx, cancel := context.WithCancel(context.Background())
			n.guardCan = cancel
			uiCtx, next := n.uiCtx, stepIdx+1
			go func() {
				res := step.asyncGuard(ctx, gc)
				uiCtx.Post(func() {
					cancel()
					if myGen != n.navGen {
						return
					}
					n.guardCan = nil
					if res.Action != GuardAllow {
						n.handleGuardOutcome(myGen, res, p)
						return
					}
					n.evalStepsFrom(myGen, next, p, m, gc)
				})
			}()
			return
		}
	}

	if n.navGen != myGen {
		return
	}
	n.commitNavigation(myGen, p, m, nil)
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
		if res.Target.err != nil {
			n.cancelNavigation()
			n.lastErrSig.Set(res.Target.err)
			return
		}
		nextKind := p.kind
		if nextKind == navInitial {
			nextKind = navReplace
		}
		if nextKind == navGo {
			nextKind = navPush
		}
		cfg := navCallConfig{kind: nextKind}
		for _, opt := range res.NavOpts {
			if opt != nil {
				opt(&cfg)
			}
		}
		n.dispatch(pendingNav{
			loc:           res.Target.Location(),
			kind:          cfg.kind,
			motion:        cfg.motion,
			preloadFn:     res.Target.preload,
			redirectCount: p.redirectCount + 1,
		})
	}
}

func (n *Navigator) commitNavigation(myGen uint64, p pendingNav, matched *routeMatch, matchErr error) {
	if n.navGen != myGen {
		return
	}
	n.phaseSig.Set(NavCommitting)
	n.preload(matched, p.loc, p.preloadFn, false)
	if n.navGen != myGen {
		return
	}
	if !n.checkHistory(p.kind) || n.navGen != myGen {
		return
	}

	commit := n.beginCommit()
	style := n.motionFor(p, matched)
	from, to := n.pathSig.Peek(), pathOfLocation(p.loc)
	if from != to {
		n.uiRouter.Transition, n.uiRouter.Animation = style.transition, style.animation
		n.startMotion(style.duration(from, to, p.kind))
	} else {
		// Query-only entries share the visible page's incoming transition.
		style = n.history[n.historyAt].edge
	}
	entry := historyEntry{loc: p.loc, edge: style}
	n.current = locationMatch{p.loc, matched, matchErr}
	n.expectedChange = n.uiCtx != nil && (p.kind == navGo || n.history[n.historyAt].loc != p.loc)
	switch p.kind {
	case navPush:
		n.recordHistoryPush(entry)
		n.uiRouter.Push(p.loc)
	case navReplace, navReplaceForward:
		n.history[n.historyAt] = entry
		if p.kind == navReplaceForward {
			n.uiRouter.ReplaceForward(p.loc)
		} else {
			n.uiRouter.Replace(p.loc)
		}
	case navGo:
		n.historyAt += p.delta
		n.uiRouter.Go(p.delta)
	}
	if commit != n.commitGen {
		return
	}
	finalLoc := ui.Untrack(n.uiRouter.Location)
	if finalLoc != p.loc {
		n.syncExternalLocation(finalLoc)
		return
	}
	n.syncPages(finalLoc, matched)
	if commit != n.commitGen {
		return
	}
	n.ready.Set(true)
	if myGen == n.navGen {
		n.phaseSig.Set(NavIdle)
	}
	n.finishCommit(commit)
}

func (n *Navigator) preload(m *routeMatch, loc string, fallback func(context.Context), intent bool) {
	if m != nil && !m.route.hasPreload || m == nil && fallback == nil {
		return
	}
	if loc == n.intentLoc {
		if !intent {
			n.intentLoc = ""
		}
		return
	}
	n.stopPreload()
	ctx, cancel := context.WithCancel(context.Background())
	n.preloadCan = cancel
	if intent {
		n.intentLoc = loc
	}
	if m == nil {
		fallback(ctx)
		return
	}
	gen := n.navGen
	for i, step := range m.route.steps {
		if step.preload != nil {
			step.preload(ctx, m.stepParams[i], loc)
		}
		if ctx.Err() != nil || gen != n.navGen {
			return
		}
	}
}

func (n *Navigator) proceedBlocked(blockerID uint64) {
	if n.pending == nil || n.pending.blockerID != blockerID {
		return
	}
	p := *n.pending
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
	n.cancelNavigation()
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
	n.resetBlocked(id)
	n.blockers = slices.DeleteFunc(n.blockers, func(e *blockerEntry) bool {
		return e.id == id
	})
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

func (n *Navigator) attachHistory(loc string) {
	n.history = []historyEntry{{loc: loc, edge: n.baseMotion}}
	n.historyAt = 0
	n.unknownBack = ui.Untrack(n.uiRouter.CanGoBack)
	n.unknownForward = ui.Untrack(n.uiRouter.CanGoForward)
}

func (n *Navigator) historyAgrees(loc string) bool {
	return loc == n.history[n.historyAt].loc &&
		ui.Untrack(n.uiRouter.CanGoBack) == (n.historyAt > 0 || n.unknownBack) &&
		ui.Untrack(n.uiRouter.CanGoForward) == (n.historyAt+1 < len(n.history) || n.unknownForward)
}

// Check before choosing a destination and again before a write can erase the evidence.
func (n *Navigator) checkHistory(kind navKind) bool {
	loc := ui.Untrack(n.uiRouter.Location)
	if n.historyAgrees(loc) {
		return true
	}
	if loc != n.history[n.historyAt].loc || kind == navGo {
		n.syncExternalLocation(loc)
	} else {
		n.attachHistory(loc)
	}
	n.expectedChange = n.uiCtx != nil
	if kind == navGo {
		n.lastErrSig.Set(ErrUnknownHistory)
		return false
	}
	return true
}

func (n *Navigator) recordHistoryPush(entry historyEntry) {
	n.history = append(n.history[:n.historyAt+1], entry)
	n.unknownForward = false
	if len(n.history) >= maxHistory {
		n.unknownBack = false
		n.history = n.history[len(n.history)-maxHistory:]
	}
	n.historyAt = len(n.history) - 1
}

func (n *Navigator) syncExternalLocation(loc string) {
	commit := n.beginCommit()
	n.expectedChange = false
	style := motion{n.uiRouter.Transition, n.uiRouter.Animation}
	n.startMotion(style.duration(n.pathSig.Peek(), pathOfLocation(loc), navGo))
	n.attachHistory(loc)
	n.cancelNavigation()
	n.lastErrSig.Set(nil)
	m, _ := n.matchLocation(loc)
	n.syncPages(loc, m)
	n.finishCommit(commit)
}

type locationMatch struct {
	loc   string
	match *routeMatch
	err   error
}

func (n *Navigator) matchLocation(loc string) (*routeMatch, error) {
	if loc != n.current.loc {
		m, err := n.tree.matchSegments(segmentsOfLocation(loc))
		n.current = locationMatch{loc, m, err}
	}
	return n.current.match, n.current.err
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

func (n *Navigator) syncPages(curLoc string, m *routeMatch) {
	gen := n.commitGen
	n.pathSig.Set(pathOfLocation(curLoc))
	if gen != n.commitGen {
		return
	}
	activeKeys := make(map[mountedPageKey]bool)
	var ids []string
	if m != nil {
		segs := m.segments
		pos := 0
		for _, step := range m.route.steps {
			ids = append(ids, step.routeID)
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
	n.activeIDs.Set(ids)
	// Remove returning pages from the LRU before making room for outgoing ones.
	for _, want := range []bool{true, false} {
		for mp := range n.mountedPages {
			if gen != n.commitGen {
				return
			}
			if activeKeys[mp.key] == want {
				n.setActive(mp, curLoc, want)
			}
		}
	}
	n.refreshUnloadHook()
}

// View mounts the router into the current MyGo view tree, preserving ui.Router's
// Keep-Alive, transitions, focus restoration, and nested Route.View layouts.
func (n *Navigator) View() ui.Element {
	n.uiCtx = ui.Current()
	n.clock = ui.OnFrame(n.advance)
	n.clock.Stop()
	n.remaining = 0
	n.synced = ui.NewSignal(n.commitGen)
	ui.Watch(n.synced.Get, func(_, _ uint64) {
		hooks := n.lifecycle
		n.lifecycle = nil
		for _, hook := range hooks {
			if hook.instance.Peek() == hook.active {
				hook.fn()
			}
		}
	})
	ui.OnCleanup(func() {
		n.beginCommit()
		n.lifecycle = nil
		n.synced = nil
		n.uiCtx = nil
		n.expectedChange = false
		n.attachHistory(ui.Untrack(n.uiRouter.Location))
		n.ready.Set(false)
		n.activeIDs.Set(nil)
		n.Close()
	})
	mounting := true
	view := n.uiRouter.View(func(r *ui.Route) {
		if n.ready.Peek() && (!mounting || n.historyAgrees(ui.Untrack(n.uiRouter.Location))) {
			n.renderLevel(r, 0)
			return
		}
		initialPath := ui.Untrack(n.uiRouter.Location)
		ui.Show(n.ready, func() {
			if pathOfLocation(initialPath) == pathOfLocation(ui.Untrack(n.uiRouter.Location)) {
				n.renderLevel(r, 0)
			}
		}, func() { ui.Show(func() bool { return n.LastError() != nil }, func() { ui.Text("Navigation denied") }) })
	})
	mounting = false
	// Even a jump between identical URLs changes MyGo's history cursor.
	ui.WatchFunc(n.uiRouter.Location, func(loc, prev string) {
		if n.expectedChange && n.historyAgrees(loc) {
			n.expectedChange = false
			return
		}
		if prev == "" || !n.ready.Peek() {
			if n.ready.Peek() && n.historyAgrees(loc) {
				return
			}
			n.attachHistory(loc)
			n.ready.Set(false)
			n.activeIDs.Set(nil)
			n.dispatch(pendingNav{loc: loc, kind: navInitial})
			return
		}
		n.syncExternalLocation(loc)
	}, nil)
	return view
}

func (n *Navigator) renderLevel(r *ui.Route, stepIdx int) {
	rawLoc := ui.Untrack(n.uiRouter.Location)
	m, err := n.matchLocation(rawLoc)
	if m == nil || stepIdx >= len(m.route.steps) || !r.Match(m.route.steps[stepIdx].uiPattern) {
		switch {
		case err != nil && n.tree.paramErr != nil:
			n.tree.paramErr(err)
		case n.tree.notFound != nil:
			n.tree.notFound(pathOfLocation(rawLoc))
		default:
			ui.Text("Not Found")
		}
		return
	}
	step := m.route.steps[stepIdx]
	allSegs := m.segments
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
	mp := &mountedPage{
		key:        mountedPageKey{step.routeID, matchPath},
		state:      ui.NewSignal(n.enterState()),
		active:     ui.NewSignal(true).OwnedWrite(),
		pageLocSig: ui.NewSignal(rawLoc),
		discard:    step.discard,
	}
	n.mountedPages[mp] = struct{}{}
	ui.OnCleanup(func() {
		delete(n.mountedPages, mp)
		n.forget(mp)
		mp.active.Set(false)
		n.refreshUnloadHook()
	})
	params := m.stepParams[stepIdx]
	if step.isLayout {
		outlet := func() ui.Element { return r.View(func(child *ui.Route) { n.renderLevel(child, stepIdx+1) }) }
		step.render(n, r, params, mp, outlet)
		return
	}
	key := contentKey{mounted: true}
	if step.keepKey != nil {
		mp.keyFor = func(loc string) string { return step.keepKey(params, loc) }
		key.key = mp.keyFor(rawLoc)
	}
	mp.content = ui.NewSignal(key)
	ui.DynamicOn(mp.content.Get, func(key contentKey) {
		if !key.mounted {
			return
		}
		mp.active = ui.NewSignal(mp.isCurrent()).OwnedWrite()
		active := mp.active
		ui.OnCleanup(func() { active.Set(false) })
		step.render(n, r, params, mp, nil)
	})
}

// IsActivePrefix reports whether routeID or targetPath prefix is currently active.
func (n *Navigator) IsActivePrefix(target Target) bool {
	if target.err != nil {
		return false
	}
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
