package generated_test

import (
	"errors"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/examples/notes/generated"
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

func TestGeneratedNotesCRUDAndFlows(t *testing.T) {
	store := notesapi.NewStore()
	fetchGate := make(chan struct{})
	store.SetFetchGate(fetchGate)

	app, err := generated.NewApp(store, "/orgs/acme")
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

	// 1. Navigate to nested URL /orgs/acme/notes/1?tab=edit via generated route + Link.
	if err := tt.Click("Edit #1: Architecture RFC"); err != nil {
		t.Fatalf("click note link: %v", err)
	}
	tt.Frame()

	if got := app.Nav.Location(); got != "/orgs/acme/notes/1?tab=edit" {
		t.Fatalf("expected /orgs/acme/notes/1?tab=edit, got %q", got)
	}
	if !tt.HasText("Org: acme") || !tt.HasText("Note #1 (edit)") {
		t.Fatalf("expected parent org + child note + tab=edit, texts=%v", tt.Texts())
	}

	// 2. Placeholder data renders while fetch is gated without hydrating the form.
	if !tt.HasText("Cached[placeholder]: Loading note...") {
		t.Fatalf("expected placeholder data while loading, texts=%v", tt.Texts())
	}
	if app.ActiveNote == nil || app.ActiveNote.State.Title.Peek() != "" {
		t.Fatalf("expected clean empty form while placeholder active, got %+v", app.ActiveNote)
	}

	// Unblock fetch -> 3. Form hydrates via generated State.ResetTo and stays clean.
	close(fetchGate)
	store.SetFetchGate(nil)
	waitUntil(t, func() bool {
		tt.Frame()
		return tt.HasText("Cached[v1]: Architecture RFC") && app.ActiveNote.State.Title.Peek() == "Architecture RFC"
	})
	if app.ActiveNote.State.Form.PeekDirty() {
		t.Fatal("expected clean form right after initial ResetTo hydration")
	}

	// 3b. Dirty edit protection against background refresh.
	app.ActiveNote.State.Title.Set("Draft In Progress")
	tt.Frame()
	if !app.ActiveNote.State.Form.PeekDirty() {
		t.Fatal("expected form to become dirty after edit")
	}
	store.SeedServerNote("acme", 1, "External Server Title", "External Server Body")
	if err := tt.Click("Refresh Note"); err != nil {
		t.Fatalf("click Refresh Note: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return tt.HasText("Cached[v2]: External Server Title")
	})
	if got := app.ActiveNote.State.Title.Peek(); got != "Draft In Progress" {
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
	app.ActiveNote.State.Title.Set("Optimistic Title")
	app.ActiveNote.State.Body.Set("Updated note body content.")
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
		return app.ActiveNote.State.Form.PeekPhase() == form.FormSubmitFailed &&
			tt.HasText("Cached[v2]: External Server Title")
	})
	if !tt.HasText("FormError: 500 internal server error") {
		t.Fatalf("expected form error banner after 500 failure, texts=%v", tt.Texts())
	}

	// 6. Client cross-field check + server 422 FieldErrors mapping.
	app.ActiveNote.State.Title.Set("Same Text")
	app.ActiveNote.State.Body.Set("Same Text")
	tt.Frame()
	if err := tt.Click("Save Note"); err != nil {
		t.Fatalf("click Save Note for cross-field check: %v", err)
	}
	tt.Frame()
	if got := app.ActiveNote.State.Body.Error(); got != "body must differ from title" {
		t.Fatalf("expected client cross-field error on body, got %q", got)
	}

	app.ActiveNote.State.Title.Set("strict")
	app.ActiveNote.State.Body.Set("short")
	tt.Frame()
	if err := tt.Click("Save Note"); err != nil {
		t.Fatalf("click Save Note for 422 check: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return app.ActiveNote.State.Form.PeekPhase() == form.FormSubmitFailed &&
			app.ActiveNote.State.Title.Error() != ""
	})
	if got := app.ActiveNote.State.Title.Error(); got != "strict title requires a longer body" {
		t.Fatalf("expected 422 title error, got %q", got)
	}
	if got := app.ActiveNote.State.Body.Error(); got != "body must be at least 12 characters when title is strict" {
		t.Fatalf("expected 422 body error, got %q", got)
	}

	// 7. Successful save -> AutoRebase + leave guard pass + InvalidateTag refreshes detail & list.
	beforeNoteFetches := store.NoteFetchCount("acme", 1)
	beforeListFetches := store.ListFetchCount("acme")
	refetchGate := make(chan struct{})
	store.SetFetchGate(refetchGate)
	app.ActiveNote.State.Title.Set("Final Clean Title")
	app.ActiveNote.State.Body.Set("Final clean note body.")
	tt.Frame()

	if err := tt.Click("Save Note"); err != nil {
		t.Fatalf("click Save Note for success: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return app.ActiveNote.State.Form.PeekPhase() == form.FormSubmitted &&
			!app.ActiveNote.State.Form.PeekDirty()
	})
	close(refetchGate)
	store.SetFetchGate(nil)
	waitUntil(t, func() bool {
		tt.Frame()
		return store.NoteFetchCount("acme", 1) > beforeNoteFetches &&
			tt.HasText("Cached[v3]: Final Clean Title")
	})

	if err := tt.Click("Back to Org"); err != nil {
		t.Fatalf("click Back to Org after AutoRebase: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return app.Nav.Location() == "/orgs/acme" &&
			store.ListFetchCount("acme") > beforeListFetches &&
			tt.HasText("Edit #1: Final Clean Title")
	})

	// Create and Delete CRUD actions on /orgs/acme.
	if err := tt.Click("Create Note"); err != nil {
		t.Fatalf("click Create Note: %v", err)
	}
	waitUntil(t, func() bool {
		tt.Frame()
		return tt.HasText("Edit #3: New Generated Note")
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
		return app.ActiveNote.State.Title.Peek() == "Final Clean Title"
	})
	app.ActiveNote.State.Title.Set("Unsaved Discardable Edit")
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
