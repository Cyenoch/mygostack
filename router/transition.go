package router

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

type motion struct {
	transition ui.PageTransition
	animation  *ui.Animation
}

type motionOverride struct {
	transition *ui.PageTransition
	animation  **ui.Animation
}

func (m motion) with(o motionOverride) motion {
	if o.transition != nil {
		m.transition = *o.transition
	}
	if o.animation != nil {
		m.animation = *o.animation
	}
	return m
}

// WithTransition sets the default page transition.
func WithTransition(t ui.PageTransition) NavigatorOption {
	return func(n *Navigator) { n.defaults.transition = &t }
}

// WithAnimation sets the default animation. Nil uses MyGo's built-in timing.
func WithAnimation(a *ui.Animation) NavigatorOption {
	return func(n *Navigator) { n.defaults.animation = &a }
}

// WithSystemStack enables native stack integration on supported platforms.
func WithSystemStack(enabled bool) NavigatorOption {
	return func(n *Navigator) { n.systemStack = &enabled }
}

// WithDisableEdgeSwipe disables MyGo's leading-edge swipe-back gesture on supported platforms
// (forwarded to ui.Router.DisableEdgeSwipe).
func WithDisableEdgeSwipe(disabled bool) NavigatorOption {
	return func(n *Navigator) { n.disableEdgeSwipe = &disabled }
}

// WithNavTransition overrides the destination's transition for this history edge.
func WithNavTransition(t ui.PageTransition) NavOption {
	return func(c *navCallConfig) { c.motion.transition = &t }
}

// WithNavAnimation overrides the destination's animation for this history edge.
func WithNavAnimation(a *ui.Animation) NavOption {
	return func(c *navCallConfig) { c.motion.animation = &a }
}

// WithTransition sets the transition when entering this route.
func (d *RouteDef[P, S]) WithTransition(t ui.PageTransition) *RouteDef[P, S] {
	clone := *d
	clone.motion.transition = &t
	return &clone
}

// WithAnimation sets the animation when entering this route.
func (d *RouteDef[P, S]) WithAnimation(a *ui.Animation) *RouteDef[P, S] {
	clone := *d
	clone.motion.animation = &a
	return &clone
}

type historyEntry struct {
	loc         string
	edge        motion
	hasOverride bool
}

func (n *Navigator) motionFor(p pendingNav, m *routeMatch) motion {
	if p.kind == navGo {
		return n.history[n.historyAt+max(p.delta, 0)].edge
	}
	style := n.baseMotion
	if m != nil {
		style = style.with(m.route.steps[len(m.route.steps)-1].motion)
	}
	return style.with(p.motion)
}

// MyGo exposes animation settings but no completion callback for route frames.
func (m motion) duration(from, to string, kind navKind) time.Duration {
	if m.transition == ui.PageNone || from == to {
		return 0
	}
	if a := m.animation; a != nil {
		d := a.Duration
		if d <= 0 {
			d = a.Spring.SettleTime()
		}
		return d + a.Delay
	}
	switch m.transition {
	case ui.PageMatch:
		return 300 * time.Millisecond
	case ui.PageSlideFade:
		if kind != navReplace {
			return 450 * time.Millisecond
		}
	case ui.PageSlide:
		if kind != navReplace {
			return 250 * time.Millisecond
		}
	case ui.PageAuto:
		if strings.HasPrefix(from+"/", strings.TrimSuffix(to, "/")+"/") || strings.HasPrefix(to+"/", strings.TrimSuffix(from, "/")+"/") {
			return 250 * time.Millisecond
		}
	}
	return 150 * time.Millisecond
}

// TransitionState describes the page content's current lifecycle phase.
type TransitionState uint8

const (
	TransitionEntering TransitionState = iota
	TransitionActive
	TransitionLeaving
	TransitionCached
)

// TransitionState reads the page phase reactively. Style UIRoute.Page() for custom motion.
func (c *Context[P, S]) TransitionState() TransitionState { return c.page.state.Get() }

// OnActivated runs on return from Keep-Alive, excluding the initial mount.
func (c *Context[P, S]) OnActivated(fn func()) {
	c.onActivity(true, fn)
}

// OnDeactivated runs when the page stops being active.
func (c *Context[P, S]) OnDeactivated(fn func()) {
	c.onActivity(false, fn)
}

type activityHook struct {
	instance ui.Reader[bool]
	active   bool
	fn       func()
}

func (c *Context[P, S]) onActivity(active bool, fn func()) {
	hook := &activityHook{c.active, active, fn}
	mp := c.page
	mp.hooks = append(mp.hooks, hook)
	ui.OnCleanup(func() {
		if !active && mp.wasActive && !ui.Untrack(mp.uiRoute.Active) {
			c.active.alive.Store(false)
			mp.state.Set(TransitionCached)
			fn()
		}
		if i := slices.Index(mp.hooks, hook); i >= 0 {
			mp.hooks = slices.Delete(mp.hooks, i, i+1)
		}
	})
}

// Snapshot notifications before eviction disposes the outgoing owner.
func (n *Navigator) runActivityHooks(mp *mountedPage, active bool) {
	for _, hook := range slices.Clone(mp.hooks) {
		if hook.active == active && hook.instance.Peek() == active {
			hook.fn()
		}
	}
}

func (n *Navigator) beginCommit() uint64 {
	n.commitGen++
	return n.commitGen
}
