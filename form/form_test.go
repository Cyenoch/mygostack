package form_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"
	"weak"

	"github.com/Cyenoch/mygostack/form"
	"github.com/egoist/mygo/ui"
)

type validationErr struct {
	fields map[string]string
}

func (e validationErr) Error() string                  { return "validation failed" }
func (e validationErr) FieldErrors() map[string]string { return e.fields }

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

func TestWindowlessFormFSMScopeLinkedAndFieldErrors(t *testing.T) {
	// Pure Go test without any ui.Tester / window!
	f := form.New()

	username := form.NewField(f, "",
		form.WithValidate(func(s string) string {
			if len(s) < 3 {
				return "min 3 chars"
			}
			return ""
		}),
	).WithName("username")
	tags := form.NewFieldFunc(f, []string{"go"}, slices.Equal,
		form.WithValidate(func(v []string) string {
			if len(v) == 0 {
				return "pick at least one tag"
			}
			return ""
		}),
	).WithName("tags")
	password := form.NewField(f, "").WithName("password")
	confirm := form.NewField(f, "",
		form.WithValidate(func(v string) string {
			if v != password.Peek() {
				return "mismatch"
			}
			return ""
		}),
	).WithName("confirm").WithListenTo(password)

	shipping := f.Scope("shipping")
	shipCity := form.NewField(shipping, "",
		form.WithValidate(func(s string) string {
			if s == "" {
				return "city required"
			}
			return ""
		}),
	).WithName("city")
	billingEnabled := true
	billing := f.Scope("billing")
	billing.ActiveWhen(func() bool { return billingEnabled })
	billCity := form.NewField(billing, "",
		form.WithValidate(func(s string) string {
			if s == "" {
				return "billing city required"
			}
			return ""
		}),
	).WithName("city")

	// InitialMode is ValidateOnBlur: editing username doesn't error until Blur.
	username.Set("ab")
	if username.PeekStatus().Phase != form.FieldIdle || !username.PeekDirty() {
		t.Fatalf("expected Idle+Dirty before blur, got %+v dirty=%v", username.PeekStatus(), username.PeekDirty())
	}
	// Editing back to baseline resets Dirty() on the fly.
	username.Set("")
	if username.PeekDirty() {
		t.Fatal("expected Dirty() to return false when value equals baseline")
	}

	// Blur triggers validation -> Invalid(ErrorSync); RevalidateMode=OnChange fixes immediately on edit.
	username.Set("ab")
	username.Blur()
	if st := username.PeekStatus(); st.Phase != form.FieldInvalid || st.Source != form.ErrorSync || st.Msg != "min 3 chars" {
		t.Fatalf("expected sync error after blur, got %+v", st)
	}
	username.Set("alice")
	if st := username.PeekStatus(); st.Phase != form.FieldValid || st.Msg != "" {
		t.Fatalf("expected OnChange revalidation to clear error, got %+v", st)
	}

	// WithListenTo: untouched confirm does NOT complain while typing password; once touched, it updates!
	password.Set("secret123")
	if confirm.PeekStatus().Phase != form.FieldIdle {
		t.Fatalf("untouched confirm should stay Idle, got %+v", confirm.PeekStatus())
	}
	confirm.Set("wrong")
	confirm.Blur()
	if confirm.PeekStatus().Phase != form.FieldInvalid {
		t.Fatalf("expected confirm mismatch, got %+v", confirm.PeekStatus())
	}
	password.Set("wrong")
	if confirm.PeekStatus().Phase != form.FieldValid {
		t.Fatalf("expected linked revalidation to clear mismatch, got %+v", confirm.PeekStatus())
	}

	// Non-comparable []string field via NewFieldFunc.
	tags.Set(nil)
	tags.Blur()
	if tags.PeekStatus().Phase != form.FieldInvalid {
		t.Fatalf("expected empty []string tags invalid, got %+v", tags.PeekStatus())
	}
	tags.Set([]string{"go", "mygo"})
	if tags.PeekStatus().Phase != form.FieldValid {
		t.Fatalf("expected tags valid, got %+v", tags.PeekStatus())
	}

	// Inactive scope must be skipped on Submit!
	shipCity.Set("Seattle")
	billingEnabled = false // billCity is empty, but inactive!
	var submitReentry bool
	ok := f.Submit(func(ctx context.Context) error {
		// Inside Submit, Phase is FormSubmitting and re-entrant Submit is locked.
		if f.PeekPhase() != form.FormSubmitting {
			return fmt.Errorf("expected FormSubmitting, got %v", f.PeekPhase())
		}
		submitReentry = f.Submit(func(context.Context) error { return nil })
		// Edits during FormSubmitting do NOT cancel ctx when CancelOnEdit=false.
		username.Set("alice2")
		if ctx.Err() != nil {
			return errors.New("unexpected ctx cancellation")
		}
		return fmt.Errorf("wrap: %w", validationErr{fields: map[string]string{
			"shipping.city": "unsupported zip",
		}})
	})
	if ok || submitReentry {
		t.Fatalf("expected server FieldErrors failure and re-entrancy lock, ok=%v reentry=%v", ok, submitReentry)
	}
	// Crucial Red Team Bug #7 check: FieldErrors MUST stay FormSubmitFailed, NEVER FormSubmitted!
	if f.PeekPhase() != form.FormSubmitFailed {
		t.Fatalf("expected FormSubmitFailed on FieldErrors, got %v", f.PeekPhase())
	}
	if st := shipCity.PeekStatus(); st.Phase != form.FieldInvalid || st.Source != form.ErrorServer || st.Msg != "unsupported zip" {
		t.Fatalf("expected shipping.city ErrorServer, got %+v", st)
	}

	// Editing shipCity clears ErrorServer, then successful submit + Rebase cleans Dirty().
	shipCity.Set("Portland")
	if shipCity.PeekStatus().Source == form.ErrorServer {
		t.Fatal("expected editing field to clear ErrorServer")
	}
	if !f.Submit(func(context.Context) error { return nil }) {
		t.Fatal("expected submit success")
	}
	if f.PeekPhase() != form.FormSubmitted {
		t.Fatalf("expected FormSubmitted, got %v", f.PeekPhase())
	}
	f.Rebase()
	if f.PeekDirty() {
		t.Fatal("expected Dirty() == false after Rebase")
	}

	// ResetTo updates baseline and clears dirty.
	username.ResetTo("bob")
	if username.Peek() != "bob" || username.PeekDirty() || username.PeekStatus().Phase != form.FieldIdle {
		t.Fatalf("unexpected ResetTo state: val=%q dirty=%v status=%+v", username.Peek(), username.PeekDirty(), username.PeekStatus())
	}
	_ = billCity
}

