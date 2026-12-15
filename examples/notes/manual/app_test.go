package manual_test

import (
	"errors"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/examples/notes/manual"
	"github.com/Cyenoch/mygostack/examples/notes/notesapi"
	"github.com/Cyenoch/mygostack/form"
	"github.com/egoist/mygo/ui"
)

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

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}

func TestManualNotesCRUDAndFlows(t *testing.T) {
	store := notesapi.NewStore()
	fetchGate := make(chan struct{})
	store.SetFetchGate(fetchGate)

	// Start at /orgs/acme so the notes list is fetched and cached first.
	app, err := manual.NewApp(store, "/orgs/acme")
	if err != nil {
		t.Fatalf("NewApp failed: %v", err)
	}
	defer app.Close()

	tt := ui.NewTester(app.View, 600, 480)
	defer tt.Close()
	defer assertTesterClean(t, tt)

	waitUntil(t, func() bool {
		tt.Frame()
		return tt.HasText("Org: acme") && tt.HasText("Edit #1: Architecture RFC")
	})
	if got := store.ListFetchCount("acme"); got != 1 {
		t.Fatalf("expected 1 list fetch for acme, got %d", got)
	}

	// 1. Navigate to nested URL /orgs/acme/notes/1?tab=edit via Link click.
	if err := tt.Click("Edit #1: Architecture RFC"); err != nil {
		t.Fatalf("click note link: %v", err)
	}
	tt.Frame()

	if got := app.Nav.Location(); got != "/orgs/acme/notes/1?tab=edit" {
		t.Fatalf("expected /orgs/acme/notes/1?tab=edit, got %q", got)
	}
	if !tt.HasText("Org: acme") || !tt.HasText("Note #1 (edit)") {
		t.Fatalf("expected parent layout + child route + tab=edit, texts=%v", tt.Texts())
	}

	// 2. While detail fetch is gated, QueryDef.WithPlaceholder renders immediately and does not hydrate form.
	if !tt.HasText("Cached[placeholder]: Loading note...") {
		t.Fatalf("expected placeholder data while loading, texts=%v", tt.Texts())
	}
	if app.ActiveNote == nil || app.ActiveNote.Title.Peek() != "" {
		t.Fatalf("expected empty clean form while placeholder is active, got %+v", app.ActiveNote)
	}

	// Unblock fetch -> 3. Form hydrates via ResetTo and remains clean.
	close(fetchGate)
	store.SetFetchGate(nil)
	waitUntil(t, func() bool {
		tt.Frame()
		return tt.HasText("Cached[v1]: Architecture RFC") && app.ActiveNote.Title.Peek() == "Architecture RFC"
	})
	if app.ActiveNote.Form.PeekDirty() {
		t.Fatal("expected clean form right after initial ResetTo hydration")
	}

	// 3b. User begins editing (form becomes dirty) -> background refresh must NOT overwrite user input.
	app.ActiveNote.Title.Set("Draft In Progress")
	tt.Frame()
	if !app.ActiveNote.Form.PeekDirty() {
		t.Fatal("expected form to become dirty after user edit")
	}
	store.SeedServerNote("acme", 1, "External Server Title", "External Server Body")
	if err := tt.Click("Refresh Note"); err != nil {
		t.Fatalf("click Refresh Note: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return tt.HasText("Cached[v2]: External Server Title")
	})
	if got := app.ActiveNote.Title.Peek(); got != "Draft In Progress" {
		t.Fatalf("background refresh overwrote dirty user input: got %q", got)
	}

	// Tab switch on same path omits default "view" and never triggers leave guard.
	if err := tt.Click("Tab: View"); err != nil {
		t.Fatalf("click Tab: View: %v", err)
	}
	tt.Frame()
	if got := app.Nav.Location(); got != "/orgs/acme/notes/1" {
		t.Fatalf("expected default tab=view omitted from URL, got %q", got)
	}
	if app.ActiveNote.Blocker.IsBlocked() || !tt.HasText("Note #1 (view)") {
		t.Fatalf("expected same-path tab switch without blocking, texts=%v", tt.Texts())
	}
	if err := tt.Click("Tab: Edit"); err != nil {
		t.Fatalf("click Tab: Edit: %v", err)
	}
	tt.Frame()
	if got := app.Nav.Location(); got != "/orgs/acme/notes/1?tab=edit" {
		t.Fatalf("expected /orgs/acme/notes/1?tab=edit, got %q", got)
	}

	// 4. UseLeaveGuard blocks navigation while dirty; Stay cancels pending nav.
	if err := tt.Click("Back to Org"); err != nil {
		t.Fatalf("click Back to Org: %v", err)
	}
	tt.Frame()
	if !app.ActiveNote.Blocker.IsBlocked() || !tt.HasText("Unsaved changes") {
		t.Fatalf("expected leave guard to block dirty navigation, texts=%v", tt.Texts())
	}
	if got := app.Nav.Location(); got != "/orgs/acme/notes/1?tab=edit" {
		t.Fatalf("expected URL to remain on note page while blocked, got %q", got)
	}
	if err := tt.Click("Stay"); err != nil {
		t.Fatalf("click Stay: %v", err)
	}
	tt.Frame()
	if app.ActiveNote.Blocker.IsBlocked() {
		t.Fatal("expected Stay to clear blocked navigation")
	}

	// 5. Optimistic update via SetDataRollback + exact atomic rollback on server error.
	updateGate := make(chan struct{})
	store.SetUpdateGate(updateGate)
	store.SetNextUpdateError(errors.New("500 internal server error"))
	app.ActiveNote.Title.Set("Optimistic Title")
	app.ActiveNote.Body.Set("Updated note body content.")
	tt.Frame()

	if err := tt.Click("Save Note"); err != nil {
		t.Fatalf("click Save Note: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return tt.HasText("Cached[v2]: Optimistic Title")
	})
	close(updateGate)
	store.SetUpdateGate(nil)
	waitUntil(t, func() bool {
		tt.Frame()
		return app.ActiveNote.Form.PeekPhase() == form.FormSubmitFailed &&
			tt.HasText("Cached[v2]: External Server Title")
	})
	if !tt.HasText("FormError: 500 internal server error") {
		t.Fatalf("expected form error banner after 500 failure, texts=%v", tt.Texts())
	}
	if !app.ActiveNote.Form.PeekDirty() {
		t.Fatal("expected form to stay dirty after failed save")
	}

	// 6. Client cross-field check + server 422 FieldErrors mapping (including title + cross-field body).
	app.ActiveNote.Title.Set("Same Text")
	app.ActiveNote.Body.Set("Same Text")
	tt.Frame()
	if err := tt.Click("Save Note"); err != nil {
		t.Fatalf("click Save Note for cross-field check: %v", err)
	}
	tt.Frame()
	if got := app.ActiveNote.Body.Error(); got != "body must differ from title" {
		t.Fatalf("expected client cross-field error on body, got %q", got)
	}

	app.ActiveNote.Title.Set("strict")
	app.ActiveNote.Body.Set("short")
	tt.Frame()
	if err := tt.Click("Save Note"); err != nil {
		t.Fatalf("click Save Note for 422 check: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return app.ActiveNote.Form.PeekPhase() == form.FormSubmitFailed &&
			app.ActiveNote.Title.Error() != ""
	})
	if got := app.ActiveNote.Title.Error(); got != "strict title requires a longer body" {
		t.Fatalf("expected 422 title error, got %q", got)
	}
	if got := app.ActiveNote.Body.Error(); got != "body must be at least 12 characters when title is strict" {
		t.Fatalf("expected 422 body error, got %q", got)
	}

	// 7. Successful save -> AutoRebase clears dirty + leave guard allows exit + InvalidateTag refreshes detail & list.
	beforeNoteFetches := store.NoteFetchCount("acme", 1)
	beforeListFetches := store.ListFetchCount("acme")
	app.ActiveNote.Title.Set("Final Clean Title")
	app.ActiveNote.Body.Set("Final clean note body.")
	tt.Frame()

	if err := tt.Click("Save Note"); err != nil {
		t.Fatalf("click Save Note for success: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return app.ActiveNote.Form.PeekPhase() == form.FormSubmitted &&
			!app.ActiveNote.Form.PeekDirty() &&
			store.NoteFetchCount("acme", 1) > beforeNoteFetches
	})

	// Leave guard now allows navigation back to /orgs/acme without blocking.
	if err := tt.Click("Back to Org"); err != nil {
		t.Fatalf("click Back to Org after AutoRebase: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return app.Nav.Location() == "/orgs/acme" &&
			store.ListFetchCount("acme") > beforeListFetches &&
			tt.HasText("Edit #1: Final Clean Title")
	})

	// Also verify Create and Delete CRUD actions on /orgs/acme invalidate the list.
	if err := tt.Click("Create Note"); err != nil {
		t.Fatalf("click Create Note: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return tt.HasText("Edit #3: New Manual Note")
	})
	if err := tt.Click("Delete #2"); err != nil {
		t.Fatalf("click Delete #2: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return !tt.HasText("Edit #2: Release Checklist")
	})

	// Verify Leave anyway (blocker.Proceed) navigates when confirmed while dirty.
	if err := tt.Click("Edit #1: Final Clean Title"); err != nil {
		t.Fatalf("re-open note #1: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return app.ActiveNote.Title.Peek() == "Final Clean Title"
	})
	app.ActiveNote.Title.Set("Unsaved Discardable Edit")
	tt.Frame()
	if err := tt.Click("Back to Org"); err != nil {
		t.Fatalf("click Back to Org while dirty: %v", err)
	}
	tt.Frame()
	if !app.ActiveNote.Blocker.IsBlocked() {
		t.Fatal("expected leave guard to block")
	}
	if err := tt.Click("Leave anyway"); err != nil {
		t.Fatalf("click Leave anyway: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return app.Nav.Location() == "/orgs/acme"
	})
}
