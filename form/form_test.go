package form_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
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

	f := form.New()

	username := form.NewField(f, "").WithValidate(form.MinLen(3, "min 3 chars")).WithName("username")
	tags := form.NewFieldFunc(f, []string{"go"}, slices.Equal).WithValidate(func(v []string) string {
		if len(v) == 0 {
			return "pick at least one tag"
		}
		return ""
	}).WithName("tags")
	password := form.NewField(f, "").WithName("password")
	confirm := form.NewField(f, "").WithValidate(form.MatchField(password, "mismatch")).WithName("confirm").WithListenTo(password)

	shipping := f.Scope("shipping")
	shipCity := form.NewField(shipping, "").WithValidate(form.Required("city required")).WithName("city")
	billingEnabled := true
	billing := f.Scope("billing")
	billing.ActiveWhen(func() bool { return billingEnabled })
	billCity := form.NewField(billing, "").WithValidate(form.Required("billing city required")).WithName("city")

	username.Set("ab")
	if username.PeekStatus().Phase != form.FieldIdle || !username.PeekDirty() {
		t.Fatalf("expected Idle+Dirty before blur, got %+v dirty=%v", username.PeekStatus(), username.PeekDirty())
	}

	username.Set("")
	if username.PeekDirty() {
		t.Fatal("expected Dirty() to return false when value equals baseline")
	}

	username.Set("ab")
	username.Blur()
	if st := username.PeekStatus(); st.Phase != form.FieldInvalid || st.Source != form.ErrorSync || st.Msg != "min 3 chars" {
		t.Fatalf("expected sync error after blur, got %+v", st)
	}
	username.Set("alice")
	if st := username.PeekStatus(); st.Phase != form.FieldValid || st.Msg != "" {
		t.Fatalf("expected OnChange revalidation to clear error, got %+v", st)
	}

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

	tags.Set(nil)
	tags.Blur()
	if tags.PeekStatus().Phase != form.FieldInvalid {
		t.Fatalf("expected empty []string tags invalid, got %+v", tags.PeekStatus())
	}
	tags.Set([]string{"go", "mygo"})
	if tags.PeekStatus().Phase != form.FieldValid {
		t.Fatalf("expected tags valid, got %+v", tags.PeekStatus())
	}

	shipCity.Set("Seattle")
	billingEnabled = false
	var submitReentry bool
	ok := f.Submit(func(ctx context.Context) error {

		if f.PeekPhase() != form.FormSubmitting {
			return fmt.Errorf("expected FormSubmitting, got %v", f.PeekPhase())
		}
		submitReentry = f.Submit(func(context.Context) error { return nil })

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

	if f.PeekPhase() != form.FormSubmitFailed {
		t.Fatalf("expected FormSubmitFailed on FieldErrors, got %v", f.PeekPhase())
	}
	if st := shipCity.PeekStatus(); st.Phase != form.FieldInvalid || st.Source != form.ErrorServer || st.Msg != "unsupported zip" {
		t.Fatalf("expected shipping.city ErrorServer, got %+v", st)
	}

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

	username.ResetTo("bob")
	if username.Peek() != "bob" || username.PeekDirty() || username.PeekStatus().Phase != form.FieldIdle {
		t.Fatalf("unexpected ResetTo state: val=%q dirty=%v status=%+v", username.Peek(), username.PeekDirty(), username.PeekStatus())
	}
	_ = billCity
}

func TestTesterDebounceRaceFlushAndFocusFirstError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var asyncCalls atomic.Int32
		gate := make(chan struct{})
		releaseOld := make(chan struct{})

		var onInvalidName string
		f2 := form.New(form.FormOptions{
			OnInvalid: func(info form.FieldInfo) { onInvalidName = info.Name },
		})
		u2 := form.NewField(f2, "").WithValidate(form.MinLen(3, "too short")).WithAsyncValidate(func(ctx context.Context, v string) (string, error) {
			n := asyncCalls.Add(1)
			if n == 1 {
				close(gate)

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
		}, 300*time.Millisecond).WithName("username")
		e2 := form.NewField(f2, "").WithValidate(form.Required("email required")).WithName("email")

		var focusedEmail bool
		showForm := ui.NewSignal(true)
		tt := ui.NewTester(func() {
			ui.Show(showForm.Get, func() {
				ui.Form(func() {
					form.FormField(u2, "Username", func(sig *ui.Signal[string]) {
						ui.TextInput(sig)
					})
					fe := form.FormField(e2, "Email", func(sig *ui.Signal[string]) {
						ui.TextInput(sig)
					})
					fe.Control().OnFocus(func(in bool) {
						if in {
							focusedEmail = true
						}
					})
				})
			})
		}, 400, 300)
		defer tt.Close()
		defer assertTesterClean(t, tt)

		u2.Set("ab")
		u2.Blur()
		if u2.PeekStatus().Phase != form.FieldInvalid || tt.Timers() != 0 || asyncCalls.Load() != 0 {
			t.Fatalf("expected sync short-circuit with 0 timers, status=%+v timers=%d async=%d", u2.PeekStatus(), tt.Timers(), asyncCalls.Load())
		}

		u2.Set("alice")
		if u2.PeekStatus().Phase != form.FieldDebouncing || tt.Timers() != 1 {
			t.Fatalf("expected FieldDebouncing + 1 timer, status=%+v timers=%d", u2.PeekStatus(), tt.Timers())
		}
		tt.Advance(200 * time.Millisecond)
		if asyncCalls.Load() != 0 {
			t.Fatalf("debounce should not fire before 300ms, calls=%d", asyncCalls.Load())
		}
		u2.Set("bob1")
		tt.Advance(150 * time.Millisecond)
		if asyncCalls.Load() != 0 {
			t.Fatalf("debounce should reset on edit, calls=%d", asyncCalls.Load())
		}
		tt.Advance(200 * time.Millisecond)
		<-gate

		u2.Set("taken")
		tt.Advance(320 * time.Millisecond)
		synctest.Wait()
		tt.Frame()

		close(releaseOld)
		synctest.Wait()
		tt.Frame()
		if st := u2.PeekStatus(); st.Msg != "already taken" || st.Source != form.ErrorAsync {
			t.Fatalf("expected gen guard to preserve 'already taken' (ErrorAsync), got %+v", st)
		}

		u2.Set("neterr")
		tt.Advance(320 * time.Millisecond)
		synctest.Wait()
		tt.Frame()

		if st := u2.PeekStatus(); st.Phase != form.FieldInvalid || st.Source != form.ErrorTransport {
			t.Fatalf("expected ErrorTransport, got %+v", st)
		}

		u2.Set("validuser")
		if u2.PeekStatus().Phase != form.FieldDebouncing {
			t.Fatalf("expected FieldDebouncing, got %+v", u2.PeekStatus())
		}
		if f2.Submit(nil) || f2.PeekPhase() != form.FormIdle || onInvalidName != "email" || u2.Phase() != form.FieldValidating {
			t.Fatal("sync error waited for unrelated validation")
		}
		synctest.Wait()
		tt.Frame()
		if onInvalidName != "email" || !focusedEmail {
			t.Fatalf("expected FocusFirstError to focus email, onInvalid=%q focused=%v", onInvalidName, focusedEmail)
		}

		showForm.Set(false)
		tt.Frame()
		tt.Advance(600 * time.Millisecond)
		if tt.Timers() != 0 {
			t.Fatalf("expected 0 timers remaining after form unmount, got %d", tt.Timers())
		}
	})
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
		r.Sku = form.NewField(&r.RowScope, sku).WithValidate(form.Required("required")).WithAsyncValidate(func(_ context.Context, s string) (string, error) {
			return "", nil
		}, 250*time.Millisecond).WithName("sku")
		return r
	}
	rows = form.NewArrayField(f, []string{"A"}, makeRow).WithName("items")

	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			ui.Button("Add").OnClick(func() {

				rows.Append(makeRow("B"))
			})
			ui.For(rows.Items(), (*itemRow).Key, func(row *itemRow) {
				ui.Row().Children(func() {
					ui.Textf("#%d", rows.IndexOf(row))
					form.FormField(row.Sku, "SKU", func(sig *ui.Signal[string]) {
						ui.TextInput(sig)
					})
					ui.Button("Del-" + row.Sku.Peek()).OnClick(func() {
						rows.Remove(row.Key())
					})
				})
			})
		})
	}, 500, 400)
	defer tt.Close()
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

	for _, r := range removed {
		prevStatus := r.Sku.PeekStatus()
		r.Sku.Signal().Set("after-remove")
		if r.Sku.PeekStatus() != prevStatus || tt.Timers() != 0 {
			t.Fatalf("Watch leak detected on removed row! status=%+v timers=%d", r.Sku.PeekStatus(), tt.Timers())
		}
	}

	f.ApplyFieldErrors(map[string]string{"items[0].sku": "duplicate sku"})
	if st := rows.PeekItems()[0].Sku.PeekStatus(); st.Source != form.ErrorServer || st.Msg != "duplicate sku" {
		t.Fatalf("expected items[0].sku server error, got %+v", st)
	}
}

