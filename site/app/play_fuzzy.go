package app

import (
	"fmt"
	"time"

	"github.com/Cyenoch/mygostack/fuzzy"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type fuzzyCatalogItem struct {
	ID      string
	Name    string
	Package string
	Summary string
}

type fuzzyHit struct {
	Item  fuzzyCatalogItem
	Score int
}

type fuzzySearchSnapshot struct {
	Pattern      fuzzy.Pattern
	Hits         []fuzzyHit
	TotalMatches int
	LatencyUS    int64
}

func buildFuzzyCatalog() []fuzzyCatalogItem {
	seeds := []struct {
		pkg  string
		apis [][2]string
	}{
		{"router", [][2]string{
			{"NewTree", "Compile Static > Param > Rest segment trie with conflict checks"},
			{"NewNavigator", "Orchestrate typed routing, guards, blockers, and preloads"},
			{"Layout", "Define parent layout route with shared outlet context"},
			{"LayoutNode", "Attach layout renderer and nested child routes"},
			{"Route", "Declare leaf route from Path[P] projection"},
			{"RouteWithSearch", "Attach typed SearchCodec[S] to route definition"},
			{"Path", "Zero-reflection pointer lens path builder"},
			{"Search", "Zero-reflection query parameter codec builder"},
			{"StringPath", "Single string parameter shorthand route path"},
			{"IntPath", "Single int parameter shorthand route path"},
			{"Int64Path", "Single int64 parameter shorthand route path"},
			{"ParamPath", "Custom parsed single-parameter route path"},
			{"Link", "O(1) selector active link with 50ms hover preload"},
			{"PreloadIntent", "Enable hover/focus/press route preloading on Link"},
			{"UseLeaveGuard", "Prevent navigation when form or editor is dirty"},
			{"UseBlocker", "Register reactive navigation blocker with prompt handle"},
			{"GuardGroup", "Apply shared route guard across nested route nodes"},
			{"WithNotFound", "Configure fallback renderer for unmatched paths"},
			{"WithMaxKeepAlive", "Bound hidden Keep-Alive page retention window"},
			{"WithKeepAliveKey", "Keyed remounting on parameter or search changes"},
		}},
		{"query", [][2]string{
			{"NewClient", "Shared async query cache and singleflight coordinator"},
			{"Define", "Declare typed QueryDef[K, V] family with StaleTime and Tags"},
			{"NewTag", "Create typed invalidation tag kind"},
			{"UseKey", "Subscribe reactively to fixed query key"},
			{"Use", "Subscribe reactively to dynamic key reader"},
			{"UseConditional", "Gate query execution until condition holds"},
			{"UseMutation", "Owner-scoped UI-thread mutation with lifecycle hooks"},
			{"SetDataRollback", "Optimistic cache update returning idempotent rollback closure"},
			{"Invalidate", "Mark single entry stale and trigger active refetch"},
			{"InvalidateFamily", "Invalidate all entries belonging to a QueryDef"},
			{"InvalidateTag", "Invalidate entries matching typed tag via inverted index"},
			{"InvalidateWhere", "Predicate-based family invalidation"},
			{"SeedIfAbsent", "Populate cold cache without clobbering active fetches"},
			{"KeepPreviousData", "Retain prior key data while fetching next key"},
			{"WithPlaceholder", "Fallback placeholder value before first fetch resolves"},
			{"WithRefetchInterval", "Periodic background refresh gated by active state"},
			{"WithRefetchOnFocus", "Refetch stale queries on window focus"},
			{"WithRefetchOnReconnect", "Resume and refetch queries when network reconnects"},
			{"AttachApp", "Bind MyGo network status and memory pressure warnings"},
			{"WithActive", "Gate query polling and refocus on Keep-Alive active state"},
		}},
		{"form", [][2]string{
			{"New", "Create windowless Form coordinator without ui.Current()"},
			{"NewField", "Strongly-typed comparable Field[T] with atomic FieldStatus"},
			{"NewSliceField", "Typed slice Field[[]E] with element equality"},
			{"NewFieldFunc", "Custom-equality Field[T] for structs or maps"},
			{"NewArrayField", "Dynamic repeating row collection with RowScope"},
			{"Scope", "Named sub-form scope with reactive ActiveWhen gating"},
			{"BindField", "Attach ui.Watch and focus handling inside view owner"},
			{"FormField", "Bind Field[T] into native ui.Field control"},
			{"UseSubmit", "Component-scoped cancelable async submission handler"},
			{"Trimmed", "Trim string whitespace before running child validators"},
			{"Required", "Reject empty or zero values"},
			{"Email", "Validate RFC-style email format without regexp"},
			{"URL", "Validate http/https URL format"},
			{"MinLen", "Enforce minimum rune/byte length"},
			{"MaxLen", "Enforce maximum rune/byte length"},
			{"Range", "Enforce ordered numeric or comparable bounds"},
			{"MatchField", "Verify equality with sibling Field[T]"},
			{"WithAsyncValidate", "Debounced context-canceled async field validator"},
			{"FocusFirstError", "Scroll and focus first invalid bound control"},
			{"FieldErrors", "Interface mapping server 422 field errors onto fields"},
		}},
		{"db", [][2]string{
			{"NewCollection", "Insertion-ordered immutable reactive Collection[K, T]"},
			{"NewHub", "Typed invalidation Hub with per-table key type safety"},
			{"UseLive", "Reactive live query subscribing to Hub row/table changes"},
			{"Persist", "Reactive *ui.Signal[T] backed by cross-platform Store"},
			{"UseStatus", "Read-only ui.Reader[Status] for persistence health"},
			{"Codec", "Typed encoder/decoder builder for Persist"},
			{"Equal", "Custom equality comparator suppressing redundant writes"},
			{"Debounce", "Debounce persistence writes to disk or storage"},
			{"Migrate", "Schema version migration hook for persisted preferences"},
			{"OpenApp", "Platform-native store in UserConfigDir or localStorage"},
			{"OpenFile", "Atomic temp-file + fsync + file watcher store"},
			{"OpenMemory", "In-memory store for headless unit tests"},
			{"WithStoreName", "Customize store filename or storage key prefix"},
			{"WithoutWatch", "Disable filesystem watch for CLI/headless tools"},
			{"sqltx.Tx", "Isolated database/sql transaction publishing db.Changes on commit"},
			{"Table.Row", "Targeted row invalidation key for Hub/UseLive"},
			{"Table.All", "Whole-table invalidation token for Hub/UseLive"},
			{"Batch", "Optimistic multi-key Collection transaction"},
			{"ErrConflict", "Concurrent optimistic write conflict sentinel"},
			{"Changes", "Accumulated row/table touches committed atomically"},
		}},
		{"fsm", [][2]string{
			{"New", "Declare enum finite state machine Builder[S, E]"},
			{"UseMachine", "Component-scoped running Machine with automatic Stop()"},
			{"Start", "Start standalone Machine with optional ManualClock"},
			{"Build", "Validate targets and duplicate edges into immutable Def"},
			{"MustBuild", "Build Def or panic on invalid graph configuration"},
			{"Transition.Run", "Launch state-entry-scoped async worker"},
			{"Transition.PostSend", "Post generation-guarded event back to UI thread"},
			{"Machine.Send", "Dispatch synchronous transition event"},
			{"Machine.SendIfGen", "Accept async event only if entry generation matches"},
			{"Machine.Can", "Reactive guard-aware transition availability check"},
			{"Machine.Is", "O(1) ui.Selector state predicate"},
			{"Machine.Current", "Reactive reader for active state"},
			{"Machine.Gen", "Current monotonic state-entry generation"},
			{"StateBuilder.After", "State-scoped timer firing event if still active"},
			{"StateBuilder.OnEnter", "Hook receiving state context and Transition helper"},
			{"StateBuilder.OnExit", "Cleanup hook executed after context cancellation"},
			{"EdgeBuilder.Guard", "Pure reactive predicate gating transition"},
			{"EdgeBuilder.Action", "Side-effect handler executed on accepted transition"},
			{"Def.Mermaid", "Export stateDiagram-v2 Mermaid definition"},
			{"Def.UnreachableStates", "Static reachability audit for declared states"},
		}},
		{"action", [][2]string{
			{"NewRegistry", "Create window command and chord registry"},
			{"RegisterAll", "Batch-register Spec definitions returning cleanup func"},
			{"Mount", "Bind registry to window Root().ObserveInput"},
			{"UseScope", "Push active scope for component lifetime"},
			{"UseScopeWhen", "Conditionally activate scope via ui.Reader[bool]"},
			{"UseOverlayInput", "IME-safe overlay input binding with Toggle shortcut"},
			{"UseComposition", "Track field IME composition state in registry"},
			{"MustChord", "Parse multi-stroke shortcut chord (e.g. 'g i', 'Mod+K')"},
			{"Single", "Build single-keystroke Chord from modifiers and key"},
			{"SetShortcuts", "Dynamically rebind action shortcuts at runtime"},
			{"ValidateShortcut", "Check candidate shortcut against conflicts"},
			{"Conflicts", "Inspect all active scope/chord collisions"},
			{"CommandItems", "Borrowed read-only memo of command.Item entries"},
			{"PaletteChoose", "Selection handler dispatching chosen command"},
			{"Binding", "Reactive ui.Reader[ButtonState] for toolbar buttons"},
			{"FillMenu", "Populate native ui.Menu from action IDs"},
			{"FillMenuGroups", "Populate grouped ui.Menu sections with separators"},
			{"CheatSheet", "Export grouped shortcut list for help modals"},
			{"InvokeWithParam", "Execute parameterized command with validation"},
			{"HandleInputEvent", "Forward root input events when host owns ObserveInput"},
		}},
		{"fuzzy", [][2]string{
			{"NewMatcher", "Reusable zero-allocation subsequence matcher"},
			{"Compile", "Compile query string into value Pattern"},
			{"Matcher.Match", "Match single string returning score and byte ranges"},
			{"Matcher.MatchFields", "Weighted multi-field match with optional cross-field terms"},
			{"Matcher.SearchInto", "Zero-alloc slice search appending into dst buffer"},
			{"Matcher.SearchFieldsInto", "Zero-alloc multi-field ranked search into dst"},
			{"Matcher.FieldRangesInto", "Merge per-field term highlight ranges"},
			{"HighlightSpans", "Allocate highlighted []ui.Span for Pattern"},
			{"HighlightSpansInto", "Zero-alloc []ui.Span highlighting into dst buffer"},
			{"SpansInto", "Convert byte Range slice to []ui.Span"},
			{"TextRangesInto", "Convert byte Range slice to rune-indexed []ui.TextRange"},
			{"WithMultiTerm", "Require all whitespace-separated query terms"},
			{"WithCrossFieldTerms", "Allow separate terms to match across different fields"},
			{"WithCaseSensitive", "Enforce exact rune case matching"},
			{"WithMinScore", "Filter hits below minimum threshold score"},
			{"WithMaxResults", "Cap returned matches to top N"},
			{"WithWeights", "Tune gap, boundary, camelCase, and prefix bonuses"},
			{"MatchString", "Convenience single-call string matcher"},
			{"Search", "Convenience single-call []string search"},
			{"SearchFunc", "Convenience generic slice search with projector"},
		}},
		{"table", [][2]string{
			{"New", "Create memoized headless table pipeline"},
			{"Ordered", "Define comparable/ordered column Field[T, V]"},
			{"By", "Define custom-comparator column Field[T, V]"},
			{"Display", "Define non-data action or badge column"},
			{"Filtering", "Enable per-column predicate filtering"},
			{"GlobalFilter", "Multi-term cross-field search across Searchable columns"},
			{"Sorting", "Enable single and multi-column sorting"},
			{"Grouping", "Hierarchical row grouping with aggregate rows"},
			{"GroupThenSort", "Sort rows inside groups after aggregation"},
			{"Faceting", "Compute distinct value counts and min/max ranges"},
			{"Pagination", "Client-side page slicing and page count signals"},
			{"ColumnLayout", "Manage widths, pinning, visibility, and order"},
			{"UIColumns", "Borrowed mount snapshot for ui.Table"},
			{"ColumnsVersion", "Version counter remounting only on layout structure changes"},
			{"SetPin", "Pin column left, right, or unpinned"},
			{"SetOrder", "Update preferred column display order"},
			{"RestoreLayout", "Restore persisted widths/visibility validating IDs"},
			{"Count", "Group row count aggregate"},
			{"Sum", "Numeric sum aggregate for grouped rows"},
			{"ParseSortSpecs", "Parse URL sort descriptors safely"},
		}},
		{"selection", [][2]string{
			{"New", "Create headless multi-selection Model[K]"},
			{"Sync", "Reconcile selection against updated item slice"},
			{"SyncItems", "Zero-alloc reconciliation via key and disabled projectors"},
			{"SyncDisabled", "Sync items with explicit disabled set"},
			{"BindFocus", "Bind focus with non-zero sentinel for 0/empty keys"},
			{"KeyOf", "Wrap zero-capable keys in unambiguous selection.Key[K]"},
			{"ClearFocus", "Clear focus without altering selected set"},
			{"Replace", "Atomically replace selection without moving focus"},
			{"Reset", "Clear selection, focus, and range anchor on new list"},
			{"OnKey", "1D/2D keyboard navigation yielding to FocusTakesText"},
			{"CheckState", "Compute TriState (Unchecked/Indeterminate/Checked)"},
			{"Set", "Expose *ui.Set[K] directly for SelectMany"},
			{"FocusSignal", "Expose *ui.Signal[K] for native Select"},
			{"IsFocused", "Check whether key k holds keyboard focus"},
			{"RepairNearest", "Move focus to nearest surviving neighbor on removal"},
			{"RepairClear", "Clear focus if focused item disappears"},
			{"DisallowEmpty", "Ensure at least one item stays selected when available"},
			{"Multiple", "Multi-select mode with Shift range & Mod toggle"},
			{"Single", "Single-select mode following focus"},
			{"Focused", "Return focused key and whether focus is active"},
		}},
		{"history", [][2]string{
			{"NewStack", "Create immutable snapshot undo/redo Stack[S]"},
			{"WithClone", "Provide defensive clone function for Stack[S]"},
			{"WithEqual", "Deduplicate no-op snapshots via equality check"},
			{"WithLimit", "Bound retained undo stack capacity"},
			{"WithMergeWindow", "Coalesce rapid edits within time window"},
			{"WithMergeKey", "Group coalesced edits by field or action key"},
			{"WithClock", "Inject *ui.Context or ManualClock for merge timing"},
			{"NewCommands", "Create forward/inverse Commands undo manager"},
			{"FuncCommand", "Construct command from Do/Undo closures"},
			{"MergeableCommand", "Zero-reflection command coalescing interface"},
			{"DirtySignal", "Read-only ui.Reader[bool] tracking savepoint state"},
			{"CanUndoSignal", "Read-only ui.Reader[bool] for Undo button state"},
			{"CanRedoSignal", "Read-only ui.Reader[bool] for Redo button state"},
			{"StateSignal", "Read-only ui.Reader[S] for stored snapshot"},
			{"MarkSaved", "Mark current revision as clean savepoint"},
			{"Transaction", "Group multiple mutations into single atomic undo step"},
			{"Jump", "Jump directly to any stack revision"},
			{"Update", "Mutate snapshot functionally with automatic clone"},
			{"Record", "Record already-applied operation onto command stack"},
			{"IsDirty", "Exact savepoint comparison across eviction and truncation"},
		}},
		{"pace", [][2]string{
			{"UseDebouncedValue", "Owner-scoped debounced signal value"},
			{"UseDebouncedValueFunc", "Custom-equality debounced signal value"},
			{"UseDebouncer", "Owner-scoped Debouncer[T] callback controller"},
			{"UseThrottledValue", "Owner-scoped throttled signal value"},
			{"UseThrottler", "Owner-scoped Throttler[T] with TriggerNow"},
			{"UseAsyncQueuer", "Concurrent/serial async queue with stale cancellation"},
			{"UseBatcher", "Accumulate items and flush by size or max wait"},
			{"NewDebouncer", "Standalone deterministic Debouncer[T]"},
			{"NewThrottler", "Standalone deterministic Throttler[T]"},
			{"NewRateLimiter", "TokenBucket or SlidingWindow rate limiter"},
			{"NewAsyncQueuer", "Standalone AsyncQueuer[In, Out]"},
			{"NewBatcher", "Standalone Batcher[T]"},
			{"ContextClock", "Delegate timers to ui.Context.Now() and After()"},
			{"NewManualClock", "Deterministic test clock shared across packages"},
			{"CancelOlderInFlight", "Abort previous async run when newer item starts"},
			{"DiscardOlderResults", "Ignore stale completions without canceling"},
			{"DropOldest", "Evict oldest queued item when capacity is full"},
			{"DropNewest", "Reject incoming item when queue is full"},
			{"Throttler.TriggerNow", "Execute synchronously and restart cooldown immediately"},
			{"AsyncQueueOptions", "Configure concurrency, FIFO/LIFO, wait, and callbacks"},
		}},
		{"mygoui", [][2]string{
			{"kit.ActionPalette", "Fuzzy command palette wired to action.Registry"},
			{"kit.BoundField", "Styled field binding *form.Field[T] with error state"},
			{"kit.ConfirmMorph", "In-place morphing confirmation pill for async actions"},
			{"kit.CodeBlock", "Syntax-highlighted Go/Mermaid code viewer with Copy"},
			{"kit.TitleBar", "Desktop/web responsive top chrome header"},
			{"kit.SidebarWith", "Collapsible categorized navigation sidebar"},
			{"kit.SplitPane", "Resizable two-column split layout"},
			{"kit.Drawer", "Slide-over compact navigation drawer"},
			{"kit.ToastStack", "Window-anchored dismissible toast deck"},
			{"kit.ThemeSwitch", "One-click Light/Dark mode toggle"},
		}},
	}

	var catalog []fuzzyCatalogItem
	for _, group := range seeds {
		for _, api := range group.apis {
			catalog = append(catalog, fuzzyCatalogItem{
				ID:      group.pkg + "." + api[0],
				Name:    api[0],
				Package: group.pkg,
				Summary: api[1],
			})
		}
	}
	return catalog
}

func renderFuzzyPlayground(_ *SiteState) {
	tokens := kit.CurrentTokens()
	catalog := buildFuzzyCatalog()

	querySig := ui.NewSignal("")
	multiTerm := ui.NewSignal(true)
	crossField := ui.NewSignal(true)
	caseSensitive := ui.NewSignal(false)
	minScoreIdx := ui.NewSignal(0)
	minScores := []int{0, 10, 25, 50}
	minScoreLabels := []string{"0", "10", "25", "50"}

	matcher := fuzzy.NewMatcher()
	var matchBuf []fuzzy.FieldMatch

	searchMemo := ui.NewMemoFunc(func() fuzzySearchSnapshot {
		start := time.Now()
		pat := fuzzy.Compile(
			querySig.Get(),
			fuzzy.WithMultiTerm(multiTerm.Get()),
			fuzzy.WithCrossFieldTerms(crossField.Get()),
			fuzzy.WithCaseSensitive(caseSensitive.Get()),
			fuzzy.WithMinScore(minScores[minScoreIdx.Get()]),
		)
		weights := [3]int{3, 2, 1}
		matchBuf = matcher.SearchFieldsInto(matchBuf, pat, len(catalog), len(weights),
			func(field int) int { return weights[field] },
			func(i, field int) string {
				switch field {
				case 0:
					return catalog[i].Name
				case 1:
					return catalog[i].Package
				default:
					return catalog[i].Summary
				}
			},
		)
		elapsed := time.Since(start).Microseconds()

		limit := min(len(matchBuf), 24)
		hits := make([]fuzzyHit, limit)
		for i := range limit {
			m := matchBuf[i]
			hits[i] = fuzzyHit{
				Item:  catalog[m.Index],
				Score: m.Score,
			}
		}
		return fuzzySearchSnapshot{
			Pattern:      pat,
			Hits:         hits,
			TotalMatches: len(matchBuf),
			LatencyUS:    elapsed,
		}
	}, nil)

	highlighted := func(text string, summary bool) {
		var spans []ui.Span
		field := ui.Spans(func() []ui.Span {
			t := tokens()
			highlight := s.Of(s.Background(t.Accent.Alpha(.16)), s.TextColor(t.Accent), s.FontWeight(s.Bold))
			spans = fuzzy.HighlightSpansInto(spans, text, searchMemo.Get().Pattern, highlight)
			return spans
		}).BaseStyle(s.SingleLine(true), s.Width(s.Fill), s.MinWidth(0)).Tooltip(text)
		if summary {
			field.Style(s.FontSize(11), s.TextColor(func() s.Color { return tokens().TextSecondary }))
		} else {
			field.Style(s.FontSize(13), s.Font("monospace"), s.TextColor(func() s.Color { return tokens().Foreground }))
		}
	}
	playgroundSplit(func() {
		playgroundStage(fmt.Sprintf("Live Matcher over %d APIs", len(catalog)), "Search across names, packages and summaries.", nil, func() {
			kit.SurfaceRaised(func() {
				kit.SearchInput(querySig, kit.InputOptions{Label: "Search 230 APIs", Placeholder: "Search APIs…"})
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Wrap(true), s.Gap(5)).Children(func() {
					for _, term := range []string{"query rollback", "fsm cancel", "highlight"} {
						kit.Button(term, kit.ButtonOptions{Size: kit.Small, Variant: kit.Secondary}).
							Style(s.Radius(16), s.Padding(0, 9)).OnClick(func() { querySig.Set(term) })
					}
				})
			}, s.Width(s.Fill), s.Padding(10), s.Gap(8), s.Radius(12), s.Dynamic(func() s.Attr { return s.Shadow(tokens().Resting) }))
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
				opts := kit.CheckOptions{Override: kit.Override{Style: []s.Attr{s.Gap(4), s.FontSize(12)}}}
				kit.Switch(multiTerm, "Multi-Term", opts)
				kit.Switch(crossField, "Cross-Field", opts).Label("Cross-Field Terms")
				kit.Switch(caseSensitive, "Case Sensitive", opts)
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(4), s.Align(s.Center)).Children(func() {
					sectionLabel("Min Score")
					var choices []kit.Choice
					for _, label := range minScoreLabels {
						choices = append(choices, kit.Choice{Label: label, Override: kit.Override{Style: []s.Attr{s.Padding(0, 5), s.FontFeatures("tnum"), s.FontSize(12)}}})
					}
					kit.SegmentedControl(minScoreIdx, kit.Choices{Label: "Minimum score", Items: choices})
				})
			})
			scrollWell("Ranked APIs", 416, func() {
				ui.Column().BaseStyle(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
					ui.Show(func() bool { return searchMemo.Get().TotalMatches == 0 }, func() {
						ui.Column().
							BaseStyle(s.Width(s.Fill), s.Height(414), s.Align(s.Center), s.Justify(s.Center)).
							Children(func() { sectionLabel("No matches · Try fewer terms or a lower score") })
					})
					ui.For(func() []fuzzyHit { return searchMemo.Get().Hits }, func(h fuzzyHit) string { return h.Item.ID }, func(h fuzzyHit) {
						tone := kit.BadgeViolet
						switch h.Item.Package {
						case "router", "form", "query":
							tone = kit.BadgeSky
						case "db", "db/persist", "db/sqltx":
							tone = kit.BadgeTeal
						}
						ui.Row().
							BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(54), s.Align(s.Center), s.Padding(0, 8), s.Gap(8), s.BorderWidth(0, 0, 1, 0)).
							Style(s.BorderColor(func() s.Color { return tokens().BorderSubtle })).Children(func() {
							fixedBadge(h.Item.Package, 76, kit.BadgeOptions{Tone: tone, Size: kit.Small, Pill: true}).Style(s.Width(76))
							ui.Column().BaseStyle(s.Gap(2), s.Grow(1), s.Basis(0), s.MinWidth(0), s.Overflow(s.Clip)).Children(func() {
								highlighted(h.Item.Name, false)
								highlighted(h.Item.Summary, true)
							})
							ui.Row().
								BaseStyle(s.Direction(s.Horizontal), s.Width(96), s.NoShrink(true), s.Align(s.Center), s.Gap(4)).
								Style(s.When(isPhone, s.Direction(s.Vertical), s.Width(48))).Children(func() {
								ui.Box().BaseStyle(s.Width(48), s.Height(5), s.Radius(3)).Style(s.Background(func() s.Color { return tokens().Border })).Children(func() {
									ui.Box().BaseStyle(s.Height(5), s.Radius(3)).Style(s.Dynamic(func() s.Attr {
										hits := searchMemo.Get().Hits
										width := float32(0)
										if len(hits) > 0 && hits[0].Score > 0 {
											width = 48 * float32(h.Score) / float32(hits[0].Score)
										}
										return s.Of(s.Width(width), s.Background(tokens().Accent))
									}))
								})
								ui.Text(func() string {
									if searchMemo.Get().Pattern.Empty() {
										return "—"
									}
									return fmt.Sprint(h.Score)
								}).BaseStyle(s.Width(42), s.SingleLine(true), s.FontSize(12), s.FontFeatures("tnum"), s.TextAlign(s.End))
							})
						})
					})
				})
			})
		})
	},
		func() {
			inspectorPanel("Runtime Inspector", "Zero-alloc SearchFieldsInto metrics", func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					metricTile("Matched", func() string {
						return fmt.Sprintf("%d / %d", searchMemo.Get().TotalMatches, len(catalog))
					})
					metricTile("Latency", func() string {
						return fmt.Sprintf("%d us", searchMemo.Get().LatencyUS)
					})
					metricTile("MinScore", func() string {
						return fmt.Sprintf("%d", minScores[minScoreIdx.Get()])
					})
					metricTile("Showing", func() string {
						return fmt.Sprintf("%d", len(searchMemo.Get().Hits))
					})
				})
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(6)).Children(func() {
					kit.BadgeWith("0-alloc SearchFieldsInto", kit.BadgeOptions{Tone: kit.BadgeSuccess, Pill: true})
					kit.BadgeWith("HighlightSpansInto", kit.BadgeOptions{Tone: kit.BadgeInfo, Pill: true})
				})
			}, nil)
		},
	)
}