func TestTesterDebounceRaceFlushAndFocusFirstError(t *testing.T) {
	var asyncCalls atomic.Int32
	gate := make(chan struct{})
	releaseOld := make(chan struct{})

	var onInvalidName string
	f2 := form.New(form.FormOptions{
		OnInvalid: func(info form.FieldInfo) { onInvalidName = info.Name },
	})
	u2 := form.NewField(f2, "",
		form.WithValidate(func(s string) string {
			if len(s) < 3 {
				return "too short"
			}
			return ""
		}),
		form.WithAsyncValidate(func(ctx context.Context, v string) (string, error) {
			n := asyncCalls.Add(1)
			if n == 1 {
				close(gate)
				// Ignore ctx to test gen monotonic guard!
				<-releaseOld
				return "stale error", nil
			}
			if v == "taken" {
				return "already taken", nil
			}
			if v == "neterr" {
				return "", errors.New("503 unavailable")
			}
			return "", nil
		}, 300*time.Millisecond),
	).WithName("username")
	e2 := form.NewField(f2, "",
		form.WithValidate(func(s string) string {
			if s == "" {
				return "email required"
			}
			return ""
		}),
	).WithName("email")

	var focusedEmail bool
	showForm := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(showForm.Get, func() {
			ui.Form(func() {
				form.FormField(u2, "Username", func() {
					ui.TextInput(u2.Signal())
				})
				fe := form.FormField(e2, "Email", func() {
					ui.TextInput(e2.Signal())
				})
				fe.Control().OnFocus(func(in bool) {
					if in {
						focusedEmail = true
					}
				})
			})
		})
	}, 400, 300)
	defer assertTesterClean(t, tt)

	// 1. Short sync error must short-circuit without starting debounce timer or async fetch!
	u2.Set("ab")
	u2.Blur()
	if u2.PeekStatus().Phase != form.FieldInvalid || tt.Timers() != 0 || asyncCalls.Load() != 0 {
		t.Fatalf("expected sync short-circuit with 0 timers, status=%+v timers=%d async=%d", u2.PeekStatus(), tt.Timers(), asyncCalls.Load())
	}

	// 2. Valid sync -> enters FieldDebouncing (1 c.After timer); edit again before 300ms -> resets debounce.
	u2.Set("alice")
	if u2.PeekStatus().Phase != form.FieldDebouncing || tt.Timers() != 1 {
		t.Fatalf("expected FieldDebouncing + 1 timer, status=%+v timers=%d", u2.PeekStatus(), tt.Timers())
	}
	tt.Advance(200 * time.Millisecond)
	if asyncCalls.Load() != 0 {
		t.Fatalf("debounce should not fire before 300ms, calls=%d", asyncCalls.Load())
	}
	u2.Set("bob1") // resets 300ms debounce!
	tt.Advance(150 * time.Millisecond)
	if asyncCalls.Load() != 0 {
		t.Fatalf("debounce should reset on edit, calls=%d", asyncCalls.Load())
	}
	tt.Advance(200 * time.Millisecond)
	<-gate // async call #1 ("bob1") is in flight!

	// 3. Supersede with "taken" while call #1 is in flight, then let call #1 return stale error!
	u2.Set("taken")
	tt.Advance(320 * time.Millisecond)
	deadline := time.Now().Add(300 * time.Millisecond)
	for u2.PeekStatus().Phase != form.FieldInvalid && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	close(releaseOld) // call #1 returns "stale error", MUST be ignored due to gen mismatch!
	tt.Frame()
	if st := u2.PeekStatus(); st.Msg != "already taken" || st.Source != form.ErrorAsync {
		t.Fatalf("expected gen guard to preserve 'already taken' (ErrorAsync), got %+v", st)
	}

	// 4. Transport error distinction (err != nil -> ErrorTransport).
	u2.Set("neterr")
	tt.Advance(320 * time.Millisecond)
	deadline = time.Now().Add(300 * time.Millisecond)
	for u2.PeekStatus().Source != form.ErrorTransport && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	if st := u2.PeekStatus(); st.Phase != form.FieldInvalid || st.Source != form.ErrorTransport {
		t.Fatalf("expected ErrorTransport, got %+v", st)
	}

	// 5. Fix username (enters debounce) and immediately Submit with invalid email ->
	// Submit flushes debounce immediately, transitions FormValidating -> FormIdle, and focuses email!
	u2.Set("validuser")
	if u2.PeekStatus().Phase != form.FieldDebouncing {
		t.Fatalf("expected FieldDebouncing, got %+v", u2.PeekStatus())
	}
	f2.Submit(func(context.Context) error { return nil })
	deadline = time.Now().Add(300 * time.Millisecond)
	for f2.PeekPhase() != form.FormIdle && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	tt.Frame()
	if onInvalidName != "email" || !focusedEmail {
		t.Fatalf("expected FocusFirstError to focus email, onInvalid=%q focused=%v", onInvalidName, focusedEmail)
	}
	// Unmounting the form cleans up all field debounce timers (and after 1 blink cycle, TextInput's caret timer).
	showForm.Set(false)
	tt.Frame()
	tt.Advance(600 * time.Millisecond)
	if tt.Timers() != 0 {
		t.Fatalf("expected 0 timers remaining after form unmount, got %d", tt.Timers())
	}
}

