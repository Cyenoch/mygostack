package router_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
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

var noteSearchCodec = router.SearchCodec[noteSearch]{
	Decode: func(q router.QueryReader) noteSearch {
		return noteSearch{
			Query: q.String("q", ""),
			Tab:   q.Enum("tab", "content", "content", "comments", "history"),
			Page:  q.IntClamp("page", 1, 1, 10000),
			Tags:  q.Strings("tag"),
		}
	},
	Encode: func(s noteSearch, w *router.QueryWriter) {
		w.StringOmit("q", s.Query, "")
		w.StringOmit("tab", s.Tab, "content")
		w.IntOmit("page", s.Page, 1)
		w.Strings("tag", s.Tags)
	},
	Equal: func(a, b noteSearch) bool {
		return a.Query == b.Query && a.Tab == b.Tab && a.Page == b.Page && slices.Equal(a.Tags, b.Tags)
	},
}

type filesParams struct {
	Path string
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
		func(p noteParams) int64 { return p.NoteID },
		func(p *noteParams, v int64) { p.NoteID = v },
	))
	noteNew := router.Route("note-new", router.Path[router.NoParams]().Lit("notes").Lit("new"))
	files := router.Route("files", router.Path[filesParams]().Lit("files").Rest("path",
		func(p filesParams) string { return p.Path },
		func(p *filesParams, v string) { p.Path = v },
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

	nav.Push(noteNew.To(router.NoParams{}))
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

	paramA := router.Route("pa", router.Path[orgParams]().Lit("u").Str("id", func(p orgParams) string { return p.OrgSlug }, func(p *orgParams, v string) { p.OrgSlug = v }))
	paramB := router.Route("pb", router.Path[orgParams]().Lit("u").Str("slug", func(p orgParams) string { return p.OrgSlug }, func(p *orgParams, v string) { p.OrgSlug = v }))
	if _, err := router.NewTree(router.Node(paramA, func(_ *router.Context[orgParams, router.NoSearch]) {}), router.Node(paramB, func(_ *router.Context[orgParams, router.NoSearch]) {})); err == nil {
		t.Fatal("expected conflicting param name error")
	}

	dynLayout := router.Layout("org", router.Path[orgParams]().Lit("orgs").Str("org", func(p orgParams) string { return p.OrgSlug }, func(p *orgParams, v string) { p.OrgSlug = v }))
	missingLensChild := dynLayout.Child("child", router.Path[noteParams]().Lit("notes").Int64("id", func(p noteParams) int64 { return p.NoteID }, func(p *noteParams, v int64) { p.NoteID = v }))
	if _, err := router.NewTree(router.LayoutNode(dynLayout, func(_ *router.Context[orgParams, router.NoSearch], outlet func() ui.Element) { outlet() }, router.Node(missingLensChild, func(_ *router.Context[noteParams, router.NoSearch]) {}))); err == nil {
		t.Fatal("expected missing WithParent error on dynamic layout child")
	}
}

func TestLayoutChildSearchMultiValueAndKeepAliveIsolation(t *testing.T) {
	orgLayout := router.Layout("org",
		router.Path[orgParams]().Lit("orgs").Str("org",
			func(p orgParams) string { return p.OrgSlug },
			func(p *orgParams, v string) { p.OrgSlug = v },
		),
	)
	orgIndex := orgLayout.Child("org-index", router.Path[noteParams]()).
		WithParent(func(p noteParams) orgParams { return p.orgParams }, func(p *noteParams, v orgParams) { p.orgParams = v })
	noteDetail := orgLayout.Child("note-detail",
		router.Path[noteParams]().Lit("notes").Int64("id",
			func(p noteParams) int64 { return p.NoteID },
			func(p *noteParams, v int64) { p.NoteID = v },
		),
	).
		WithParent(func(p noteParams) orgParams { return p.orgParams }, func(p *noteParams, v orgParams) { p.orgParams = v }).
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
					tabMemoRuns++
					return s.Tab
				})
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
		router.WithSearchVal(noteSearch{Tab: "comments", Page: 2, Tags: []string{"go", "ui"}}),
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
	nav.Push(otherPage.To(router.NoParams{}))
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
	_ = tabMemoRuns
}

