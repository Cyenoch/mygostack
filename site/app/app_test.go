package app

import (
	"strings"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/db/persist"
	"github.com/egoist/mygo/ui"
)

func assertCleanDiagnostics(t *testing.T, tt *ui.Tester) {
	t.Helper()
	for name, diags := range map[string][]string{
		"Untracked":     tt.Untracked(),
		"OwnedWrites":   tt.OwnedWrites(),
		"StaticEffects": tt.StaticEffects(),
		"DisposedMemos": tt.DisposedMemos(),
	} {
		if len(diags) != 0 {
			t.Errorf("%s diagnostics: %v", name, diags)
		}
	}
	if n := tt.Timers(); n != 0 {
		t.Errorf("leaked timers: %d", n)
	}
}

func waitUntil(t *testing.T, tt *ui.Tester, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		tt.Frame()
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	tt.Frame()
	if !cond() {
		t.Fatalf("condition not met within %v; texts=%v", timeout, tt.Texts())
	}
}

func TestAppMountDesktopAndMobileCleanDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name  string
		width float32
		h     float32
	}{
		{name: "Desktop", width: 1280, h: 800},
		{name: "Mobile", width: 390, h: 844},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var state *SiteState
			tt := ui.NewTesterWith(func() {
				state = ViewWith(Options{})
			}, tc.width, tc.h, ui.TesterOptions{ReduceMotion: true})
			tt.Frame()

			if !tt.HasText("Headless Application Primitives for Go & MyGo") {
				t.Fatalf("missing hero heading at %s", tc.name)
			}
			if !tt.HasExactText("1 package") {
				t.Fatalf("expected singular '1 package' for Local Data at %s", tc.name)
			}
			if state.nav.Location() != "/" {
				t.Fatalf("expected initial location /, got %q", state.nav.Location())
			}

			if tc.width < 1024 {
				// Mobile drawer opens cleanly via Toggle sidebar
				if err := tt.Click("Toggle sidebar"); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
				if !state.compactDrawer.Peek() {
					t.Fatal("expected compactDrawer to open on mobile")
				}
				if err := tt.Click("Getting Started"); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
				if state.nav.Location() != "/getting-started" || state.compactDrawer.Peek() {
					t.Fatalf("expected mobile nav to /getting-started with drawer closed, loc=%q drawer=%v",
						state.nav.Location(), state.compactDrawer.Peek())
				}
			}

			tt.Close()
			assertCleanDiagnostics(t, tt)
		})
	}
}