type itemRow struct {
	form.RowScope
	Sku *form.Field[string]
}

func TestArrayFieldDynamicAddRemoveZeroWatchAndTimerLeaks(t *testing.T) {
	f := form.New()
	var rows *form.ArrayField[*itemRow]
	makeRow := func(sku string) *itemRow {
		r := &itemRow{}
		r.Sku = form.NewField(&r.RowScope, sku,
			form.WithValidate(func(s string) string {
				if s == "" {
					return "required"
				}
				return ""
			}),
			form.WithAsyncValidate(func(_ context.Context, s string) (string, error) {
				return "", nil
			}, 250*time.Millisecond),
		).WithName("sku")
		return r
	}
	rows = form.NewArrayField(f, []string{"A"}, makeRow).WithName("items")

	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			ui.Button("Add").OnClick(func() {
				// Creating fields inside OnClick MUST NOT leak Watch/Current!
				rows.Append(makeRow("B"))
			})
			ui.For(rows.Items(), (*itemRow).Key, func(row *itemRow) {
				ui.Row().Children(func() {
					ui.Textf("#%d", rows.IndexOf(row))
					form.FormField(row.Sku, "SKU", func() {
						ui.TextInput(row.Sku.Signal())
					})
					ui.Button("Del-"+row.Sku.Peek()).OnClick(func() {
						rows.Remove(row.Key())
					})
				})
			})
		})
	}, 500, 400)
	defer assertTesterClean(t, tt)

	for range 3 {
		if err := tt.Click("Add"); err != nil {
			t.Fatal(err)
		}
	}
	cur := rows.PeekItems()
	if len(cur) != 4 {
		t.Fatalf("expected 4 rows, got %d", len(cur))
	}

	// Edit via Signal() directly then Blur rows 1..3 (proving Watch & OnBlur debounce are live),
	// then Remove rows 1..3 and verify both Watches and c.After timers are 100% disposed!
	for i := 1; i < len(cur); i++ {
		cur[i].Sku.Signal().Set("B-edited")
		cur[i].Sku.Blur()
	}
	if tt.Timers() != 3 {
		t.Fatalf("expected 3 active row debounce timers, got %d", tt.Timers())
	}
	removed := slices.Clone(cur[1:])
	for _, r := range removed {
		rows.Remove(r.Key())
	}
	tt.Frame()

	if tt.Timers() != 0 {
		t.Fatalf("Timer leak detected after row removal! timers=%d", tt.Timers())
	}

	// Mutating removed rows' Signals directly must NOT fire any leaked Watch or start timers.
	for _, r := range removed {
		prevStatus := r.Sku.PeekStatus()
		r.Sku.Signal().Set("after-remove")
		if r.Sku.PeekStatus() != prevStatus || tt.Timers() != 0 {
			t.Fatalf("Watch leak detected on removed row! status=%+v timers=%d", r.Sku.PeekStatus(), tt.Timers())
		}
	}

	// Verify array server field error mapping items[0].sku.
	f.ApplyFieldErrors(map[string]string{"items[0].sku": "duplicate sku"})
	if st := rows.PeekItems()[0].Sku.PeekStatus(); st.Source != form.ErrorServer || st.Msg != "duplicate sku" {
		t.Fatalf("expected items[0].sku server error, got %+v", st)
	}
}

