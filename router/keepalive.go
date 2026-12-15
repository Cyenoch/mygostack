package router

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

const upstreamPageLimit = 10

// WithMaxKeepAlive limits hidden leaf content to the last n pages, clamped to 0..10.
// MyGo may discard its own page frames earlier based on history distance.
func WithMaxKeepAlive(n int) NavigatorOption {
	return func(nav *Navigator) { nav.keepLimit = max(0, min(n, upstreamPageLimit)) }
}

// WithKeepAlive controls whether page content survives its exit transition.
func (d *RouteDef[P, S]) WithKeepAlive(keep bool) *RouteDef[P, S] {
	clone := *d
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
		if mp.key.routeID == routeID {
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
	key        mountedPageKey
	state      *ui.Signal[TransitionState]
	pageLocSig *ui.Signal[string]
	content    *ui.Signal[contentKey]
	keyFor     func(string) string
	discard    bool
	active     *ui.Signal[bool]
	hooks      []*activityHook
}

func (n *Navigator) forget(mp *mountedPage) {
	if i := slices.Index(n.cached, mp); i >= 0 {
		n.cached = slices.Delete(n.cached, i, i+1)
	}
}

func (n *Navigator) evict(mp *mountedPage) {
	if mp.content == nil || mp.isCurrent() {
		return
	}
	n.forget(mp)
	if mp.state.Peek() == TransitionCached {
		mp.content.Set(contentKey{})
	}
}

// Content may be between owners during a keyed remount.
func (mp *mountedPage) isCurrent() bool {
	state := mp.state.Peek()
	return state == TransitionEntering || state == TransitionActive
}

func (n *Navigator) setActive(mp *mountedPage, loc string, want bool) {
	gen := n.commitGen
	if want {
		key := contentKey{mounted: true}
		if mp.keyFor != nil {
			key.key = mp.keyFor(loc)
		}
		remount := mp.content != nil && mp.content.Peek() != key
		if remount {
			n.setActivity(mp, false)
			if gen != n.commitGen {
				return
			}
		}
		mp.pageLocSig.Set(loc)
		if gen != n.commitGen {
			return
		}
		if !mp.isCurrent() {
			n.forget(mp)
			mp.state.Set(n.enterState())
		} else if n.remaining <= 0 {
			n.settlePage(mp)
		}
		if gen != n.commitGen {
			return
		}
		if remount {
			mp.content.Set(key)
		} else {
			n.setActivity(mp, true)
		}
		return
	}
	if !mp.isCurrent() {
		if mp.state.Peek() == TransitionLeaving && n.remaining <= 0 {
			mp.state.Set(TransitionCached)
		}
		return
	}
	mp.state.Set(TransitionLeaving)
	if gen != n.commitGen {
		return
	}
	if mp.content != nil && !mp.discard {
		n.cached = append(n.cached, mp)
		if len(n.cached) > n.keepLimit {
			n.evict(n.cached[0])
		}
	}
	if gen != n.commitGen {
		return
	}
	n.setActivity(mp, false)
	if gen == n.commitGen && n.remaining <= 0 {
		mp.state.Set(TransitionCached)
	}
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

// Keep the outgoing owner alive through OnDeactivated.
func (n *Navigator) disposeInactive() {
	for mp := range n.mountedPages {
		if mp.content != nil && mp.state.Peek() == TransitionCached && mp.content.Peek().mounted && !slices.Contains(n.cached, mp) {
			mp.content.Set(contentKey{})
		}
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
	for mp := range n.mountedPages {
		n.settlePage(mp)
	}
	n.disposeInactive()
	return false
}