func TestTesterSubmitLockAndCancelOnEdit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {

		f1 := form.New()
		name1 := form.NewField(f1, "alice").WithName("name")
		started := make(chan struct{})
		release := make(chan struct{})
		var ctxCancelled atomic.Bool

		tt1 := ui.NewTester(func() {
			form.FormField(name1, "Name", func(sig *ui.Signal[string]) {
				ui.TextInput(sig)
			})
		}, 300, 200)
		defer tt1.Close()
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

		if f1.Submit(func(context.Context) error { return nil }) {
			t.Fatal("expected re-entrant Submit blocked")
		}
		name1.Set("alice2")
		close(release)
		synctest.Wait()
		tt1.Frame()

		tt1.Frame()
		if ctxCancelled.Load() {
			t.Fatal("default FormSubmitting must NOT cancel POST on keystroke")
		}
		if f1.PeekPhase() != form.FormSubmitFailed || name1.PeekStatus().Source != form.ErrorServer {
			t.Fatalf("expected FormSubmitFailed + ErrorServer, phase=%v status=%+v", f1.PeekPhase(), name1.PeekStatus())
		}

		f2 := form.New(form.FormOptions{CancelOnEdit: true})
		name2 := form.NewField(f2, "bob").WithName("name")
		started2 := make(chan struct{})
		var cancelled2 atomic.Bool
		tt2 := ui.NewTester(func() {
			form.FormField(name2, "Name", func(sig *ui.Signal[string]) {
				ui.TextInput(sig)
			})
		}, 300, 200)
		defer tt2.Close()
		defer assertTesterClean(t, tt2)

		f2.Submit(func(ctx context.Context) error {
			close(started2)
			<-ctx.Done()
			cancelled2.Store(true)
			return ctx.Err()
		})
		<-started2
		name2.Set("bob2")
		synctest.Wait()

		if !cancelled2.Load() || f2.PeekPhase() != form.FormIdle {
			t.Fatalf("expected CancelOnEdit to cancel ctx and return FormIdle, cancelled=%v phase=%v", cancelled2.Load(), f2.PeekPhase())
		}
	})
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

func TestArrayPendingAndWindowDiscovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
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
		defer tt.Close()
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
		synctest.Wait()
		tt.Frame()

		if fm.PeekPhase() != form.FormIdle || arr.PeekItems()[1].V.PeekStatus().Phase != form.FieldInvalid {
			t.Fatalf("expected FormIdle with row 2 invalid, phase=%v row2=%+v", fm.PeekPhase(), arr.PeekItems()[1].V.PeekStatus())
		}
	})
}

func TestAutoRebaseSnapshotPreservesUnsentEdits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fm := form.New(form.FormOptions{AutoRebase: true})
		x := form.NewField(fm, "a")
		arr := form.NewArrayField(fm, []int{1}, newRegRow)
		tt := ui.NewTester(func() {
			form.BindField(x)
			ui.Text("rebase")
		}, 300, 200)
		defer tt.Close()
		defer assertTesterClean(t, tt)

		x.Set("sent")
		rel := make(chan struct{})
		fm.Submit(func(context.Context) error {
			<-rel
			return nil
		})

		x.Set("unsent")
		arr.Append(newRegRow(2))
		close(rel)
		synctest.Wait()
		tt.Frame()

		if fm.PeekPhase() != form.FormSubmitted || !fm.PeekDirty() {
			t.Fatalf("expected FormSubmitted and Dirty=true for unsent edits, phase=%v dirty=%v", fm.PeekPhase(), fm.PeekDirty())
		}
		if x.Reset(); x.Peek() != "sent" {
			t.Fatalf("expected baseline promoted to 'sent', got %q", x.Peek())
		}
	})
}

