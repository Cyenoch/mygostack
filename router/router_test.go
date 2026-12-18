package router_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/router"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type orgParams struct {
	OrgSlug string
}

type noteParams struct {
	orgParams
	NoteID int64
}

type noteSearch struct {
	Query string
	Tab   string
	Page  int
	Tags  []string
}

var noteSearchCodec = router.Search[noteSearch]().
	Str("q", func(s *noteSearch) *string { return &s.Query }, "").
	Enum("tab", func(s *noteSearch) *string { return &s.Tab }, "content", "comments", "history").
	IntClamp("page", func(s *noteSearch) *int { return &s.Page }, 1, 1, 10000).
	Strings("tag", func(s *noteSearch) *[]string { return &s.Tags })

func parentOrg(p *noteParams) *orgParams { return &p.orgParams }

type filesParams struct {
	Path string
}

type plainContext = router.Context[router.NoParams, router.NoSearch]

func settleGuards(t *testing.T, tt *ui.Tester, nav *router.Navigator) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for nav.Phase() == router.NavCheckingGuards {
		select {
		case <-deadline:
			t.Fatal("guard did not settle")
		default:
			runtime.Gosched()
			tt.Frame()
		}
	}
}

func TestInitialAsyncRedirectAndPremount(t *testing.T) {
	start, release := make(chan struct{}), make(chan struct{})
	public := router.Route("public", router.Path[router.NoParams]().Lit("public"))
	var guards, renders int
	parent := router.Layout("protected", router.Path[router.NoParams]().Lit("protected")).WithAsyncGuard(func(ctx context.Context, _ *router.GuardContext) router.GuardResult {
		if ctx.Done() == nil {
			return router.Deny(nil)
		}
		close(start)
		<-release
		return router.Allow()
	})
	child := parent.Child("child", router.Path[router.NoParams]()).WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
		guards++
		return router.Redirect(public.Target())
	})
	tree, err := router.NewTree(router.LayoutNode(parent, func(_ *plainContext, o func() ui.Element) { renders++; o() }, router.Node(child, func(*plainContext) { renders++ })), router.Node(public, func(*plainContext) { ui.Text("public") }))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree, router.WithInitialLocation("/protected"))
	tt := ui.NewTester(func() { nav.View() }, 300, 200)
	defer assertTesterClean(t, tt)
	<-start
	if guards != 0 || renders != 0 || nav.Phase() != router.NavCheckingGuards {
		t.Fatal("content escaped async guard")
	}
	close(release)
	settleGuards(t, tt, nav)
	if _, ok := tt.Find("public"); !ok || guards != 1 || renders != 0 || nav.UIRouter().CanGoBack() {
		t.Fatalf("redirect loc=%s guards=%d renders=%d", nav.Location(), guards, renders)
	}
	nav2 := router.NewNavigator(tree)
	nav2.Push(child.Target())
	if nav2.Phase() != router.NavIdle || !errors.Is(nav2.LastError(), router.ErrViewRequired) {
		t.Fatal(nav2.LastError())
	}
}

func TestPreapprovedMountAndInvalidRedirect(t *testing.T) {
	checks := 0
	target := router.Route("allowed", router.Path[router.NoParams]().Lit("ok")).WithGuard(func(context.Context, *router.GuardContext) router.GuardResult { checks++; return router.Allow() })
	broken := router.Route("broken", router.Path[router.NoParams]().Lit("broken")).WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
		return router.Redirect(target.Target().WithHash("%"))
	})
	tree, err := router.NewTree(router.Node(target, func(*plainContext) { ui.Text("ok") }), router.Node(broken, func(*plainContext) { t.Fatal("broken page rendered") }))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree)
	nav.Push(target.Target())
	tt := ui.NewTester(func() { nav.View() }, 300, 200)
	defer assertTesterClean(t, tt)
	nav.Push(broken.Target())
	if checks != 1 || nav.Location() != "/ok" || nav.Phase() != router.NavIdle || !errors.Is(nav.LastError(), router.ErrInvalidLocation) {
		t.Fatalf("checks=%d loc=%s phase=%v err=%v", checks, nav.Location(), nav.Phase(), nav.LastError())
	}
	if target.Target().WithHash("#").Location() != "/ok" {
		t.Fatal("empty fragment")
	}
}

func TestLeaveGuardOwnerCleanup(t *testing.T) {
	show := ui.NewSignal(true)
	var blocker *router.Blocker
	home := router.Route("home", router.Path[router.NoParams]())
	tree, err := router.NewTree(router.Node(home, func(rc *plainContext) {
		ui.Show(show.Get, func() { blocker = router.UseLeaveGuard(rc, func() bool { return true }); ui.Text("dirty") })
	}))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree)
	tt := ui.NewTester(func() { nav.View() }, 300, 200)
	defer assertTesterClean(t, tt)
	nav.NavigateLocation("/?q=x")
	nav.NavigateLocation("/away")
	if !blocker.IsBlocked() || nav.Location() != "/?q=x" {
		t.Fatal("leave guard missed")
	}
	show.Set(false)
	tt.Frame()
	blocker.Proceed()
	if blocker.IsBlocked() || nav.Phase() != router.NavIdle || nav.Location() != "/?q=x" {
		t.Fatal("pending blocker survived unmount")
	}
}

func TestViewUnmountInvalidatesCallbacks(t *testing.T) {
	show := ui.NewSignal(true)
	var old *router.Context[router.NoParams, noteSearch]
	page := router.RouteWithSearch("page", router.Path[router.NoParams](), noteSearchCodec)
	async := router.Route("async", router.Path[router.NoParams]().Lit("async")).WithAsyncGuard(func(context.Context, *router.GuardContext) router.GuardResult {
		t.Error("guard ran without View")
		return router.Allow()
	})
	tree, err := router.NewTree(router.Node(page, func(rc *router.Context[router.NoParams, noteSearch]) { old = rc; ui.Text("home") }), router.Node(async, func(*plainContext) { ui.Text("async") }))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree)
	tt := ui.NewTester(func() { ui.Show(show.Get, func() { nav.View() }) }, 300, 200)
	defer assertTesterClean(t, tt)
	show.Set(false)
	tt.Frame()
	old.UpdateSearch(func(*noteSearch) { t.Fatal("disposed page updated search") })
	nav.Push(async.Target())
	if old.Active().Peek() || nav.Phase() != router.NavIdle || !errors.Is(nav.LastError(), router.ErrViewRequired) {
		t.Fatalf("active=%v phase=%v err=%v", old.Active().Peek(), nav.Phase(), nav.LastError())
	}
}

func TestTransitionsAndReactivation(t *testing.T) {
	base := &ui.Animation{Duration: 50 * time.Millisecond}
	custom := &ui.Animation{Duration: 80 * time.Millisecond}
	once := &ui.Animation{Duration: 110 * time.Millisecond, Delay: 30 * time.Millisecond}
	home := router.Route("home", router.Path[router.NoParams]())
	page := router.Route("detail", router.Path[router.NoParams]().Lit("d")).WithTransition(ui.PageMatch).WithAnimation(custom)
	var first, second *plainContext
	var events []string
	tree, err := router.NewTree(router.Node(home, func(rc *plainContext) {
		first = rc
		rc.OnActivated(func() { events = append(events, "activated") })
		rc.OnDeactivated(func() { events = append(events, "deactivated") })
		ui.Text("home")
	}), router.Node(page, func(rc *plainContext) { second = rc; ui.Text("page") }))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree, router.WithTransition(ui.PageFade), router.WithAnimation(base), router.WithSystemStack(true))
	tt := ui.NewTester(func() { nav.View() }, 320, 200)
	defer assertTesterClean(t, tt)
	r := nav.UIRouter()
	if !r.SystemStack || r.Transition != ui.PageFade || r.Animation != base || first.TransitionState() != router.TransitionActive || !first.UIRoute.Page().Valid() || len(events) != 0 {
		t.Fatal("initial state")
	}
	nav.Push(page.Target(), router.WithNavTransition(ui.PageSlide), router.WithNavAnimation(once))
	tt.Frame()
	if r.Transition != ui.PageFade || r.Animation != base || first.TransitionState() != router.TransitionLeaving || second.TransitionState() != router.TransitionEntering {
		t.Fatal("navigation override")
	}
	// once has Duration=110ms + Delay=30ms (140ms): still running at 100ms, settled by 160ms.
	tt.Advance(90 * time.Millisecond)
	if first.TransitionState() != router.TransitionLeaving || second.TransitionState() != router.TransitionEntering {
		t.Fatal("override settled too early")
	}
	tt.Advance(70 * time.Millisecond)
	if first.TransitionState() != router.TransitionCached || second.TransitionState() != router.TransitionActive {
		t.Fatal("settled states")
	}
	nav.Back()
	tt.Advance(100 * time.Millisecond)
	if r.Transition != ui.PageFade || r.Animation != base || tt.Timers() == 0 || !slices.Equal(events, []string{"deactivated", "activated"}) {
		t.Fatalf("reverse transition or events: %v timers=%d", events, tt.Timers())
	}
	tt.Advance(60 * time.Millisecond)
	nav.Forward()
	tt.Advance(100 * time.Millisecond)
	if r.Animation != base || r.Transition != ui.PageFade || tt.Timers() == 0 {
		t.Fatal("forward transition")
	}
	tt.Advance(60 * time.Millisecond)
	nav.NavigateLocation("/d?q=one")
	nav.Go(-2)
	tt.Advance(100 * time.Millisecond)
	if r.Animation != base || r.Transition != ui.PageFade || nav.Location() != "/" || tt.Timers() == 0 {
		t.Fatal("query history lost the page transition")
	}
	tt.Advance(60 * time.Millisecond)
	// Clear KeepAlive on page so route default PageMatch/custom (80ms) mounts cleanly without prior WithNavTransition.
	nav.EvictKeepAlive("detail")
	page2 := router.Route("detail2", router.Path[router.NoParams]().Lit("d2")).WithTransition(ui.PageMatch).WithAnimation(custom)
	tree2, err := router.NewTree(router.Node(home, func(*plainContext) { ui.Text("home") }), router.Node(page2, func(*plainContext) { ui.Text("page2") }))
	if err != nil {
		t.Fatal(err)
	}
	nav2 := router.NewNavigator(tree2, router.WithTransition(ui.PageFade), router.WithAnimation(base))
	tt2 := ui.NewTester(func() { nav2.View() }, 320, 200)
	defer assertTesterClean(t, tt2)
	nav2.Push(page2.Target())
	tt2.Advance(60 * time.Millisecond)
	if nav2.UIRouter().Animation != base || nav2.UIRouter().Transition != ui.PageFade || tt2.Timers() == 0 {
		t.Fatal("route defaults leaked or missing")
	}
	tt2.Advance(40 * time.Millisecond)
	if tt2.Timers() != 0 {
		t.Fatal("route default custom 80ms transition did not settle")
	}
	nav2.Push(home.Target())
	tt2.Advance(60 * time.Millisecond)
	if nav2.UIRouter().Animation != base || nav2.UIRouter().Transition != ui.PageFade || tt2.Timers() != 0 {
		t.Fatal("navigator defaults")
	}
}

func TestActivityNotificationsAcrossReplace(t *testing.T) {
	for _, mode := range []string{"Watch", "Listener", "Return"} {
		t.Run(mode, func(t *testing.T) {
			home := router.Route("home", router.Path[router.NoParams]())
			var events []string
			tree, err := router.NewTree(router.Node(home, func(c *plainContext) {
				if mode == "Listener" {
					c.OnDeactivated(func() { c.Nav.NavigateLocation("/a?q=x", router.Replace()) })
					c.OnActivated(func() { c.Nav.NavigateLocation("/?q=x", router.Replace()) })
				}
				c.OnDeactivated(func() { events = append(events, "leave") })
				c.OnActivated(func() { events = append(events, "return") })
				ui.Text("home")
			}))
			if err != nil {
				t.Fatal(err)
			}
			nav := router.NewNavigator(tree, router.WithTransition(ui.PageNone))
			trigger := ui.NewSignal(false)
			tt := ui.NewTester(func() {
				nav.View()
				ui.Watch(trigger.Get, func(on, _ bool) {
					if !on {
						return
					}
					nav.NavigateLocation("/a")
					if mode == "Return" {
						nav.Back()
						return
					}
					nav.NavigateLocation("/a?q=x", router.Replace())
				})
			}, 320, 200)
			defer assertTesterClean(t, tt)
			if mode == "Listener" {
				nav.NavigateLocation("/a")
			} else {
				trigger.Set(true)
			}
			tt.Frame()
			if mode == "Return" {
				if slices.Contains(events, "leave") {
					t.Fatalf("stale deactivation: %v", events)
				}
				return
			}
			if nav.Location() != "/a?q=x" || !slices.Equal(events, []string{"leave"}) {
				t.Fatalf("loc=%q events=%v", nav.Location(), events)
			}
			nav.Back()
			tt.Frame()
			if !slices.Equal(events, []string{"leave", "return"}) {
				t.Fatalf("loc=%q events=%v", nav.Location(), events)
			}
		})
	}
}

func TestNavigationFromDeactivation(t *testing.T) {
	for _, mode := range []string{"Push", "Block", "Async"} {
		t.Run(mode, func(t *testing.T) {
			home := router.Route("home", router.Path[router.NoParams]())
			a := router.Route("a", router.Path[router.NoParams]().Lit("a"))
			b := router.Route("b", router.Path[router.NoParams]().Lit("b"))
			release := make(chan struct{})
			if mode == "Async" {
				b = b.WithAsyncGuard(func(context.Context, *router.GuardContext) router.GuardResult {
					<-release
					return router.Allow()
				})
			}
			var blocker *router.Blocker
			var last *plainContext
			tree, err := router.NewTree(
				router.Node(home, func(c *plainContext) { c.OnDeactivated(func() { c.Nav.Push(b.Target()) }) }),
				router.Node(a, func(c *plainContext) { blocker = router.UseLeaveGuard(c, func() bool { return mode == "Block" }) }),
				router.Node(b, func(c *plainContext) { last = c; ui.Text("b") }),
			)
			if err != nil {
				t.Fatal(err)
			}
			nav := router.NewNavigator(tree, router.WithTransition(ui.PageNone))
			tt := ui.NewTester(func() { nav.View() }, 320, 200)
			defer assertTesterClean(t, tt)
			nav.Push(a.Target())
			tt.Frame()
			switch mode {
			case "Block":
				if nav.Phase() != router.NavBlocking || !blocker.IsBlocked() {
					t.Fatalf("block phase %v", nav.Phase())
				}
				blocker.Proceed()
			case "Async":
				close(release)
				if nav.Phase() != router.NavCheckingGuards {
					t.Fatalf("guard phase %v", nav.Phase())
				}
				settleGuards(t, tt, nav)
			}
			if last == nil || !last.Active().Peek() || nav.Location() != "/b" || !slices.Equal(nav.ActiveRouteIDs(), []string{"b"}) {
				t.Fatalf("nested navigation lost at %s", nav.Location())
			}
		})
	}
}

func TestDeniedNavigationFromLifecycle(t *testing.T) {
	denied := router.Route("denied", router.Path[router.NoParams]().Lit("denied")).
		WithGuard(func(context.Context, *router.GuardContext) router.GuardResult { return router.Deny(nil) })
	for _, mode := range []string{"Activate", "Discard", "KeyChange"} {
		t.Run(mode, func(t *testing.T) {
			home := router.RouteWithSearch("home", router.Path[router.NoParams](), noteSearchCodec).
				WithKeepAlive(mode != "Discard").
				WithKeepAliveKey(func(_ router.NoParams, s noteSearch) string { return s.Query })
			detail := router.RouteWithSearch("detail", router.Path[router.NoParams]().Lit("detail"), noteSearchCodec)
			var current, oldDetail *router.Context[router.NoParams, noteSearch]
			drops := 0
			tree, err := router.NewTree(
				router.Node(home, func(c *router.Context[router.NoParams, noteSearch]) {
					current = c
					ui.OnCleanup(func() { drops++ })
					if mode == "Activate" {
						c.OnActivated(func() {
							if oldDetail.Active().Peek() {
								t.Error("detail still active during re-entry")
							}
							c.Nav.Push(denied.Target())
						})
					} else {
						c.OnDeactivated(func() {
							if mode == "Discard" && (drops != 0 || c.TransitionState() != router.TransitionCached) {
								t.Error("expected deactivation after exit and before disposal")
							}
							c.Nav.Push(denied.Target())
						})
					}
					ui.Text("home")
				}),
				router.Node(detail, func(c *router.Context[router.NoParams, noteSearch]) { oldDetail = c; ui.Text("detail") }),
				router.Node(denied, func(*plainContext) { t.Fatal("denied page rendered") }),
			)
			if err != nil {
				t.Fatal(err)
			}
			nav := router.NewNavigator(tree, router.WithTransition(ui.PageNone))
			tt := ui.NewTester(func() { nav.View() }, 320, 200)
			defer assertTesterClean(t, tt)
			switch mode {
			case "Activate":
				nav.Push(detail.Target())
				nav.Back()
				oldDetail.UpdateSearch(func(*noteSearch) { t.Fatal("hidden detail updated search") })
				if nav.Location() != "/" || oldDetail.Active().Peek() {
					t.Fatal("detail stayed active")
				}
			case "Discard":
				nav.Push(detail.Target())
				if drops != 1 || current.Active().Peek() || current.TransitionState() != router.TransitionCached {
					t.Fatal("discarded content stayed mounted")
				}
			case "KeyChange":
				nav.NavigateLocation("/?q=x")
				if !current.Active().Peek() || current.Search().Peek().Query != "x" {
					t.Fatal("key change lost the active page")
				}
			}
			if !errors.Is(nav.LastError(), router.ErrNavigationDenied) || nav.Phase() != router.NavIdle {
				t.Fatalf("phase=%v err=%v", nav.Phase(), nav.LastError())
			}
		})
	}
}

func TestDelayedKeyChangeStaysHidden(t *testing.T) {
	page := router.RouteWithSearch("p", router.Path[router.NoParams](), noteSearchCodec).WithKeepAliveKey(func(_ router.NoParams, s noteSearch) string { return s.Query })
	var pages []*router.Context[router.NoParams, noteSearch]
	tree, err := router.NewTree(router.Node(page, func(c *router.Context[router.NoParams, noteSearch]) {
		pages = append(pages, c)
		ui.Text("page")
	}))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree, router.WithTransition(ui.PageNone))
	change := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		nav.View()
		ui.Watch(change.Get, func(on, _ bool) {
			if on {
				nav.NavigateLocation("/?q=x")
				nav.NavigateLocation("/away")
			}
		})
	}, 320, 200)
	defer assertTesterClean(t, tt)
	change.Set(true)
	tt.Frame()
	for _, c := range pages {
		if c.Active().Peek() || c.TransitionState() != router.TransitionCached {
			t.Fatal("hidden page activated")
		}
		c.UpdateSearch(func(*noteSearch) { t.Fatal("hidden page wrote search") })
	}
	nav.Back()
	tt.Frame()
	current := pages[len(pages)-1]
	if !current.Active().Peek() || current.Search().Peek().Query != "x" || pages[0].Active().Peek() {
		t.Fatal("failed to restore keyed content")
	}
}