func TestTesterSubmitLockAndCancelOnEdit(t *testing.T) {
	// 1. Default FormSubmitting locks against re-entry and does NOT cancel POST on keystroke.
	f1 := form.New()
	name1 := form.NewField(f1, "alice").WithName("name")
	started := make(chan struct{})
	release := make(chan struct{})
	var ctxCancelled atomic.Bool

	tt1 := ui.NewTester(func() {
		form.FormField(name1, "Name", func() {
			ui.TextInput(name1.Signal())
		})
	}, 300, 200)
	defer assertTesterClean(t, tt1)

	ok := f1.Submit(func(ctx context.Context) error {
		close(started)
		<-release
		ctxCancelled.Store(ctx.Err() != nil)
		return validationErr{fields: map[string]string{"name": "taken"}}
	})
	if !ok {
		t.Fatal("expected Submit to start")
	}
	<-started
	if f1.PeekPhase() != form.FormSubmitting {
		t.Fatalf("expected FormSubmitting, got %v", f1.PeekPhase())
	}
	// Re-entry blocked and edit does NOT cancel non-idempotent POST!
	if f1.Submit(func(context.Context) error { return nil }) {
		t.Fatal("expected re-entrant Submit blocked")
	}
	name1.Set("alice2")
	close(release)
	deadline := time.Now().Add(300 * time.Millisecond)
	for f1.PeekPhase() == form.FormSubmitting && time.Now().Before(deadline) {
		tt1.Frame()
		time.Sleep(2 * time.Millisecond)
	}
	tt1.Frame()
	if ctxCancelled.Load() {
		t.Fatal("default FormSubmitting must NOT cancel POST on keystroke")
	}
	if f1.PeekPhase() != form.FormSubmitFailed || name1.PeekStatus().Source != form.ErrorServer {
		t.Fatalf("expected FormSubmitFailed + ErrorServer, phase=%v status=%+v", f1.PeekPhase(), name1.PeekStatus())
	}

	// 2. Explicit CancelOnEdit: true cancels in-flight submit when edited.
	f2 := form.New(form.FormOptions{CancelOnEdit: true})
	name2 := form.NewField(f2, "bob").WithName("name")
	started2 := make(chan struct{})
	var cancelled2 atomic.Bool
	tt2 := ui.NewTester(func() {
		form.FormField(name2, "Name", func() {
			ui.TextInput(name2.Signal())
		})
	}, 300, 200)
	defer assertTesterClean(t, tt2)

	f2.Submit(func(ctx context.Context) error {
		close(started2)
		<-ctx.Done()
		cancelled2.Store(true)
		return ctx.Err()
	})
	<-started2
	name2.Set("bob2")
	deadline = time.Now().Add(300 * time.Millisecond)
	for !cancelled2.Load() && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if !cancelled2.Load() || f2.PeekPhase() != form.FormIdle {
		t.Fatalf("expected CancelOnEdit to cancel ctx and return FormIdle, cancelled=%v phase=%v", cancelled2.Load(), f2.PeekPhase())
	}
}

type regRow struct {
	form.RowScope
	V *form.Field[int]
}

func newRegRow(i int) *regRow {
	r := &regRow{}
	r.V = form.NewField(&r.RowScope, i)
	return r
}

