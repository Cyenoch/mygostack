package app

import (
	"context"
	"strings"
	"time"

	"github.com/Cyenoch/mygostack/action"
	"github.com/Cyenoch/mygostack/db"
	"github.com/Cyenoch/mygostack/db/persist"
	"github.com/Cyenoch/mygostack/query"
	"github.com/Cyenoch/mygostack/router"
	kit "github.com/Cyenoch/mygoui"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

// Options configures initial Site application state (for tests and previews).
type Options struct {
	InitialLocation  string
	Dark             *bool
	Accent           *kit.Accent
	MemoryPrefs      bool
	PrefsStore       *db.Store
	OpenPalette      bool
	SidebarCollapsed bool
}

// SiteState holds the mounted documentation site's services, router, and UI signals.
type SiteState struct {
	window           *ui.Context
	stack            *stackServices
	catalog          []*PackageEntry
	appearance       *kit.Appearance
	appearancePref   *ui.Signal[siteAppearancePrefs]
	appearanceStatus ui.Reader[db.Status]
	tree             *router.Tree
	nav              *router.Navigator
	sidebarSelected  *ui.Signal[string]
	sidebarQuery     *ui.Signal[string]
	sidebarWidth     *ui.Signal[float32]
	sidebarCollapsed *ui.Signal[bool]
	compactDrawer    *ui.Signal[bool]
	sectionOpen      map[string]*ui.Signal[bool]
	palette          *command.State
}

type stackServices struct {
	queries     *query.Client
	actions     *action.Registry
	prefs       *db.Store
	ownsPrefs   bool
	detachQuery func()
	closed      bool
}

func newStackServices(opts Options) *stackServices {
	var prefs *db.Store
	ownsPrefs := true
	switch {
	case opts.PrefsStore != nil:
		prefs = opts.PrefsStore
		ownsPrefs = false
	case opts.MemoryPrefs || mygo.CurrentWindow() == nil:
		prefs = persist.OpenMemory()
	default:
		var err error
		prefs, err = persist.OpenApp("mygostack-site")
		if err != nil {
			prefs = persist.OpenMemory()
		}
	}

	queries := query.NewClient()
	svc := &stackServices{
		queries:     queries,
		actions:     action.NewRegistry(),
		prefs:       prefs,
		ownsPrefs:   ownsPrefs,
		detachQuery: queries.AttachApp(),
	}
	ui.OnCleanup(svc.close)
	return svc
}

func (s *stackServices) close() {
	if s == nil || s.closed {
		return
	}
	s.closed = true
	if s.detachQuery != nil {
		s.detachQuery()
		s.detachQuery = nil
	}
	if s.queries != nil {
		s.queries.Close()
	}
	if s.ownsPrefs && s.prefs != nil {
		_ = s.prefs.Close(context.Background())
	}
}

const appearancePrefsKey = "appearance"

type siteAppearancePrefs struct {
	Theme  string `json:"theme"`
	Accent string `json:"accent"`
}

func (p siteAppearancePrefs) equal(other siteAppearancePrefs) bool { return p == other }

func themePrefName(dark bool) string {
	if dark {
		return "dark"
	}
	return "light"
}

func parseThemePref(v string) (dark, ok bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "dark":
		return true, true
	case "light":
		return false, true
	default:
		return false, false
	}
}

func parseAccentPref(v string) (kit.Accent, bool) {
	trimmed := strings.TrimSpace(v)
	for accent := kit.Neutral; accent <= kit.Rose; accent++ {
		if strings.EqualFold(trimmed, accent.String()) {
			return accent, true
		}
	}
	return kit.Neutral, false
}