func TestSharedLayoutSettlesWhenMotionStops(t *testing.T) {
	l := router.Layout("layout", router.Path[router.NoParams]().Lit("p"))
	a := l.Child("a", router.Path[router.NoParams]().Lit("a"))
	b := l.Child("b", router.Path[router.NoParams]().Lit("b"))
	var parent *plainContext
	tree, err := router.NewTree(router.LayoutNode(l, func(c *plainContext, outlet func() ui.Element) { parent = c; outlet() },
		router.Node(a, func(*plainContext) { ui.Text("a") }), router.Node(b, func(*plainContext) { ui.Text("b") })))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree, router.WithTransition(ui.PageSlide), router.WithAnimation(&ui.Animation{Duration: time.Second}))
	tt := ui.NewTester(func() { nav.View() }, 320, 200)
	defer assertTesterClean(t, tt)
	nav.Push(a.Target())
	tt.Frame()
	if parent.TransitionState() != router.TransitionEntering {
		t.Fatal("expected entering layout")
	}
	nav.Push(b.Target(), router.WithNavTransition(ui.PageNone))
	tt.Frame()
	if parent.TransitionState() != router.TransitionActive {
		t.Fatal("layout still entering")
	}
}

func TestDisableKeepAliveWaitsForExit(t *testing.T) {
	home := router.Route("home", router.Path[router.NoParams]()).WithKeepAlive(false)
	other := router.Route("other", router.Path[router.NoParams]().Lit("o"))
	builds, drops := 0, 0
	var old *plainContext
	tree, err := router.NewTree(router.Node(home, func(rc *plainContext) {
		if old == nil {
			old = rc
		}
		builds++
		ui.OnCleanup(func() { drops++ })
		ui.Text("home")
	}), router.Node(other, func(*plainContext) { ui.Text("other") }))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree, router.WithTransition(ui.PageSlide), router.WithAnimation(&ui.Animation{Duration: 200 * time.Millisecond, Delay: 90 * time.Millisecond}))
	tt := ui.NewTester(func() { nav.View() }, 320, 200)
	defer assertTesterClean(t, tt)
	nav.Push(other.Target())
	tt.Advance(210 * time.Millisecond)
	if drops != 0 {
		t.Fatal("unmounted during exit")
	}
	// Native ui.Route.KeepAlive(false) keeps the exiting page until the transition settles or is interrupted.
	tt.Advance(140 * time.Millisecond)
	if drops != 1 {
		t.Fatalf("expected drop after exit transition, got %d", drops)
	}
	nav.Back()
	tt.Advance(350 * time.Millisecond)
	if builds != 2 {
		t.Fatalf("mount count %d", builds)
	}
	if old.Active().Peek() {
		t.Fatal("disposed handle reactivated")
	}
	nav.Forward()
	nav.NavigateLocation("/another", router.WithNavTransition(ui.PageNone))
	tt.Advance(400 * time.Millisecond)
	if drops != 2 {
		t.Fatalf("interrupted transition kept content: drops=%d", drops)
	}
}

func TestKeepAliveKeysAndEviction(t *testing.T) {
	page := router.RouteWithSearch("p", router.Path[router.NoParams](), noteSearchCodec).WithKeepAliveKey(func(_ router.NoParams, s noteSearch) string { return s.Tab })
	a := router.Route("a", router.Path[router.NoParams]().Lit("a"))
	b := router.Route("b", router.Path[router.NoParams]().Lit("b"))
	var old *router.Context[router.NoParams, noteSearch]
	var drops []string
	builds := 0
	tree, err := router.NewTree(router.Node(page, func(rc *router.Context[router.NoParams, noteSearch]) {
		if old == nil {
			old = rc
		}
		builds++
		ui.OnCleanup(func() { drops = append(drops, "p") })
		ui.Text("p")
	}), router.Node(a, func(*plainContext) { ui.OnCleanup(func() { drops = append(drops, "a") }); ui.Text("a") }), router.Node(b, func(*plainContext) { ui.Text("b") }))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree, router.WithTransition(ui.PageNone), router.WithMaxKeepAlive(1))
	tt := ui.NewTester(func() { nav.View() }, 320, 200)
	defer assertTesterClean(t, tt)
	nav.NavigateLocation("/?q=abc")
	nav.NavigateLocation("/?tab=comments")
	tt.Frame()
	if builds != 2 || old.Active().Peek() {
		t.Fatalf("key change builds=%d, old active=%v", builds, old.Active().Peek())
	}
	old.UpdateSearch(func(*noteSearch) { t.Fatal("stale update") })
	nav.Push(a.Target())
	nav.Push(b.Target())
	tt.Frame()
	if !slices.Equal(drops, []string{"p", "p"}) {
		t.Fatalf("LRU dropped %v", drops)
	}
	nav.EvictKeepAlive("a")
	tt.Frame()
	if !slices.Equal(drops, []string{"p", "p", "a"}) {
		t.Fatalf("manual drops %v", drops)
	}
	nav.Back()
	nav.Back()
	nav.ClearKeepAlive()
	tt.Frame()
	if builds != 3 || !slices.Equal(drops, []string{"p", "p", "a", "a"}) {
		t.Fatalf("builds=%d, drops=%v", builds, drops)
	}
}

func TestNodeHooksAndIntentHandoff(t *testing.T) {
	l := router.Layout("p", router.Path[router.NoParams]().Lit("p"))
	c := l.Child("c", router.Path[router.NoParams]().Lit("c"))
	home := router.Route("home", router.Path[router.NoParams]())
	var calls []string
	var intent context.Context
	guard := func(_ context.Context, g *router.GuardContext) router.GuardResult {
		calls = append(calls, g.RouteID)
		return router.Allow()
	}
	child := router.Node(c, func(*plainContext) { ui.Text("child") }).WithGuard(guard).WithPreload(func(ctx context.Context, _ router.NoParams, _ router.NoSearch) {
		intent = ctx
		calls = append(calls, "child")
	})
	tree, err := router.NewTree(router.Node(home, func(*plainContext) { ui.Text("home") }), router.LayoutNode(l, func(_ *plainContext, o func() ui.Element) { o() }, child).WithGuard(guard).WithPreload(func(context.Context, router.NoParams, router.NoSearch) { calls = append(calls, "layout") }))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree)
	tt := ui.NewTester(func() { nav.View() }, 300, 200)
	defer assertTesterClean(t, tt)
	nav.Preload(c.Target())
	first := intent
	nav.Preload(home.Target())
	nav.Push(c.Target())
	if !slices.Equal(calls, []string{"layout", "child", "c", "c"}) || first.Err() != nil {
		t.Fatalf("calls=%v, err=%v", calls, first.Err())
	}
	nav.Close()
	if first.Err() == nil {
		t.Fatal("intent survived close")
	}
}

func TestPreloadUsesBindingOrEncodedFallback(t *testing.T) {
	var seen []string
	page := router.RouteWithSearch("tags", router.Path[router.NoParams]().Lit("tags"), noteSearchCodec).
		WithPreload(func(_ context.Context, _ router.NoParams, s noteSearch) { seen = append(seen, s.Tags...) })
	tags := []string{"first"}
	target := page.ToSearch(noteSearch{Tags: tags})
	tags[0] = "changed"
	tree, err := router.NewTree(router.Node(page, func(*router.Context[router.NoParams, noteSearch]) {}).WithPreload(nil))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree)
	nav.Preload(target)
	nav.Push(target)
	if len(seen) != 0 {
		t.Fatalf("disabled hook received %v", seen)
	}
	empty, err := router.NewTree()
	if err != nil {
		t.Fatal(err)
	}
	router.NewNavigator(empty).Preload(target)
	if !slices.Equal(seen, []string{"first"}) {
		t.Fatalf("fallback received %v for %q", seen, target.Location())
	}
}

func TestProjectionsRequireAFieldOnZeroValue(t *testing.T) {
	type optional struct{ Name *string }
	type child struct{ *filesParams }
	field := func(v *optional) *string { return v.Name }
	layout := router.Layout("files", router.Path[filesParams]().Str("path", func(p *filesParams) *string { return &p.Path }))
	leaf := layout.Child("child", router.Path[child]()).WithParent(func(p *child) *filesParams { return p.filesParams })
	for name, node := range map[string]router.TreeNode{
		"search": router.Node(router.Route("search", router.Path[router.NoParams]()).WithSearch(router.Search[optional]().Str("name", field, "")), nil),
		"path":   router.Node(router.Route("path", router.Path[optional]().Str("name", field)), nil),
		"rest":   router.Node(router.Route("rest", router.Path[optional]().Rest("name", field)), nil),
		"parent": router.LayoutNode(layout, nil, router.Node(leaf, nil)),
	} {
		if _, err := router.NewTree(node); err == nil {
			t.Errorf("accepted nil %s projection", name)
		}
	}
}

func TestTreeInputAndCanonicalMatch(t *testing.T) {
	var nilLeaf *router.RouteDef[router.NoParams, router.NoSearch]
	var nilLayout *router.LayoutDef[router.NoParams, router.NoSearch]
	for _, n := range []router.TreeNode{router.Node(nilLeaf, nil), router.LayoutNode(nilLayout, nil), router.Node(router.Route("a", router.Path[router.NoParams]()).WithTitle(func(router.NoParams, router.NoSearch) string { return "title" }).WithSearch(noteSearchCodec), nil), router.LayoutNode(router.Layout("b", router.Path[router.NoParams]().Lit("b")).WithPreload(func(context.Context, router.NoParams, router.NoSearch) {}).WithSearch(noteSearchCodec), nil)} {
		if _, err := router.NewTree(n); err == nil {
			t.Fatal("invalid definition accepted")
		}
	}
	anyPage := router.Route("any", router.Path[any]())
	other := router.Route("other", router.Path[router.NoParams]().Lit("a").Lit("b"))
	runs := 0
	tree, err := router.NewTree(router.Node(anyPage, func(rc *router.Context[any, router.NoSearch]) {
		ui.Effect(func() { _ = rc.Search().Get(); runs++ })
		ui.Text("any")
	}), router.Node(other, func(*plainContext) { ui.Text("other") }))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tree.Match("/%zz"); ok {
		t.Fatal("invalid path matched")
	}
	for _, loc := range []string{"/a//b", "/a/./b"} {
		if id, _ := tree.Match(loc); id != "other" {
			t.Fatal(loc)
		}
	}
	nav := router.NewNavigator(tree)
	tt := ui.NewTester(func() { nav.View() }, 300, 200)
	defer assertTesterClean(t, tt)
	nav.NavigateLocation("/?x=2")
	tt.Frame()
	ids := nav.ActiveRouteIDs()
	ids[0] = "mutated"
	if runs != 1 || nav.ActiveRouteIDs()[0] != "any" {
		t.Fatalf("runs=%d active=%v", runs, nav.ActiveRouteIDs())
	}
}

func TestSearchCodecErr(t *testing.T) {
	duplicate := noteSearchCodec.Str("q", func(s *noteSearch) *string { return &s.Query }, "")
	if err := duplicate.Err(); err == nil {
		t.Fatal("duplicate key accepted before route construction")
	}
	if err := noteSearchCodec.Err(); err != nil {
		t.Fatalf("extending a schema invalidated the original: %v", err)
	}
}

func TestSearchOwnership(t *testing.T) {
	type settings struct {
		Lang    string
		Count   int
		Enabled bool
	}
	codec := router.Search[settings]().Str("lang", func(s *settings) *string { return &s.Lang }, "en").Int("count", func(s *settings) *int { return &s.Count }, 0).Bool("enabled", func(s *settings) *bool { return &s.Enabled }, false)
	parent := router.LayoutWithSearch("layout", router.Path[router.NoParams]().Lit("p"), codec)
	child := parent.ChildWithSearch("child", router.Path[router.NoParams](), noteSearchCodec)
	if loc := child.ToSearch(noteSearch{Page: 10001, Tab: "bad"}).Location(); loc != "/p?page=10000" {
		t.Fatal(loc)
	}
	var shell *router.Context[router.NoParams, settings]
	var leaf *router.Context[router.NoParams, noteSearch]
	tree, err := router.NewTree(router.LayoutNode(parent, func(rc *router.Context[router.NoParams, settings], o func() ui.Element) { shell = rc; o() }, router.Node(child, func(rc *router.Context[router.NoParams, noteSearch]) { leaf = rc; ui.Text("leaf") })))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree, router.WithInitialLocation("/p?lang=fr&enabled=yes&count=3&q=x&tab=bad&tag=a&extra=1&extra=2"))
	tt := ui.NewTester(func() { nav.View() }, 300, 200)
	defer assertTesterClean(t, tt)
	leaf.UpdateSearch(func(s *noteSearch) { s.Tags = nil; s.Query = "y" })
	if shell.Search().Peek() != (settings{"fr", 3, true}) || nav.Location() != "/p?count=3&enabled=yes&extra=1&extra=2&lang=fr&q=y" {
		t.Fatal(nav.Location())
	}
	shell.UpdateSearch(func(s *settings) { *s = settings{Lang: "en"} })
	if nav.Location() != "/p?extra=1&extra=2&q=y" {
		t.Fatal(nav.Location())
	}
	nav.NavigateLocation("/other")
	tt.Frame()
	leaf.UpdateSearch(func(*noteSearch) { t.Fatal("hidden callback") })
}

func TestRejectCollapsingTargets(t *testing.T) {
	type item struct{ ID int }
	intPage := router.Route("item", router.Path[item]().Lit("item").Int("id", func(p *item) *int { return &p.ID }))
	if !errors.Is(intPage.Target().Err(), router.ErrInvalidParam) || intPage.To(item{}).Path() != "/item/0" {
		t.Fatal("missing parameters must differ from explicit zero")
	}
	field := func(p *filesParams) *string { return &p.Path }
	base := router.Path[filesParams]().Lit("files")
	param := router.Route("param", base.Str("id", field))
	rest := router.Route("rest", base.Rest("path", field))
	custom := router.Route("custom", router.Param(base, "x", func(s string) (string, error) { return s, nil }, func(string) string { return ".." }, field))
	tree, err := router.NewTree(router.Node(param, func(*router.Context[filesParams, router.NoSearch]) {}))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree, router.WithInitialLocation("/start"))
	if nav.IsActivePrefix(intPage.Target()) {
		t.Fatal("invalid target matched a path prefix")
	}
	for _, target := range []router.Target{param.To(filesParams{}), param.To(filesParams{"."}), param.To(filesParams{".."}), custom.To(filesParams{"valid"}), rest.To(filesParams{"a//b"}), rest.To(filesParams{"a/../b"})} {
		nav.Push(target)
		if !errors.Is(nav.LastError(), router.ErrInvalidParam) || nav.Location() != "/start" {
			t.Fatalf("invalid target reached %q, error=%v", nav.Location(), nav.LastError())
		}
	}
	if rest.To(filesParams{}).Path() != "/files" {
		t.Fatal("empty rest")
	}
	if _, err := router.NewTree(router.Node(router.Route("dot", base.Lit("..")), func(*router.Context[filesParams, router.NoSearch]) {})); err == nil {
		t.Fatal("dot literal accepted")
	}
}

func TestGuardedHistoryStopsAtUnknownEntries(t *testing.T) {
	checks := 0
	page := router.Route("c", router.Path[router.NoParams]().Lit("c")).WithGuard(func(context.Context, *router.GuardContext) router.GuardResult { checks++; return router.Allow() })
	tree, err := router.NewTree(router.Node(page, func(*plainContext) { ui.Text("C") }))
	if err != nil {
		t.Fatal(err)
	}
	r := ui.NewRouter("/")
	r.Push("/a")
	nav := router.NewNavigator(tree, router.WithUIRouter(r))
	tt := ui.NewTester(func() { nav.View() }, 300, 200)
	defer assertTesterClean(t, tt)
	check := func(loc string) {
		t.Helper()
		nav.Back()
		if nav.Location() != loc || nav.LastError() == nil {
			t.Fatalf("unknown history reached %s, err=%v", nav.Location(), nav.LastError())
		}
	}
	check("/a")
	nav.NavigateLocation("/b")
	nav.NavigateLocation("/c")
	r.Go(-2)
	tt.Frame()
	check("/a")
	if checks != 1 {
		t.Fatal("guard ran against a guessed entry")
	}
	nav.NavigateLocation("/b")
	r.Push("/a")
	tt.Frame()
	// BeforeNavigate keeps r.Push("/a") in guarded history while still stopping at pre-attachment "/".
	nav.Back()
	nav.Back()
	check("/a")
	nav.NavigateLocation("/b")
	nav.Back()
	if nav.Location() != "/a" || nav.LastError() != nil {
		t.Fatal("new history not usable")
	}
}

func TestSameLocationExternalHistoryJump(t *testing.T) {
	tree, err := router.NewTree()
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree)
	tt := ui.NewTester(func() { nav.View() }, 300, 200)
	defer assertTesterClean(t, tt)
	for _, loc := range []string{"/a", "/b", "/a", "/c"} {
		nav.NavigateLocation(loc)
	}
	nav.Back()
	nav.UIRouter().Go(-2)
	tt.Frame()
	nav.Back()
	if nav.Location() != "/a" || !errors.Is(nav.LastError(), router.ErrUnknownHistory) {
		t.Fatalf("loc=%s err=%v", nav.Location(), nav.LastError())
	}
}