func TestStaleBlurEditAndResetToDiscardOldAsync(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fm := form.New()
		rel1 := make(chan struct{})
		x1 := form.NewField(fm, "old").WithAsyncValidate(func(_ context.Context, s string) (string, error) {
			<-rel1
			return s, nil
		}, 0)
		rel2 := make(chan struct{})
		x2 := form.NewField(fm, "old").WithAsyncValidate(func(_ context.Context, s string) (string, error) {
			<-rel2
			return s, nil
		}, 0)
		tt := ui.NewTester(func() {
			form.BindField(x1)
			form.BindField(x2)
			ui.Text("stale")
		}, 300, 200)
		defer tt.Close()
		defer assertTesterClean(t, tt)

		x1.Blur()
		x1.Set("new")
		close(rel1)
		x2.Blur()
		x2.ResetTo("new")
		close(rel2)
		tt.Frame()
		synctest.Wait()
		tt.Frame()
		if x1.PeekStatus().Msg == "old" || x2.PeekStatus().Msg == "old" {
			t.Fatalf("stale async validator overwrote x1=%+v x2=%+v", x1.PeekStatus(), x2.PeekStatus())
		}
	})
}

func TestPendingCanceledAndCrossInvalidSettleFormValidating(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fm := form.New()
		x := form.NewField(fm, "a").WithValidate(form.Required("required")).WithAsyncValidate(func(ctx context.Context, _ string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}, 0)
		tt := ui.NewTester(func() { form.BindField(x); ui.Text("pending") }, 300, 200)
		defer tt.Close()
		defer assertTesterClean(t, tt)

		fm.Submit(nil)
		x.Set("")
		tt.Frame()
		if fm.PeekPhase() == form.FormValidating {
			t.Fatalf("stuck in FormValidating after sync error: field=%+v", x.PeekStatus())
		}

		fm2 := form.New()
		x2 := form.NewField(fm2, 0).WithAsyncValidate(func(context.Context, int) (string, error) { return "", nil }, 0)
		fm2.AddValidator(func(s *form.ErrorSink) { s.Set(x2, "cross error") })
		tt2 := ui.NewTester(func() { form.BindField(x2); ui.Text("cross") }, 300, 200)
		defer tt2.Close()
		defer assertTesterClean(t, tt2)

		fm2.Submit(nil)
		synctest.Wait()
		tt2.Frame()
		if fm2.PeekPhase() == form.FormValidating || x2.PeekStatus().Msg != "cross error" {
			t.Fatalf("stuck or missing cross error: phase=%v status=%+v", fm2.PeekPhase(), x2.PeekStatus())
		}
	})
}

func TestRemovedArrayRowUnbindsWithListenTo(t *testing.T) {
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
}

func TestArrayBaselineResetRebaseAndScopeSetActiveReactive(t *testing.T) {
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
}