func bindAppearancePrefs(window *ui.Context, store *db.Store, opts Options) (*kit.Appearance, *ui.Signal[siteAppearancePrefs], ui.Reader[db.Status]) {
	systemDark := false
	if theme := ui.Untrack(window.Theme); theme != nil && theme.Dark {
		systemDark = true
	}
	fallback := siteAppearancePrefs{
		Theme:  themePrefName(systemDark),
		Accent: kit.Violet.String(),
	}
	pref := db.Equal(siteAppearancePrefs.equal).Persist(
		store,
		appearancePrefsKey,
		fallback,
		db.Debounce(200*time.Millisecond),
	)
	status := db.UseStatus(store, appearancePrefsKey)

	loaded := pref.Peek()
	initialDark := systemDark
	if d, ok := parseThemePref(loaded.Theme); ok {
		initialDark = d
	}
	if opts.Dark != nil {
		initialDark = *opts.Dark
	}
	initialAccent := kit.Violet
	if a, ok := parseAccentPref(loaded.Accent); ok {
		initialAccent = a
	}
	if opts.Accent != nil {
		initialAccent = *opts.Accent
	}
	appearance := kit.NewAppearance(initialDark, initialAccent)

	var pendingDark *bool
	var pendingAccent *kit.Accent
	var hydrating bool

	applyPending := func() {
		if pendingDark == nil && pendingAccent == nil {
			return
		}
		cur := pref.Peek()
		changed := false
		if pendingDark != nil {
			want := themePrefName(*pendingDark)
			if curDark, ok := parseThemePref(cur.Theme); !ok || curDark != *pendingDark {
				cur.Theme = want
				changed = true
			}
			pendingDark = nil
		}
		if pendingAccent != nil {
			want := pendingAccent.String()
			if curAccent, ok := parseAccentPref(cur.Accent); !ok || curAccent != *pendingAccent {
				cur.Accent = want
				changed = true
			}
			pendingAccent = nil
		}
		if changed {
			pref.Set(cur)
		}
	}

	firstPref := true
	ui.Watch(pref.Get, func(p, _ siteAppearancePrefs) {
		if firstPref {
			firstPref = false
			return
		}
		hydrating = true
		defer func() { hydrating = false }()
		if opts.Dark == nil && pendingDark == nil {
			if d, ok := parseThemePref(p.Theme); ok && appearance.Dark.Peek() != d {
				appearance.Dark.Set(d)
			}
		}
		if opts.Accent == nil && pendingAccent == nil {
			if a, ok := parseAccentPref(p.Accent); ok && appearance.Accent.Peek() != a {
				appearance.Accent.Set(a)
			}
		}
	})

	firstStatus := true
	ui.Watch(status.Get, func(st, _ db.Status) {
		if firstStatus {
			firstStatus = false
			if st.State == db.Loading {
				return
			}
		}
		if st.State != db.Loading {
			applyPending()
		}
	})

	firstDark := true
	ui.Watch(appearance.Dark.Get, func(dark, _ bool) {
		if firstDark {
			firstDark = false
			return
		}
		if hydrating {
			return
		}
		if status.Peek().State == db.Loading {
			v := dark
			pendingDark = &v
			return
		}
		cur := pref.Peek()
		if curDark, ok := parseThemePref(cur.Theme); ok && curDark == dark {
			return
		}
		cur.Theme = themePrefName(dark)
		pref.Set(cur)
	})

	firstAccent := true
	ui.Watch(appearance.Accent.Get, func(accent, _ kit.Accent) {
		if firstAccent {
			firstAccent = false
			return
		}
		if hydrating {
			return
		}
		if status.Peek().State == db.Loading {
			v := accent
			pendingAccent = &v
			return
		}
		cur := pref.Peek()
		if curAccent, ok := parseAccentPref(cur.Accent); ok && curAccent == accent {
			return
		}
		cur.Accent = accent.String()
		pref.Set(cur)
	})

	ui.OnCleanup(applyPending)
	return appearance, pref, status
}

// View mounts the default MyGo Stack documentation & playground app.
func View() {
	viewWith(Options{})
}