func TestGuardedHistoryChecksNativeCursor(t *testing.T) {
	for _, mode := range []string{"BeforeView", "InWatch", "Remount", "DuringGuard", "Push", "Replace", "PushAfterGuard"} {
		t.Run(mode, func(t *testing.T) {
			var nav *router.Navigator
			revoked := false
			private := router.Route("private", router.Path[router.NoParams]().Lit("private")).WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
				if revoked {
					return router.Deny(nil)
				}
				return router.Allow()
			})
			b := router.Route("b", router.Path[router.NoParams]().Lit("b")).WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
				if revoked && mode == "DuringGuard" {
					nav.UIRouter().Go(-2)
				}
				return router.Allow()
			})
			fresh := router.Route("new", router.Path[router.NoParams]().Lit("new")).WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
				if mode == "PushAfterGuard" {
					nav.UIRouter().Go(-2)
				}
				return router.Allow()
			})
			tree, err := router.NewTree(router.Node(private, func(*plainContext) { ui.Text("private") }), router.Node(b, func(*plainContext) { ui.Text("b") }), router.Node(fresh, func(*plainContext) { ui.Text("new") }))
			if err != nil {
				t.Fatal(err)
			}
			nav = router.NewNavigator(tree, router.WithTransition(ui.PageNone))
			show, trigger := ui.NewSignal(mode != "BeforeView"), ui.NewSignal(false)
			tt := ui.NewTester(func() {
				ui.Show(show.Get, func() { nav.View() })
				ui.Watch(trigger.Get, func(on, _ bool) {
					if !on {
						return
					}
					if mode != "DuringGuard" && mode != "PushAfterGuard" {
						nav.UIRouter().Go(-2)
					}
					switch mode {
					case "Push", "PushAfterGuard":
						nav.Push(fresh.Target())
					case "Replace":
						nav.Replace(fresh.Target())
					default:
						nav.Back()
					}
				})
			}, 320, 200)
			defer assertTesterClean(t, tt)
			for _, loc := range []string{"/private", "/a", "/b", "/a"} {
				nav.NavigateLocation(loc)
			}
			revoked = true
			if mode == "Remount" {
				show.Set(false)
				tt.Frame()
				nav.UIRouter().Go(-2)
				show.Set(true)
				tt.Frame()
				nav.Back()
			} else {
				trigger.Set(true)
			}
			tt.Frame()
			want := "/a"
			switch mode {
			case "Push", "PushAfterGuard":
				if nav.Location() != "/new" {
					t.Fatal("lost valid push")
				}
				nav.Back()
				if nav.Location() != "/a" || nav.LastError() != nil {
					t.Fatal("lost newly recorded history")
				}
				nav.Back()
			case "Replace":
				want = "/new"
				nav.Back()
			}
			tt.Frame()
			if _, visible := tt.Find("private"); visible || nav.Location() != want || !errors.Is(nav.LastError(), router.ErrUnknownHistory) || nav.Phase() != router.NavIdle {
				t.Fatalf("loc=%q visible=%v err=%v phase=%v", nav.Location(), visible, nav.LastError(), nav.Phase())
			}
		})
	}
}

func TestDecodeFailureSurvivesRender(t *testing.T) {
	for _, initial := range []bool{true, false} {
		decodes := 0
		page := router.Route("private", router.Param(router.Path[filesParams](), "name", func(s string) (string, error) {
			decodes++
			if decodes == 1 {
				return "", router.ErrInvalidParam
			}
			return s, nil
		}, func(s string) string { return s }, func(p *filesParams) *string { return &p.Path })).WithGuard(func(context.Context, *router.GuardContext) router.GuardResult { return router.Deny(nil) })
		tree, err := router.NewTree(router.WithParamError(func(error) { ui.Text("invalid") }), router.Node(page, func(*router.Context[filesParams, router.NoSearch]) { t.Fatal("unguarded render") }))
		if err != nil {
			t.Fatal(err)
		}
		loc := "/"
		if initial {
			loc = "/private"
		}
		nav := router.NewNavigator(tree, router.WithInitialLocation(loc))
		tt := ui.NewTester(func() { nav.View() }, 320, 200)
		if !initial {
			nav.NavigateLocation("/private")
		}
		tt.Frame()
		if _, ok := tt.Find("invalid"); !ok || decodes != 1 || len(nav.ActiveRouteIDs()) != 0 {
			t.Fatalf("initial=%t decodes=%d", initial, decodes)
		}
		assertTesterClean(t, tt)
	}
}

func TestOneDecodePerNavigation(t *testing.T) {
	decodes := 0
	page := router.Route("item", router.Param(router.Path[filesParams]().Lit("item"), "name", func(s string) (string, error) { decodes++; return s, nil }, func(s string) string { return s }, func(p *filesParams) *string { return &p.Path }))
	tree, err := router.NewTree(router.Node(page, func(rc *router.Context[filesParams, router.NoSearch]) { ui.Text(rc.Params.Path) }))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree)
	tt := ui.NewTester(func() { nav.View() }, 300, 200)
	defer assertTesterClean(t, tt)
	nav.NavigateLocation("/item/one")
	tt.Frame()
	if _, ok := tt.Find("one"); !ok || decodes != 1 {
		t.Fatalf("decode count %d", decodes)
	}
}

func TestInitialGuardBeforeRender(t *testing.T) {
	calls, renders := 0, 0
	private := router.Route("private", router.Path[router.NoParams]().Lit("private")).WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
		calls++
		return router.Deny(nil)
	})
	tree, err := router.NewTree(router.Node(private, func(*plainContext) { renders++ }))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree, router.WithInitialLocation("/private"))
	tt := ui.NewTester(func() { nav.View() }, 300, 200)
	defer assertTesterClean(t, tt)
	if calls != 1 || renders != 0 || !errors.Is(nav.LastError(), router.ErrNavigationDenied) || nav.Phase() != router.NavIdle || len(nav.ActiveRouteIDs()) != 0 {
		t.Fatalf("guard calls=%d, renders=%d, error=%v, phase=%v, active=%v", calls, renders, nav.LastError(), nav.Phase(), nav.ActiveRouteIDs())
	}
	nav.NavigateLocation("/public")
	tt.Frame()
	if nav.Location() != "/public" || renders != 0 {
		t.Fatal("denied content escaped the gate")
	}
}

func TestRemountDenialAndExternalRecovery(t *testing.T) {
	allowed := true
	checks := 0
	home := router.Route("home", router.Path[router.NoParams]()).WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
		if allowed {
			return router.Allow()
		}
		return router.Deny(nil)
	})
	public := router.Route("public", router.Path[router.NoParams]().Lit("public")).WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
		checks++
		return router.Allow()
	})
	tree, err := router.NewTree(router.Node(home, func(*plainContext) { ui.Text("private") }), router.Node(public, func(*plainContext) { ui.Text("public") }))
	if err != nil {
		t.Fatal(err)
	}
	show := ui.NewSignal(true)
	nav := router.NewNavigator(tree, router.WithTransition(ui.PageNone))
	tt := ui.NewTester(func() { ui.Show(show.Get, func() { nav.View() }) }, 320, 200)
	defer assertTesterClean(t, tt)
	if _, ok := tt.Find("private"); !ok {
		t.Fatal("missing initial page")
	}
	show.Set(false)
	tt.Frame()
	allowed = false
	show.Set(true)
	tt.Frame()
	if _, ok := tt.Find("private"); ok || len(nav.ActiveRouteIDs()) != 0 || !errors.Is(nav.LastError(), router.ErrNavigationDenied) {
		t.Fatal("denied page still active")
	}
	nav.UIRouter().Push("/public")
	tt.Frame()
	if _, ok := tt.Find("public"); !ok || checks != 1 || !slices.Equal(nav.ActiveRouteIDs(), []string{"public"}) {
		t.Fatalf("public visible=%v checks=%d ids=%v", ok, checks, nav.ActiveRouteIDs())
	}
}

func assertTesterClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", got)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", got)
	}
}

func TestTrieStaticPriorityAndConflicts(t *testing.T) {
	home := router.Route("home", router.Path[router.NoParams]())
	noteDetail := router.Route("note-detail", router.Path[noteParams]().Lit("notes").Int64("id",
		func(p *noteParams) *int64 { return &p.NoteID },
	))
	noteNew := router.Route("note-new", router.Path[router.NoParams]().Lit("notes").Lit("new"))
	files := router.Route("files", router.Path[filesParams]().Lit("files").Rest("path",
		func(p *filesParams) *string { return &p.Path },
	))

	var rendered string
	var gotID int64
	var gotFile string
	var gotParamErr error

	// Register param route BEFORE static route; trie must still match /notes/new to noteNew.
	tree, err := router.NewTree(
		router.WithParamError(func(err error) { gotParamErr = err; ui.Text("bad param") }),
		router.WithNotFound(func(path string) { rendered = "404:" + path; ui.Text(rendered) }),
		router.Node(home, func(_ *router.Context[router.NoParams, router.NoSearch]) {
			rendered = "home"
			ui.Text("home")
		}),
		router.Node(noteDetail, func(rc *router.Context[noteParams, router.NoSearch]) {
			rendered = "detail"
			gotID = rc.Params.NoteID
			ui.Textf("detail:%d", gotID)
		}),
		router.Node(noteNew, func(_ *router.Context[router.NoParams, router.NoSearch]) {
			rendered = "new"
			ui.Text("new")
		}),
		router.Node(files, func(rc *router.Context[filesParams, router.NoSearch]) {
			rendered = "files"
			gotFile = rc.Params.Path
			ui.Text("files:" + gotFile)
		}),
	)
	if err != nil {
		t.Fatalf("NewTree failed: %v", err)
	}

	nav := router.NewNavigator(tree)
	tt := ui.NewTester(func() { nav.View() }, 400, 300)
	defer assertTesterClean(t, tt)

	if rendered != "home" {
		t.Fatalf("expected home, got %q", rendered)
	}

	nav.Push(noteNew.Target())
	tt.Frame()
	if rendered != "new" {
		t.Fatalf("expected static /notes/new to win over /notes/{id}, got %q", rendered)
	}

	nav.Push(noteDetail.To(noteParams{NoteID: 42}))
	tt.Frame()
	if rendered != "detail" || gotID != 42 {
		t.Fatalf("expected detail 42, got %q %d", rendered, gotID)
	}

	nav.Push(files.To(filesParams{Path: "docs/spec.md"}))
	tt.Frame()
	if rendered != "files" || gotFile != "docs/spec.md" {
		t.Fatalf("expected files docs/spec.md, got %q %q", rendered, gotFile)
	}

	// Invalid int64 param must hit ParamError and never silently decode to 0.
	nav.NavigateLocation("/notes/not-a-number")
	tt.Frame()
	if !errors.Is(gotParamErr, router.ErrInvalidParam) {
		t.Fatalf("expected ErrInvalidParam, got %v", gotParamErr)
	}

	// Build-time conflict checks.
	dupID1 := router.Route("dup", router.Path[router.NoParams]().Lit("a"))
	dupID2 := router.Route("dup", router.Path[router.NoParams]().Lit("b"))
	if _, err := router.NewTree(router.Node(dupID1, func(_ *router.Context[router.NoParams, router.NoSearch]) {}), router.Node(dupID2, func(_ *router.Context[router.NoParams, router.NoSearch]) {})); err == nil {
		t.Fatal("expected duplicate route ID error")
	}

	paramA := router.Route("pa", router.Path[orgParams]().Lit("u").Str("id", func(p *orgParams) *string { return &p.OrgSlug }))
	paramB := router.Route("pb", router.Path[orgParams]().Lit("u").Str("slug", func(p *orgParams) *string { return &p.OrgSlug }))
	if _, err := router.NewTree(router.Node(paramA, func(_ *router.Context[orgParams, router.NoSearch]) {}), router.Node(paramB, func(_ *router.Context[orgParams, router.NoSearch]) {})); err == nil {
		t.Fatal("expected conflicting param name error")
	}

	dynLayout := router.Layout("org", router.Path[orgParams]().Lit("orgs").Str("org", func(p *orgParams) *string { return &p.OrgSlug }))
	missingLensChild := dynLayout.Child("child", router.Path[noteParams]().Lit("notes").Int64("id", func(p *noteParams) *int64 { return &p.NoteID }))
	if _, err := router.NewTree(router.LayoutNode(dynLayout, func(_ *router.Context[orgParams, router.NoSearch], outlet func() ui.Element) { outlet() }, router.Node(missingLensChild, func(_ *router.Context[noteParams, router.NoSearch]) {}))); err == nil {
		t.Fatal("expected missing WithParent error on dynamic layout child")
	}
}

func TestLayoutChildSearchMultiValueAndKeepAliveIsolation(t *testing.T) {
	orgLayout := router.Layout("org",
		router.Path[orgParams]().Lit("orgs").Str("org",
			func(p *orgParams) *string { return &p.OrgSlug },
		),
	)
	orgIndex := orgLayout.Child("org-index", router.Path[noteParams]()).
		WithParent(parentOrg)
	noteDetail := orgLayout.Child("note-detail",
		router.Path[noteParams]().Lit("notes").Int64("id",
			func(p *noteParams) *int64 { return &p.NoteID },
		),
	).
		WithParent(parentOrg).
		WithSearch(noteSearchCodec)

	otherPage := router.RouteWithSearch("other", router.Path[router.NoParams]().Lit("other"), noteSearchCodec)

	var layoutBuilds int
	var noteBuilds int
	var tabMemoRuns int
	var noteSearchRuns int
	var lastNoteRC *router.Context[noteParams, noteSearch]
	var lastOtherRC *router.Context[router.NoParams, noteSearch]
	var noteActive, otherActive bool

	tree, err := router.NewTree(
		router.LayoutNode(orgLayout,
			func(rc *router.Context[orgParams, router.NoSearch], outlet func() ui.Element) {
				layoutBuilds++
				ui.Column().Children(func() {
					ui.Text("Org:" + rc.Params.OrgSlug)
					outlet()
				})
			},
			router.Index(orgIndex, func(rc *router.Context[noteParams, router.NoSearch]) {
				ui.Text("OrgIndex:" + rc.Params.OrgSlug)
			}),
			router.Node(noteDetail, func(rc *router.Context[noteParams, noteSearch]) {
				noteBuilds++
				lastNoteRC = rc
				tabMemo := rc.Select(func(s noteSearch) string {
					return s.Tab
				})
				ui.Effect(func() { _ = tabMemo.Get(); tabMemoRuns++ })
				ui.Effect(func() {
					_ = rc.Search().Get()
					noteSearchRuns++
				})
				ui.Watch(rc.Active().Get, func(v, _ bool) { noteActive = v })
				tagsMemo := rc.SelectFunc(func(s noteSearch) []string { return s.Tags }, slices.Equal)
				ui.Text(func() string {
					return fmt.Sprintf("Note#%d[%s](%s)", rc.Params.NoteID, tabMemo.Get(), rc.Params.OrgSlug)
				})
				ui.Textf("Tags:%v", tagsMemo)
			}),
		),
		router.Node(otherPage, func(rc *router.Context[router.NoParams, noteSearch]) {
			lastOtherRC = rc
			ui.Watch(rc.Active().Get, func(v, _ bool) { otherActive = v })
			ui.Text("Other")
		}),
	)
	if err != nil {
		t.Fatalf("NewTree failed: %v", err)
	}

	target := noteDetail.To(
		noteParams{orgParams: orgParams{OrgSlug: "a/b"}, NoteID: 7},
		router.WithSearch(noteSearch{Tab: "comments", Page: 2, Tags: []string{"go", "ui"}}),
	)
	nav := router.NewNavigator(tree, router.WithInitialLocation(target.Location()))
	tt := ui.NewTester(func() { nav.View() }, 500, 300)
	defer assertTesterClean(t, tt)

	if layoutBuilds != 1 || noteBuilds != 1 {
		t.Fatalf("expected 1 layout & 1 note build, got %d, %d", layoutBuilds, noteBuilds)
	}
	if lastNoteRC.Params.OrgSlug != "a/b" || lastNoteRC.Params.NoteID != 7 {
		t.Fatalf("unexpected decoded params (escaped slash failed?): %+v", lastNoteRC.Params)
	}
	s := lastNoteRC.Search().Peek()
	if s.Tab != "comments" || s.Page != 2 || !slices.Equal(s.Tags, []string{"go", "ui"}) {
		t.Fatalf("expected multi-value tags preserved, got %+v", s)
	}
	if !noteActive {
		t.Fatal("expected note page active")
	}

	// Same-path search update changing ONLY Page must NOT rebuild page/layout and NOT re-trigger Tab selector downstream if Tab unchanged.
	runsBefore := noteSearchRuns
	lastNoteRC.UpdateSearch(func(s *noteSearch) { s.Page = 3 }, router.Replace())
	tt.Frame()
	if layoutBuilds != 1 || noteBuilds != 1 {
		t.Fatalf("same-path search update must not rebuild layout/note, got %d, %d", layoutBuilds, noteBuilds)
	}
	if noteSearchRuns != runsBefore+1 {
		t.Fatalf("expected note search effect to run once, got %d -> %d", runsBefore, noteSearchRuns)
	}
	if lastNoteRC.Search().Peek().Page != 3 {
		t.Fatalf("expected Page=3, got %d", lastNoteRC.Search().Peek().Page)
	}

	// Navigate to OrgIndex inside same OrgLayout: OrgLayout must NOT rebuild!
	nav.Push(orgIndex.To(noteParams{orgParams: orgParams{OrgSlug: "a/b"}}))
	tt.Frame()
	if layoutBuilds != 1 {
		t.Fatalf("OrgLayout rebuilt on child navigation: %d", layoutBuilds)
	}

	// Navigate to /other: note page goes to Keep-Alive inactive; updating search on /other MUST NOT wake hidden note page!
	nav.Push(otherPage.Target())
	tt.Frame()
	if noteActive || !otherActive {
		t.Fatalf("expected noteActive=false, otherActive=true, got %v, %v", noteActive, otherActive)
	}
	hiddenNoteRuns := noteSearchRuns
	lastOtherRC.UpdateSearch(func(s *noteSearch) { s.Query = "abc" }, router.Replace())
	tt.Frame()
	if noteSearchRuns != hiddenNoteRuns {
		t.Fatalf("hidden Keep-Alive page re-evaluated search on other page update: %d -> %d", hiddenNoteRuns, noteSearchRuns)
	}

	// Navigate back: noteActive flips back to true.
	nav.Back()
	nav.Back()
	tt.Frame()
	if !noteActive {
		t.Fatal("expected noteActive=true after Back")
	}
	if tabMemoRuns != 1 {
		t.Fatalf("unrelated updates woke tab %d times", tabMemoRuns)
	}
}

