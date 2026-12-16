package app

import (
	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/egoist/mygo/ui"
)

// PackageLayer groups packages into the three architectural layers of MyGo Stack.
type PackageLayer string

const (
	LayerCoreTriad PackageLayer = "Core App Triad"
	LayerLocalData PackageLayer = "Local Data & Persistence"
	LayerDX        PackageLayer = "Headless DX"
)

// PackageEntry defines documentation metadata, dual code samples, and the
// live playground renderer for one MyGo Stack package.
type PackageEntry struct {
	Slug             string
	Title            string
	ImportPath       string
	Layer            PackageLayer
	Icon             *ui.SVG
	Capability       string
	Tagline          string
	Summary          string
	Keywords         string
	Highlights       []string
	NativeCode       string
	MyGoUICode       string
	RenderPlayground func(state *SiteState, slug string)
}

// buildPackageCatalog returns the ordered registry of all 12 MyGo Stack packages.
func buildPackageCatalog() []*PackageEntry {
	return []*PackageEntry{
		{
			Slug:       "query",
			Title:      "query",
			ImportPath: "github.com/Cyenoch/mygostack/query",
			Layer:      LayerCoreTriad,
			Icon:       lucide.RefreshCw(),
			Capability: "Singleflight · SWR",
			Tagline:    "Share requests and roll back optimistic updates.",
			Summary:    "Typed query families with tag/predicate invalidation, KeepPreviousData placeholders, offline pausing, and atomic SetDataRollback mutations.",
			Keywords:   "query cache singleflight swr invalidation tag optimistic mutation offline refetch",
			Highlights: []string{
				"Ref-counted singleflight dedupes concurrent fetches across widgets",
				"3-slot View (Loading / Error / Content) without unmounting SWR data",
				"UseMutation with generation-safe SetDataRollback",
				"Keep-Alive activity gating via client.WithActive(rc.Active())",
			},
			RenderPlayground: func(state *SiteState, _ string) { renderQueryPlayground(state) },
			NativeCode: `var repoTag = query.NewTag[string]("repo")

var repoDef = query.Define(query.Spec[string, Repo]{
    Name:      "repo",
    StaleTime: 30 * time.Second,
    Tags:      func(id string) []query.Tag { return []query.Tag{repoTag.Of(id)} },
    Fetch:     fetchRepo,
}).WithPlaceholder(func() Repo { return Repo{Name: "Loading..."} })

// Inside a native MyGo view:
res := query.UseKey(client, repoDef, "mygostack", query.KeepPreviousData())
res.View(query.Render[Repo]{
    Loading: func() { ui.Text("Loading...") },
    Error:   func(err error, retry func()) { ui.Button("Retry").OnClick(retry) },
    Content: func(data ui.Reader[Repo]) ui.Element {
        return ui.Text(func() string {
            r := data.Get()
            return fmt.Sprintf("%s (%d stars)", r.Name, r.Stars)
        })
    },
})`,
			MyGoUICode: `res := query.UseKey(client.WithActive(rc.Active()), repoDef, "mygostack", query.KeepPreviousData())

starMut := query.UseMutation(client, toggleStar).
    OnMutate(func(next Repo) (func(), error) {
        return client.SetDataRollback(repoDef, next.Name, next), nil
    }).
    OnSuccess(func(_ Repo, next Repo) {
        client.InvalidateTag(repoTag.Of(next.Name))
    })

res.View(query.Render[Repo]{
    Loading: func() { kit.Skeleton(s.Height(48)) },
    Error: func(err error, retry func()) {
        kit.Alert("Fetch failed", kit.NoticeOptions{Description: err.Error(), Tone: kit.ErrorTone})
        kit.Button("Retry", kit.ButtonOptions{}).OnClick(retry)
    },
    Content: func(data ui.Reader[Repo]) ui.Element {
        return kit.StatCard("Stars", func() string {
            return fmt.Sprint(data.Get().Stars)
        }, kit.StatOptions{})
    },
})`,
		},
		{
			Slug:       "form",
			Title:      "form",
			ImportPath: "github.com/Cyenoch/mygostack/form",
			Layer:      LayerCoreTriad,
			Icon:       lucide.FileCheck2(),
			Capability: "9 validators",
			Tagline:    "Validate typed fields and cancel stale checks.",
			Summary:    "Construct forms and fields without ui.Current(), bind lazily via FormField or BoundField, cancel in-flight async checks via Scope.ActiveWhen, and map 422 errors.",
			Keywords:   "form validation field scope async trimmed email match submit usesubmit fielderrors",
			Highlights: []string{
				"Pure windowless construction safe in headless unit tests",
				"9 zero-reflection validators: Trimmed, Required, Email, URL, MinLen, MaxLen, Range, MatchField, All",
				"Scope.ActiveWhen cancels in-flight async validators immediately on disable",
				"UseSubmit + FieldErrors error interface mapping on 422 responses",
			},
			RenderPlayground: func(state *SiteState, _ string) { renderFormPlayground(state) },
			NativeCode: `f := form.New(form.FormOptions{AutoRebase: true})

email := form.NewField(f, "").
    WithName("email").
    WithValidate(form.Trimmed(form.Required("Required"), form.Email("Invalid email")))

billing := f.Scope("billing")
billing.ActiveWhen(needsBilling.Get)
vat := form.NewField(billing, "").
    WithName("vat").
    WithAsyncValidate(verifyVAT, 150*time.Millisecond)

submit := f.UseSubmit(func() func(context.Context) error {
    payload := Signup{Email: email.Peek(), VAT: vat.Peek()}
    return func(ctx context.Context) error { return api.Signup(ctx, payload) }
})

ui.Form(func() {
    form.FormField(email, "Email", func(sig *ui.Signal[string]) { ui.TextInput(sig) })
    ui.Show(needsBilling.Get, func() {
        form.FormField(vat, "VAT ID", func(sig *ui.Signal[string]) { ui.TextInput(sig) })
    })
    ui.Button("Submit").OnClick(func() { go func() { _ = submit(context.Background()) }() })
})`,
			MyGoUICode: `submit := f.UseSubmit(func() func(context.Context) error {
    payload := Profile{Handle: handle.Peek(), Email: email.Peek(), VAT: vat.Peek()}
    return func(ctx context.Context) error { return saveProfile(ctx, payload) }
})

ui.Column().BaseStyle(s.Gap(12)).Children(func() {
    kit.BoundField("Handle", handle, "Checked asynchronously", func(sig *ui.Signal[string]) {
        kit.TextInput(sig, kit.InputOptions{Placeholder: "e.g. gopher"})
    })
    kit.BoundField("Email", email, "", func(sig *ui.Signal[string]) {
        kit.TextInput(sig, kit.InputOptions{Placeholder: "dev@company.com"})
    })
    kit.ConfirmMorph("Save Profile", submit, kit.ConfirmMorphOptions{
        Prompt:       "Submit form?",
        ConfirmLabel: "Submit",
    })
})`,
		},
		{
			Slug:       "router",
			Title:      "router",
			ImportPath: "github.com/Cyenoch/mygostack/router",
			Layer:      LayerCoreTriad,
			Icon:       lucide.Route(),
			Capability: "Typed URLs",
			Tagline:    "Encode search params and guard navigation.",
			Summary:    "Pointer-projected Path[P] and Search[S] codecs layered on ui.Router with Static > Param > Rest trie matching, NavPhase FSM, and Link hover preload.",
			Keywords:   "router route search codec params layout guard blocker keepalive link preload",
			Highlights: []string{
				"Zero-reflection pointer lenses plus StringPath/IntPath/Int64Path shorthands",
				"Normalized SearchCodec[S] with Enum, StrNorm, StrCSV, and StringsCSV",
				"Explicit NavPhase FSM with GuardGroup, UseLeaveGuard, and UseBlocker",
				"50ms hover-intent preloading via router.Link(..., router.PreloadIntent())",
			},
			RenderPlayground: func(state *SiteState, _ string) { renderRouterPlayground(state) },
			NativeCode: `var noteSearch = router.Search[NoteSearch]().
    Enum("tab", func(s *NoteSearch) *string { return &s.Tab }, "view", "edit")

var noteRoute = router.RouteWithSearch("note", router.IntPath("/notes/:id"), noteSearch)

tree, err := router.NewTree(
    router.Node(noteRoute, func(rc *router.Context[int, NoteSearch]) {
        tab := rc.Select(func(s NoteSearch) string { return s.Tab })
        ui.Text(func() string { return fmt.Sprintf("Note #%d (%s)", rc.Params, tab.Get()) })
    }),
)
nav := router.NewNavigator(tree, router.WithTransition(ui.PageFade))
router.Link(nav, "Open Note #42", noteRoute.To(42), router.PreloadIntent())`,
			MyGoUICode: `kit.TitleBar(kit.TitleBarOptions{
    Leading: func() {
        router.Link(nav, "Overview", homeRoute.Target())
        router.Link(nav, "Notes", noteRoute.To(42, router.WithSearch(NoteSearch{Tab: "edit"})))
    },
})
nav.View()`,
		},
		{
			Slug:       "db",
			Title:      "db",
			ImportPath: "github.com/Cyenoch/mygostack/db",
			Layer:      LayerLocalData,
			Icon:       lucide.Database(),
			Capability: "Atomic writes",
			Tagline:    "Keep local queries in sync across transactions.",
			Summary:    "Zero-SQLite-pollution local state: immutable Collection[K, T] snapshots, typed Hub invalidation, cross-platform Persist[T], and optional db/sqltx.",
			Keywords:   "db collection hub uselive persist openapp openmemory sqltx preferences storage",
			Highlights: []string{
				"Zero database/sql or SQLite imports in db and db/persist (WASM-safe)",
				"Cross-platform persist.OpenApp storing JSON prefs in UserConfigDir or localStorage",
				"Insertion-ordered Collection[K, T] with optimistic Batch transactions",
				"db/sqltx.Tx publishes db.Changes only after SQL commit succeeds",
			},
			RenderPlayground: func(state *SiteState, _ string) { renderDBPlayground(state) },
			NativeCode: `store, err := persist.OpenApp("myapp")
if err != nil {
    store = persist.OpenMemory()
}
theme := db.Persist(store, "theme", "light", db.Debounce(200*time.Millisecond))

todos := db.NewCollection(func(t Todo) int64 { return t.ID })
live := db.UseLive(todos.Hub(), selectedID.Get, todos.Table().Row,
    func(_ context.Context, id int64) (Todo, error) {
        t, _ := todos.Get(id)
        return t, nil
    },
)
ui.Text(func() string { return live.Get().Value.Title + " · " + theme.Get() })`,
			MyGoUICode: `prefs := db.Equal(AppPrefs.Equal).Persist(store, "prefs", defaultPrefs, db.Debounce(200*time.Millisecond))
status := db.UseStatus(store, "prefs")

ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
    kit.ThemeSwitch(appearance, kit.Override{})
    kit.Badge(func() string {
        return fmt.Sprintf("Rev %d", status.Get().Revision)
    }, kit.Override{})
})`,
		},
		{
			Slug:       "ai",
			Title:      "ai",
			ImportPath: "github.com/Cyenoch/mygostack/ai",
			Layer:      LayerDX,
			Icon:       lucide.Sparkles(),
			Capability: "120fps · Tool approvals",
			Tagline:    "Stream multi-part chats and gate client tools without remounts.",
			Summary:    "Two-lane 120fps streaming (comparable CommittedRefs + frame-coalesced ActiveSlots), pure io.Reader SSE/NDJSON framers, typed DefineTool approval loops, UseStructured decoding, and Snapshot persistence.",
			Keywords:   "ai chat stream sse ndjson tool approval reasoning agent structured snapshot hydrate",
			Highlights: []string{
				"Two-lane 120fps streaming: 0 CommittedRefs updates and 0 reflect.DeepEqual calls per token",
				"Explicit 7-phase ChatStatus state machine with generation-fenced Stop, Reload, and Edit",
				"Typed DefineTool[In, Out] with human-in-the-loop RequireApproval and //mygostack:tool schemas",
				"Pure io.Reader ReadSSE and ReadNDJSON framers (>64 KiB safe, ErrStreamTruncated detection, WASM-clean)",
			},
			RenderPlayground: func(state *SiteState, _ string) { renderAIPlayground(state) },
			NativeCode: `//mygostack:tool name=apply_patch
type PatchInput struct {
    Service  string ` + "`json:\"service\" tool:\"desc=Target service\"`" + `
    Strategy string ` + "`json:\"strategy\" tool:\"enum=canary|rolling\"`" + `
}

patchTool := ai.DefineTool(ai.ToolSpec[PatchInput, string]{
    Approval: ai.RequireApproval, // schema & name auto-discovered from //mygostack:tool
    Execute:  applyServicePatch,
})

chat := ai.UseChat(ai.TransportFunc(func(ctx context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
    return ai.DecodeSSEEvents(ai.ReadSSE(ctx, openSSEStream(ctx, req)))
}), ai.SessionOptions{Model: "hydrogen-4", Tools: []ai.Tool{patchTool}})

// Committed lane: 0 emissions while tokens stream
ui.For(chat.CommittedRefs().Get, ai.MessageRef.Key, func(ref ai.MessageRef) {
    msg, _ := chat.Message(ref.ID)
    ui.Text(msg.Text())
})
// Active lane: frame-coalesced 120fps leaf updates
ui.Show(chat.HasActive, func() {
    ui.Text(chat.StreamingText().Get)
})`,
			MyGoUICode: `snapSig := db.Equal(ai.Snapshot.Equal).Persist(store, "chat:main", ai.Snapshot{}, db.Debounce(250*time.Millisecond))
chat := ai.UseChat(sseTransport, ai.SessionOptions{
    Model: "hydrogen-4",
    Tools: []ai.Tool{metricsTool, patchTool},
}, ai.WithStateSignal(snapSig))

report := ai.UseStructured[IncidentReport](chat)

kit.Surface(func() {
    ui.For(chat.PendingApprovals().Get, func(a ai.ApprovalRequest) string { return a.CallID }, func(a ai.ApprovalRequest) {
        ui.Row().BaseStyle(s.Gap(8), s.Align(s.Center)).Children(func() {
            kit.BadgeWith(a.ToolName, kit.BadgeOptions{Tone: kit.BadgeWarning, Pill: true})
            kit.Button("Approve", kit.ButtonOptions{Variant: kit.Primary, Size: kit.Small}).
                OnClick(func() { _ = chat.ApproveTool(a.CallID) })
            kit.Button("Deny", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
                OnClick(func() { _ = chat.DenyTool(a.CallID, "Rejected by operator") })
        })
    })
    ui.Show(func() bool { return report.Get().Phase == ai.StructuredReady }, func() {
        kit.BadgeWith(func() string { return report.Get().Value.Summary }, kit.BadgeOptions{Tone: kit.BadgeSuccess})
    })
})`,
		},
		{
			Slug:       "fsm",
			Title:      "fsm",
			ImportPath: "github.com/Cyenoch/mygostack/fsm",
			Layer:      LayerDX,
			Icon:       lucide.GitBranch(),
			Capability: "State graph",
			Tagline:    "Cancel work on state transitions.",
			Summary:    "Build-time validated state transitions with automatic context.Context and timer cancellation on exit, Gen guards against stale async completions, and Mermaid export.",
			Keywords:   "fsm state machine enum context cancel run after gen guard mermaid",
			Highlights: []string{
				"Build() validates undeclared targets and duplicate unguarded edges upfront",
				"Leaving a state cancels its context.Context and After() timer before OnExit",
				"Transition.Run / Machine.Run drop stale results automatically on exit",
				"Reactive State(), O(1) Is(s) selector, and guard-aware Can(ev)",
			},
			RenderPlayground: func(state *SiteState, _ string) { renderFSMPlayground(state) },
			NativeCode: `b := fsm.New[deployState, deployEvent](stDraft)
b.State(stDraft).On(evValidate, stValidating)
b.State(stValidating).
    OnEnter(func(_ context.Context, tr fsm.Transition[deployState, deployEvent]) {
        tr.Run(func(ctx context.Context) deployEvent {
            if err := runPreflight(ctx); err != nil {
                return evFail
            }
            return evPass
        })
    }).
    On(evPass, stConfirm).
    On(evFail, stFailed).
    On(evBack, stDraft) // cancels ctx immediately!

m := fsm.UseMachine(b.MustBuild())
ui.Button("Validate").Disabled(func() bool { return !m.Can(evValidate) }).
    OnClick(func() { _ = m.Send(evValidate) })`,
			MyGoUICode: `ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
    kit.BadgeWith(func() string { return m.Current().String() }, kit.BadgeOptions{
        Tone: kit.BadgeInfo,
        Pill: true,
    })
    kit.Button("Validate", kit.ButtonOptions{Variant: kit.Primary}).
        Disabled(func() bool { return !m.Can(evValidate) }).
        OnClick(func() { _ = m.Send(evValidate) })
    kit.Button("Cancel", kit.ButtonOptions{Variant: kit.Ghost}).
        Disabled(func() bool { return !m.Can(evBack) }).
        OnClick(func() { _ = m.Send(evBack) })
})`,
		},
		{
			Slug:       "action",
			Title:      "action",
			ImportPath: "github.com/Cyenoch/mygostack/action",
			Layer:      LayerDX,
			Icon:       lucide.Command(),
			Capability: "IME-safe",
			Tagline:    "Resolve keyboard shortcut conflicts.",
			Summary:    "Define commands once to drive command palettes, menus, toolbars, conflict inspection, dynamic overrides, keycap parts, held-key hints, multi-step recording, and IME composition guards.",
			Keywords:   "action command registry shortcut chord conflict scope menu palette ime overlay held keys hints recorder overrides parts keyup",
			Highlights: []string{
				"Single Spec drives CommandItems(), FillMenu(), Binding(), CheatSheet(), and TriggerKeyUp / RequireReset",
				"HeldKeys(), HeldModifiers(), IsKeyHeld(), and hold-to-reveal HintMatching hints with deterministic delay",
				"JSON-ready Overrides() / ApplyOverrides(), ResetShortcuts(), and platform-aware Chord.Parts() keycaps",
				"Headless multi-step UseRecorder with automatic pause isolation, conflict checks, and release-swallow",
			},
			RenderPlayground: func(state *SiteState, _ string) { renderActionPlayground(state) },
			NativeCode: `r := action.NewRegistry(action.RegistryOptions{
    HintMode:  action.HintMatching,
    HintDelay: 250 * time.Millisecond,
})
r.RegisterAll(
    action.Spec{ID: "save", Label: "Save", Category: "File", RequireReset: true,
        Shortcuts: []action.Chord{action.MustChord("Mod+S")}, Run: saveDoc},
    action.Spec{ID: "peek", Label: "Peek", Trigger: action.TriggerKeyUp,
        Shortcuts: []action.Chord{action.Single(0, ui.KeySpace)}, Run: endPeek},
)
action.Mount(r)
rec := action.UseRecorder(r, action.RecorderOptions{MaxSteps: 2, AutoCommit: true})
_ = rec.State()

if chords := r.Shortcuts("save"); len(chords) > 0 {
    _ = chords[0].Parts() // e.g. [["⌘", "S"]] on macOS
}
data, _ := json.Marshal(r.Overrides())`,
			MyGoUICode: `palette := command.NewState()
kit.ActionPalette(palette, r, kit.ActionPaletteOptions{Toggle: "palette.toggle"})

ui.Button("Save").
    Disabled(func() bool { return !r.Binding("save").Get().Enabled }).
    OnClick(func() { r.Invoke("save", action.SourceButton) })

ui.Show(func() bool { return r.Binding("save").Get().ShowHint }, func() {
    for _, stroke := range r.Shortcuts("save")[0].Parts() {
        kit.Badge(strings.Join(stroke, "+"), kit.Override{})
    }
})

for _, c := range r.Conflicts() {
    kit.BadgeWith(c.Chord.String(), kit.BadgeOptions{Tone: kit.BadgeDanger})
}`,
		},
		{
			Slug:       "fuzzy",
			Title:      "fuzzy",
			ImportPath: "github.com/Cyenoch/mygostack/fuzzy",
			Layer:      LayerDX,
			Icon:       lucide.Search(),
			Capability: "0-alloc matching",
			Tagline:    "Rank APIs and highlight matches.",
			Summary:    "Two-phase tight-window + fzf-v2 bounded DP matcher with multi-term and cross-field matching, achieving 0 heap allocations per search pass.",
			Keywords:   "fuzzy search match subsequence highlight spans textrange utf8 multi term cross field",
			Highlights: []string{
				"0 allocs/op steady-state search via Matcher.SearchInto / SearchFieldsInto",
				"WithMultiTerm and WithCrossFieldTerms match terms across separate fields",
				"Unicode/CJK folding via unicode.SimpleFold alongside ASCII fast path",
				"HighlightSpansInto and TextRangesInto emit ready-to-render MyGo spans",
			},
			RenderPlayground: func(state *SiteState, _ string) { renderFuzzyPlayground(state) },
			NativeCode: `matcher := fuzzy.NewMatcher()
var matches []fuzzy.FieldMatch
var spans []ui.Span

pat := fuzzy.Compile(query.Get(), fuzzy.WithMultiTerm(true), fuzzy.WithCrossFieldTerms(true))
matches = matcher.SearchFieldsInto(matches, pat, len(items), 2,
    func(field int) int { return 2 - field },
    func(i, field int) string {
        if field == 0 { return items[i].Title }
        return items[i].Package
    },
)

ui.Spans(func() []ui.Span {
    spans = fuzzy.HighlightSpansInto(spans, items[0].Title, pat, style.FontWeight(style.Semibold))
    return spans
})`,
			MyGoUICode: `kit.SearchInput(query, kit.InputOptions{Placeholder: "Filter 220+ APIs..."})

ui.For(rankedItems.Get, func(it CatalogItem) string { return it.ID }, func(it CatalogItem) {
    ui.Row().BaseStyle(s.Gap(8), s.Align(s.Center)).Children(func() {
        kit.Badge(it.Package, kit.Override{})
        ui.Spans(func() []ui.Span {
            return fuzzy.HighlightSpans(it.Name, pattern.Get(), s.Background(tokens().AccentSubtle))
        })
    })
})`,
		},
		{
			Slug:       "table",
			Title:      "table",
			ImportPath: "github.com/Cyenoch/mygostack/table",
			Layer:      LayerDX,
			Icon:       lucide.Table2(),
			Capability: "10k rows",
			Tagline:    "Filter and resize without remounts.",
			Summary:    "Orthogonal ColumnOption pipeline compiling fields once into filtering, multi-sort, grouping with aggregates, faceting, and pinned flex column layouts.",
			Keywords:   "table grid sort filter group aggregate facet pagination columns layout",
			Highlights: []string{
				"Ordered/By typed fields with Searchable, SearchText, and GroupKey options",
				"Built-in Avg, Count, Min, Max, and Sum aggregates for grouped tables",
				"ColumnsVersion() remounts ui.Table only on visibility, pin, or order changes",
				"RestoreLayout preserves preferred order while validating persisted IDs",
			},
			RenderPlayground: func(state *SiteState, _ string) { renderTablePlayground(state) },
			NativeCode: `team := table.Ordered("team", func(r Row) string { return r.Team })
cost := table.Ordered("cost", func(r Row) int64 { return r.Cents })

grid := table.New(rows.Get, Row.Key,
    []table.Column[Row]{
        team.Column(table.Searchable(team), table.Count(team)).Header(ui.TableColumn{Title: "Team"}),
        cost.Column(table.Sum(cost)).Header(ui.TableColumn{Title: "Cost"}),
    },
    table.Filtering(), table.GlobalFilter(), table.Sorting(), table.Grouping(team),
)
ui.Table(grid.Rows, table.Row[Row].ID, grid.UIColumns(), renderCell)`,
			MyGoUICode: `ui.DynamicOn(grid.ColumnsVersion().Get, func(_ uint64) {
    stacktable.DataTable(grid, renderCell, kit.TableOptions{
        Label: "Invoices",
        Style: []s.Attr{s.Width(s.Fill), s.Height(320)},
    })
})
stacktable.Pagination(grid, kit.PaginationOptions{Label: "Pages"})`,
		},
		{
			Slug:       "selection",
			Title:      "selection",
			ImportPath: "github.com/Cyenoch/mygostack/selection",
			Layer:      LayerDX,
			Icon:       lucide.ListChecks(),
			Capability: "Range selection",
			Tagline:    "Keep selection and focus in sync.",
			Summary:    "Zero-copy bridge over *ui.Set[K] and *ui.Signal[K] with BindFocus for zero-value keys, SyncItems list reconciliation, and CheckState tri-state calculation.",
			Keywords:   "selection multi select range anchor keyboard navigation focus list sync",
			Highlights: []string{
				"Direct *ui.Set[K] and *ui.Signal[K] integration for List, GridView, Table, and Tree",
				"BindFocus(-1) / KeyOf handles zero-value keys (0 or \"\") unambiguously",
				"Zero-alloc SyncItems reconciles filtered/sorted lists with RepairNearest",
				"OnKey automatically yields when ui.Context.FocusTakesText() is active",
			},
			RenderPlayground: func(state *SiteState, _ string) { renderSelectionPlayground(state) },
			NativeCode: `sel := selection.New[int](selection.Options{
    Mode:        selection.Multiple,
    FocusRepair: selection.RepairNearest,
})
selection.SyncItems(sel, items.Get(), func(it Item) int { return it.ID }, func(it Item) bool { return it.Disabled })

ui.Column().OnKey(sel.OnKey(openItem)).Children(func() {
    ui.List(items, func(it Item) int { return it.ID }, func(it Item, _ ui.ListRow) {
        ui.Text(it.Name)
    }).SelectMany(sel.Set()).Select(sel.BindFocus(-1))
})`,
			MyGoUICode: `kit.Surface(func() {
    ui.Column().OnKey(sel.OnKey(openItem)).Children(func() {
        ui.List(items, func(it Item) int { return it.ID }, func(it Item, _ ui.ListRow) {
            ui.Row().BaseStyle(s.Padding(8, 12)).Children(func() {
                ui.Text(it.Name)
            })
        }).SelectMany(sel.Set()).Select(sel.BindFocus(-1))
    })
})`,
		},
		{
			Slug:       "history",
			Title:      "history",
			ImportPath: "github.com/Cyenoch/mygostack/history",
			Layer:      LayerDX,
			Icon:       lucide.History(),
			Capability: "Savepoints",
			Tagline:    "Merge edits and undo changes.",
			Summary:    "Choose Stack[S] for immutable snapshot undo/redo or Commands for forward/inverse operations, with exact IsDirty() tracking across truncation and eviction.",
			Keywords:   "history undo redo stack commands savepoint dirty merge window transaction",
			Highlights: []string{
				"Stack[S] with WithClone / WithEqual and rollback Transaction",
				"Commands model with FuncCommand and zero-reflection MergeableCommand",
				"Monotonic revisions keep DirtySignal() accurate even after limit eviction",
				"*ui.Context satisfies history.Clock directly for deterministic merge windows",
			},
			RenderPlayground: func(state *SiteState, _ string) { renderHistoryPlayground(state) },
			NativeCode: `h := history.WithClone(cloneDoc).WithEqual(equalDoc).NewStack(initialDoc,
    history.WithLimit(100),
    history.WithMergeWindow(500*time.Millisecond),
    history.WithClock(ui.Current()),
)
h.Push(editedDoc, history.WithLabel("Rename"), history.WithMergeKey("title"))

ui.Button("Undo").Disabled(func() bool { return !h.CanUndo() }).OnClick(func() { h.Undo() })
ui.Show(h.DirtySignal().Get, func() { ui.Text("* Unsaved") })`,
			MyGoUICode: `ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8)).Children(func() {
    kit.Button("Undo", kit.ButtonOptions{Variant: kit.Secondary}).
        Disabled(func() bool { return !h.CanUndo() }).
        OnClick(func() { h.Undo() })
    kit.Button("Redo", kit.ButtonOptions{Variant: kit.Secondary}).
        Disabled(func() bool { return !h.CanRedo() }).
        OnClick(func() { h.Redo() })
    ui.Show(h.DirtySignal().Get, func() {
        kit.BadgeWith("Unsaved", kit.BadgeOptions{Tone: kit.BadgeWarning, Dot: true})
    })
})`,
		},
		{
			Slug:       "pace",
			Title:      "pace",
			ImportPath: "github.com/Cyenoch/mygostack/pace",
			Layer:      LayerDX,
			Icon:       lucide.Activity(),
			Capability: "Pulse timeline",
			Tagline:    "Debounce or throttle event bursts.",
			Summary:    "Five timing and concurrency primitives wired to ContextClock(ui.Current()) or ManualClock so ui.Tester.Advance drives every timer deterministically.",
			Keywords:   "pace debounce throttle rate limit async queue batcher clock timer",
			Highlights: []string{
				"Owner-scoped UseDebouncedValue, UseThrottledValue, UseAsyncQueuer, and UseBatcher",
				"AsyncQueuer supports FIFO/LIFO, Drop policies, and CancelOlderInFlight",
				"Throttler.TriggerNow discards pending value and restarts cooldown immediately",
				"ContextClock delegates to ui.Context.Now() / After() for zero-sleep tests",
			},
			RenderPlayground: func(state *SiteState, _ string) { renderPacePlayground(state) },
			NativeCode: `query := ui.NewSignal("")
debounced := pace.UseDebouncedValue(query, 150*time.Millisecond)

results := ui.NewSignalFunc([]string(nil), slices.Equal)
searchQ := pace.UseAsyncQueuer(
    func(ctx context.Context, q string) ([]string, error) { return searchAPI(ctx, q) },
    pace.AsyncQueueOptions[[]string]{
        Stale:     pace.CancelOlderInFlight,
        OnSuccess: results.Set,
    },
)
ui.Watch(debounced.Get, func(q, _ string) { searchQ.Enqueue(q) })`,
			MyGoUICode: `kit.SearchInput(query, kit.InputOptions{Placeholder: "Debounced 150ms..."})
kit.Badge(func() string {
    st := searchQ.Status()
    return fmt.Sprintf("Pending: %d · Running: %d", st.Pending, st.Running)
}, kit.Override{})`,
		},
	}
}

func findPackage(catalog []*PackageEntry, slug string) *PackageEntry {
	for _, p := range catalog {
		if p.Slug == slug {
			return p
		}
	}
	return nil
}