func TestRound1FormRegressions(t *testing.T) {
	t.Run("ArrayPendingAndWindowDiscovery", func(t *testing.T) {
		fm := form.New()
		arr := form.NewArrayField(fm, []int{1, 2}, newRegRow)
		gate := make(chan struct{})
		for _, x := range arr.PeekItems() {
			x.V.WithAsyncValidate(func(_ context.Context, i int) (string, error) {
				if i == 2 {
					<-gate
					return "invalid row 2", nil
				}
				return "", nil
			}, 0)
		}
		var submitBg atomic.Bool
		tt := ui.NewTester(func() {
			for _, x := range arr.PeekItems() {
				form.BindField(x.V)
			}
			ui.Text("array-only")
		}, 300, 200)
		defer assertTesterClean(t, tt)

		fm.Submit(func(context.Context) error {
			submitBg.Store(true)
			return nil
		})
		tt.Frame()
		if fm.PeekPhase() != form.FormValidating || submitBg.Load() {
			t.Fatalf("expected FormValidating while row 2 pending, phase=%v submitted=%v", fm.PeekPhase(), submitBg.Load())
		}
		close(gate)
		deadline := time.Now().Add(300 * time.Millisecond)
		for fm.PeekPhase() == form.FormValidating && time.Now().Before(deadline) {
			tt.Frame()
			time.Sleep(time.Millisecond)
		}
		if fm.PeekPhase() != form.FormIdle || arr.PeekItems()[1].V.PeekStatus().Phase != form.FieldInvalid {
			t.Fatalf("expected FormIdle with row 2 invalid, phase=%v row2=%+v", fm.PeekPhase(), arr.PeekItems()[1].V.PeekStatus())
		}
	})

	t.Run("AutoRebaseSnapshotPreservesUnsentEdits", func(t *testing.T) {
		fm := form.New(form.FormOptions{AutoRebase: true})
		x := form.NewField(fm, "a")
		arr := form.NewArrayField(fm, []int{1}, newRegRow)
		tt := ui.NewTester(func() {
			form.BindField(x)
			ui.Text("rebase")
		}, 300, 200)
		defer assertTesterClean(t, tt)

		x.Set("sent")
		rel := make(chan struct{})
		fm.Submit(func(context.Context) error {
			<-rel
			return nil
		})
		// Edit both field and array while POST is in flight.
		x.Set("unsent")
		arr.Append(newRegRow(2))
		close(rel)
		deadline := time.Now().Add(300 * time.Millisecond)
		for fm.PeekPhase() == form.FormSubmitting && time.Now().Before(deadline) {
			tt.Frame()
			time.Sleep(time.Millisecond)
		}
		if fm.PeekPhase() != form.FormSubmitted || !fm.PeekDirty() {
			t.Fatalf("expected FormSubmitted and Dirty=true for unsent edits, phase=%v dirty=%v", fm.PeekPhase(), fm.PeekDirty())
		}
		if x.Reset(); x.Peek() != "sent" {
			t.Fatalf("expected baseline promoted to 'sent', got %q", x.Peek())
		}
	})

	t.Run("StaleBlurEditAndResetToDiscardOldAsync", func(t *testing.T) {
		fm := form.New()
		rel1 := make(chan struct{})
		x1 := form.NewField(fm, "old", form.WithAsyncValidate(func(_ context.Context, s string) (string, error) {
			<-rel1
			return s, nil
		}, 0))
		rel2 := make(chan struct{})
		x2 := form.NewField(fm, "old", form.WithAsyncValidate(func(_ context.Context, s string) (string, error) {
			<-rel2
			return s, nil
		}, 0))
		tt := ui.NewTester(func() {
			form.BindField(x1)
			form.BindField(x2)
			ui.Text("stale")
		}, 300, 200)
		defer assertTesterClean(t, tt)

		x1.Blur()
		x1.Set("new")
		close(rel1)
		x2.Blur()
		x2.ResetTo("new")
		close(rel2)
		tt.Frame()
		time.Sleep(15 * time.Millisecond)
		tt.Frame()
		if x1.PeekStatus().Msg == "old" || x2.PeekStatus().Msg == "old" {
			t.Fatalf("stale async validator overwrote x1=%+v x2=%+v", x1.PeekStatus(), x2.PeekStatus())
		}
	})

	t.Run("PendingCanceledAndCrossInvalidSettleFormValidating", func(t *testing.T) {
		fm := form.New()
		x := form.NewField(fm, "a",
			form.WithValidate(func(s string) string {
				if s == "" {
					return "required"
				}
				return ""
			}),
			form.WithAsyncValidate(func(ctx context.Context, _ string) (string, error) {
				<-ctx.Done()
				return "", ctx.Err()
			}, 0),
		)
		tt := ui.NewTester(func() { form.BindField(x); ui.Text("pending") }, 300, 200)
		defer assertTesterClean(t, tt)

		fm.Submit(nil)
		x.Set("")
		tt.Frame()
		if fm.PeekPhase() == form.FormValidating {
			t.Fatalf("stuck in FormValidating after sync error: field=%+v", x.PeekStatus())
		}

		fm2 := form.New()
		x2 := form.NewField(fm2, 0, form.WithAsyncValidate(func(ctx context.Context, _ int) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}, 0))
		fm2.AddValidator(func(s *form.ErrorSink) { s.Set(x2, "cross error") })
		tt2 := ui.NewTester(func() { form.BindField(x2); ui.Text("cross") }, 300, 200)
		defer assertTesterClean(t, tt2)

		fm2.Submit(nil)
		tt2.Frame()
		if fm2.PeekPhase() == form.FormValidating || x2.PeekStatus().Msg != "cross error" {
			t.Fatalf("stuck or missing cross error: phase=%v status=%+v", fm2.PeekPhase(), x2.PeekStatus())
		}
	})

	t.Run("RemovedArrayRowUnbindsWithListenTo", func(t *testing.T) {
		fm := form.New()
		src := form.NewField(fm, 0)
		arr := form.NewArrayField(fm, []int{1}, newRegRow)
		row0 := arr.PeekItems()[0]
		calls := 0
		row0.V.WithListenTo(src).WithValidate(func(int) string {
			calls++
			return ""
		})
		row0.V.Blur()
		arr.Remove(row0.Key())
		src.Set(1)
		if calls != 1 {
			t.Fatalf("removed array row still listened to src: calls=%d", calls)
		}
	})

	t.Run("ArrayBaselineResetRebaseAndScopeSetActiveReactive", func(t *testing.T) {
		fm := form.New()
		arr := form.NewArrayField(fm, []int{1}, newRegRow)
		dirtyMemo := ui.NewMemo(fm.Dirty)
		arr.Append(newRegRow(2))
		_ = dirtyMemo.Peek()
		fm.Rebase()
		if dirtyMemo.Peek() || fm.PeekDirty() {
			t.Fatalf("expected clean after Rebase: memo=%v direct=%v", dirtyMemo.Peek(), fm.PeekDirty())
		}
		arr.Remove(arr.PeekItems()[0].Key())
		fm.Reset()
		if fm.PeekDirty() || dirtyMemo.Peek() || len(arr.PeekItems()) != 2 {
			t.Fatalf("expected Reset to restore structure: dirty=%v memo=%v len=%d", fm.PeekDirty(), dirtyMemo.Peek(), len(arr.PeekItems()))
		}

		fm2 := form.New()
		sc := fm2.Scope("address")
		v := form.NewField(sc, 0)
		v.Set(1)
		dMemo := ui.NewMemo(fm2.Dirty)
		if !dMemo.Peek() {
			t.Fatal("expected dirty true")
		}
		sc.SetActive(false)
		if dMemo.Peek() || fm2.PeekDirty() {
			t.Fatalf("expected reactive dirty false after SetActive(false): memo=%v direct=%v", dMemo.Peek(), fm2.PeekDirty())
		}
	})

	t.Run("SubmitPanicRecoversCleanly", func(t *testing.T) {
		// Windowless headless panic unwinding still resets FormSubmitting.
		fm := form.New()
		func() {
			defer func() { _ = recover() }()
			fm.Submit(func(context.Context) error { panic("boom") })
		}()
		if fm.PeekPhase() != form.FormSubmitFailed || fm.FormError() == "" {
			t.Fatalf("expected FormSubmitFailed after recovered headless panic, phase=%v err=%q", fm.PeekPhase(), fm.FormError())
		}

		// Background window-bound panic transitions cleanly via win.Post without crashing process.
		fm2 := form.New()
		f2 := form.NewField(fm2, "ok")
		tt := ui.NewTester(func() { form.BindField(f2); ui.Text("panic-bg") }, 300, 200)
		defer assertTesterClean(t, tt)

		fm2.Submit(func(context.Context) error { panic("bg-boom") })
		deadline := time.Now().Add(300 * time.Millisecond)
		for fm2.PeekPhase() == form.FormSubmitting && time.Now().Before(deadline) {
			tt.Frame()
			time.Sleep(time.Millisecond)
		}
		if fm2.PeekPhase() != form.FormSubmitFailed || fm2.FormError() == "" {
			t.Fatalf("expected FormSubmitFailed on background panic, phase=%v err=%q", fm2.PeekPhase(), fm2.FormError())
		}
	})
}