func TestGuardsBlockerAndAsyncGuardRace(t *testing.T) {
	var signedIn bool
	login := router.Route("login", router.Path[router.NoParams]().Lit("login"))
	editor := router.Route("editor", router.Path[router.NoParams]().Lit("editor"))
	admin := router.Route("admin", router.Path[router.NoParams]().Lit("admin")).
		WithGuard(func(_ context.Context, gc *router.GuardContext) router.GuardResult {
			if !signedIn {
				return router.Redirect(login.Target())
			}
			return router.Allow()
		})
	slowRoute := router.Route("slow", router.Path[router.NoParams]().Lit("slow")).
		WithAsyncGuard(func(ctx context.Context, _ *router.GuardContext) router.GuardResult {
			<-ctx.Done()
			return router.Allow()
		})
	fastRoute := router.Route("fast", router.Path[router.NoParams]().Lit("fast"))

	var editorDirty = ui.NewSignal(false)
	var editorBlocker *router.Blocker
	var otherDirty = ui.NewSignal(true)
	other := router.Route("other", router.Path[router.NoParams]().Lit("other"))

	tree, err := router.NewTree(
		router.Node(login, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("login") }),
		router.Node(editor, func(rc *router.Context[router.NoParams, router.NoSearch]) {
			editorBlocker = router.UseBlocker(rc, func(tx router.Transition) bool {
				return editorDirty.Peek() && tx.FromPath != tx.ToPath
			})
			ui.Text("editor")
		}),
		router.Node(other, func(rc *router.Context[router.NoParams, router.NoSearch]) {
			// Hidden Keep-Alive blocker must not block navigation from editor!
			router.UseBlocker(rc, func(tx router.Transition) bool {
				return otherDirty.Peek()
			})
			ui.Text("other")
		}),
		router.Node(admin, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("admin") }),
		router.Node(slowRoute, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("slow") }),
		router.Node(fastRoute, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("fast") }),
	)
	if err != nil {
		t.Fatal(err)
	}

	nav := router.NewNavigator(tree, router.WithInitialLocation("/other"))
	tt := ui.NewTester(func() { nav.View() }, 400, 300)
	defer assertTesterClean(t, tt)

	// Clear otherDirty momentarily to leave /other, then re-dirty it while hidden in Keep-Alive.
	otherDirty.Set(false)
	nav.Push(editor.Target())
	tt.Frame()
	otherDirty.Set(true) // hidden /other is now dirty, but inactive!

	// Editor is clean: hidden /other's blocker MUST NOT block leaving editor!
	nav.Push(admin.Target())
	tt.Frame()
	if got := ui.Untrack(nav.UIRouter().Path); got != "/login" {
		t.Fatalf("expected /admin guard to redirect to /login, got %q", got)
	}

	// Go back to editor, mark dirty, attempt navigation -> NavBlocking.
	nav.Back()
	tt.Frame()
	editorDirty.Set(true)
	signedIn = true
	nav.Push(admin.Target())
	tt.Frame()
	if nav.Phase() != router.NavBlocking || !editorBlocker.IsBlocked() {
		t.Fatalf("expected NavBlocking, got phase=%v blocked=%v", nav.Phase(), editorBlocker.IsBlocked())
	}

	// Reset cancels navigation.
	editorBlocker.Reset()
	tt.Frame()
	if nav.Phase() != router.NavIdle || editorBlocker.IsBlocked() || ui.Untrack(nav.UIRouter().Path) != "/editor" {
		t.Fatalf("expected Reset to stay on /editor, got %q", ui.Untrack(nav.UIRouter().Path))
	}

	// Try again and Proceed -> enters /admin.
	nav.Push(admin.Target())
	tt.Frame()
	editorBlocker.Proceed()
	tt.Frame()
	if ui.Untrack(nav.UIRouter().Path) != "/admin" {
		t.Fatalf("expected Proceed to reach /admin, got %q", ui.Untrack(nav.UIRouter().Path))
	}

	// Start slowRoute async guard, supersede with fastRoute -> slowRoute cancelled & ignored!
	nav.Push(slowRoute.Target())
	if nav.Phase() != router.NavCheckingGuards {
		t.Fatalf("expected NavCheckingGuards while async guard pending, got %v", nav.Phase())
	}
	nav.Push(fastRoute.Target())
	tt.Frame()
	if ui.Untrack(nav.UIRouter().Path) != "/fast" || nav.Phase() != router.NavIdle {
		t.Fatalf("expected fastRoute to supersede slowRoute, got %q phase=%v", ui.Untrack(nav.UIRouter().Path), nav.Phase())
	}
}

func TestTypedLinkSelectorAndHoverIntentPreload(t *testing.T) {
	home := router.Route("home", router.Path[router.NoParams]())
	var preloads atomic.Int32
	about := router.Route("about", router.Path[router.NoParams]().Lit("about")).
		WithPreload(func(ctx context.Context, _ router.NoParams, _ router.NoSearch) {
			preloads.Add(1)
		})

	tree, err := router.NewTree(
		router.Node(home, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("HomePage") }),
		router.Node(about, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("AboutPage") }),
	)
	if err != nil {
		t.Fatal(err)
	}

	nav := router.NewNavigator(tree)
	showLinks := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Gap(8), style.Padding(12)).Children(func() {
			ui.Show(showLinks.Get, func() {
				router.Link(nav, "GoHome", home.Target(),
					router.ActiveStyle(style.FontWeight(style.Bold)),
				)
				router.Link(nav, "GoAbout", about.Target(),
					router.ActiveStyle(style.FontWeight(style.Bold)),
					router.PreloadIntent(50*time.Millisecond),
				)
			})
			nav.View()
		})
	}, 400, 300)
	defer assertTesterClean(t, tt)

	box, ok := tt.Find("GoAbout")
	if !ok {
		t.Fatal("GoAbout link not found")
	}

	// Hover < 50ms then leave: must cancel timer and NOT preload.
	// Note: MoveTo and Advance each end with a 16ms Frame().
	tt.MoveTo(box.Center())
	tt.Advance(10 * time.Millisecond)
	tt.MoveTo(ui.Point{X: 390, Y: 290})
	tt.Advance(50 * time.Millisecond)
	if preloads.Load() != 0 {
		t.Fatalf("expected 0 preloads when hovering away before 50ms, got %d", preloads.Load())
	}

	if !tt.Checked("GoHome") || tt.Checked("GoAbout") {
		t.Fatal("initial link state")
	}
	tt.MoveTo(box.Center())
	if err := tt.Focus("GoAbout"); err != nil {
		t.Fatal(err)
	}
	if preloads.Load() != 1 || tt.Timers() != 0 {
		t.Fatal("focus did not consume pending hover")
	}
	tt.Advance(60 * time.Millisecond)
	if preloads.Load() != 1 {
		t.Fatalf("expected 1 preload after 50ms hover, got %d", preloads.Load())
	}

	// Click link: navigates via Navigator.
	if err := tt.Click("GoAbout"); err != nil {
		t.Fatal(err)
	}
	if got := ui.Untrack(nav.UIRouter().Path); got != "/about" {
		t.Fatalf("expected /about after clicking Link, got %q", got)
	}

	if tt.Checked("GoHome") || !tt.Checked("GoAbout") || preloads.Load() != 1 {
		t.Fatalf("link click preloads=%d", preloads.Load())
	}
	// Settle ui.Router's transition animation timer (250ms PageAuto slide), then verify Link hover timer cleans up on unmount.
	tt.Advance(300 * time.Millisecond)
	if timers := tt.Timers(); timers != 0 {
		t.Fatalf("expected 0 timers after route transition settled, got %d", timers)
	}
	tt.MoveTo(ui.Point{X: 390, Y: 290})
	tt.MoveTo(box.Center())
	if timers := tt.Timers(); timers != 1 {
		t.Fatalf("expected 1 hover preload timer while hovered, got %d", timers)
	}
	showLinks.Set(false)
	tt.Frame()
	if timers := tt.Timers(); timers != 0 {
		t.Fatalf("expected 0 leaked timers after Link unmount, got %d", timers)
	}
}

func TestGuardGroupDenyRedirectCapAndActivePrefix(t *testing.T) {
	settingsLayout := router.Layout("settings", router.Path[router.NoParams]().Lit("settings"))
	general := settingsLayout.Child("settings-general", router.Path[router.NoParams]().Lit("general"))
	denied := router.Route("denied", router.Path[router.NoParams]().Lit("denied")).
		WithGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
			return router.Deny(errors.New("forbidden"))
		})
	var loopA, loopB *router.RouteDef[router.NoParams, router.NoSearch]
	loopA = router.Route("loop-a", router.Path[router.NoParams]().Lit("loop-a")).
		WithGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
			return router.Redirect(loopB.Target())
		})
	loopB = router.Route("loop-b", router.Path[router.NoParams]().Lit("loop-b")).
		WithGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
			return router.Redirect(loopA.Target())
		})

	groupAllowed := false
	secret := router.Route("secret", router.Path[router.NoParams]().Lit("secret"))
	groupGuard := func(_ context.Context, _ *router.GuardContext) router.GuardResult {
		if !groupAllowed {
			return router.Deny(errors.New("must auth"))
		}
		return router.Allow()
	}

	tree, err := router.NewTree(
		router.LayoutNode(settingsLayout, func(_ *router.Context[router.NoParams, router.NoSearch], o func() ui.Element) { o() },
			router.Node(general, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("general") }),
		),
		router.Node(denied, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("denied") }),
		router.Node(loopA, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("a") }),
		router.Node(loopB, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("b") }),
		router.GuardGroup(groupGuard,
			router.Node(secret, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("secret") }),
		),
	)
	if err != nil {
		t.Fatal(err)
	}

	nav := router.NewNavigator(tree, router.WithInitialLocation("/settings/general"))
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			router.Link(nav, "Settings", settingsLayout.Child("idx", router.Path[router.NoParams]()).Target(),
				router.ActivePrefix(),
				router.PreloadOnPress(),
			)
			nav.View()
		})
	}, 400, 300)
	defer assertTesterClean(t, tt)

	section := settingsLayout.Child("index", router.Path[router.NoParams]()).Target()
	if !nav.IsActivePrefix(section) || !tt.Checked("Settings") {
		t.Fatal("missing section prefix")
	}
	nav.NavigateLocation("/settings-other")
	tt.Frame()
	if nav.IsActivePrefix(section) || tt.Checked("Settings") {
		t.Fatal("prefix crossed segment boundary")
	}
	nav.Push(denied.Target())
	if nav.LastError() == nil || nav.LastError().Error() != "forbidden" {
		t.Fatalf("expected forbidden error, got %v", nav.LastError())
	}

	nav.Push(secret.Target())
	if nav.LastError() == nil || nav.LastError().Error() != "must auth" {
		t.Fatalf("expected guard group error, got %v", nav.LastError())
	}
	groupAllowed = true
	nav.Push(secret.Target())
	tt.Frame()
	if ui.Untrack(nav.UIRouter().Path) != "/secret" {
		t.Fatalf("expected /secret, got %q", ui.Untrack(nav.UIRouter().Path))
	}

	nav.Push(loopA.Target())
	if !errors.Is(nav.LastError(), router.ErrTooManyRedirects) {
		t.Fatalf("expected ErrTooManyRedirects, got %v", nav.LastError())
	}
}

func TestRound1RouterRegressions(t *testing.T) {
	t.Run("OldGuardInvalidatedByBlockerAndClose", func(t *testing.T) {
		home := router.Route("home", router.Path[router.NoParams]())
		guardStarted := make(chan struct{})
		guardDone := make(chan struct{})
		slow := router.Route("slow", router.Path[router.NoParams]().Lit("slow")).
			WithAsyncGuard(func(ctx context.Context, _ *router.GuardContext) router.GuardResult {
				close(guardStarted)
				defer close(guardDone)
				<-ctx.Done()
				return router.Allow()
			})
		blockedDest := router.Route("blocked-dest", router.Path[router.NoParams]().Lit("dest"))

		var blocker *router.Blocker
		tree, err := router.NewTree(
			router.Node(home, func(rc *router.Context[router.NoParams, router.NoSearch]) {
				blocker = router.UseBlocker(rc, func(tx router.Transition) bool {
					return tx.ToPath == "/dest"
				})
				ui.Text("Home")
			}),
			router.Node(slow, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Slow") }),
			router.Node(blockedDest, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Dest") }),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}

		nav := router.NewNavigator(tree)
		tt := ui.NewTester(func() { nav.View() }, 400, 300)
		defer assertTesterClean(t, tt)

		nav.Push(slow.Target())
		if nav.Phase() != router.NavCheckingGuards {
			t.Fatalf("expected NavCheckingGuards, got %v", nav.Phase())
		}
		<-guardStarted
		// New navigation pauses at blocker and must supersede & cancel the in-flight slow guard.
		nav.Push(blockedDest.Target())
		if nav.Phase() != router.NavBlocking || !blocker.IsBlocked() {
			t.Fatalf("expected NavBlocking after superseding navigation, got phase=%v blocked=%v", nav.Phase(), blocker.IsBlocked())
		}
		<-guardDone
		tt.Frame()
		if loc := ui.Untrack(nav.UIRouter().Location); loc != "/" {
			t.Fatalf("stale slow guard committed after being superseded by blocker: loc=%q", loc)
		}
		if nav.Phase() != router.NavBlocking {
			t.Fatalf("expected NavBlocking preserved, got %v", nav.Phase())
		}

		// Close clears pending blocker state and resets to NavIdle.
		nav.Close()
		if nav.Phase() != router.NavIdle || blocker.IsBlocked() {
			t.Fatalf("expected Close to reset phase & blocker, got phase=%v blocked=%v", nav.Phase(), blocker.IsBlocked())
		}
	})

	t.Run("ReentrantGuardSupersedesOuterNavigation", func(t *testing.T) {
		var nav *router.Navigator
		home := router.Route("home", router.Path[router.NoParams]())
		inner := router.Route("inner", router.Path[router.NoParams]().Lit("inner"))
		outer := router.Route("outer", router.Path[router.NoParams]().Lit("outer")).
			WithGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
				nav.Push(inner.Target())
				return router.Deny(errors.New("stale outer deny"))
			})

		tree, err := router.NewTree(
			router.Node(home, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Home") }),
			router.Node(outer, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Outer") }),
			router.Node(inner, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Inner") }),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}
		nav = router.NewNavigator(tree)
		tt := ui.NewTester(func() { nav.View() }, 400, 300)
		defer assertTesterClean(t, tt)

		nav.Push(outer.Target())
		tt.Frame()
		if loc := ui.Untrack(nav.UIRouter().Location); loc != "/inner" {
			t.Fatalf("expected reentrant navigation /inner to win, got %q", loc)
		}
		if nav.LastError() != nil || nav.Phase() != router.NavIdle {
			t.Fatalf("expected clean state after reentrant win, got err=%v phase=%v", nav.LastError(), nav.Phase())
		}
	})

	t.Run("HistoryNormalizationDedupAnd100Cap", func(t *testing.T) {
		home := router.Route("home", router.Path[router.NoParams]())
		item := router.Route("item", router.Path[noteParams]().Lit("items").Int64("id",
			func(p *noteParams) *int64 { return &p.NoteID },
		))

		var blockerSeen []string
		tree, err := router.NewTree(
			router.Node(home, func(rc *router.Context[router.NoParams, router.NoSearch]) {
				router.UseBlocker(rc, func(tx router.Transition) bool {
					blockerSeen = append(blockerSeen, tx.ToLocation)
					return false
				})
				ui.Text("Home")
			}),
			router.Node(item, func(_ *router.Context[noteParams, router.NoSearch]) { ui.Text("Item") }),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}
		nav := router.NewNavigator(tree)
		tt := ui.NewTester(func() { nav.View() }, 400, 300)
		defer assertTesterClean(t, tt)

		// Normalized no-op ("/" or "/#frag") must not invoke blockers or push history.
		nav.NavigateLocation("/#top")
		if len(blockerSeen) != 0 {
			t.Fatalf("expected no blocker invocation for normalized same-location /#top, got %v", blockerSeen)
		}
		// Fragment stripped and trailing slash cleaned before blocker sees target.
		nav.NavigateLocation("/items/1/#sec")
		tt.Frame()
		if len(blockerSeen) != 1 || blockerSeen[0] != "/items/1" {
			t.Fatalf("expected normalized blocker target /items/1, got %v", blockerSeen)
		}

		// Exceed 100 entries and verify history matches ui.Router's 100-entry window on Back.
		for i := int64(2); i <= 105; i++ {
			nav.Push(item.To(noteParams{NoteID: i}))
		}
		tt.Frame()
		for range 99 {
			nav.Back()
		}
		tt.Frame()
		uiLoc := ui.Untrack(nav.UIRouter().Location)
		if uiLoc != "/items/6" {
			t.Fatalf("expected earliest retained history entry /items/6 after 99 backs on 105 pushes (cap 100), got %q", uiLoc)
		}
	})

	t.Run("BackTriggeringRedirectCommitsTarget", func(t *testing.T) {
		allowA := false
		pageC := router.Route("c", router.Path[router.NoParams]().Lit("c"))
		pageB := router.Route("b", router.Path[router.NoParams]().Lit("b"))
		pageA := router.Route("a", router.Path[router.NoParams]().Lit("a")).
			WithGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
				if !allowA {
					return router.Redirect(pageC.Target())
				}
				return router.Allow()
			})

		tree, err := router.NewTree(
			router.Node(pageA, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("A") }),
			router.Node(pageB, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("B") }),
			router.Node(pageC, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("C") }),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}
		allowA = true
		nav := router.NewNavigator(tree, router.WithInitialLocation("/a"))
		tt := ui.NewTester(func() { nav.View() }, 400, 300)
		defer assertTesterClean(t, tt)

		nav.Push(pageB.Target())
		tt.Frame()
		allowA = false
		nav.Back()
		tt.Frame()
		if loc := ui.Untrack(nav.UIRouter().Location); loc != "/c" {
			t.Fatalf("expected Back redirect to commit /c, got %q", loc)
		}
		if nav.Phase() != router.NavIdle {
			t.Fatalf("expected NavIdle after Back redirect, got %v", nav.Phase())
		}

		// Guard redirecting back to the current location must also settle back to NavIdle.
		selfRedirect := router.Route("self-red", router.Path[router.NoParams]().Lit("self")).
			WithGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
				return router.Redirect(pageC.Target())
			})
		tree2, err := router.NewTree(
			router.Node(pageC, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("C") }),
			router.Node(selfRedirect, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Self") }),
		)
		if err != nil {
			t.Fatalf("NewTree2 failed: %v", err)
		}
		nav2 := router.NewNavigator(tree2, router.WithInitialLocation("/c"))
		tt2 := ui.NewTester(func() { nav2.View() }, 400, 300)
		defer assertTesterClean(t, tt2)
		nav2.Push(selfRedirect.Target())
		if nav2.Phase() != router.NavIdle || ui.Untrack(nav2.UIRouter().Location) != "/c" {
			t.Fatalf("expected redirect back to /c to stay NavIdle, got phase=%v loc=%q", nav2.Phase(), ui.Untrack(nav2.UIRouter().Location))
		}
	})

	t.Run("OrderedParentAsyncBeforeChildSyncAndFullChainPreload", func(t *testing.T) {
		var mu sync.Mutex
		var order []string
		var preloaded []string
		record := func(s string) {
			mu.Lock()
			order = append(order, s)
			mu.Unlock()
		}

		parent := router.Layout("parent", router.Path[router.NoParams]().Lit("p")).
			WithGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
				record("parent-sync")
				return router.Allow()
			}).
			WithAsyncGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
				record("parent-async")
				return router.Allow()
			}).
			WithPreload(func(_ context.Context, _ router.NoParams, _ router.NoSearch) {
				preloaded = append(preloaded, "parent-preload")
			})

		child := parent.Child("child", router.Path[router.NoParams]().Lit("c")).
			WithGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
				record("child-sync")
				return router.Allow()
			}).
			WithAsyncGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
				record("child-async")
				return router.Allow()
			}).
			WithPreload(func(_ context.Context, _ router.NoParams, _ router.NoSearch) {
				preloaded = append(preloaded, "child-preload")
			})

		home := router.Route("home", router.Path[router.NoParams]())
		tree, err := router.NewTree(
			router.Node(home, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Home") }),
			router.LayoutNode(parent, func(_ *router.Context[router.NoParams, router.NoSearch], o func() ui.Element) { o() },
				router.Node(child, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Child") }),
			),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}

		nav := router.NewNavigator(tree)
		tt := ui.NewTester(func() { nav.View() }, 400, 300)
		defer assertTesterClean(t, tt)

		nav.Push(child.Target())
		settleGuards(t, tt, nav)
		mu.Lock()
		gotOrder := slices.Clone(order)
		mu.Unlock()
		wantOrder := []string{"parent-sync", "parent-async", "child-sync", "child-async"}
		if !slices.Equal(gotOrder, wantOrder) {
			t.Fatalf("expected strict parent->child sync+async guard order %v, got %v", wantOrder, gotOrder)
		}
		wantPreload := []string{"parent-preload", "child-preload"}
		if !slices.Equal(preloaded, wantPreload) {
			t.Fatalf("expected full-chain preload %v, got %v", wantPreload, preloaded)
		}

		preloaded = nil
		nav.Preload(child.Target())
		if !slices.Equal(preloaded, wantPreload) {
			t.Fatalf("expected Navigator.Preload full-chain preload %v, got %v", wantPreload, preloaded)
		}
	})

	t.Run("HiddenPageSearchIsolationAndImmutableUpdateSearch", func(t *testing.T) {
		page1 := router.RouteWithSearch("p1", router.Path[router.NoParams]().Lit("p1"), noteSearchCodec).
			WithGuard(func(_ context.Context, gc *router.GuardContext) router.GuardResult {
				if gc.FromPath == "/p1" {
					return router.Deny(errors.New("reject search update"))
				}
				return router.Allow()
			})
		page2 := router.RouteWithSearch("p2", router.Path[router.NoParams]().Lit("p2"), noteSearchCodec)

		var p1RC, p2RC *router.Context[router.NoParams, noteSearch]
		tree, err := router.NewTree(
			router.Node(page1, func(rc *router.Context[router.NoParams, noteSearch]) {
				p1RC = rc
				ui.Text("P1")
			}),
			router.Node(page2, func(rc *router.Context[router.NoParams, noteSearch]) {
				p2RC = rc
				_ = rc.Search()
				ui.Text("P2")
			}),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}

		nav := router.NewNavigator(tree, router.WithInitialLocation(
			page1.To(router.NoParams{}, router.WithSearch(noteSearch{Tab: "comments", Tags: []string{"keep"}})).Location(),
		))
		tt := ui.NewTester(func() { nav.View() }, 400, 300)
		defer assertTesterClean(t, tt)

		// Force initial Memo read of p1, then navigate to p2 with different tags.
		_ = p1RC.Search().Peek()
		nav.Push(page2.To(router.NoParams{}, router.WithSearch(noteSearch{Tab: "history", Tags: []string{"other"}})))
		tt.Frame()

		// Even lazily reading p1RC.Search() while p1 is hidden in Keep-Alive must see p1's own snapshot, not p2's!
		if got := p1RC.Search().Peek(); !slices.Equal(got.Tags, []string{"keep"}) || got.Tab != "comments" {
			t.Fatalf("hidden page read leaked p2 search: got %+v", got)
		}

		// Navigate back to p1 via fresh page or use p2 with rejected UpdateSearch mutating slice in place.
		_ = p2RC.Search().Peek()
		nav.Back()
		tt.Frame()

		p1RC.UpdateSearch(func(s *noteSearch) {
			s.Tags[0] = "MUTATED"
		})
		if got := p1RC.Search().Peek(); !slices.Equal(got.Tags, []string{"keep"}) {
			t.Fatalf("rejected UpdateSearch mutated cached Search slice: got %v", got.Tags)
		}
	})

	t.Run("PathBranchIsolationAndEscapedStaticLayoutAncestors", func(t *testing.T) {
		base := router.Path[router.NoParams]().Lit("base")
		branchA := router.Route("ba", base.Lit("a"))
		branchB := router.Route("bb", base.Lit("b"))
		if branchA.Target().Path() != "/base/a" || branchB.Target().Path() != "/base/b" {
			t.Fatalf("shared PathBuilder aliased branches: a=%q b=%q", branchA.Target().Path(), branchB.Target().Path())
		}

		weirdLayout := router.Layout("weird", router.Path[router.NoParams]().Lit("a?b#c"))
		weirdChild := weirdLayout.Child("weird-child", router.Path[router.NoParams]().Lit("leaf"))
		target := weirdChild.Target()
		if target.Path() != "/a%3Fb%23c/leaf" {
			t.Fatalf("expected escaped static layout ancestor path /a%%3Fb%%23c/leaf, got %q", target.Path())
		}

		tree, err := router.NewTree(
			router.LayoutNode(weirdLayout, func(_ *router.Context[router.NoParams, router.NoSearch], o func() ui.Element) { o() },
				router.Node(weirdChild, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Weird") }),
			),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}
		nav := router.NewNavigator(tree, router.WithInitialLocation(target.Location()))
		tt := ui.NewTester(func() { nav.View() }, 300, 200)
		defer assertTesterClean(t, tt)
		if _, ok := tt.Find("Weird"); !ok {
			t.Fatal("escaped layout failed to mount")
		}
		if id, ok := tree.Match(target.Location()); !ok || id != "weird-child" {
			t.Fatalf("expected tree.Match to match weird-child for %q, got id=%q ok=%v", target.Location(), id, ok)
		}
	})
}