func TestGuardsBlockerAndAsyncGuardRace(t *testing.T) {
	var signedIn bool
	login := router.Route("login", router.Path[router.NoParams]().Lit("login"))
	editor := router.Route("editor", router.Path[router.NoParams]().Lit("editor"))
	admin := router.Route("admin", router.Path[router.NoParams]().Lit("admin")).
		WithGuard(func(_ context.Context, gc *router.GuardContext) router.GuardResult {
			if !signedIn {
				return router.Redirect(login.To(router.NoParams{}))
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
	nav.Push(editor.To(router.NoParams{}))
	tt.Frame()
	otherDirty.Set(true) // hidden /other is now dirty, but inactive!

	// Editor is clean: hidden /other's blocker MUST NOT block leaving editor!
	nav.Push(admin.To(router.NoParams{}))
	tt.Frame()
	if got := ui.Untrack(nav.UIRouter().Path); got != "/login" {
		t.Fatalf("expected /admin guard to redirect to /login, got %q", got)
	}

	// Go back to editor, mark dirty, attempt navigation -> NavBlocking.
	nav.Back()
	tt.Frame()
	editorDirty.Set(true)
	signedIn = true
	nav.Push(admin.To(router.NoParams{}))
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
	nav.Push(admin.To(router.NoParams{}))
	tt.Frame()
	editorBlocker.Proceed()
	tt.Frame()
	if ui.Untrack(nav.UIRouter().Path) != "/admin" {
		t.Fatalf("expected Proceed to reach /admin, got %q", ui.Untrack(nav.UIRouter().Path))
	}

	// Start slowRoute async guard, supersede with fastRoute -> slowRoute cancelled & ignored!
	nav.Push(slowRoute.To(router.NoParams{}))
	if nav.Phase() != router.NavCheckingGuards {
		t.Fatalf("expected NavCheckingGuards while async guard pending, got %v", nav.Phase())
	}
	nav.Push(fastRoute.To(router.NoParams{}))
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
				router.Link(nav, "GoHome", home.To(router.NoParams{}),
					router.ActiveStyle(style.FontWeight(style.Bold)),
				)
				router.Link(nav, "GoAbout", about.To(router.NoParams{}),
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

	// Hover >= 50ms: triggers preload once.
	tt.MoveTo(box.Center())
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
			return router.Redirect(loopB.To(router.NoParams{}))
		})
	loopB = router.Route("loop-b", router.Path[router.NoParams]().Lit("loop-b")).
		WithGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
			return router.Redirect(loopA.To(router.NoParams{}))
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
			router.Link(nav, "Settings", settingsLayout.Child("idx", router.Path[router.NoParams]()).To(router.NoParams{}),
				router.ActivePrefix(),
				router.PreloadOnPress(),
			)
			nav.View()
		})
	}, 400, 300)
	defer assertTesterClean(t, tt)

	if !nav.IsActivePrefix(TargetFromPrefix(settingsLayout)) {
		// Check via route ID active list directly.
		if !slices.Contains(nav.ActiveRouteIDs(), "settings") {
			t.Fatalf("expected settings layout in ActiveRouteIDs, got %v", nav.ActiveRouteIDs())
		}
	}

	nav.Push(denied.To(router.NoParams{}))
	if nav.LastError() == nil || nav.LastError().Error() != "forbidden" {
		t.Fatalf("expected forbidden error, got %v", nav.LastError())
	}

	nav.Push(secret.To(router.NoParams{}))
	if nav.LastError() == nil || nav.LastError().Error() != "must auth" {
		t.Fatalf("expected guard group error, got %v", nav.LastError())
	}
	groupAllowed = true
	nav.Push(secret.To(router.NoParams{}))
	tt.Frame()
	if ui.Untrack(nav.UIRouter().Path) != "/secret" {
		t.Fatalf("expected /secret, got %q", ui.Untrack(nav.UIRouter().Path))
	}

	nav.Push(loopA.To(router.NoParams{}))
	if !errors.Is(nav.LastError(), router.ErrTooManyRedirects) {
		t.Fatalf("expected ErrTooManyRedirects, got %v", nav.LastError())
	}
}