func TestRound2FormRegressions(t *testing.T) {
	pendingAsync := func(ctx context.Context, _ string) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}

	t.Run("CanceledValidationDoesNotSubmit", func(t *testing.T) {
		for _, action := range []string{"Unmount", "ResetTo", "OnBlurEdit"} {
			t.Run(action, func(t *testing.T) {
				fm := form.New(form.FormOptions{RevalidateMode: form.ValidateOnBlur})
				x := form.NewField(fm, "a",
					form.WithAsyncValidate(pendingAsync, 0),
					form.WithValidate(func(s string) string {
						if s == "" {
							return "required"
						}
						return ""
					}),
				)
				show := ui.NewSignal(true)
				tt := ui.NewTester(func() {
					ui.Show(show.Get, func() {
						form.BindField(x)
						ui.Text("field")
					})
				}, 300, 200)
				defer assertTesterClean(t, tt)

				var sent atomic.Bool
				fm.Submit(func(context.Context) error { sent.Store(true); return nil })
				if fm.PeekPhase() != form.FormValidating {
					t.Fatalf("expected FormValidating, got %v", fm.PeekPhase())
				}

				switch action {
				case "Unmount":
					show.Set(false)
				case "ResetTo":
					x.ResetTo("")
				case "OnBlurEdit":
					x.Set("")
				}
				tt.Advance(20 * time.Millisecond)
				if sent.Load() {
					t.Fatalf("submitted after %s (field=%v, form=%v)", action, x.PeekStatus().Phase, fm.PeekPhase())
				}
			})
		}
	})

	t.Run("NewRowDuringValidation", func(t *testing.T) {
		type itemRow struct {
			form.RowScope
			v *form.Field[int]
		}
		makeItem := func(v int) *itemRow {
			r := &itemRow{}
			r.v = form.NewField(&r.RowScope, v, form.WithValidate(func(n int) string {
				if n == 0 {
					return "required"
				}
				return ""
			})).WithName("v")
			return r
		}

		fm := form.New()
		release := make(chan struct{})
		x := form.NewField(fm, "ok", form.WithAsyncValidate(func(context.Context, string) (string, error) {
			<-release
			return "", nil
		}, 0))
		arr := form.NewArrayField(fm, []int{1}, makeItem)
		tt := ui.NewTester(func() { form.BindField(x); ui.Text("row-wait") }, 300, 200)
		defer assertTesterClean(t, tt)

		var sent atomic.Bool
		fm.Submit(func(context.Context) error { sent.Store(true); return nil })
		y := arr.Append(makeItem(0))
		close(release)
		deadline := time.Now().Add(500 * time.Millisecond)
		for fm.PeekPhase() == form.FormValidating && time.Now().Before(deadline) {
			tt.Frame()
			time.Sleep(time.Millisecond)
		}
		if sent.Load() || fm.PeekPhase() != form.FormIdle || y.v.PeekStatus().Phase != form.FieldInvalid {
			t.Fatalf("submitted with invalid newly-appended row: sent=%v y=%v form=%v", sent.Load(), y.v.PeekStatus(), fm.PeekPhase())
		}
	})

	t.Run("RowErrorAfterReorder", func(t *testing.T) {
		type itemRow struct {
			form.RowScope
			v *form.Field[int]
		}
		makeItem := func(v int) *itemRow {
			r := &itemRow{}
			r.v = form.NewField(&r.RowScope, v).WithName("v")
			return r
		}
		fm := form.New()
		arr := form.NewArrayField(fm, []int{1, 2}, makeItem).WithName("items")
		first, second := arr.PeekItems()[0], arr.PeekItems()[1]
		release := make(chan struct{})
		tt := ui.NewTester(func() {
			form.BindField(first.v)
			form.BindField(second.v)
			ui.Text("reorder")
		}, 300, 200)
		defer assertTesterClean(t, tt)

		fm.Submit(func(context.Context) error {
			<-release
			return validationErr{fields: map[string]string{"items[0].v": "bad 1"}}
		})
		arr.MoveMany(func(rows []*itemRow) []*itemRow { rows[0], rows[1] = rows[1], rows[0]; return rows })
		close(release)
		deadline := time.Now().Add(300 * time.Millisecond)
		for fm.PeekPhase() != form.FormSubmitFailed && time.Now().Before(deadline) {
			tt.Frame()
			time.Sleep(time.Millisecond)
		}
		if fm.PeekPhase() != form.FormSubmitFailed {
			t.Fatalf("expected FormSubmitFailed, got %v", fm.PeekPhase())
		}
		if first.v.PeekStatus().Msg != "bad 1" || second.v.PeekStatus().Msg != "" {
			t.Fatalf("misrouted reordered error: first=%q second=%q", first.v.PeekStatus().Msg, second.v.PeekStatus().Msg)
		}
	})

	t.Run("RemovedDependencyCollectible", func(t *testing.T) {
		type itemRow struct {
			form.RowScope
			v *form.Field[int]
		}
		fm := form.New()
		src := form.NewField(fm, 1)
		arr := form.NewArrayField(fm, []int{}, func(i int) *itemRow {
			r := &itemRow{}
			r.v = form.NewField(&r.RowScope, i)
			return r
		})
		createRemoved := func() weak.Pointer[itemRow] {
			r := arr.Append(&itemRow{v: nil})
			r.v = form.NewField(&r.RowScope, 1).WithListenTo(src)
			arr.Remove(r.Key())
			return weak.Make(r)
		}
		wp := createRemoved()
		runtime.GC()
		runtime.GC()
		if wp.Value() != nil {
			t.Fatal("removed array row closure retained by source field dependents tail slot")
		}
		runtime.KeepAlive(src)
		runtime.KeepAlive(fm)
	})

	t.Run("NestedArraySettlesAndPrefix", func(t *testing.T) {
		type innerRow struct {
			form.RowScope
			v *form.Field[int]
		}
		type outerRow struct {
			form.RowScope
			sub *form.ArrayField[*innerRow]
		}
		makeInner := func(i int) *innerRow {
			r := &innerRow{}
			r.v = form.NewField(&r.RowScope, i).WithName("v")
			return r
		}
		fm := form.New()
		parent := form.NewArrayField(fm, []int{1}, func(i int) *outerRow {
			o := &outerRow{}
			o.sub = form.NewArrayField(&o.RowScope, []int{i}, makeInner).WithName("inner")
			return o
		}).WithName("outer")
		leaf := parent.PeekItems()[0].sub.PeekItems()[0].v
		leaf.WithAsyncValidate(func(context.Context, int) (string, error) { return "", nil }, 0)

		tt := ui.NewTester(func() { form.BindField(leaf); ui.Text("nested") }, 300, 200)
		defer assertTesterClean(t, tt)

		fm.Submit(nil)
		deadline := time.Now().Add(300 * time.Millisecond)
		for fm.PeekPhase() == form.FormValidating && time.Now().Before(deadline) {
			tt.Frame()
			time.Sleep(time.Millisecond)
		}
		if fm.PeekPhase() != form.FormSubmitted {
			t.Fatalf("nested field=%s form=%s", leaf.PeekStatus().Phase, fm.PeekPhase())
		}
		fm.ApplyFieldErrors(map[string]string{"outer[0].inner[0].v": "nested err"})
		if leaf.PeekStatus().Msg != "nested err" {
			t.Fatalf("expected nested prefix error outer[0].inner[0].v, got %+v", leaf.PeekStatus())
		}
	})
}