func TestRound2RouterRegressions(t *testing.T) {
	t.Run("BlockerOnRedirectAndProceedExemption", func(t *testing.T) {
		pageB := router.Route("b", router.Path[router.NoParams]().Lit("b"))
		pageC := router.Route("c", router.Path[router.NoParams]().Lit("c"))
		pageA := router.Route("a", router.Path[router.NoParams]().Lit("a")).
			WithGuard(func(_ context.Context, gc *router.GuardContext) router.GuardResult {
				if gc.ToLocation == "/a?tab=2" {
					return router.Redirect(pageB.Target())
				}
				return router.Allow()
			})

		var b1, b2 *router.Blocker
		tree, err := router.NewTree(
			router.Node(pageA, func(rc *router.Context[router.NoParams, router.NoSearch]) {
				b1 = router.UseBlocker(rc, func(tx router.Transition) bool { return tx.FromPath != tx.ToPath })
				b2 = router.UseBlocker(rc, func(tx router.Transition) bool { return tx.ToPath == "/c" })
				ui.Text("A")
			}),
			router.Node(pageB, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("B") }),
			router.Node(pageC, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("C") }),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}
		nav := router.NewNavigator(tree, router.WithInitialLocation("/a"))
		tt := ui.NewTester(func() { nav.View() }, 300, 200)
		defer assertTesterClean(t, tt)

		// Navigation to /a?tab=2 passes b1, then guard redirects to /b which MUST re-check blocker b1.
		nav.NavigateLocation("/a?tab=2")
		tt.Frame()
		if ui.Untrack(nav.UIRouter().Location) != "/a" || nav.Phase() != router.NavBlocking || !b1.IsBlocked() {
			t.Fatalf("expected blocker on redirect /b, got loc=%q phase=%v b1=%v", ui.Untrack(nav.UIRouter().Location), nav.Phase(), b1.IsBlocked())
		}
		b1.Proceed()
		tt.Frame()
		if ui.Untrack(nav.UIRouter().Location) != "/b" || nav.Phase() != router.NavIdle {
			t.Fatalf("expected Proceed to reach /b, got loc=%q phase=%v", ui.Untrack(nav.UIRouter().Location), nav.Phase())
		}

		// Navigate back to /a, confirm b1 on /c -> b2 must still evaluate /c independently.
		nav.Back()
		tt.Frame()
		nav.Push(pageC.Target())
		if !b1.IsBlocked() {
			t.Fatal("expected b1 blocked on /c")
		}
		b1.Proceed()
		if !b2.IsBlocked() || nav.Phase() != router.NavBlocking {
			t.Fatalf("expected b2 still evaluated for /c after b1.Proceed(), phase=%v b2=%v", nav.Phase(), b2.IsBlocked())
		}
	})

	t.Run("PreloadNavigationSupersedesCommit", func(t *testing.T) {
		var nav *router.Navigator
		inner := router.Route("inner", router.Path[router.NoParams]().Lit("inner"))
		outer := router.Route("outer", router.Path[router.NoParams]().Lit("outer")).
			WithPreload(func(_ context.Context, _ router.NoParams, _ router.NoSearch) {
				nav.Push(inner.Target())
			})
		tree, err := router.NewTree(
			router.Node(inner, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Inner") }),
			router.Node(outer, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Outer") }),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}
		nav = router.NewNavigator(tree)
		nav.Push(outer.Target())
		if ui.Untrack(nav.UIRouter().Location) != "/inner" {
			t.Fatalf("outer commit overwrote navigation started inside WithPreload: got %q", ui.Untrack(nav.UIRouter().Location))
		}
	})

	t.Run("NativeBackSupersedesAsyncGuard", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		slow := router.Route("slow", router.Path[router.NoParams]().Lit("slow")).
			WithAsyncGuard(func(ctx context.Context, _ *router.GuardContext) router.GuardResult {
				close(started)
				select {
				case <-release:
					return router.Allow()
				case <-ctx.Done():
					return router.Deny(ctx.Err())
				}
			})
		pageA := router.Route("a", router.Path[router.NoParams]().Lit("a"))
		pageB := router.Route("b", router.Path[router.NoParams]().Lit("b"))
		tree, err := router.NewTree(
			router.Node(pageA, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("A") }),
			router.Node(pageB, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("B") }),
			router.Node(slow, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Slow") }),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}
		nav := router.NewNavigator(tree, router.WithInitialLocation("/a"))
		tt := ui.NewTester(func() { nav.View() }, 300, 200)
		defer assertTesterClean(t, tt)

		nav.Push(pageB.Target())
		tt.Frame()
		nav.Push(slow.Target())
		<-started

		// Native back on underlying ui.Router while async guard is in flight must invalidate slow guard.
		nav.UIRouter().Back()
		tt.Frame()
		close(release)
		tt.Advance(20 * time.Millisecond)
		if loc := ui.Untrack(nav.UIRouter().Location); loc != "/a" {
			t.Fatalf("stale async guard overwrote native back: got %q", loc)
		}
		if nav.Phase() != router.NavIdle {
			t.Fatalf("expected NavIdle after native back supersedes guard, got %v", nav.Phase())
		}
	})

	t.Run("EscapedSegmentPrefixCollision", func(t *testing.T) {
		type xyParams struct{ X, Y string }
		p := router.Path[xyParams]().Lit("u").
			Str("x", func(p *xyParams) *string { return &p.X }).
			Str("y", func(p *xyParams) *string { return &p.Y })
		codec := router.ComparableSearchCodec(
			func(q router.QueryReader) string { return q.String("v", "") },
			func(v string, w *router.QueryWriter) { w.String("v", v) },
		)
		uRoute := router.RouteWithSearch("u", p, codec)

		var firstRC *router.Context[xyParams, string]
		tree, err := router.NewTree(router.Node(uRoute, func(rc *router.Context[xyParams, string]) {
			if firstRC == nil {
				firstRC = rc
			}
			ui.Text("U")
		}))
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}

		nav := router.NewNavigator(tree, router.WithInitialLocation("/u/a%2Fb/c?v=first"))
		tt := ui.NewTester(func() { nav.View() }, 300, 200)
		defer assertTesterClean(t, tt)

		nav.NavigateLocation("/u/a/b%2Fc?v=second")
		tt.Frame()
		if firstRC.Active().Peek() || firstRC.Search().Peek() != "first" {
			t.Fatalf("escaped segment collision: hidden active=%v search=%q", firstRC.Active().Peek(), firstRC.Search().Peek())
		}
	})
}

func TestRound3RouterRegressions(t *testing.T) {
	t.Run("TwoBlockersCanBothProceedWithoutLoop", func(t *testing.T) {
		var first, second *router.Blocker
		home := router.Route("home", router.Path[router.NoParams]())
		dest := router.Route("dest", router.Path[router.NoParams]().Lit("dest"))
		tree, err := router.NewTree(
			router.Node(home, func(rc *router.Context[router.NoParams, router.NoSearch]) {
				first = router.UseBlocker(rc, func(router.Transition) bool { return true })
				second = router.UseBlocker(rc, func(router.Transition) bool { return true })
				ui.Text("two")
			}),
			router.Node(dest, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("dest") }),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}
		nav := router.NewNavigator(tree)
		tt := ui.NewTester(func() { nav.View() }, 300, 200)
		defer assertTesterClean(t, tt)

		nav.Push(dest.Target())
		tt.Frame()
		if !first.IsBlocked() {
			t.Fatal("expected first blocker to pause navigation")
		}
		first.Proceed()
		tt.Frame()
		if !second.IsBlocked() || first.IsBlocked() {
			t.Fatalf("expected second blocker next without looping back to first: first=%v second=%v", first.IsBlocked(), second.IsBlocked())
		}
		second.Proceed()
		tt.Frame()
		if ui.Untrack(nav.UIRouter().Location) != "/dest" || nav.Phase() != router.NavIdle {
			t.Fatalf("expected commit to /dest after both Proceeds, got loc=%q phase=%v", ui.Untrack(nav.UIRouter().Location), nav.Phase())
		}
	})

	t.Run("RedirectCapEnforcedAcrossProceed", func(t *testing.T) {
		var blocker *router.Blocker
		var routeA, routeB *router.RouteDef[router.NoParams, router.NoSearch]
		home := router.Route("home", router.Path[router.NoParams]())
		routeA = router.Route("a", router.Path[router.NoParams]().Lit("a")).
			WithGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
				return router.Redirect(routeB.Target())
			})
		routeB = router.Route("b", router.Path[router.NoParams]().Lit("b")).
			WithGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
				return router.Redirect(routeA.Target())
			})
		tree, err := router.NewTree(
			router.Node(home, func(rc *router.Context[router.NoParams, router.NoSearch]) {
				blocker = router.UseBlocker(rc, func(router.Transition) bool { return true })
				ui.Text("dirty")
			}),
			router.Node(routeA, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("A") }),
			router.Node(routeB, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("B") }),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}
		nav := router.NewNavigator(tree)
		tt := ui.NewTester(func() { nav.View() }, 300, 200)
		defer assertTesterClean(t, tt)

		nav.Push(routeA.Target())
		for range 12 {
			if !blocker.IsBlocked() {
				break
			}
			blocker.Proceed()
			tt.Frame()
		}
		if !errors.Is(nav.LastError(), router.ErrTooManyRedirects) || nav.Phase() != router.NavIdle {
			t.Fatalf("expected ErrTooManyRedirects & NavIdle across Proceed redirects, got err=%v phase=%v", nav.LastError(), nav.Phase())
		}
	})
}