func TestSubmitPanicRecoversCleanly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {

		fm := form.New()
		func() {
			defer func() { _ = recover() }()
			fm.Submit(func(context.Context) error { panic("boom") })
		}()
		if fm.PeekPhase() != form.FormSubmitFailed || fm.FormError() == "" {
			t.Fatalf("expected FormSubmitFailed after recovered headless panic, phase=%v err=%q", fm.PeekPhase(), fm.FormError())
		}

		fm2 := form.New()
		f2 := form.NewField(fm2, "ok")
		tt := ui.NewTester(func() { form.BindField(f2); ui.Text("panic-bg") }, 300, 200)
		defer tt.Close()
		defer assertTesterClean(t, tt)

		fm2.Submit(func(context.Context) error { panic("bg-boom") })
		synctest.Wait()
		tt.Frame()

		if fm2.PeekPhase() != form.FormSubmitFailed || fm2.FormError() == "" {
			t.Fatalf("expected FormSubmitFailed on background panic, phase=%v err=%q", fm2.PeekPhase(), fm2.FormError())
		}
	})
}

func TestCanceledValidationDoesNotSubmit(t *testing.T) {
	for _, action := range []string{"Unmount", "ResetTo", "OnBlurEdit"} {
		t.Run(action, func(t *testing.T) {
			fm := form.New(form.FormOptions{RevalidateMode: form.ValidateOnBlur})
			x := form.NewField(fm, "a").WithAsyncValidate(func(ctx context.Context, _ string) (string, error) { <-ctx.Done(); return "", ctx.Err() }, 0).WithValidate(form.Required("required"))
			show := ui.NewSignal(true)
			tt := ui.NewTester(func() {
				ui.Show(show.Get, func() {
					form.BindField(x)
					ui.Text("field")
				})
			}, 300, 200)
			defer tt.Close()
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
			if sent.Load() || fm.PeekPhase() != form.FormIdle {
				t.Fatalf("submitted after %s (field=%v, form=%v)", action, x.PeekStatus().Phase, fm.PeekPhase())
			}
		})
	}
}

func TestNewRowDuringValidation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type itemRow struct {
			form.RowScope
			v *form.Field[int]
		}
		makeItem := func(v int) *itemRow {
			r := &itemRow{}
			r.v = form.NewField(&r.RowScope, v).WithValidate(func(n int) string {
				if n == 0 {
					return "required"
				}
				return ""
			}).WithName("v")
			return r
		}

		fm := form.New()
		release := make(chan struct{})
		x := form.NewField(fm, "ok").WithAsyncValidate(func(context.Context, string) (string, error) {
			<-release
			return "", nil
		}, 0)
		arr := form.NewArrayField(fm, []int{1}, makeItem)
		tt := ui.NewTester(func() { form.BindField(x); ui.Text("row-wait") }, 300, 200)
		defer tt.Close()
		defer assertTesterClean(t, tt)

		var sent atomic.Bool
		fm.Submit(func(context.Context) error { sent.Store(true); return nil })
		y := arr.Append(makeItem(0))
		close(release)
		synctest.Wait()
		tt.Frame()

		if sent.Load() || fm.PeekPhase() != form.FormIdle || y.v.PeekStatus().Phase != form.FieldInvalid {
			t.Fatalf("submitted with invalid newly-appended row: sent=%v y=%v form=%v", sent.Load(), y.v.PeekStatus(), fm.PeekPhase())
		}
	})
}

func TestRowErrorAfterReorder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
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
		defer tt.Close()
		defer assertTesterClean(t, tt)

		fm.Submit(func(context.Context) error {
			<-release
			return validationErr{fields: map[string]string{"items[0].v": "bad 1"}}
		})
		arr.MoveMany(func(rows []*itemRow) []*itemRow { rows[0], rows[1] = rows[1], rows[0]; return rows })
		close(release)
		synctest.Wait()
		tt.Frame()

		if fm.PeekPhase() != form.FormSubmitFailed {
			t.Fatalf("expected FormSubmitFailed, got %v", fm.PeekPhase())
		}
		if first.v.PeekStatus().Msg != "bad 1" || second.v.PeekStatus().Msg != "" {
			t.Fatalf("misrouted reordered error: first=%q second=%q", first.v.PeekStatus().Msg, second.v.PeekStatus().Msg)
		}
	})
}