func TestRound3FormRegressions(t *testing.T) {
	t.Run("UnboundAsyncRowAddedDuringValidationSingleSubmit", func(t *testing.T) {
		type itemRow struct {
			form.RowScope
			v *form.Field[int]
		}
		makeItem := func(i int) *itemRow {
			r := &itemRow{}
			r.v = form.NewField(&r.RowScope, i, form.WithAsyncValidate(func(context.Context, int) (string, error) {
				return "", nil
			}, 0))
			return r
		}
		fm := form.New()
		arr := form.NewArrayField(fm, []int{}, makeItem)
		release := make(chan struct{})
		postStarted := make(chan struct{}, 2)
		postDone := make(chan struct{})
		defer close(postDone)

		other := form.NewField(fm, "ok", form.WithAsyncValidate(func(context.Context, string) (string, error) {
			<-release
			return "", nil
		}, 0))
		tt := ui.NewTester(func() { form.BindField(other); ui.Text("virtual-row") }, 300, 200)
		defer assertTesterClean(t, tt)

		fm.Submit(func(context.Context) error {
			postStarted <- struct{}{}
			<-postDone
			return nil
		})
		arr.Append(makeItem(1))
		close(release)

		deadline := time.Now().Add(time.Second)
		for len(postStarted) == 0 && time.Now().Before(deadline) {
			tt.Frame()
			time.Sleep(time.Millisecond)
		}
		if len(postStarted) != 1 {
			t.Fatalf("expected single POST start, got %d", len(postStarted))
		}
		if fm.PeekPhase() != form.FormSubmitting {
			t.Fatalf("expected FormSubmitting while POST still blocked, got %v", fm.PeekPhase())
		}
		if fm.Submit(nil) {
			t.Fatal("duplicate Submit succeeded while POST was still in flight")
		}
	})

	t.Run("AlreadyValidEditedInOnBlurModeRevalidatedBeforeSubmit", func(t *testing.T) {
		fm := form.New(form.FormOptions{RevalidateMode: form.ValidateOnBlur})
		name := form.NewField(fm, "valid", form.WithValidate(func(s string) string {
			if s == "" {
				return "required"
			}
			return ""
		}))
		release := make(chan struct{})
		other := form.NewField(fm, "other", form.WithAsyncValidate(func(context.Context, string) (string, error) {
			<-release
			return "", nil
		}, 0))
		tt := ui.NewTester(func() { form.BindField(name); form.BindField(other); ui.Text("onblur-edit") }, 300, 200)
		defer assertTesterClean(t, tt)

		var sent atomic.Bool
		fm.Submit(func(context.Context) error { sent.Store(true); return nil })
		if name.PeekStatus().Phase != form.FieldValid || fm.PeekPhase() != form.FormValidating {
			t.Fatalf("unexpected initial state: name=%v form=%v", name.PeekStatus(), fm.PeekPhase())
		}

		// Editing an already-valid field under ValidateOnBlur must invalidate old FieldValid immediately.
		name.Set("")
		if name.PeekStatus().Phase != form.FieldIdle {
			t.Fatalf("expected name invalidated to FieldIdle on edit, got %v", name.PeekStatus().Phase)
		}
		close(release)
		deadline := time.Now().Add(time.Second)
		for fm.IsSubmitting() && time.Now().Before(deadline) {
			tt.Frame()
			time.Sleep(time.Millisecond)
		}
		if sent.Load() || name.PeekStatus().Phase != form.FieldInvalid {
			t.Fatalf("submitted invalid edited field: sent=%v name=%v form=%v", sent.Load(), name.PeekStatus(), fm.PeekPhase())
		}
	})
}