func TestSingleParamPaths(t *testing.T) {
	t.Run("ValidationRejectsZeroOrMultipleParamsAndInvalidSyntax", func(t *testing.T) {
		invalidInts := []string{
			"",
			"/",
			"notes/:id",
			"/notes",
			"/notes/new",
			"/orgs/:org/notes/:id",
			"/orgs/{org}/notes/{id}",
			"/notes/:id/",
			"/notes//id/:id",
			"/notes/./:id",
			"/notes/../:id",
			"/notes/:id?tab=1",
			"/notes/:id#top",
			"/notes/:",
			"/notes/{}",
			"/notes/{id",
			"/notes/id}",
			"/notes/:id...",
			"/notes/:a:b",
			"/notes/:a*b",
			"/files/*path",
			"/files/{path...}",
		}
		for _, pat := range invalidInts {
			pb := router.IntPath(pat)
			if pb.Err() == nil {
				t.Errorf("IntPath(%q) expected error, got nil", pat)
			}
			r := router.Route("bad", pb)
			if r.To(1).Err() == nil {
				t.Errorf("IntPath(%q).To(1) expected error, got nil", pat)
			}
			if _, err := router.NewTree(router.Node(r, func(*router.Context[int, router.NoSearch]) {})); err == nil {
				t.Errorf("NewTree(IntPath(%q)) expected error, got nil", pat)
			}
		}
		if pb := router.Int64Path("/files/*path"); pb.Err() == nil {
			t.Fatal("Int64Path accepted rest parameter")
		}
		if pb := router.ParamPath[uint]("/files/{path...}", func(s string) (uint, error) {
			v, err := strconv.ParseUint(s, 10, 64)
			return uint(v), err
		}, func(v uint) string { return strconv.FormatUint(uint64(v), 10) }); pb.Err() == nil {
			t.Fatal("ParamPath accepted rest parameter")
		}
		if pb := router.ParamPath[int]("/notes/:id", nil, strconv.Itoa); pb.Err() == nil {
			t.Fatal("ParamPath accepted nil decode")
		}
		if pb := router.ParamPath[int]("/notes/:id", strconv.Atoi, nil); pb.Err() == nil {
			t.Fatal("ParamPath accepted nil encode")
		}
		for _, pat := range []string{
			"/files/*path/raw",
			"/files/{path...}/raw",
			"/orgs/:org/*path",
			"/files/*",
			"/files/{...}",
			"/files/*a:b",
		} {
			if pb := router.StringPath(pat); pb.Err() == nil {
				t.Errorf("StringPath(%q) expected error, got nil", pat)
			}
		}
	})

	t.Run("IntInt64StringParamAndRestRoutingWithHooksAndGuards", func(t *testing.T) {
		home := router.Route("home", router.Path[router.NoParams]())
		note := router.Route("note", router.IntPath("/notes/:id")).
			WithSearch(noteSearchCodec).
			WithTitle(func(id int, s noteSearch) string { return fmt.Sprintf("Note#%d:%s", id, s.Tab) }).
			WithTransition(ui.PageSlide).
			WithKeepAlive(true)
		item := router.Route("item", router.Int64Path("/items/{id}/edit"))
		user := router.Route("user", router.StringPath("/orgs/acme/users/:slug"))
		files := router.Route("files", router.StringPath("/files/*path"))
		badge := router.Route("badge", router.ParamPath("/badges/:code",
			func(raw string) (uint, error) {
				v, err := strconv.ParseUint(raw, 10, strconv.IntSize)
				if err != nil {
					return 0, fmt.Errorf("%w: code=%q: %w", router.ErrInvalidParam, raw, err)
				}
				return uint(v), nil
			},
			func(v uint) string { return strconv.FormatUint(uint64(v), 10) },
		))

		var preloaded int
		var guardHits atomic.Int32
		note = note.WithPreload(func(_ context.Context, id int, s noteSearch) {
			preloaded = id
			if s.Page < 1 {
				t.Errorf("unexpected decoded search page %d", s.Page)
			}
		}).WithGuard(func(_ context.Context, gc *router.GuardContext) router.GuardResult {
			guardHits.Add(1)
			if gc.ToPath == "/notes/999" {
				return router.Deny(errors.New("forbidden note"))
			}
			return router.Allow()
		})

		staticLayout := router.Layout("admin", router.Path[router.NoParams]().Lit("admin"))
		adminNote := staticLayout.Child("admin-note", router.IntPath("/notes/:id"))

		var gotNoteID int
		var gotNoteTab string
		var gotItemID int64
		var gotSlug string
		var gotFile string
		var gotBadge uint
		var gotAdminNote int
		var gotParamErr error

		tree, err := router.NewTree(
			router.WithParamError(func(err error) { gotParamErr = err; ui.Text("bad param") }),
			router.Node(home, func(_ *plainContext) { ui.Text("home") }),
			router.Node(note, func(rc *router.Context[int, noteSearch]) {
				gotNoteID = rc.Params
				ui.Effect(func() { gotNoteTab = rc.Search().Get().Tab })
				ui.Textf("note:%d:%s", gotNoteID, rc.Search().Peek().Tab)
			}),
			router.Node(item, func(rc *router.Context[int64, router.NoSearch]) {
				gotItemID = rc.Params
				ui.Textf("item:%d", gotItemID)
			}),
			router.Node(user, func(rc *router.Context[string, router.NoSearch]) {
				gotSlug = rc.Params
				ui.Text("user:" + gotSlug)
			}),
			router.Node(files, func(rc *router.Context[string, router.NoSearch]) {
				gotFile = rc.Params
				ui.Text("files:" + gotFile)
			}),
			router.Node(badge, func(rc *router.Context[uint, router.NoSearch]) {
				gotBadge = rc.Params
				ui.Textf("badge:%d", gotBadge)
			}),
			router.LayoutNode(staticLayout,
				func(_ *plainContext, outlet func() ui.Element) { outlet() },
				router.Node(adminNote, func(rc *router.Context[int, router.NoSearch]) {
					gotAdminNote = rc.Params
					ui.Textf("admin-note:%d", gotAdminNote)
				}),
			),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}

		// Target validation: missing params & collapsing segments must fail; zero int is valid.
		if !errors.Is(note.Target().Err(), router.ErrInvalidParam) {
			t.Fatalf("expected ErrInvalidParam on note.Target(), got %v", note.Target().Err())
		}
		if note.To(0).Path() != "/notes/0" {
			t.Fatalf("expected /notes/0, got %q", note.To(0).Path())
		}
		for _, badSlug := range []string{"", ".", ".."} {
			if !errors.Is(user.To(badSlug).Err(), router.ErrInvalidParam) {
				t.Fatalf("expected ErrInvalidParam for slug %q", badSlug)
			}
		}
		if got := user.To("a/b c+d").Path(); got != "/orgs/acme/users/a%2Fb%20c+d" {
			t.Fatalf("unexpected escaped path: %q", got)
		}
		if got := adminNote.To(12).Path(); got != "/admin/notes/12" {
			t.Fatalf("unexpected static-parent path: %q", got)
		}

		nav := router.NewNavigator(tree, router.WithTransition(ui.PageNone))
		tt := ui.NewTester(func() {
			ui.Column().Children(func() {
				router.Link(nav, "GoNote42", note.To(42, router.WithSearch(noteSearch{Tab: "comments", Page: 2})),
					router.ActiveStyle(style.FontWeight(style.Bold)),
				)
				nav.View()
			})
		}, 400, 300)
		defer assertTesterClean(t, tt)

		if err := tt.Click("GoNote42"); err != nil {
			t.Fatal(err)
		}
		if gotNoteID != 42 || gotNoteTab != "comments" || preloaded != 42 || !tt.Checked("GoNote42") {
			t.Fatalf("note=%d tab=%q preload=%d checked=%v", gotNoteID, gotNoteTab, preloaded, tt.Checked("GoNote42"))
		}
		if gotTitle := ui.Untrack(nav.UIRouter().Title); gotTitle != "Note#42:comments" {
			t.Fatalf("expected title Note#42:comments, got %q", gotTitle)
		}

		// Guard must still block denied single-param target (no guard bypass).
		nav.Navigate(note.To(999))
		tt.Frame()
		if nav.LastError() == nil || nav.LastError().Error() != "forbidden note" || gotNoteID != 42 {
			t.Fatalf("expected guard denial for note 999, err=%v gotNoteID=%d", nav.LastError(), gotNoteID)
		}

		// Negative int, escaped string, int64, custom ParamPath, rest, static-parent child.
		nav.Navigate(note.To(-7))
		tt.Frame()
		if gotNoteID != -7 {
			t.Fatalf("expected -7, got %d", gotNoteID)
		}

		nav.Navigate(user.To("a/b c+d"))
		tt.Frame()
		if gotSlug != "a/b c+d" {
			t.Fatalf("expected unescaped slug %q, got %q", "a/b c+d", gotSlug)
		}

		nav.Navigate(item.To(9001))
		tt.Frame()
		if gotItemID != 9001 {
			t.Fatalf("expected item 9001, got %d", gotItemID)
		}

		nav.Navigate(badge.To(77))
		tt.Frame()
		if gotBadge != 77 {
			t.Fatalf("expected badge 77, got %d", gotBadge)
		}

		nav.Navigate(files.To("docs/v0.3/spec.md"))
		tt.Frame()
		if gotFile != "docs/v0.3/spec.md" {
			t.Fatalf("expected rest file %q, got %q", "docs/v0.3/spec.md", gotFile)
		}

		nav.Navigate(files.To(""))
		tt.Frame()
		if gotFile != "" {
			t.Fatalf("expected empty rest file, got %q", gotFile)
		}

		nav.Navigate(adminNote.To(55))
		tt.Frame()
		if gotAdminNote != 55 {
			t.Fatalf("expected admin note 55, got %d", gotAdminNote)
		}

		// Invalid int / ParamPath decode must trigger ParamError and never render the page.
		beforeNote := gotNoteID
		nav.NavigateLocation("/notes/not-an-int")
		tt.Frame()
		if !errors.Is(gotParamErr, router.ErrInvalidParam) || gotNoteID != beforeNote {
			t.Fatalf("expected ErrInvalidParam without page render, err=%v noteID=%d", gotParamErr, gotNoteID)
		}
		gotParamErr = nil
		nav.NavigateLocation("/badges/-1")
		tt.Frame()
		if !errors.Is(gotParamErr, router.ErrInvalidParam) || gotBadge != 77 {
			t.Fatalf("expected ErrInvalidParam on negative uint badge, err=%v badge=%d", gotParamErr, gotBadge)
		}
	})

	t.Run("DynamicLayoutWithoutWithParentNeverDropsParentParams", func(t *testing.T) {
		org := router.Layout("org", router.StringPath("/orgs/:org"))
		childNoLens := org.Child("note", router.IntPath("/notes/:id"))
		if err := childNoLens.To(42).Err(); !errors.Is(err, router.ErrInvalidParam) {
			t.Fatalf("expected ErrInvalidParam when dynamic layout child omits WithParent, got %v (path=%q)", err, childNoLens.To(42).Path())
		}
		if _, err := router.NewTree(router.LayoutNode(org, func(_ *router.Context[string, router.NoSearch], o func() ui.Element) { o() }, router.Node(childNoLens, nil))); err == nil {
			t.Fatal("expected NewTree error when dynamic layout child omits WithParent")
		}

		// Dynamic single-param layout + composite struct child with WithParent works seamlessly.
		type orgNoteParams struct {
			Org    string
			NoteID int
		}
		orgNote := org.Child("org-note",
			router.Path[orgNoteParams]().Lit("notes").Int("id", func(p *orgNoteParams) *int { return &p.NoteID }),
		).WithParent(func(p *orgNoteParams) *string { return &p.Org })

		if got := orgNote.To(orgNoteParams{Org: "acme", NoteID: 9}).Path(); got != "/orgs/acme/notes/9" {
			t.Fatalf("expected /orgs/acme/notes/9, got %q", got)
		}
		var gotOrg string
		var gotChild orgNoteParams
		tree, err := router.NewTree(router.LayoutNode(org,
			func(rc *router.Context[string, router.NoSearch], o func() ui.Element) {
				gotOrg = rc.Params
				o()
			},
			router.Node(orgNote, func(rc *router.Context[orgNoteParams, router.NoSearch]) {
				gotChild = rc.Params
				ui.Textf("%s:%d", rc.Params.Org, rc.Params.NoteID)
			}),
		))
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}
		nav := router.NewNavigator(tree, router.WithInitialLocation(orgNote.To(orgNoteParams{Org: "acme", NoteID: 9}).Location()))
		tt := ui.NewTester(func() { nav.View() }, 300, 200)
		defer assertTesterClean(t, tt)
		if gotOrg != "acme" || gotChild != (orgNoteParams{Org: "acme", NoteID: 9}) {
			t.Fatalf("gotOrg=%q gotChild=%+v", gotOrg, gotChild)
		}
	})

	t.Run("AncestorBuildErrAndFailedSubLayoutWithParentNeverDropParentSegments", func(t *testing.T) {
		for _, badLayout := range []*router.LayoutDef[string, router.NoSearch]{
			router.Layout("bad-zero", router.StringPath("/orgs")),
			router.Layout("bad-two", router.StringPath("/orgs/:a/:b")),
		} {
			child := badLayout.Child("note", router.IntPath("/notes/:id"))
			target := child.To(42)
			if target.Err() == nil || target.Path() != "" {
				t.Fatalf("expected non-nil Err() and empty Path() for bad ancestor %q, got err=%v path=%q", badLayout.ID(), target.Err(), target.Path())
			}
		}

		type subParams struct {
			Org *string
		}
		type leafParams struct {
			subParams
			ID int
		}
		org := router.Layout("org", router.StringPath("/orgs/:org"))
		badSub := org.SubLayout("sub", router.Path[subParams]().Lit("admin")).
			WithParent(func(p *subParams) *string { return p.Org })
		leaf := badSub.Child("leaf", router.Path[leafParams]().Lit("notes").Int("id", func(p *leafParams) *int { return &p.ID })).
			WithParent(func(p *leafParams) *subParams { return &p.subParams })

		if target := leaf.To(leafParams{ID: 7}); target.Err() == nil || target.Path() != "" {
			t.Fatalf("expected non-nil Err() and empty Path() when intermediate SubLayout.WithParent fails, got err=%v path=%q", target.Err(), target.Path())
		}
		if _, err := router.NewTree(router.LayoutNode(org, nil, router.LayoutNode(badSub, nil, router.Node(leaf, nil)))); err == nil {
			t.Fatal("expected NewTree error when intermediate SubLayout.WithParent fails")
		}

		// Re-binding a child with an invalid WithParent must clear any prior valid WithParent.
		rebound := org.Child("rebound", router.Path[leafParams]().Lit("notes").Int("id", func(p *leafParams) *int { return &p.ID })).
			WithParent(func(p *leafParams) *string {
				var s string
				if p.Org != nil {
					s = *p.Org
				}
				return &s
			}).
			WithParent(func(*leafParams) *string { return nil })
		if target := rebound.To(leafParams{ID: 7}); target.Err() == nil || target.Path() != "" {
			t.Fatalf("expected non-nil Err() after invalid WithParent override, got err=%v path=%q", target.Err(), target.Path())
		}
	})
}

func BenchmarkTrieMatch(b *testing.B) {
	orgLayout := router.Layout("org",
		router.Path[orgParams]().Lit("orgs").Str("org",
			func(p *orgParams) *string { return &p.OrgSlug },
		),
	)
	var nodes []router.TreeNode
	for i := range 40 {
		r := orgLayout.Child(fmt.Sprintf("static-%d", i), router.Path[noteParams]().Lit(fmt.Sprintf("s%d", i))).
			WithParent(parentOrg)
		nodes = append(nodes, router.Node(r, func(_ *router.Context[noteParams, router.NoSearch]) {}))
	}
	noteDetail := orgLayout.Child("note-detail", router.Path[noteParams]().Lit("notes").Int64("id",
		func(p *noteParams) *int64 { return &p.NoteID },
	)).WithParent(parentOrg)
	nodes = append(nodes, router.Node(noteDetail, func(_ *router.Context[noteParams, router.NoSearch]) {}))

	tree, err := router.NewTree(router.LayoutNode(orgLayout, func(_ *router.Context[orgParams, router.NoSearch], o func() ui.Element) { o() }, nodes...))
	if err != nil {
		b.Fatal(err)
	}
	loc := "/orgs/acme/notes/12345"
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, ok := tree.Match(loc); !ok {
			b.Fatal("expected match")
		}
	}
}

func BenchmarkTrieMatchSingleParam(b *testing.B) {
	var nodes []router.TreeItem
	for i := range 40 {
		r := router.Route(fmt.Sprintf("static-%d", i), router.Path[router.NoParams]().Lit("orgs").Lit("acme").Lit(fmt.Sprintf("s%d", i)))
		nodes = append(nodes, router.Node(r, func(_ *router.Context[router.NoParams, router.NoSearch]) {}))
	}
	noteDetail := router.Route("note-detail", router.IntPath("/orgs/acme/notes/:id"))
	nodes = append(nodes, router.Node(noteDetail, func(_ *router.Context[int, router.NoSearch]) {}))

	tree, err := router.NewTree(nodes...)
	if err != nil {
		b.Fatal(err)
	}
	loc := "/orgs/acme/notes/12345"
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, ok := tree.Match(loc); !ok {
			b.Fatal("expected match")
		}
	}
}

func BenchmarkSearchDecode(b *testing.B) {
	q := router.ParseLocationQuery("/orgs/acme/notes/42?q=hello&tab=comments&page=5&tag=a&tag=b")
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		s := noteSearchCodec.Decode(router.NewQueryReader(q))
		if s.Page != 5 || len(s.Tags) != 2 {
			b.Fatal("unexpected decode")
		}
	}
}

func BenchmarkTypedLinkSelector(b *testing.B) {
	sig := ui.NewSignal("/item/0")
	sel := ui.NewSelector(sig)
	reads := make([]bool, 100)
	for i := range 100 {
		k := fmt.Sprintf("/item/%d", i)
		ui.Effect(func() {
			reads[i] = sel.Is(k)
		})
	}
	b.ReportAllocs()
	b.ResetTimer()
	i := 0
	for b.Loop() {
		i = (i + 1) % 100
		sig.Set(fmt.Sprintf("/item/%d", i))
	}
}