// ViewWith mounts the MyGo Stack site with custom test/preview options.
func ViewWith(opts Options) *SiteState {
	opts.MemoryPrefs = true
	return viewWith(opts)
}

func viewWith(opts Options) *SiteState {
	window := ui.Current()
	stack := newStackServices(opts)
	catalog := buildPackageCatalog()

	appearance, appearancePref, appearanceStatus := bindAppearancePrefs(window, stack.prefs, opts)

	initialLoc := opts.InitialLocation
	if initialLoc == "" {
		initialLoc = "/"
	}

	palette := command.NewState()
	palette.Placeholder = "Search packages, playgrounds, or actions..."
	if opts.OpenPalette {
		palette.Open = ui.NewSignal(true)
	}

	state := &SiteState{
		window:           window,
		stack:            stack,
		catalog:          catalog,
		appearance:       appearance,
		appearancePref:   appearancePref,
		appearanceStatus: appearanceStatus,
		sidebarSelected:  ui.NewSignal(initialLoc),
		sidebarQuery:     ui.NewSignal(""),
		sidebarWidth:     ui.NewSignal[float32](246),
		sidebarCollapsed: ui.NewSignal(opts.SidebarCollapsed),
		compactDrawer:    ui.NewSignal(false),
		sectionOpen: map[string]*ui.Signal[bool]{
			"sec-overview": ui.NewSignal(true),
			"sec-triad":    ui.NewSignal(true),
			"sec-data":     ui.NewSignal(true),
			"sec-dx":       ui.NewSignal(true),
		},
		palette: palette,
	}

	tree, err := buildRouterTree(state)
	if err != nil {
		panic(err)
	}
	state.tree = tree
	state.nav = router.NewNavigator(
		tree,
		router.WithInitialLocation(initialLoc),
		router.WithTransition(ui.PageFade),
	)
	ui.OnCleanup(state.nav.Close)

	syncingRoute := false
	ui.Watch(state.nav.PathReader().Get, func(path, _ string) {
		state.compactDrawer.Set(false)
		state.palette.Open.Set(false)
		if state.sidebarSelected.Peek() != path {
			syncingRoute = true
			state.sidebarSelected.Set(path)
			syncingRoute = false
		}
	})
	ui.Watch(state.sidebarSelected.Get, func(path, _ string) {
		if syncingRoute || path == "" {
			return
		}
		if state.nav.PathReader().Peek() != path {
			navigateByPath(state.nav, path)
		}
		state.compactDrawer.Set(false)
	})

	winSize := window.Size()
	isCompact := func() bool { return winSize.Get().Width < 1024 }
	sidebarHidden := func() bool { return isCompact() || state.sidebarCollapsed.Get() }

	ui.Watch(isCompact, func(compact, _ bool) {
		if !compact && state.compactDrawer.Peek() {
			state.compactDrawer.Set(false)
		}
	})

	mountSiteActions(state)

	kit.KitProvider(state.appearance, func() {
		renderTopBar(state)

		kit.SplitPane(state.sidebarWidth, kit.SplitOptions{
			Limits:    ui.SplitLimits{FirstMin: 210, FirstMax: 300, SecondMin: 340},
			Collapsed: sidebarHidden,
			Style:     []s.Attr{s.Grow(1), s.MinHeight(0)},
		}, func() {
			ui.Show(func() bool { return !isCompact() }, func() { renderSidebar(state, false) })
		}, func() {
			state.nav.View()
		})

		ui.Show(isCompact, func() {
			kit.Drawer(state.compactDrawer, kit.ModalOptions{
				Side:  kit.DrawerLeft,
				Label: "Package directory",
				Style: []s.Attr{s.Padding(0), s.Width(280), s.Overflow(s.Clip)},
			}, func() {
				renderSidebar(state, true)
			})
		})

		kit.ActionPalette(state.palette, stack.actions, kit.ActionPaletteOptions{Toggle: paletteAction})
		kit.ToastStack(kit.ToastOptions{})
	})

	return state
}