func TestRound4FormRegressions(t *testing.T) {
	t.Run("RevalidationPanicReleasesSubmitLockAndAllowsRetry", func(t *testing.T) {
		type itemRow struct {
			form.RowScope
			value *form.Field[int]
		}
		fm := form.New()
		rows := form.NewArrayField(fm, []int{}, func(int) *itemRow { return &itemRow{} })
		gate := make(chan struct{})
		other := form.NewField(fm, "initial", form.WithAsyncValidate(func(context.Context, string) (string, error) {
			<-gate
			return "", nil
		}, 0))
		tt := ui.NewTester(func() {
			form.BindField(other)
			ui.Text("virtual-rows")
		}, 300, 200)
		defer assertTesterClean(t, tt)

		var shouldPanic atomic.Bool
		shouldPanic.Store(true)
		fm.Submit(nil)
		r := &itemRow{}
		r.value = form.NewField(&r.RowScope, 1, form.WithAsyncValidate(func(context.Context, int) (string, error) {
			if shouldPanic.Load() {
				panic("validator failed")
			}
			return "", nil
		}, 0))
		rows.Append(r)
		close(gate)

		var caught any
		func() {
			defer func() { caught = recover() }()
			deadline := time.Now().Add(time.Second)
			for fm.IsSubmitting() && time.Now().Before(deadline) {
				tt.Frame()
				time.Sleep(time.Millisecond)
			}
		}()

		if caught != "validator failed" {
			t.Fatalf("expected original panic propagated, got %v", caught)
		}
		if st := r.value.PeekStatus(); st.Phase != form.FieldInvalid || st.Source != form.ErrorTransport {
			t.Fatalf("expected Invalid/Transport error preserved on field, got %+v", st)
		}
		if fm.IsSubmitting() || fm.PeekPhase() != form.FormIdle {
			t.Fatalf("expected FormIdle unlocked after revalidation panic, got phase=%v", fm.PeekPhase())
		}

		// Retry Submit after fixing validator condition must succeed cleanly.
		shouldPanic.Store(false)
		if !fm.Submit(nil) {
			t.Fatal("expected retry Submit to be accepted after panic recovery")
		}
		deadline := time.Now().Add(time.Second)
		for fm.PeekPhase() == form.FormValidating && time.Now().Before(deadline) {
			tt.Frame()
			time.Sleep(time.Millisecond)
		}
		if fm.PeekPhase() != form.FormSubmitted {
			t.Fatalf("expected retry Submit to reach FormSubmitted, got %v", fm.PeekPhase())
		}
	})
}

func BenchmarkFormFieldSetAndValidate(b *testing.B) {
	f := form.New(form.FormOptions{
		InitialMode:    form.ValidateOnChange,
		RevalidateMode: form.ValidateOnChange,
	})
	email := form.NewField(f, "a@b.com",
		form.WithValidate(func(s string) string {
			if len(s) < 3 {
				return "short"
			}
			return ""
		}),
	).WithName("email")
	b.ReportAllocs()
	b.ResetTimer()
	i := 0
	for b.Loop() {
		i++
		if i&1 == 0 {
			email.Set("alice@example.com")
		} else {
			email.Set("bob@example.com")
		}
	}
}

func BenchmarkFormDirty50Fields(b *testing.B) {
	f := form.New()
	fields := make([]*form.Field[string], 50)
	for i := range fields {
		fields[i] = form.NewField(f, "init").WithName(fmt.Sprintf("f%d", i))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if f.PeekDirty() {
			b.Fatal("expected clean")
		}
	}
}

func BenchmarkFormSubmitSync(b *testing.B) {
	f := form.New()
	for i := range 10 {
		form.NewField(f, "value", form.WithValidate(func(s string) string {
			if s == "" {
				return "required"
			}
			return ""
		})).WithName(fmt.Sprintf("f%d", i))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if !f.Submit(func(context.Context) error { return nil }) {
			b.Fatal("expected submit success")
		}
	}
}