func TestSearchCodecNormalizationCSVAndWriterOptions(t *testing.T) {
	type iconSearch struct {
		Query string
		Cats  string
		Tags  []string
		Min   int
		Max   int
	}
	isSlug := func(s string) bool {
		if s == "" {
			return false
		}
		for _, r := range s {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
		return true
	}
	limit10 := func(s string) string {
		s = strings.TrimSpace(s)
		if len(s) > 10 {
			return s[:10]
		}
		return s
	}

	codec := router.Search[iconSearch]().
		StrNorm("q", func(s *iconSearch) *string { return &s.Query }, "", limit10).
		StrCSV("cat", func(s *iconSearch) *string { return &s.Cats }, router.CSVOptions{
			Trim:   true,
			Sort:   true,
			Dedupe: true,
			Filter: isSlug,
		}).
		StringsCSV("tag", func(s *iconSearch) *[]string { return &s.Tags }, router.CSVOptions{
			Trim:   true,
			Dedupe: true,
		}).
		Int("min", func(s *iconSearch) *int { return &s.Min }, 0).
		Int("max", func(s *iconSearch) *int { return &s.Max }, 0).
		Transform(func(s iconSearch) iconSearch {
			if s.Min > 0 && s.Max > 0 && s.Min > s.Max {
				s.Min, s.Max = s.Max, s.Min
			}
			return s
		}).
		WithWriterOptions(router.QueryWriterOptions{
			PreserveOrder: true,
			SafeChars:     ",",
		})
	if err := codec.Err(); err != nil {
		t.Fatalf("unexpected codec error: %v", err)
	}

	// Empty and malformed inputs normalize cleanly.
	got := codec.Decode(router.NewQueryReader(router.ParseLocationQuery("/icons?q=+++&cat=,,,!bad,,&tag=,,")))
	if got.Query != "" || got.Cats != "" || len(got.Tags) != 0 {
		t.Fatalf("expected empty normalized state, got %+v", got)
	}

	// CSV dedupe, sort, filter, trim, cross-field Transform, and multi-value merge.
	q := url.Values{
		"q":   {"  hello world extra  "},
		"cat": {" ui , arrows , !bad , arrows , dev-tools "},
		"tag": {"beta, alpha", "beta, gamma"},
		"min": {"20"},
		"max": {"5"},
	}
	got = codec.Decode(router.NewQueryReader(q))
	if got.Query != "hello worl" || got.Cats != "arrows,dev-tools,ui" ||
		!slices.Equal(got.Tags, []string{"beta", "alpha", "gamma"}) ||
		got.Min != 5 || got.Max != 20 {
		t.Fatalf("unexpected decoded state: %+v", got)
	}

	// Controllable serialization preserves declaration order ("q" before "cat") and literal commas.
	encoded := codec.EncodeQuery(iconSearch{
		Query: "  arrow right  ",
		Cats:  "ui,arrows,arrows,!bad",
		Tags:  []string{"beta", "alpha", "beta"},
		Min:   30,
		Max:   10,
	})
	wantEncoded := "q=arrow+righ&cat=arrows,ui&tag=beta,alpha&min=10&max=30"
	if encoded != wantEncoded {
		t.Fatalf("EncodeQuery = %q, want %q", encoded, wantEncoded)
	}

	// Round-trip EncodeQuery -> ParseQuery -> Decode preserves canonical state.
	parsed, err := url.ParseQuery(encoded)
	if err != nil {
		t.Fatalf("ParseQuery failed: %v", err)
	}
	roundTrip := codec.Decode(router.NewQueryReader(parsed))
	wantState := iconSearch{
		Query: "arrow righ",
		Cats:  "arrows,ui",
		Tags:  []string{"beta", "alpha"},
		Min:   10,
		Max:   30,
	}
	if !codec.Equal(roundTrip, wantState) {
		t.Fatalf("round-trip = %+v, want %+v", roundTrip, wantState)
	}

	// Default NewQueryWriter remains alphabetical and percent-encodes commas as %2C.
	defW := router.NewQueryWriter()
	codec.Encode(wantState, defW)
	if defEnc := defW.Encode(); defEnc != "cat=arrows%2Cui&max=30&min=10&q=arrow+righ&tag=beta%2Calpha" {
		t.Fatalf("default QueryWriter.Encode = %q", defEnc)
	}
}

func TestQueryWriterSafeCharsAndInjectionSafety(t *testing.T) {
	// Attempt to whitelist dangerous characters alongside ','; only ',' may remain unescaped.
	w := router.NewQueryWriter(router.QueryWriterOptions{
		PreserveOrder: true,
		SafeChars:     ",&=#?%+;<>\n\"'`\\ ",
	})
	w.String("q", "a,b&c=d#e?f%g+h;i<j>k\"l'm`n\\o p\nq")
	w.String("cat", "arrows,ui")
	// Overwrite existing key: must keep its original declaration position ("q" before "cat").
	w.String("q", "a,b&c=d#e?f%g+h;i<j>k\"l'm`n\\o p\nq")

	got := w.Encode()
	want := "q=a,b%26c%3Dd%23e%3Ff%25g%2Bh%3Bi%3Cj%3Ek%22l%27m%60n%5Co+p%0Aq&cat=arrows,ui"
	if got != want {
		t.Fatalf("safe-char escape = %q, want %q", got, want)
	}
	vals, err := url.ParseQuery(got)
	if err != nil {
		t.Fatalf("ParseQuery(%q): %v", got, err)
	}
	if vals.Get("q") != "a,b&c=d#e?f%g+h;i<j>k\"l'm`n\\o p\nq" || vals.Get("cat") != "arrows,ui" {
		t.Fatalf("round-trip mismatch: %v", vals)
	}

	// Raw() fallback when keys are added/removed directly on url.Values.
	w2 := router.NewQueryWriter(router.QueryWriterOptions{PreserveOrder: true, SafeChars: ","})
	w2.String("first", "1,2")
	w2.String("removed", "x")
	w2.Raw().Del("removed")
	w2.Raw().Set("added", "3,4")
	if got2 := w2.Encode(); got2 != "first=1,2&added=3,4" {
		t.Fatalf("Raw fallback order = %q", got2)
	}

	// Regression: Del + re-set with an unrecorded Raw().Set must place the re-inserted key at the post-deletion tail without duplicating keys or dropping Raw() keys.
	w3 := router.NewQueryWriter(router.QueryWriterOptions{PreserveOrder: true})
	w3.String("a", "1")
	w3.String("b", "2")
	w3.Raw().Del("a")
	w3.Raw().Set("z", "9")
	w3.String("a", "3")
	if got3 := w3.Encode(); got3 != "b=2&a=3&z=9" {
		t.Fatalf("Del + re-set order = %q, want %q", got3, "b=2&a=3&z=9")
	}

	// Regression: Raw().Set followed by QueryWriter.String on same key must not duplicate.
	w4 := router.NewQueryWriter(router.QueryWriterOptions{PreserveOrder: true})
	w4.Raw().Set("a", "1")
	w4.String("a", "2")
	if got4 := w4.Encode(); got4 != "a=2" {
		t.Fatalf("Raw().Set + String = %q, want %q", got4, "a=2")
	}
}

func TestComparableSearchCodecTransformOrder(t *testing.T) {
	type qst struct{ Q string }
	trim := func(s qst) qst {
		s.Q = strings.TrimSpace(s.Q)
		return s
	}
	cut4 := func(s qst) qst {
		if len(s.Q) > 4 {
			s.Q = s.Q[:4]
		}
		return s
	}
	base := router.ComparableSearchCodec(
		func(q router.QueryReader) qst { return qst{Q: q.String("q", "")} },
		func(s qst, w *router.QueryWriter) { w.StringOmit("q", s.Q, "") },
	).Transform(trim)
	c := base.Transform(cut4)

	decoded := c.Decode(router.NewQueryReader(url.Values{"q": {"  hello  "}}))
	if decoded != (qst{Q: "hell"}) {
		t.Fatalf("Decode = %+v, want {Q:hell}", decoded)
	}
	if enc := c.EncodeQuery(qst{Q: "  hello  "}); enc != "q=hell" {
		t.Fatalf("EncodeQuery = %q, want %q", enc, "q=hell")
	}
	// Extending base must not mutate base's transforms.
	if encBase := base.EncodeQuery(qst{Q: "  hello  "}); encBase != "q=hello" {
		t.Fatalf("base EncodeQuery = %q, want %q", encBase, "q=hello")
	}
}

func TestSearchCodecBuilderValidationAndImmutability(t *testing.T) {
	type state struct {
		Q    string
		Cats string
		Tags []string
	}
	base := router.Search[state]().Str("q", func(s *state) *string { return &s.Q }, "")
	if base.Err() != nil {
		t.Fatal(base.Err())
	}
	if err := base.StrNorm("n", func(s *state) *string { return &s.Cats }, "", nil).Err(); err == nil {
		t.Fatal("expected error for nil normalizer")
	}
	if err := base.Transform(nil).Err(); err == nil {
		t.Fatal("expected error for nil transform")
	}
	if err := base.StrCSV("c", func(s *state) *string { return &s.Cats }, router.CSVOptions{}, router.CSVOptions{}).Err(); err == nil {
		t.Fatal("expected error for multiple CSVOptions on StrCSV")
	}
	if err := base.StringsCSV("t", func(s *state) *[]string { return &s.Tags }, router.CSVOptions{}, router.CSVOptions{}).Err(); err == nil {
		t.Fatal("expected error for multiple CSVOptions on StringsCSV")
	}
	if base.Err() != nil {
		t.Fatalf("extending base mutated original error: %v", base.Err())
	}

	// Regression: StrCSV/StringsCSV after an earlier error must preserve the first error without panicking.
	badCSV := router.Search[state]().
		Str("", func(s *state) *string { return &s.Q }, "").
		StrCSV("cat", func(s *state) *string { return &s.Cats }, router.CSVOptions{}, router.CSVOptions{})
	if badCSV.Err() == nil || !strings.Contains(badCSV.Err().Error(), `invalid or duplicate search field ""`) {
		t.Fatalf("expected original error to be preserved on StrCSV, got %v", badCSV.Err())
	}
	badStringsCSV := router.Search[state]().
		Str("", func(s *state) *string { return &s.Q }, "").
		StringsCSV("tag", func(s *state) *[]string { return &s.Tags }, router.CSVOptions{}, router.CSVOptions{})
	if badStringsCSV.Err() == nil || !strings.Contains(badStringsCSV.Err().Error(), `invalid or duplicate search field ""`) {
		t.Fatalf("expected original error to be preserved on StringsCSV, got %v", badStringsCSV.Err())
	}

	// Route integration: ToSearch and UpdateSearch honor WithWriterOptions.
	codec := router.Search[state]().
		StrNorm("q", func(s *state) *string { return &s.Q }, "", strings.TrimSpace).
		StrCSV("cat", func(s *state) *string { return &s.Cats }, router.CSVOptions{Sort: true, Dedupe: true}).
		WithWriterOptions(router.QueryWriterOptions{PreserveOrder: true, SafeChars: ","})
	page := router.RouteWithSearch("icons", router.Path[router.NoParams]().Lit("icons"), codec)
	if loc := page.ToSearch(state{Q: "  bell  ", Cats: "ui,alerts,ui"}).Location(); loc != "/icons?q=bell&cat=alerts,ui" {
		t.Fatalf("ToSearch location = %q", loc)
	}

	var rc *router.Context[router.NoParams, state]
	tree, err := router.NewTree(router.Node(page, func(ctx *router.Context[router.NoParams, state]) {
		rc = ctx
		ui.Text("icons")
	}))
	if err != nil {
		t.Fatal(err)
	}
	nav := router.NewNavigator(tree, router.WithInitialLocation("/icons?extra=1"))
	tt := ui.NewTester(func() { nav.View() }, 300, 200)
	defer assertTesterClean(t, tt)
	rc.UpdateSearch(func(s *state) {
		s.Q = "  home "
		s.Cats = "b,a,b"
	})
	if nav.Location() != "/icons?q=home&cat=a,b&extra=1" {
		t.Fatalf("UpdateSearch location = %q", nav.Location())
	}
}

func BenchmarkSearchEncodeCSVOrder(b *testing.B) {
	type iconSearch struct {
		Query string
		Cats  string
	}
	codec := router.Search[iconSearch]().
		StrNorm("q", func(s *iconSearch) *string { return &s.Query }, "", strings.TrimSpace).
		StrCSV("cat", func(s *iconSearch) *string { return &s.Cats }, router.CSVOptions{Sort: true, Dedupe: true}).
		WithWriterOptions(router.QueryWriterOptions{PreserveOrder: true, SafeChars: ","})
	s := iconSearch{Query: "arrow right", Cats: "ui,arrows,dev,arrows"}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if out := codec.EncodeQuery(s); out == "" {
			b.Fatal("empty encode")
		}
	}
}

func TestBeta14HistoryModeBasePathResetAndDisableEdgeSwipe(t *testing.T) {
	home := router.Route("home", router.Path[router.NoParams]())
	detail := router.Route("detail", router.IntPath("/notes/:id"))
	denied := router.Route("denied", router.Path[router.NoParams]().Lit("denied")).
		WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
			return router.Deny(errors.New("blocked reset"))
		})

	tree, err := router.NewTree(
		router.Node(home, func(*plainContext) { ui.Text("Home") }),
		router.Node(detail, func(rc *router.Context[int, router.NoSearch]) { ui.Textf("Note %d", rc.Params) }),
		router.Node(denied, func(*plainContext) { ui.Text("Denied") }),
	)
	if err != nil {
		t.Fatal(err)
	}

	nav := router.NewNavigator(
		tree,
		router.WithHistoryMode(ui.HistoryPath),
		router.WithBasePath("/app"),
		router.WithDisableEdgeSwipe(true),
		router.WithTransition(ui.PageNone),
	)
	r := nav.UIRouter()
	if r.HistoryMode != ui.HistoryPath || r.BasePath != "/app" || !r.DisableEdgeSwipe {
		t.Fatalf("unexpected UIRouter config: mode=%v base=%q edgeSwipe=%v", r.HistoryMode, r.BasePath, r.DisableEdgeSwipe)
	}

	tt := ui.NewTester(func() { nav.View() }, 320, 200)
	defer assertTesterClean(t, tt)

	nav.Push(detail.To(7))
	tt.Frame()
	if !r.CanGoBack() || nav.Location() != "/notes/7" {
		t.Fatalf("expected /notes/7 with back history, got loc=%q back=%v", nav.Location(), r.CanGoBack())
	}

	// Denied Reset must leave history intact.
	nav.Reset(denied.Target())
	if nav.LastError() == nil || nav.Location() != "/notes/7" || !r.CanGoBack() {
		t.Fatalf("denied Reset mutated state: loc=%q back=%v err=%v", nav.Location(), r.CanGoBack(), nav.LastError())
	}

	// Allowed Reset clears prior history on both Navigator and ui.Router.
	nav.Reset(home.Target())
	tt.Frame()
	if nav.Location() != "/" || r.CanGoBack() || r.CanGoForward() {
		t.Fatalf("expected Reset to clear history at /, got loc=%q back=%v fwd=%v", nav.Location(), r.CanGoBack(), r.CanGoForward())
	}
	nav.Back()
	if nav.Location() != "/" {
		t.Fatalf("expected Back after Reset to stay at /, got %q", nav.Location())
	}
}

func TestBeta14BeforeNavigateNativeSources(t *testing.T) {
	var signedIn bool
	var dirty = ui.NewSignal(false)
	asyncRelease := make(chan struct{})

	home := router.Route("home", router.Path[router.NoParams]())
	login := router.Route("login", router.Path[router.NoParams]().Lit("login"))
	admin := router.Route("admin", router.Path[router.NoParams]().Lit("admin")).
		WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
			if !signedIn {
				return router.Redirect(login.Target())
			}
			return router.Allow()
		})
	secret := router.Route("secret", router.Path[router.NoParams]().Lit("secret")).
		WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
			return router.Deny(errors.New("forbidden"))
		})
	asyncPage := router.Route("async", router.Path[router.NoParams]().Lit("async")).
		WithAsyncGuard(func(context.Context, *router.GuardContext) router.GuardResult {
			<-asyncRelease
			return router.Allow()
		})

	var blocker *router.Blocker
	tree, err := router.NewTree(
		router.Node(home, func(rc *plainContext) {
			blocker = router.UseBlocker(rc, func(tx router.Transition) bool {
				return dirty.Peek() && tx.FromPath != tx.ToPath
			})
			ui.Column().Children(func() {
				ui.Text("Home")
				ui.Link("AdminLink", "/admin")
				ui.Link("SecretLink", "/secret")
				ui.Link("AsyncLink", "/async")
			})
		}),
		router.Node(login, func(*plainContext) { ui.Text("Login") }),
		router.Node(admin, func(*plainContext) { ui.Text("Admin") }),
		router.Node(secret, func(*plainContext) { t.Fatal("denied route rendered via ui.Link") }),
		router.Node(asyncPage, func(*plainContext) { ui.Text("AsyncOK") }),
	)
	if err != nil {
		t.Fatal(err)
	}

	nav := router.NewNavigator(tree, router.WithTransition(ui.PageNone))
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			ui.Row().Children(func() {
				ui.BackButton(nav.UIRouter())
				ui.ForwardButton(nav.UIRouter())
			})
			nav.View()
		})
	}, 400, 300)
	defer assertTesterClean(t, tt)

	// 1. Native ui.Link to denied route is stopped by BeforeNavigate.
	if err := tt.Click("SecretLink"); err != nil {
		t.Fatal(err)
	}
	if nav.Location() != "/" || nav.LastError() == nil || nav.LastError().Error() != "forbidden" {
		t.Fatalf("expected SecretLink denial, got loc=%q err=%v", nav.Location(), nav.LastError())
	}

	// 2. Native ui.Link to guarded route redirects cleanly to /login.
	if err := tt.Click("AdminLink"); err != nil {
		t.Fatal(err)
	}
	if nav.Location() != "/login" || !tt.HasText("Login") {
		t.Fatalf("expected AdminLink redirect to /login, got loc=%q texts=%v", nav.Location(), tt.Texts())
	}

	// Return to Home via BackButton, enable blocker, and verify ui.Link triggers blocker.
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	if nav.Location() != "/" {
		t.Fatalf("expected BackButton to return /, got %q", nav.Location())
	}
	dirty.Set(true)
	signedIn = true
	if err := tt.Click("AdminLink"); err != nil {
		t.Fatal(err)
	}
	if !blocker.IsBlocked() || nav.Phase() != router.NavBlocking || nav.Location() != "/" {
		t.Fatalf("expected blocker to intercept ui.Link, blocked=%v phase=%v loc=%q", blocker.IsBlocked(), nav.Phase(), nav.Location())
	}
	blocker.Proceed()
	tt.Frame()
	if nav.Location() != "/admin" || !tt.HasText("Admin") {
		t.Fatalf("expected blocker.Proceed() to complete /admin, got loc=%q", nav.Location())
	}

	// 3. Async guard via native ui.Link settles when released.
	dirty.Set(false)
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("AsyncLink"); err != nil {
		t.Fatal(err)
	}
	if nav.Phase() != router.NavCheckingGuards || nav.Location() != "/" {
		t.Fatalf("expected NavCheckingGuards on AsyncLink, got phase=%v loc=%q", nav.Phase(), nav.Location())
	}
	close(asyncRelease)
	settleGuards(t, tt, nav)
	if nav.Location() != "/async" || !tt.HasText("AsyncOK") {
		t.Fatalf("expected AsyncLink to reach /async, got loc=%q texts=%v", nav.Location(), tt.Texts())
	}
}