func TestRemovedDependencyCollectible(t *testing.T) {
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
}

func TestNestedArraySettlesAndPrefix(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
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
		defer tt.Close()
		defer assertTesterClean(t, tt)

		fm.Submit(nil)
		synctest.Wait()
		tt.Frame()

		if fm.PeekPhase() != form.FormSubmitted {
			t.Fatalf("nested field=%s form=%s", leaf.PeekStatus().Phase, fm.PeekPhase())
		}
		fm.ApplyFieldErrors(map[string]string{"outer[0].inner[0].v": "nested err"})
		if leaf.PeekStatus().Msg != "nested err" {
			t.Fatalf("expected nested prefix error outer[0].inner[0].v, got %+v", leaf.PeekStatus())
		}
	})
}

func TestUnboundAsyncRowAddedDuringValidationSingleSubmit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type itemRow struct {
			form.RowScope
			v *form.Field[int]
		}
		makeItem := func(i int) *itemRow {
			r := &itemRow{}
			r.v = form.NewField(&r.RowScope, i).WithAsyncValidate(func(context.Context, int) (string, error) {
				return "", nil
			}, 0)
			return r
		}
		fm := form.New()
		arr := form.NewArrayField(fm, []int{}, makeItem)
		release := make(chan struct{})
		postStarted := make(chan struct{}, 2)
		postDone := make(chan struct{})
		defer close(postDone)

		other := form.NewField(fm, "ok").WithAsyncValidate(func(context.Context, string) (string, error) {
			<-release
			return "", nil
		}, 0)
		tt := ui.NewTester(func() { form.BindField(other); ui.Text("virtual-row") }, 300, 200)
		defer tt.Close()
		defer assertTesterClean(t, tt)

		fm.Submit(func(context.Context) error {
			postStarted <- struct{}{}
			<-postDone
			return nil
		})
		arr.Append(makeItem(1))
		close(release)
		synctest.Wait()
		tt.Frame()

		synctest.Wait()
		tt.Frame()
		synctest.Wait()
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
}

func TestAlreadyValidEditedInOnBlurModeRevalidatedBeforeSubmit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fm := form.New(form.FormOptions{RevalidateMode: form.ValidateOnBlur})
		name := form.NewField(fm, "valid").WithValidate(form.Required("required"))
		release := make(chan struct{})
		other := form.NewField(fm, "other").WithAsyncValidate(func(context.Context, string) (string, error) {
			<-release
			return "", nil
		}, 0)
		tt := ui.NewTester(func() { form.BindField(name); form.BindField(other); ui.Text("onblur-edit") }, 300, 200)
		defer tt.Close()
		defer assertTesterClean(t, tt)

		var sent atomic.Bool
		fm.SubmitWith(func() func(context.Context) error {
			return func(context.Context) error { sent.Store(true); return nil }
		})
		if name.PeekStatus().Phase != form.FieldValid || fm.PeekPhase() != form.FormValidating {
			t.Fatalf("unexpected initial state: name=%v form=%v", name.PeekStatus(), fm.PeekPhase())
		}

		name.Set("")
		if name.PeekStatus().Phase != form.FieldIdle {
			t.Fatalf("expected name invalidated to FieldIdle on edit, got %v", name.PeekStatus().Phase)
		}
		close(release)
		synctest.Wait()
		tt.Frame()

		if sent.Load() || name.PeekStatus().Phase != form.FieldInvalid {
			t.Fatalf("submitted invalid edited field: sent=%v name=%v form=%v", sent.Load(), name.PeekStatus(), fm.PeekPhase())
		}
	})
}

