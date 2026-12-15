package router

import (
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const defaultHoverPreloadDelay = 50 * time.Millisecond

// LinkOption configures a typed Link element.
type LinkOption func(*linkConfig)

type linkConfig struct {
	navOpts      []NavOption
	activePrefix bool
	hasActiveSty bool
	activeStyle  style.Attr
	preloadHover bool
	hoverDelay   time.Duration
	preloadPress bool
}

// ActivePrefix matches active state when the target route or path prefix is active
// (useful for layout/section navigation items).
func ActivePrefix() LinkOption {
	return func(c *linkConfig) { c.activePrefix = true }
}

// ActiveStyle applies style attributes while the Link target is active.
func ActiveStyle(attrs ...style.Attr) LinkOption {
	return func(c *linkConfig) {
		c.hasActiveSty = true
		c.activeStyle = style.Of(attrs...)
	}
}

// PreloadIntent enables 50ms debounced hover + focus preloading for desktop/web links.
// The first non-negative duration overrides the default.
func PreloadIntent(delay ...time.Duration) LinkOption {
	d := defaultHoverPreloadDelay
	for _, v := range delay {
		if v >= 0 {
			d = v
			break
		}
	}
	return func(c *linkConfig) {
		c.preloadHover = true
		c.hoverDelay = d
	}
}

// PreloadOnPress triggers target preload on pointer press (ideal for touch/mobile).
func PreloadOnPress() LinkOption {
	return func(c *linkConfig) { c.preloadPress = true }
}

// LinkNavOptions forwards NavOptions (such as Replace()) to the Link click navigation.
func LinkNavOptions(opts ...NavOption) LinkOption {
	return func(c *linkConfig) {
		c.navOpts = append(c.navOpts, opts...)
	}
}

// Link renders a type-safe navigation link that routes through Navigator (guards & blockers),
// highlights in O(1) via ui.NewSelector, and optionally preloads on hover/focus/press.
func Link[V ui.StringValue](nav *Navigator, label V, target Target, opts ...LinkOption) ui.Element {
	var cfg linkConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	c := ui.Current()
	el := ui.Link(label, "").OnClick(func() {
		nav.Navigate(target, cfg.navOpts...)
	})

	isActive := func() bool {
		if cfg.activePrefix {
			return nav.IsActivePrefix(target)
		}
		return nav.PathSelector().Is(target.Path())
	}

	if cfg.hasActiveSty {
		el.Style(style.When(isActive, cfg.activeStyle))
	}
	el.Checked(isActive)

	if cfg.preloadHover {
		var cancelTimer func()
		cancel := func() {
			if cancelTimer != nil {
				cancelTimer()
				cancelTimer = nil
			}
		}
		ui.OnCleanup(cancel)

		el.OnHover(func(in bool) {
			cancel()
			if !in {
				return
			}
			if cfg.hoverDelay == 0 {
				nav.Preload(target)
				return
			}
			cancelTimer = c.After(cfg.hoverDelay, func() {
				cancelTimer = nil
				nav.Preload(target)
			})
		})
		el.OnFocus(func(focused bool) {
			if focused {
				cancel()
				nav.Preload(target)
			}
		})
	}

	if cfg.preloadPress {
		el.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress {
				nav.Preload(target)
			}
		})
	}

	return el
}
