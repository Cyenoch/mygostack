package router

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// WithMaxKeepAlive forwards n to ui.Router.MaxKeepAlive (0 = default 10,
// >0 = nearest N pages in history, <0 = disabled).
func WithMaxKeepAlive(n int) NavigatorOption {
	return func(nav *Navigator) { nav.maxKeepAlive = &n }
}

// WithKeepAlive controls whether the page stays mounted in ui.Router's Keep-Alive cache
// after leaving the screen (forwarded to ui.Route.KeepAlive).
func (d *RouteDef[P, S]) WithKeepAlive(keep bool) *RouteDef[P, S] {
	clone := *d
	clone.hasKeepAlive = true
	clone.discard = !keep
	return &clone
}

// WithKeepAliveKey remounts content when the key changes within a MyGo page.
func (d *RouteDef[P, S]) WithKeepAliveKey(key func(P, S) string) *RouteDef[P, S] {
	clone := *d
	clone.keepKey = key
	return &clone
}

// EvictKeepAlive disposes hidden content for every instance of routeID after exit.
func (n *Navigator) EvictKeepAlive(routeID string) {
	for mp := range n.mountedPages {
		if mp.routeID == routeID {
			n.evict(mp)
		}
	}
}

// ClearKeepAlive evicts hidden leaf content and leaves active pages intact.
func (n *Navigator) ClearKeepAlive() {
	for mp := range n.mountedPages {
		n.evict(mp)
	}
}

type contentKey struct {
	mounted bool
	key     string
}

type mountedPage struct {
	routeID   string
	uiRoute   *ui.Route
	state     *ui.Signal[TransitionState]
	content   *ui.Signal[contentKey]
	keyFor    func(string) string
	wasActive bool
	active    *routeActiveReader
	hooks     []*activityHook
}

func (n *Navigator) evict(mp *mountedPage) {
	if mp.content == nil || mp.isCurrent() {
		return
	}
	if mp.state.Peek() == TransitionCached {
		mp.content.Set(contentKey{})
	}
}

// Content may be between owners during a keyed remount.
func (mp *mountedPage) isCurrent() bool {
	state := mp.state.Peek()
	return state == TransitionEntering || state == TransitionActive
}

func (n *Navigator) enterState() TransitionState {
	if n.remaining > 0 {
		return TransitionEntering
	}
	return TransitionActive
}

func (n *Navigator) settlePage(mp *mountedPage) {
	switch mp.state.Peek() {
	case TransitionEntering:
		mp.state.Set(TransitionActive)
	case TransitionLeaving:
		mp.state.Set(TransitionCached)
	}
}

func (n *Navigator) startMotion(d time.Duration) {
	if n.uiCtx == nil {
		return
	}
	if n.uiCtx.Instant() {
		d = 0
	}
	n.remaining = d
	n.clock.Stop()
	if d > 0 {
		n.clock.Start()
	}
}

func (n *Navigator) advance(f ui.Frame) bool {
	n.remaining -= f.Delta
	if n.remaining > 0 {
		return true
	}
	n.restoreBaseMotion()
	for mp := range n.mountedPages {
		n.settlePage(mp)
	}
	return false
}