func TestBeta14LeaveGuardPreventPopAndOnPopAttempt(t *testing.T) {
	home := router.Route("home", router.Path[router.NoParams]())
	edit := router.RouteWithSearch("edit", router.Path[router.NoParams]().Lit("edit"), noteSearchCodec)

	dirty := ui.NewSignal(false)
	var blocker *router.Blocker
	var editRC *router.Context[router.NoParams, noteSearch]

	tree, err := router.NewTree(
		router.Node(home, func(*plainContext) { ui.Text("Home") }),
		router.Node(edit, func(rc *router.Context[router.NoParams, noteSearch]) {
			editRC = rc
			blocker = router.UseLeaveGuard(rc, dirty.Get)
			ui.Text("Edit")
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	nav := router.NewNavigator(tree, router.WithTransition(ui.PageSlide))
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			ui.BackButton(nav.UIRouter())
			nav.View()
		})
	}, 400, 300)
	defer assertTesterClean(t, tt)

	nav.Push(edit.ToSearch(noteSearch{Tab: "comments"}))
	tt.Advance(300 * time.Millisecond)
	editRC.UpdateSearch(func(s *noteSearch) { s.Tab = "history" })
	tt.Frame()

	// Dirty same-path query back must NOT trigger PreventPop.
	dirty.Set(true)
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(50 * time.Millisecond)
	if blocker.IsBlocked() || nav.Location() != "/edit?tab=comments" {
		t.Fatalf("expected same-path query back to pass, blocked=%v loc=%q", blocker.IsBlocked(), nav.Location())
	}
	// Now previous entry is "/", so PreventPop MUST re-arm immediately on return to /edit?tab=comments.
	g := nav.UIRouter().BeginBack()
	if g == nil {
		t.Fatal("expected non-nil BackGesture when history exists")
	}
	g.Update(0.8)
	tt.Frame()
	if box, ok := tt.Find("Edit"); !ok || box.X != 0 {
		t.Fatalf("expected PreventPop to block swipe peek (X==0), ok=%v box=%+v", ok, box)
	}
	g.Finish()
	tt.Advance(300 * time.Millisecond)
	if !blocker.IsBlocked() || nav.Location() != "/edit?tab=comments" {
		t.Fatalf("expected BeginBack Finish() to trigger OnPopAttempt blocker, blocked=%v loc=%q", blocker.IsBlocked(), nav.Location())
	}
	blocker.Reset()
	tt.Frame()

	// Cross-path back via BackButton, KeyBack, and BeginBack must trigger PreventPop -> OnPopAttempt.
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	if !blocker.IsBlocked() || nav.Phase() != router.NavBlocking || nav.Location() != "/edit?tab=comments" {
		t.Fatalf("expected BackButton to trigger blocker, blocked=%v phase=%v loc=%q", blocker.IsBlocked(), nav.Phase(), nav.Location())
	}
	blocker.Reset()
	tt.Frame()

	tt.Key(0, ui.KeyBack)
	if !blocker.IsBlocked() {
		t.Fatal("expected KeyBack to trigger OnPopAttempt blocker")
	}
	blocker.Reset()
	tt.Frame()

	g2 := nav.UIRouter().BeginBack()
	g2.Update(0.8)
	tt.Frame()
	if box, ok := tt.Find("Edit"); !ok || box.X != 0 {
		t.Fatalf("expected swipe-back peek disabled while dirty PreventPop active, ok=%v box=%+v", ok, box)
	}
	g2.Finish()
	tt.Advance(300 * time.Millisecond)
	if !blocker.IsBlocked() || nav.Location() != "/edit?tab=comments" {
		t.Fatalf("expected swipe-back prevented while dirty, blocked=%v loc=%q", blocker.IsBlocked(), nav.Location())
	}
	blocker.Reset()
	tt.Frame()

	// Proceed commits the pop cleanly.
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	blocker.Proceed()
	tt.Advance(300 * time.Millisecond)
	if nav.Location() != "/" || blocker.IsBlocked() {
		t.Fatalf("expected Proceed to return /, got loc=%q blocked=%v", nav.Location(), blocker.IsBlocked())
	}
}

func TestBeta14ConcurrentIdenticalPathActiveAndLocation(t *testing.T) {
	note := router.RouteWithSearch("note", router.IntPath("/notes/:id"), noteSearchCodec)
	other := router.Route("other", router.Path[router.NoParams]().Lit("other"))

	var instances []*router.Context[int, noteSearch]
	tree, err := router.NewTree(
		router.Node(note, func(rc *router.Context[int, noteSearch]) {
			instances = append(instances, rc)
			ui.Text(func() string { return fmt.Sprintf("note-%d-%s", rc.Params, rc.Search().Get().Tab) })
		}),
		router.Node(other, func(*plainContext) { ui.Text("other") }),
	)
	if err != nil {
		t.Fatal(err)
	}

	nav := router.NewNavigator(tree, router.WithTransition(ui.PageNone), router.WithInitialLocation("/notes/1?tab=content"))
	tt := ui.NewTester(func() { nav.View() }, 320, 200)
	defer assertTesterClean(t, tt)

	nav.Push(other.Target())
	nav.Push(note.To(1, router.WithSearch(noteSearch{Tab: "comments"})))
	tt.Frame()

	if len(instances) != 2 {
		t.Fatalf("expected 2 distinct routePage instances for /notes/1, got %d", len(instances))
	}
	first, second := instances[0], instances[1]
	if first.Active().Peek() || !second.Active().Peek() {
		t.Fatalf("expected first inactive & second active, got first=%v second=%v", first.Active().Peek(), second.Active().Peek())
	}
	if first.Search().Peek().Tab != "content" || second.Search().Peek().Tab != "comments" {
		t.Fatalf("expected isolated searches (first=%q, second=%q)", first.Search().Peek().Tab, second.Search().Peek().Tab)
	}

	nav.Go(-2)
	tt.Frame()
	if !first.Active().Peek() || second.Active().Peek() {
		t.Fatalf("expected Go(-2) to reactivate first instance, got first=%v second=%v", first.Active().Peek(), second.Active().Peek())
	}
}

func TestBeta14MaxKeepAliveAndPerRouteTransition(t *testing.T) {
	anim := &ui.Animation{Duration: 90 * time.Millisecond}
	home := router.Route("home", router.Path[router.NoParams]())
	detail := router.Route("detail", router.IntPath("/item/:id")).
		WithTransition(ui.PageSlide).
		WithAnimation(anim)
	ephemeral := router.Route("ephemeral", router.Path[router.NoParams]().Lit("ephemeral")).
		WithKeepAlive(false)

	var detailBuilds, ephemeralDrops int
	tree, err := router.NewTree(
		router.Node(home, func(*plainContext) {
			ui.Column().Children(func() {
				ui.Link("OpenDetail", "/item/1")
				ui.Link("OpenEphemeral", "/ephemeral")
			})
		}),
		router.Node(detail, func(rc *router.Context[int, router.NoSearch]) {
			detailBuilds++
			ui.Textf("Item %d", rc.Params)
		}),
		router.Node(ephemeral, func(*plainContext) {
			ui.OnCleanup(func() { ephemeralDrops++ })
			ui.Text("Ephemeral")
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	// Verify MaxKeepAlive > 10 is forwarded directly without clamping.
	nav12 := router.NewNavigator(tree, router.WithMaxKeepAlive(12), router.WithTransition(ui.PageFade))
	if nav12.UIRouter().MaxKeepAlive != 12 {
		t.Fatalf("expected MaxKeepAlive=12 forwarded, got %d", nav12.UIRouter().MaxKeepAlive)
	}
	nav12.Close()

	// Verify per-route Transition/Animation works via native ui.Link and MaxKeepAlive(-1) disables retention.
	nav := router.NewNavigator(tree, router.WithMaxKeepAlive(-1), router.WithTransition(ui.PageNone))
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			ui.Row().Children(func() {
				ui.BackButton(nav.UIRouter())
				ui.ForwardButton(nav.UIRouter())
			})
			nav.View()
		})
	}, 320, 200)
	defer assertTesterClean(t, tt)

	if err := tt.Click("OpenDetail"); err != nil {
		t.Fatal(err)
	}
	// Per-route Slide transition (90ms) should still be settling at 40ms.
	tt.Advance(40 * time.Millisecond)
	if tt.Timers() == 0 {
		t.Fatal("expected active per-route transition timer at 40ms")
	}
	tt.Advance(80 * time.Millisecond)
	// MaxKeepAlive(-1) should drop / when leaving it for /item/1, and drop /item/1 when navigating back to /.
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(120 * time.Millisecond)
	if err := tt.Click("Forward"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(120 * time.Millisecond)
	if detailBuilds != 2 {
		t.Fatalf("expected MaxKeepAlive(-1) to rebuild detail on re-entry, got builds=%d", detailBuilds)
	}

	// Verify Route.KeepAlive(false) drops page after exit even with default MaxKeepAlive.
	navDef := router.NewNavigator(tree, router.WithTransition(ui.PageNone))
	ttDef := ui.NewTester(func() {
		ui.Column().Children(func() {
			ui.BackButton(navDef.UIRouter())
			navDef.View()
		})
	}, 320, 200)
	defer assertTesterClean(t, ttDef)
	if err := ttDef.Click("OpenEphemeral"); err != nil {
		t.Fatal(err)
	}
	if err := ttDef.Click("Back"); err != nil {
		t.Fatal(err)
	}
	if ephemeralDrops != 1 {
		t.Fatalf("expected KeepAlive(false) to drop ephemeral on exit, drops=%d", ephemeralDrops)
	}
}

func TestBeta14NativeLinkHistoryForwardMultiStepAndRedirect(t *testing.T) {
	t.Run("LinkBackForwardAndBlockedForwardPreservesStack", func(t *testing.T) {
		home := router.Route("home", router.Path[router.NoParams]())
		a := router.Route("a", router.Path[router.NoParams]().Lit("a"))
		b := router.Route("b", router.Path[router.NoParams]().Lit("b"))
		dirty := ui.NewSignal(false)
		var homeBlocker, bBlocker *router.Blocker

		tree, err := router.NewTree(
			router.Node(home, func(rc *plainContext) {
				homeBlocker = router.UseLeaveGuard(rc, dirty.Get)
				ui.Column().Children(func() {
					ui.Text("Home")
					ui.Link("GoA", "/a")
				})
			}),
			router.Node(a, func(*plainContext) {
				ui.Column().Children(func() {
					ui.Text("PageA")
					ui.Link("GoB", "/b")
				})
			}),
			router.Node(b, func(rc *plainContext) {
				bBlocker = router.UseLeaveGuard(rc, dirty.Get)
				ui.Text("PageB")
			}),
		)
		if err != nil {
			t.Fatal(err)
		}

		nav := router.NewNavigator(tree, router.WithTransition(ui.PageNone))
		tt := ui.NewTester(func() {
			ui.Column().Children(func() {
				ui.Row().Children(func() {
					ui.BackButton(nav.UIRouter())
					ui.ForwardButton(nav.UIRouter())
				})
				nav.View()
			})
		}, 320, 200)
		defer assertTesterClean(t, tt)

		// 1. ui.Link("/a") -> nav.Back() -> nav.Forward() succeeds without ErrUnknownHistory.
		if err := tt.Click("GoA"); err != nil {
			t.Fatal(err)
		}
		nav.Back()
		if nav.Location() != "/" || nav.LastError() != nil {
			t.Fatalf("nav.Back after ui.Link failed: loc=%q err=%v", nav.Location(), nav.LastError())
		}
		nav.Forward()
		if nav.Location() != "/a" || nav.LastError() != nil {
			t.Fatalf("nav.Forward after ui.Link failed: loc=%q err=%v", nav.Location(), nav.LastError())
		}

		// 2. Push /b via ui.Link, Go(-2) to /, block ForwardButton, Proceed() -> preserves /b in forward stack!
		if err := tt.Click("GoB"); err != nil {
			t.Fatal(err)
		}
		dirty.Set(true)
		nav.UIRouter().Go(-2)
		if !bBlocker.IsBlocked() || nav.Location() != "/b" {
			t.Fatalf("expected Go(-2) blocked on /b, blocked=%v loc=%q", bBlocker.IsBlocked(), nav.Location())
		}
		bBlocker.Proceed()
		tt.Frame()
		if nav.Location() != "/" || bBlocker.IsBlocked() {
			t.Fatalf("expected Go(-2) Proceed to land on /, got loc=%q blocked=%v", nav.Location(), bBlocker.IsBlocked())
		}
		if err := tt.Click("Forward"); err != nil {
			t.Fatal(err)
		}
		if !homeBlocker.IsBlocked() || nav.Location() != "/" {
			t.Fatalf("expected ForwardButton blocked on /, blocked=%v loc=%q", homeBlocker.IsBlocked(), nav.Location())
		}
		homeBlocker.Proceed()
		tt.Frame()
		if nav.Location() != "/a" || !nav.UIRouter().CanGoForward() {
			t.Fatalf("expected Forward Proceed to reach /a with /b still forward, loc=%q fwd=%v", nav.Location(), nav.UIRouter().CanGoForward())
		}
		nav.Forward()
		if nav.Location() != "/b" || nav.LastError() != nil {
			t.Fatalf("expected nav.Forward to reach /b, loc=%q err=%v", nav.Location(), nav.LastError())
		}
	})

	t.Run("PreAttachedUnknownBackDirtyLeaveGuardAndRedirect", func(t *testing.T) {
		redirectHome := false
		home := router.Route("home", router.Path[router.NoParams]()).
			WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
				if redirectHome {
					return router.Redirect(router.Route("login", router.Path[router.NoParams]().Lit("login")).Target())
				}
				return router.Allow()
			})
		login := router.Route("login", router.Path[router.NoParams]().Lit("login"))
		edit := router.Route("edit", router.Path[router.NoParams]().Lit("edit"))

		dirty := ui.NewSignal(true)
		var blocker *router.Blocker
		tree, err := router.NewTree(
			router.Node(home, func(*plainContext) { ui.Text("Home") }),
			router.Node(login, func(*plainContext) { ui.Text("Login") }),
			router.Node(edit, func(rc *plainContext) {
				blocker = router.UseLeaveGuard(rc, dirty.Get)
				ui.Text("Edit")
			}),
		)
		if err != nil {
			t.Fatal(err)
		}

		// Pre-populate ui.Router before Navigator attaches so back history is genuinely unknown.
		r := ui.NewRouter("/")
		r.Transition = ui.PageNone
		r.Push("/edit")
		nav := router.NewNavigator(tree, router.WithUIRouter(r))
		tt := ui.NewTester(func() {
			ui.Column().Children(func() {
				ui.BackButton(nav.UIRouter())
				nav.View()
			})
		}, 320, 200)
		defer assertTesterClean(t, tt)

		if err := tt.Click("Back"); err != nil {
			t.Fatal(err)
		}
		if !blocker.IsBlocked() || nav.Location() != "/edit" {
			t.Fatalf("expected unknown-back dirty LeaveGuard to block, blocked=%v loc=%q", blocker.IsBlocked(), nav.Location())
		}
		blocker.Reset()
		tt.Frame()
		if nav.Location() != "/edit" || blocker.IsBlocked() {
			t.Fatalf("expected Reset to stay on /edit, loc=%q blocked=%v", nav.Location(), blocker.IsBlocked())
		}

		// Also verify GuardRedirect on navNativeBack redirects to /login instead of calling uiRouter.Back().
		redirectHome = true
		dirty.Set(false)
		if err := tt.Click("Back"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if nav.Location() != "/login" || !tt.HasText("Login") {
			t.Fatalf("expected GuardRedirect on navNativeBack to land on /login, got loc=%q texts=%v", nav.Location(), tt.Texts())
		}
	})

	t.Run("PerRouteTransitionNoLeakAndNoKeepAliveMutation", func(t *testing.T) {
		detailAnim := &ui.Animation{Duration: 200 * time.Millisecond}
		home := router.Route("home", router.Path[router.NoParams]())
		detail := router.Route("detail", router.Path[router.NoParams]().Lit("detail")).
			WithTransition(ui.PageSlide).
			WithAnimation(detailAnim)
		other := router.Route("other", router.Path[router.NoParams]().Lit("other"))
		item := router.Route("item", router.IntPath("/item/:id")).
			WithTransition(ui.PageSlide).
			WithAnimation(detailAnim)

		var item1Route *ui.Route
		tree, err := router.NewTree(
			router.Node(home, func(*plainContext) {
				ui.Column().Children(func() {
					ui.Link("GoOther", "/other")
					ui.Link("GoItem1", "/item/1")
				})
			}),
			router.Node(detail, func(*plainContext) {
				ui.Link("GoOtherFromDetail", "/other")
			}),
			router.Node(other, func(*plainContext) { ui.Text("Other") }),
			router.Node(item, func(rc *router.Context[int, router.NoSearch]) {
				if rc.Params == 1 {
					item1Route = rc.UIRoute
				}
				ui.Textf("Item %d", rc.Params)
			}),
		)
		if err != nil {
			t.Fatal(err)
		}

		nav := router.NewNavigator(tree, router.WithTransition(ui.PageNone))
		tt := ui.NewTester(func() { nav.View() }, 320, 200)
		defer assertTesterClean(t, tt)

		nav.Push(detail.Target())
		tt.Advance(250 * time.Millisecond)
		if nav.UIRouter().Transition != ui.PageNone {
			t.Fatalf("expected uiRouter.Transition untouched (PageNone), got %v", nav.UIRouter().Transition)
		}
		if err := tt.Click("GoOtherFromDetail"); err != nil {
			t.Fatal(err)
		}
		if tt.Timers() != 0 {
			t.Fatalf("expected zero transition timers on /other after native ui.Link, got %d", tt.Timers())
		}

		// Cache /item/1 with route default Slide/200ms, then push /item/2 with WithNavTransition(PageFade).
		// /item/1's cached ui.Route must NOT be mutated; re-entering /item/1 via ui.Link must still slide for 200ms.
		nav.Push(item.To(1))
		tt.Advance(250 * time.Millisecond)
		if item1Route == nil {
			t.Fatal("missing item1Route")
		}
		nav.Push(item.To(2), router.WithNavTransition(ui.PageFade))
		tt.Advance(200 * time.Millisecond)
		nav.Push(home.Target())
		tt.Frame()
		if err := tt.Click("GoItem1"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(100 * time.Millisecond)
		if tt.Timers() == 0 {
			t.Fatal("expected cached /item/1 to retain its 200ms route Slide transition")
		}
		tt.Advance(150 * time.Millisecond)
	})

	t.Run("WithNavTransitionDoesNotAbortOnFrame1", func(t *testing.T) {
		home := router.Route("home", router.Path[router.NoParams]())
		other := router.Route("other", router.Path[router.NoParams]().Lit("other"))
		third := router.Route("third", router.Path[router.NoParams]().Lit("third"))

		tree, err := router.NewTree(
			router.Node(home, func(*plainContext) { ui.Text("Home") }),
			router.Node(other, func(*plainContext) { ui.Link("GoThird", "/third") }),
			router.Node(third, func(*plainContext) { ui.Text("Third") }),
		)
		if err != nil {
			t.Fatal(err)
		}

		nav := router.NewNavigator(tree, router.WithTransition(ui.PageNone))
		tt := ui.NewTester(func() { nav.View() }, 320, 200)
		defer assertTesterClean(t, tt)

		nav.Push(other.Target(),
			router.WithNavTransition(ui.PageSlide),
			router.WithNavAnimation(&ui.Animation{Duration: 200 * time.Millisecond}),
		)
		tt.Advance(50 * time.Millisecond)
		if tt.Timers() == 0 {
			t.Fatal("expected WithNavTransition on PageNone navigator to remain active at 50ms of 200ms slide")
		}
		tt.Advance(200 * time.Millisecond)
		if tt.Timers() != 0 {
			t.Fatalf("expected WithNavTransition to settle after 200ms, timers=%d", tt.Timers())
		}
		if nav.UIRouter().Transition != ui.PageNone {
			t.Fatalf("expected uiRouter.Transition restored to PageNone after settle, got %v", nav.UIRouter().Transition)
		}

		// Subsequent native ui.Link to a non-animated route must stay PageNone with 0 timers.
		if err := tt.Click("GoThird"); err != nil {
			t.Fatal(err)
		}
		if nav.UIRouter().Transition != ui.PageNone || tt.Timers() != 0 {
			t.Fatalf("expected native ui.Link to see PageNone and 0 timers, got transition=%v timers=%d", nav.UIRouter().Transition, tt.Timers())
		}
	})
}