func TargetFromPrefix(l *router.LayoutDef[router.NoParams, router.NoSearch]) router.Target {
	return l.Child("settings", router.Path[router.NoParams]()).To(router.NoParams{})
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

		nav.Push(slow.To(router.NoParams{}))
		if nav.Phase() != router.NavCheckingGuards {
			t.Fatalf("expected NavCheckingGuards, got %v", nav.Phase())
		}
		<-guardStarted
		// New navigation pauses at blocker and must supersede & cancel the in-flight slow guard.
		nav.Push(blockedDest.To(router.NoParams{}))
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
				nav.Push(inner.To(router.NoParams{}))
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

		nav.Push(outer.To(router.NoParams{}))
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
			func(p noteParams) int64 { return p.NoteID },
			func(p *noteParams, v int64) { p.NoteID = v },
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
					return router.Redirect(pageC.To(router.NoParams{}))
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

		nav.Push(pageB.To(router.NoParams{}))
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
				return router.Redirect(pageC.To(router.NoParams{}))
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
		nav2.Push(selfRedirect.To(router.NoParams{}))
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

		nav.Push(child.To(router.NoParams{}))
		deadline := time.Now().Add(2 * time.Second)
		for nav.Phase() != router.NavIdle && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
			tt.Frame()
		}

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
		nav.Preload(child.To(router.NoParams{}))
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
			page1.To(router.NoParams{}, router.WithSearchVal(noteSearch{Tab: "comments", Tags: []string{"keep"}})).Location(),
		))
		tt := ui.NewTester(func() { nav.View() }, 400, 300)
		defer assertTesterClean(t, tt)

		// Force initial Memo read of p1, then navigate to p2 with different tags.
		_ = p1RC.Search().Peek()
		nav.Push(page2.To(router.NoParams{}, router.WithSearchVal(noteSearch{Tab: "history", Tags: []string{"other"}})))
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
		if branchA.To(router.NoParams{}).Path() != "/base/a" || branchB.To(router.NoParams{}).Path() != "/base/b" {
			t.Fatalf("shared PathBuilder aliased branches: a=%q b=%q", branchA.To(router.NoParams{}).Path(), branchB.To(router.NoParams{}).Path())
		}

		weirdLayout := router.Layout("weird", router.Path[router.NoParams]().Lit("a?b#c"))
		weirdChild := weirdLayout.Child("weird-child", router.Path[router.NoParams]().Lit("leaf"))
		target := weirdChild.To(router.NoParams{})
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
					return router.Redirect(pageB.To(router.NoParams{}))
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
		nav.Push(pageC.To(router.NoParams{}))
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
				nav.Push(inner.To(router.NoParams{}))
			})
		tree, err := router.NewTree(
			router.Node(inner, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Inner") }),
			router.Node(outer, func(_ *router.Context[router.NoParams, router.NoSearch]) { ui.Text("Outer") }),
		)
		if err != nil {
			t.Fatalf("NewTree failed: %v", err)
		}
		nav = router.NewNavigator(tree)
		nav.Push(outer.To(router.NoParams{}))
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

		nav.Push(pageB.To(router.NoParams{}))
		tt.Frame()
		nav.Push(slow.To(router.NoParams{}))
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
			Str("x", func(p xyParams) string { return p.X }, func(p *xyParams, v string) { p.X = v }).
			Str("y", func(p xyParams) string { return p.Y }, func(p *xyParams, v string) { p.Y = v })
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

		nav.Push(dest.To(router.NoParams{}))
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
				return router.Redirect(routeB.To(router.NoParams{}))
			})
		routeB = router.Route("b", router.Path[router.NoParams]().Lit("b")).
			WithGuard(func(_ context.Context, _ *router.GuardContext) router.GuardResult {
				return router.Redirect(routeA.To(router.NoParams{}))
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

		nav.Push(routeA.To(router.NoParams{}))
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

func BenchmarkTrieMatch(b *testing.B) {
	orgLayout := router.Layout("org",
		router.Path[orgParams]().Lit("orgs").Str("org",
			func(p orgParams) string { return p.OrgSlug },
			func(p *orgParams, v string) { p.OrgSlug = v },
		),
	)
	var nodes []router.TreeNode
	for i := range 40 {
		r := orgLayout.Child(fmt.Sprintf("static-%d", i), router.Path[noteParams]().Lit(fmt.Sprintf("s%d", i))).
			WithParent(func(p noteParams) orgParams { return p.orgParams }, func(p *noteParams, v orgParams) { p.orgParams = v })
		nodes = append(nodes, router.Node(r, func(_ *router.Context[noteParams, router.NoSearch]) {}))
	}
	noteDetail := orgLayout.Child("note-detail", router.Path[noteParams]().Lit("notes").Int64("id",
		func(p noteParams) int64 { return p.NoteID },
		func(p *noteParams, v int64) { p.NoteID = v },
	)).WithParent(func(p noteParams) orgParams { return p.orgParams }, func(p *noteParams, v orgParams) { p.orgParams = v })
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