func TestRevalidationPanicReleasesSubmitLockAndAllowsRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type itemRow struct {
			form.RowScope
			value *form.Field[int]
		}
		fm := form.New()
		rows := form.NewArrayField(fm, []int{}, func(int) *itemRow { return &itemRow{} })
		gate := make(chan struct{})
		other := form.NewField(fm, "initial").WithAsyncValidate(func(context.Context, string) (string, error) {
			<-gate
			return "", nil
		}, 0)
		tt := ui.NewTester(func() {
			form.BindField(other)
			ui.Text("virtual-rows")
		}, 300, 200)
		defer tt.Close()
		defer assertTesterClean(t, tt)

		var shouldPanic atomic.Bool
		shouldPanic.Store(true)
		fm.Submit(nil)
		r := &itemRow{}
		r.value = form.NewField(&r.RowScope, 1).WithAsyncValidate(func(context.Context, int) (string, error) {
			if shouldPanic.Load() {
				panic("validator failed")
			}
			return "", nil
		}, 0)
		rows.Append(r)
		close(gate)
		synctest.Wait()
		tt.Frame()
		synctest.Wait()
		tt.Frame()
		if st := r.value.PeekStatus(); st.Phase != form.FieldInvalid || st.Source != form.ErrorTransport {
			t.Fatalf("expected Invalid/Transport error preserved on field, got %+v", st)
		}
		if fm.IsSubmitting() || fm.PeekPhase() != form.FormIdle {
			t.Fatalf("expected FormIdle unlocked after revalidation panic, got phase=%v", fm.PeekPhase())
		}

		shouldPanic.Store(false)
		if !fm.Submit(nil) {
			t.Fatal("expected retry Submit to be accepted after panic recovery")
		}
		synctest.Wait()
		tt.Frame()

		synctest.Wait()
		tt.Frame()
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
	email := form.NewField(f, "a@b.com").WithValidate(func(s string) string {
		if len(s) < 3 {
			return "short"
		}
		return ""
	}).WithName("email")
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
		form.NewField(f, "value").WithValidate(func(s string) string {
			if s == "" {
				return "required"
			}
			return ""
		}).WithName(fmt.Sprintf("f%d", i))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if !f.Submit(func(context.Context) error { return nil }) {
			b.Fatal("expected submit success")
		}
	}
}

func TestFormPreventPop(t *testing.T) {
	f := form.New()
	title := form.NewField(f, "Draft").WithName("title")
	r := ui.NewRouter("/")
	r.Transition = ui.PageNone
	attempts := 0

	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			ui.BackButton(r)
			r.View(func(rt *ui.Route) {
				switch {
				case rt.Match("/"):
					ui.Text("Home")
				case rt.Match("/edit"):
					f.PreventPop(rt, func() { attempts++ })
					ui.Text("Edit")
				}
			})
		})
	}, 320, 200)
	defer func() {
		tt.Close()
		if len(tt.Untracked()) != 0 || len(tt.OwnedWrites()) != 0 || len(tt.StaticEffects()) != 0 {
			t.Fatalf("hygiene violations: untracked=%v writes=%v static=%v", tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects())
		}
	}()

	r.Push("/edit")
	tt.Frame()

	// Dirty form prevents pop on BackButton and KeyBack.
	title.Set("Modified")
	tt.Frame()
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	if r.Path() != "/edit" || attempts != 1 {
		t.Fatalf("expected dirty form to block BackButton, path=%q attempts=%d", r.Path(), attempts)
	}
	tt.Key(0, ui.KeyBack)
	if r.Path() != "/edit" || attempts != 2 {
		t.Fatalf("expected dirty form to block KeyBack, path=%q attempts=%d", r.Path(), attempts)
	}

	// Rebase clears dirty state, allowing pop cleanly.
	f.Rebase()
	tt.Frame()
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	if r.Path() != "/" || attempts != 2 {
		t.Fatalf("expected clean form after Rebase to allow pop, path=%q attempts=%d", r.Path(), attempts)
	}
}