func TestRouteNavigationAndSearchTabs(t *testing.T) {
	var state *SiteState
	tt := ui.NewTesterWith(func() {
		state = ViewWith(Options{})
	}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(func() {
		tt.Close()
		assertCleanDiagnostics(t, tt)
	})
	tt.Frame()

	routes := []struct {
		path     string
		wantText string
	}{
		{"/getting-started", "Zero-Cross-Dependency Modularity"},
		{"/codegen", "Optional Codegen"},
		{"/packages/query", "Query Client Controls"},
		{"/packages/form", "Typed Form & Scoped Async Validation"},
		{"/packages/fsm", "Deploy Pipeline State Machine"},
		{"/packages/action", "Shortcut Registry, Conflicts & IME Guards"},
		{"/packages/fuzzy", "Live Matcher over"},
		{"/packages/table", "Virtualized Table Pipeline & ColumnLayout"},
		{"/packages/selection", "0-Based Selection & BindFocus(-1)"},
		{"/packages/db", "Reactive Collection, Batch Tx & Persist"},
		{"/packages/router", "SearchCodec Builder & Isolated Memory Router"},
		{"/packages/history", "Snapshot Editor & Merge Windows"},
		{"/packages/pace", "Burst Trigger, Debouncer & Throttler"},
		{"/", "4-Layer Ecosystem Stack"},
	}

	for _, tc := range routes {
		state.window.Post(func() {
			navigateByPath(state.nav, tc.path)
		})
		tt.Frame()
		if !tt.HasText(tc.wantText) {
			t.Fatalf("route %s missing expected text %q", tc.path, tc.wantText)
		}
	}

	// Verify PackageSearch codec syncs ?tab=ui when switching to "With MyGo UI"
	state.window.Post(func() {
		navigateByPath(state.nav, "/packages/query")
	})
	tt.Frame()
	var clickErr error
	for range 8 {
		clickErr = tt.Click("With MyGo UI")
		if clickErr == nil {
			break
		}
		tt.Scroll(ui.Point{X: 700, Y: 400}, 0, 400)
		tt.Frame()
	}
	if clickErr != nil {
		t.Fatal(clickErr)
	}
	tt.Frame()
	if !strings.Contains(state.nav.Location(), "tab=ui") {
		t.Fatalf("expected ?tab=ui in location, got %q", state.nav.Location())
	}
}

func TestCommandPaletteSearchAndNavigation(t *testing.T) {
	var state *SiteState
	tt := ui.NewTesterWith(func() {
		state = ViewWith(Options{})
	}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(func() {
		tt.Close()
		assertCleanDiagnostics(t, tt)
	})
	tt.Frame()

	tt.Key(ui.Cmd, ui.KeyK)
	tt.Frame()
	if !state.palette.Open.Peek() {
		t.Fatal("expected Mod+K to open command palette")
	}
	tt.Type("fuzzy")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Frame()

	if state.nav.Location() != "/packages/fuzzy" || state.palette.Open.Peek() {
		t.Fatalf("expected palette enter to navigate to /packages/fuzzy, loc=%q open=%v",
			state.nav.Location(), state.palette.Open.Peek())
	}
}

func TestQueryInspectorSingleflightOfflineAndRollback(t *testing.T) {
	tt := ui.NewTesterWith(func() {
		ViewWith(Options{InitialLocation: "/packages/query"})
	}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(func() {
		tt.Close()
		assertCleanDiagnostics(t, tt)
	})

	// Wait for initial mount fetch to settle
	waitUntil(t, tt, 2*time.Second, func() bool {
		return tt.HasText("mygostack · 420 stars")
	})

	// Fire 3x Simultaneous Requests -> singleflight dedupes 3 callers into 1 extra network hit
	if err := tt.Click("Fire 3x Simultaneous Requests"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, 2*time.Second, func() bool {
		return tt.HasText("caller #3 resolved from shared flight")
	})
	if !tt.HasText("Deduped Calls") {
		t.Fatal("missing Deduped Calls metric")
	}

	// Toggle Offline -> Paused
	if err := tt.Click("Go Offline"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Offline (Paused)") {
		t.Fatal("expected Offline (Paused) readout")
	}
	if err := tt.Click("Invalidate Tag"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Paused") {
		t.Fatal("expected Paused fetch status while offline")
	}
	if err := tt.Click("Go Online"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, 2*time.Second, func() bool {
		return tt.HasText("Online")
	})

	// Optimistic Mutation failure -> toggle Simulate Failure mid-flight -> Rollback to 420 stars
	if err := tt.Click("Star Repo (Optimistic +1)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Simulate Failure -> Rollback"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// Immediately optimistic +1 -> 421 stars
	if !tt.HasText("mygostack · 421 stars") {
		t.Fatal("expected optimistic 421 stars immediately on mutate")
	}
	// After 80ms error, rolled back to 420 stars
	waitUntil(t, tt, 2*time.Second, func() bool {
		return tt.HasText("rolled back!") && tt.HasText("mygostack · 420 stars")
	})
}

func TestFormInspectorScopeCancelAndUseSubmit(t *testing.T) {
	tt := ui.NewTesterWith(func() {
		ViewWith(Options{InitialLocation: "/packages/form"})
	}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(func() {
		tt.Close()
		assertCleanDiagnostics(t, tt)
	})
	tt.Frame()

	// Start async VAT check, then immediately disable Billing scope to test Scope.ActiveWhen cancellation
	if err := tt.Click("Start Async VAT Check"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(45 * time.Millisecond)
	time.Sleep(45 * time.Millisecond)
	tt.Frame()

	if err := tt.Click("Enable Billing Scope (Scope.ActiveWhen)"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, 2*time.Second, func() bool {
		return tt.HasText("async VAT verification canceled by Scope.ActiveWhen")
	})

	// Fill valid handle & email (Trimmed handles leading/trailing spaces)
	if err := tt.Focus("Handle input"); err != nil {
		t.Fatal(err)
	}
	tt.Type("  gopher  ")
	if err := tt.Focus("Email input"); err != nil {
		t.Fatal(err)
	}
	tt.Type("  gopher@mygo.dev  ")
	tt.Advance(50 * time.Millisecond)

	waitUntil(t, tt, 2*time.Second, func() bool {
		return tt.HasText("async handle available")
	})

	// Submit via ConfirmMorph -> Confirm Submit -> Saved!
	if err := tt.Click("Save Profile"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Confirm Submit"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, 2*time.Second, func() bool {
		return tt.HasText("OnSubmitted -> FormSubmitted (count=1)")
	})
	// Advance past ConfirmMorph ResultTimeout so no timer remains
	tt.Advance(3 * time.Second)
}

func TestFSMInspectorCanAndRunCancellation(t *testing.T) {
	tt := ui.NewTesterWith(func() {
		ViewWith(Options{InitialLocation: "/packages/fsm"})
	}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(func() {
		tt.Close()
		assertCleanDiagnostics(t, tt)
	})
	tt.Frame()

	// Initially Draft: Ship is disabled, Validate is enabled
	if err := tt.Click("Validate"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("OnEnter(Validating)") {
		t.Fatal("expected transition to Validating")
	}

	// Click Back / Cancel mid-flight -> cancels Transition.Run ctx and returns to Draft
	if err := tt.Click("Back / Cancel"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, 2*time.Second, func() bool {
		return tt.HasText("ctx.Done() canceled preflight")
	})
	// Wait longer than 450ms to prove stale worker result never transitions to Confirm
	time.Sleep(500 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Draft") || tt.HasText("-[Pass]-> Confirm") {
		t.Fatal("stale Transition.Run event escaped after Back / Cancel")
	}

	// Now validate again and toggle Simulate Preflight Failure mid-flight under -race
	if err := tt.Click("Validate"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Simulate Preflight Failure"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, 2*time.Second, func() bool {
		return tt.HasText("-[Fail]-> Failed")
	})
}

func TestActionConflictsAndFuzzyFiltering(t *testing.T) {
	t.Run("ActionConflicts", func(t *testing.T) {
		tt := ui.NewTesterWith(func() {
			ViewWith(Options{InitialLocation: "/packages/action"})
		}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
		t.Cleanup(func() {
			tt.Close()
			assertCleanDiagnostics(t, tt)
		})
		tt.Frame()

		if !tt.HasText("0 Conflicts") {
			t.Fatal("expected 0 Conflicts initially")
		}
		if err := tt.Click("Trigger Conflict (Bind Export -> Mod+S)"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if !tt.HasText("1 Conflict(s)") {
			t.Fatal("expected 1 Conflict(s) after binding colliding Mod+S")
		}
		if err := tt.Click("Resolve Conflict"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if !tt.HasText("0 Conflicts") {
			t.Fatal("expected 0 Conflicts after resolving")
		}
	})

	t.Run("FuzzyFiltering", func(t *testing.T) {
		tt := ui.NewTesterWith(func() {
			ViewWith(Options{InitialLocation: "/packages/fuzzy"})
		}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
		t.Cleanup(func() {
			tt.Close()
			assertCleanDiagnostics(t, tt)
		})
		tt.Frame()

		if err := tt.Focus("Search 230 APIs"); err != nil {
			t.Fatal(err)
		}
		tt.Type("query rollback")
		tt.Frame()
		if !tt.HasText("SetDataRollback") {
			t.Fatal("expected cross-field fuzzy query 'query rollback' to match SetDataRollback")
		}
	})
}

func TestThemePersistenceWithMemoryStore(t *testing.T) {
	store := persist.OpenMemory()
	defer store.Close(t.Context())

	var state1 *SiteState
	tt1 := ui.NewTesterWith(func() {
		state1 = viewWith(Options{PrefsStore: store})
	}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
	tt1.Frame()

	initialDark := state1.appearance.Dark.Peek()
	state1.window.Post(func() {
		state1.appearance.Dark.Set(!initialDark)
	})
	tt1.Frame()
	tt1.Close()
	assertCleanDiagnostics(t, tt1)

	// Reopen with same store -> Dark mode persisted
	var state2 *SiteState
	tt2 := ui.NewTesterWith(func() {
		state2 = viewWith(Options{PrefsStore: store})
	}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
	tt2.Frame()
	if state2.appearance.Dark.Peek() == initialDark {
		t.Fatalf("expected persisted Dark=%v across mounts, got %v", !initialDark, state2.appearance.Dark.Peek())
	}
	tt2.Close()
	assertCleanDiagnostics(t, tt2)
}

func TestTableInspector10kFilterAndColumnsVersion(t *testing.T) {
	tt := ui.NewTesterWith(func() {
		ViewWith(Options{InitialLocation: "/packages/table"})
	}, 1440, 900, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(func() {
		tt.Close()
		assertCleanDiagnostics(t, tt)
	})
	tt.Frame()

	// Verify all 5 default columns (including MRR) fit cleanly without horizontal clipping at 1440x900
	tblNode, okT := tt.AccessByRole(ui.RoleTable, "Tenants data table")
	mrrHdr, okM := tt.AccessByRole(ui.RoleColumnHeader, "MRR")
	if !okT || !okM {
		t.Fatalf("missing table or MRR header: okT=%v okM=%v", okT, okM)
	}
	tblRight := tblNode.Bounds.X + tblNode.Bounds.W
	if mrrHdr.Bounds.X+mrrHdr.Bounds.W > tblRight+0.5 {
		t.Fatalf("MRR header clipped on 1440x900: mrr=%+v table=%+v", mrrHdr.Bounds, tblNode.Bounds)
	}
	for _, sample := range []string{"$250", "Enterprise", "Critical", "EU-Central", "Degraded"} {
		rect, ok := tt.Find(sample)
		if !ok {
			t.Fatalf("missing sample cell %q", sample)
		}
		if rect.X+rect.W > tblRight+0.5 {
			t.Fatalf("cell %q clipped on 1440x900: cell=%+v table=%+v", sample, rect, tblNode.Bounds)
		}
	}
	if !tt.HasExactText("EU-Central") || !tt.HasExactText("Degraded") {
		t.Fatalf("expected untruncated EU-Central and Degraded cells, texts=%v", tt.Texts())
	}

	// Switch to 10,000 rows
	if err := tt.Click("10,000 rows"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("10000") {
		t.Fatalf("expected 10000 matched rows, texts=%v", tt.Texts())
	}

	// Cross-field multi-term GlobalFilter preset ("acme west" -> 1,250 rows)
	if err := tt.Click(`Preset: "acme west"`); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("1250") {
		t.Fatalf("expected multi-term 'acme west' filter to match 1250 rows, texts=%v", tt.Texts())
	}

	// Initial ColumnsVersion is v0 and Mount Count is 1
	if !tt.HasExactText("v0") || !tt.HasExactText("1") {
		t.Fatalf("expected initial ColumnsVersion v0 and Mount Count 1, texts=%v", tt.Texts())
	}

	// Hiding a column MUST bump ColumnsVersion to v1 and Mount Count to 2
	if err := tt.Click("Hide Region Col"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("v1") || !tt.HasExactText("2") {
		t.Fatalf("expected ColumnsVersion v1 and Mount Count 2 after Hide Region Col, texts=%v", tt.Texts())
	}
	if !tt.HasText("SetVisible(region, false)") || !tt.HasText("ColumnsVersion bumped v0 -> v1") {
		t.Fatal("missing SetVisible or ColumnsVersion bump log entry")
	}

	// Resize width must NOT bump ColumnsVersion (stays v1) or Mount Count (stays 2)
	if err := tt.Click("Resize MRR Width (0-Remount)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("v1") || !tt.HasExactText("2") {
		t.Fatalf("width resize unexpectedly changed ColumnsVersion or Mount Count, texts=%v", tt.Texts())
	}
	if !tt.HasText("ColumnsVersion still v1 (0 remount)") {
		t.Fatal("missing width resize 0-remount log entry")
	}
}

func TestSelectionInspectorZeroBasedBindFocus(t *testing.T) {
	tt := ui.NewTesterWith(func() {
		ViewWith(Options{InitialLocation: "/packages/selection"})
	}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(func() {
		tt.Close()
		assertCleanDiagnostics(t, tt)
	})
	tt.Frame()

	if !tt.HasExactText("None (unfocused)") {
		t.Fatal("expected 0-based selection list to start unfocused via BindFocus(-1)")
	}

	if err := tt.Click("Focus Key 0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("Key 0") || tt.HasExactText("None (unfocused)") {
		t.Fatal("expected Focused() to report Key 0")
	}

	if err := tt.Click("ClearFocus()"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("None (unfocused)") {
		t.Fatal("expected ClearFocus() to restore None (unfocused)")
	}

	// Focus Key 0 then remove focused item -> RepairNearest moves focus to Key 1
	if err := tt.Click("Focus Key 0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Remove Focused"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("Key 1") {
		t.Fatal("expected RepairNearest to focus Key 1 after removing Key 0")
	}
}

func TestDBInspectorBatchTxAndUseLive(t *testing.T) {
	tt := ui.NewTesterWith(func() {
		ViewWith(Options{InitialLocation: "/packages/db"})
	}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(func() {
		tt.Close()
		assertCleanDiagnostics(t, tt)
	})

	waitUntil(t, tt, 2*time.Second, func() bool {
		return tt.HasText("Wire persist.OpenApp store")
	})

	if err := tt.Click("Run Atomic Batch Tx (2 ops)"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, tt, 2*time.Second, func() bool {
		return tt.HasExactText("5") && tt.HasText("Tx committed 2 upserts")
	})

	if err := tt.Click("db.Persist Preference: Auto-Archive Done"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	if !tt.HasExactText("ON") {
		t.Fatal("expected Auto-Archive preference to switch ON")
	}
}

func TestRouterInspectorSearchCodecAndGuard(t *testing.T) {
	tt := ui.NewTesterWith(func() {
		ViewWith(Options{InitialLocation: "/packages/router"})
	}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(func() {
		tt.Close()
		assertCleanDiagnostics(t, tt)
	})
	tt.Frame()

	// PreserveOrder=true, SafeChars="," -> ?q=mygo+stack&cat=core,dx
	if !tt.HasExactText("?q=mygo+stack&cat=core,dx") {
		t.Fatalf("expected canonical query ?q=mygo+stack&cat=core,dx, texts=%v", tt.Texts())
	}

	// Toggle PreserveOrder off -> alphabetical keys (?cat=core,dx&q=mygo+stack)
	if err := tt.Click("PreserveOrder"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("?cat=core,dx&q=mygo+stack") {
		t.Fatalf("expected alphabetical query ?cat=core,dx&q=mygo+stack, texts=%v", tt.Texts())
	}

	// Malformed %ZZ query test
	if err := tt.Click("Test Malformed %ZZ"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Decode Error") {
		t.Fatal("expected Decode Error alert for malformed %ZZ")
	}

	// Isolated Navigator + UseLeaveGuard blocking
	if err := tt.Click("Push /notes/42"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Unsaved Changes (Blocks leaving /notes/42)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Push /settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Navigation blocked by UseLeaveGuard") {
		t.Fatal("expected UseLeaveGuard to block navigation to /settings")
	}
	for range 4 {
		if tt.Click("Proceed Anyway") == nil {
			goto proceeded
		}
		tt.Scroll(ui.Point{X: 700, Y: 400}, 0, 300)
		tt.Frame()
	}
	t.Fatal("could not click Proceed Anyway")
proceeded:
	tt.Frame()
	if !tt.HasText("Settings Page (/settings)") {
		t.Fatal("expected Proceed Anyway to complete navigation to /settings")
	}
}

func TestHistoryInspectorUndoRedoCoalesceAndClear(t *testing.T) {
	tt := ui.NewTesterWith(func() {
		ViewWith(Options{InitialLocation: "/packages/history"})
	}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(func() {
		tt.Close()
		assertCleanDiagnostics(t, tt)
	})
	tt.Frame()

	if err := tt.Click("Coalesced Burst (+3)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("Count: 4") || !tt.HasText("Burst Increment (+3 coalesced)") {
		t.Fatalf("expected 3 rapid updates to coalesce into Count: 4, texts=%v", tt.Texts())
	}

	if err := tt.Click("Undo"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("Count: 1") {
		t.Fatal("expected Undo to restore Count: 1 in one step")
	}

	if err := tt.Click("Redo"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("Count: 4") {
		t.Fatal("expected Redo to restore Count: 4")
	}

	if err := tt.Click("Clear History"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("Count: 1") || tt.HasText("Burst Increment (+3 coalesced)") {
		t.Fatal("expected Clear History to reset state and timeline")
	}
}

func TestPaceInspectorDebouncerAndThrottler(t *testing.T) {
	tt := ui.NewTesterWith(func() {
		ViewWith(Options{InitialLocation: "/packages/pace"})
	}, 1280, 800, ui.TesterOptions{ReduceMotion: true})
	t.Cleanup(func() {
		tt.Close()
		assertCleanDiagnostics(t, tt)
	})
	tt.Frame()

	// Rapid burst of 3 clicks -> Raw=3, Throttled leading edge=1, Debounced=0
	for range 3 {
		if err := tt.Click("Burst +1"); err != nil {
			t.Fatal(err)
		}
	}
	tt.Frame()
	if !tt.HasText("THROTTLED fired (300ms): \"burst-1\"") {
		t.Fatal("expected throttler leading edge to fire on burst-1")
	}
	if tt.HasText("DEBOUNCED fired (300ms):") {
		t.Fatal("debouncer fired prematurely before trailing window")
	}

	// Advance past 300ms -> Debouncer fires burst-3, Throttler trailing fires burst-3
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("DEBOUNCED fired (300ms): \"burst-3\"") {
		t.Fatal("expected debouncer trailing edge to fire burst-3")
	}
	if !tt.HasText("THROTTLED fired (300ms): \"burst-3\"") {
		t.Fatal("expected throttler trailing edge to fire burst-3")
	}

	// Trigger Burst +1 then Cancel Pending -> neither fires after Advance
	if err := tt.Click("Burst +1"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Cancel Pending"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	if tt.HasText("DEBOUNCED fired (300ms): \"burst-4\"") {
		t.Fatal("debouncer fired after Cancel Pending")
	}

	// TriggerNow executes synchronously even during cooldown
	if err := tt.Click("TriggerNow (Throttler)"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("THROTTLED fired (300ms): \"now-5\"") {
		t.Fatal("expected TriggerNow to execute throttler immediately")
	}
}
