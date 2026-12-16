package form_test

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"weak"

	"github.com/Cyenoch/mygostack/form"
	"github.com/egoist/mygo/ui"
)

func TestListenerReattachesAfterRowRemoval(t *testing.T) {
	f := form.New(form.FormOptions{InitialMode: form.ValidateOnChange})
	source := form.NewField(f, 1)
	rows := form.NewArrayField(f, []int{1}, newRegRow)
	row := rows.PeekItems()[0]
	row.V.WithListenTo(source).WithValidate(form.MatchField(source, "mismatch"))
	row.V.Blur()
	listener := form.NewField(f, 0)
	calls := 0
	listener.WithListenTo(row.V).WithValidate(func(int) string { calls++; return "" }).Blur()
	rows.Remove(row.Key())
	row.V.Set(3)
	row.V.Blur()
	if calls != 1 || row.V.Phase() == form.FieldInvalid {
		t.Fatal("detached row validated or notified")
	}
	rows.Append(row)
	source.Set(2)
	if row.V.Error() != "mismatch" {
		t.Fatal("missing dependency after append")
	}
	row.V.Set(2)
	if calls != 2 || !f.Submit(nil) {
		t.Fatal("failed to restore row")
	}
	rows.Remove(row.Key())
	f.Reset()
	listener.Blur()
	calls = 0
	row.V.Set(4)
	if calls != 1 {
		t.Fatalf("baseline listener called %d times", calls)
	}
}

func TestRemovedSourceCollectible(t *testing.T) {
	f := form.New()
	listener := form.NewField(f, 1)
	rows := form.NewArrayField(f, []int{}, newRegRow)
	ref := func() weak.Pointer[regRow] {
		r := rows.Append(newRegRow(1))
		listener.WithListenTo(r.V)
		rows.Remove(r.Key())
		return weak.Make(r)
	}()
	runtime.GC()
	runtime.GC()
	if ref.Value() != nil {
		t.Fatal("listener retained removed source")
	}
	runtime.KeepAlive(f)
}

func TestPartialRestoreDoesNotRetainOtherRow(t *testing.T) {
	for _, listenerFirst := range []bool{true, false} {
		f := form.New()
		rows := form.NewArrayField(f, []int{}, newRegRow)
		ref := func() weak.Pointer[regRow] {
			a, b := rows.Append(newRegRow(1)), rows.Append(newRegRow(2))
			a.V.WithListenTo(b.V)
			if !listenerFirst {
				a, b = b, a
			}
			rows.Remove(a.Key())
			rows.Remove(b.Key())
			rows.Append(a)
			return weak.Make(b)
		}()
		runtime.GC()
		runtime.GC()
		if ref.Value() != nil {
			t.Fatal("restored row retained a detached peer")
		}
		runtime.KeepAlive(f)
	}
}

func TestRestoreBothRowsReconnectsDependency(t *testing.T) {
	for _, listenerFirst := range []bool{true, false} {
		rows := form.NewArrayField(form.New(), []int{1, 2}, newRegRow)
		a, b := rows.PeekItems()[0], rows.PeekItems()[1]
		calls := 0
		a.V.WithListenTo(b.V).WithValidate(func(int) string { calls++; return "" }).Blur()
		rows.Remove(a.Key())
		rows.Remove(b.Key())
		if listenerFirst {
			rows.Append(a)
			rows.Append(b)
		} else {
			rows.Append(b)
			rows.Append(a)
		}
		b.V.Set(3)
		if calls != 2 {
			t.Fatalf("expected one notification after restore, got %d", calls-1)
		}
	}
}

func TestResetNotifiesOnceOnChange(t *testing.T) {
	f := form.New()
	x := form.NewField(f, 1)
	calls := 0
	y := form.NewField(f, 1).WithListenTo(x).WithValidate(func(int) string { calls++; return "" }, form.MatchField(x, "mismatch"))
	y.Blur()
	x.Set(2)
	x.Reset()
	x.Reset()
	if calls != 3 || y.Error() != "" {
		t.Fatalf("reset: %d, %q", calls, y.Error())
	}
	x.ResetTo(3)
	if calls != 4 || y.Error() != "mismatch" {
		t.Fatalf("reset to: %d, %q", calls, y.Error())
	}
	x.Set(4)
	f.Reset()
	if calls != 5 || y.Phase() != form.FieldIdle {
		t.Fatal("whole reset validated a dependent")
	}
}

func TestScopeStopsValidation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New(form.FormOptions{InitialMode: form.ValidateOnChange})
		s := f.Scope("address")
		x := form.NewField(f, 1)
		row := form.NewArrayField(s.Scope("city"), []int{1}, newRegRow).PeekItems()[0]
		calls := 0
		row.V.WithListenTo(x).WithValidate(func(int) string { calls++; return "" }).WithAsyncValidate(func(ctx context.Context, _ int) (string, error) { <-ctx.Done(); return "", ctx.Err() }, 0)
		tt := ui.NewTester(func() { form.BindField(row.V) }, 300, 200)
		defer tt.Close()
		f.Submit(nil)
		s.SetActive(false)
		if f.PeekPhase() != form.FormSubmitted || row.V.Phase() != form.FieldIdle {
			t.Fatal("pending scope did not settle")
		}
		row.V.Set(2)
		row.V.Blur()
		x.Set(2)
		if calls != 1 {
			t.Fatalf("inactive row validated %d times", calls-1)
		}
	})
}

func TestActiveWhenCancelsAsyncAndReactivates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		on := ui.NewSignal(true)
		s := f.Scope("address")
		s.ActiveWhen(on.Get)
		field := form.NewArrayField(s.Scope("city"), []int{1}, newRegRow).PeekItems()[0].V
		started := make(chan context.Context, 2)
		release := make(chan struct{})
		field.WithAsyncValidate(func(ctx context.Context, _ int) (string, error) {
			started <- ctx
			<-release
			if ctx.Err() != nil {
				return "stale", nil
			}
			return "", nil
		}, time.Second)
		// The offscreen row borrows a sibling's binding.
		host := form.NewField(f, 1)
		tt := ui.NewTester(func() { form.BindField(host) }, 300, 200)
		defer tt.Close()
		defer assertTesterClean(t, tt)
		f.Submit(nil)
		first := <-started
		on.Set(false)
		if first.Err() == nil || field.Phase() != form.FieldIdle || f.PeekPhase() != form.FormSubmitted {
			close(release)
			t.Fatal(first.Err(), field.Phase(), f.PeekPhase())
		}
		on.Set(true)
		field.Blur()
		on.Set(false)
		if field.Phase() != form.FieldIdle || tt.Timers() != 0 {
			close(release)
			t.Fatal("inactive debounce still pending")
		}
		on.Set(true)
		f.Submit(nil)
		second := <-started
		close(release)
		synctest.Wait()
		tt.Frame()
		if second == first || field.Phase() != form.FieldValid || f.PeekPhase() != form.FormSubmitted {
			t.Fatal(field.PeekStatus(), f.PeekPhase())
		}
	})
}

func TestActiveWhenConsecutiveScopeDeactivations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		step := ui.NewSignal(0)
		enabled := ui.NewSignal(true)
		first, second := f.Scope("first"), f.Scope("second")
		first.ActiveWhen(func() bool { return step.Get() == 0 })
		second.ActiveWhen(enabled.Get)
		started := make(chan context.Context, 2)
		check := func(ctx context.Context, _ int) (string, error) {
			started <- ctx
			<-ctx.Done()
			return "", ctx.Err()
		}
		a := form.NewField(first, 1).WithAsyncValidate(check, 0)
		b := form.NewField(second, 2).WithAsyncValidate(check, 0)
		host := form.NewField(f, 0)
		tt := ui.NewTester(func() {
			form.BindField(host)
			ui.Show(func() bool { return step.Get() == 1 }, func() {
				ui.Watch(step.Get, func(v, _ int) { enabled.Set(v != 1) })
			})
		}, 300, 200)
		defer tt.Close()
		defer assertTesterClean(t, tt)
		f.Submit(nil)
		one, two := <-started, <-started
		step.Set(1)
		if one.Err() == nil || two.Err() == nil || a.Phase() != form.FieldIdle || b.Phase() != form.FieldIdle || f.PeekPhase() != form.FormSubmitted {
			t.Fatal(one.Err(), two.Err(), a.Phase(), b.Phase(), f.PeekPhase())
		}
	})
}

func TestActiveWhenCancelsAllPeersBeforeSubmit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var a, b *form.Field[int]
		f := form.New(form.FormOptions{OnSubmitted: func() {
			if a.Phase() != form.FieldIdle || b.Phase() != form.FieldIdle {
				t.Errorf("pending checks at completion: %v, %v", a.Phase(), b.Phase())
			}
		}})
		on := ui.NewSignal(true)
		s := f.Scope("address")
		s.ActiveWhen(on.Get)
		check := func(ctx context.Context, _ int) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}
		a = form.NewField(s, 1).WithAsyncValidate(check, 0)
		b = form.NewField(s, 2).WithAsyncValidate(check, 0)
		host := form.NewField(f, 0)
		tt := ui.NewTester(func() { form.BindField(host) }, 300, 200)
		defer tt.Close()
		f.Submit(nil)
		on.Set(false)
		if f.PeekPhase() != form.FormSubmitted {
			t.Fatal(f.PeekPhase())
		}
	})
}

func TestActiveWhenHidesBoundFieldDuringSubmit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		on := ui.NewSignal(true)
		s := f.Scope("address")
		field := form.NewField(s, "").WithAsyncValidate(func(ctx context.Context, _ string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}, 0)
		tt := ui.NewTester(func() {
			s.ActiveWhen(on.Get)
			ui.Show(on.Get, func() { form.BindField(field) })
		}, 300, 200)
		defer tt.Close()
		defer assertTesterClean(t, tt)
		f.Submit(nil)
		on.Set(false)
		synctest.Wait()
		tt.Frame()
		if field.Phase() != form.FieldIdle || f.PeekPhase() != form.FormSubmitted {
			t.Fatal(field.PeekStatus(), f.PeekPhase())
		}
	})
}

func TestMountValidation(t *testing.T) {
	var f *form.Form
	var x *form.Field[int]
	var rows *form.ArrayField[*regRow]
	calls := 0
	makeRow := func(v int) *regRow {
		r := newRegRow(v)
		r.V.WithValidate(func(n int) string { calls++; return "missing" })
		return r
	}
	tt := ui.NewTester(func() {
		f = form.New(form.FormOptions{InitialMode: form.ValidateOnMount})
		x = form.NewField(f, 1).WithValidate(form.Range(2, 5, "low"))
		rows = form.NewArrayField(f, []int{0}, makeRow)
		form.BindField(x)
	}, 300, 200)
	defer tt.Close()
	assertTesterClean(t, tt)
	added := rows.Append(makeRow(1))
	if calls != 2 || added.V.Error() != "missing" || rows.PeekItems()[0].V.Error() != "missing" || x.Error() != "low" {
		t.Fatalf("mount: %v, %v, %d", x.PeekStatus(), added.V.PeekStatus(), calls)
	}
}

func TestNestedMountRunsOncePerLeaf(t *testing.T) {
	type group struct {
		form.RowScope
		rows *form.ArrayField[*regRow]
	}
	f := form.New(form.FormOptions{InitialMode: form.ValidateOnMount})
	calls := 0
	groups := form.NewArrayField(f, []int{1}, func(v int) *group {
		g := &group{}
		g.rows = form.NewArrayField(g, []int{v}, func(i int) *regRow {
			r := newRegRow(i)
			r.V.WithValidate(func(int) string { calls++; return "" })
			return r
		})
		return g
	})
	if calls != 1 || groups.PeekItems()[0].rows.PeekItems()[0].V.Phase() != form.FieldValid {
		t.Fatalf("nested mount ran %d times", calls)
	}
}

func TestRemovedPendingRowCanSubmitAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New(form.FormOptions{InitialMode: form.ValidateOnChange})
		rows := form.NewArrayField(f, []int{1}, newRegRow)
		r := rows.PeekItems()[0]
		r.V.WithAsyncValidate(func(context.Context, int) (string, error) { return "", nil }, time.Hour)
		tt := ui.NewTester(func() { form.BindField(r.V) }, 300, 200)
		defer tt.Close()
		r.V.Blur()
		rows.Remove(r.Key())
		r.V.Set(2)
		r.V.Blur()
		if tt.Timers() != 0 || r.V.Phase() != form.FieldIdle {
			t.Fatal("removed row scheduled work")
		}
		rows.Append(r)
		f.Submit(nil)
		synctest.Wait()
		tt.Frame()
		if f.PeekPhase() != form.FormSubmitted {
			t.Fatalf("stuck after append: %v", f.PeekPhase())
		}
	})
}

func TestMountAsyncAfterEarlierSubmission(t *testing.T) {
	f := form.New(form.FormOptions{InitialMode: form.ValidateOnMount})
	f.Submit(nil)
	calls := 0
	x := form.NewField(f, 1).WithAsyncValidate(func(context.Context, int) (string, error) { calls++; return "", nil }, time.Hour)
	if calls != 0 || x.Phase() != form.FieldIdle {
		t.Fatal("new field ran remote check before mount")
	}
}

func TestAsyncMountAndOverlappingViews(t *testing.T) {
	f := form.New()
	calls := 0
	x := form.NewField(f, 1).WithInitialMode(form.ValidateOnMount).WithAsyncValidate(func(context.Context, int) (string, error) { calls++; return "", nil }, time.Hour)
	if calls != 0 || x.Phase() != form.FieldIdle {
		t.Fatal("async validation ran before mount")
	}
	view := func() *ui.Tester { return ui.NewTester(func() { form.BindField(x) }, 300, 200) }
	a, b := view(), view()
	if a.Timers() != 1 || b.Timers() != 0 {
		t.Fatal("expected one mount timer")
	}
	assertTesterClean(t, a)
	a.Close()
	if x.Phase() != form.FieldIdle {
		t.Fatal("lost timer left pending status")
	}
	x.WithInitialMode(form.ValidateOnBlur).Blur()
	if b.Timers() != 1 {
		t.Fatal("second view lost timer")
	}
	c := view()
	c.Close()
	x.Blur()
	if b.Timers() != 1 || calls != 0 {
		t.Fatal("closing later view lost the original binding")
	}
	b.Close()
}

func TestMountDoesNotRepeatOnEdit(t *testing.T) {
	f := form.New(form.FormOptions{InitialMode: form.ValidateOnMount})
	var sig *ui.Signal[string]
	x := form.NewField(f, "ok").WithValidate(form.Required("required"))
	tt := ui.NewTester(func() {
		form.FormField(x, "Title", func(v *ui.Signal[string]) {
			sig = v
			ui.TextInput(v)
		})
	}, 300, 200)
	sig.Set("")
	if !x.Touched() || x.Phase() != form.FieldIdle {
		t.Errorf("edit repeated mount validation: %v", x.PeekStatus())
	}
	tt.Close()
	x.Reset()
	sig.Set("edit")
	if x.Touched() {
		t.Fatal("unmounted watch handled an edit")
	}
}

func TestBlurSubmitAndRebaseShareFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		started := make(chan context.Context, 3)
		gate := make(chan struct{})
		x := form.NewField(f, "").WithAsyncValidate(func(ctx context.Context, _ string) (string, error) {
			started <- ctx
			<-gate
			return "", nil
		}, 0)
		tt := ui.NewTester(func() { form.BindField(x) }, 300, 200)
		defer tt.Close()
		x.Set("name")
		x.Blur()
		ctx := <-started
		x.Blur()
		f.Submit(nil)
		f.Rebase()
		close(gate)
		synctest.Wait()
		if ctx.Err() != nil || len(started) != 0 || f.PeekDirty() {
			t.Fatal("unchanged value restarted validation")
		}
		tt.Frame()
		if f.PeekPhase() != form.FormSubmitted {
			t.Fatalf("phase: %v", f.PeekPhase())
		}
	})
}

func TestBorrowedWindowClosesDuringValidation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		rows := form.NewArrayField(f, []int{1}, newRegRow)
		started := make(chan context.Context, 1)
		gate := make(chan struct{})
		defer close(gate)
		x := form.NewField(f, 2).WithAsyncValidate(func(ctx context.Context, _ int) (string, error) {
			started <- ctx
			<-gate
			return "", nil
		}, 0)
		tt := ui.NewTester(func() {
			ui.For(rows.Items(), (*regRow).Key, func(row *regRow) { form.BindField(row.V) })
		}, 300, 200)
		defer tt.Close()
		f.Submit(nil)
		ctx := <-started
		rows.Remove(rows.PeekItems()[0].Key())
		tt.Frame()
		if ctx.Err() == nil || x.Phase() != form.FieldIdle || f.IsSubmitting() {
			t.Fatalf("lost host: %v, %v, %v", ctx.Err(), x.Phase(), f.PeekPhase())
		}
	})
}

func TestRemoveLastPendingRow(t *testing.T) {
	for _, post := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			f := form.New(form.FormOptions{CancelOnEdit: true})
			rows := form.NewArrayField(f, []int{1}, newRegRow)
			row := rows.PeekItems()[0]
			row.V.WithAsyncValidate(func(ctx context.Context, _ int) (string, error) {
				<-ctx.Done()
				return "", ctx.Err()
			}, 0)
			tt := ui.NewTester(func() {
				ui.For(rows.Items(), (*regRow).Key, func(r *regRow) {
					form.BindField(r.V)
					ui.Button("Delete").OnClick(func() { rows.Remove(r.Key()) })
				})
			}, 300, 200)
			defer tt.Close()
			var fn func(context.Context) error
			started := make(chan context.Context, 1)
			finish := make(chan struct{})
			if post {
				fn = func(ctx context.Context) error {
					started <- ctx
					<-finish
					return nil
				}
			}
			f.Submit(fn)
			if err := tt.Click("Delete"); err != nil {
				t.Fatal(err)
			}
			if post {
				ctx := <-started
				close(finish)
				if ctx.Err() != nil {
					t.Fatal(ctx.Err())
				}
				synctest.Wait()
				tt.Frame()
			}
			if f.PeekPhase() != form.FormSubmitted {
				t.Fatalf("phase after removal: %v", f.PeekPhase())
			}
		})
	}
}

func TestSubmitHostLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		x := form.NewField(f, "")
		show := ui.NewSignal(true)
		tt := ui.NewTester(func() {
			ui.Show(show.Get, func() { form.BindField(x) })
		}, 300, 200)
		started := make(chan context.Context, 1)
		release := make(chan struct{})
		defer close(release)
		f.Submit(func(ctx context.Context) error {
			started <- ctx
			<-release
			return nil
		})
		ctx := <-started
		show.Set(false)
		tt.Frame()
		if ctx.Err() != nil || f.PeekPhase() != form.FormSubmitting {
			t.Fatal("widget unmount canceled submission")
		}
		tt.Close()
		next := ui.NewTester(func() {
			ui.Textf("%v", ui.NewMemo(f.IsSubmitting))
			form.BindField(x)
		}, 300, 200)
		defer next.Close()
		assertTesterClean(t, next)
		if f.PeekPhase() != form.FormSubmitFailed || !strings.Contains(f.FormError(), "unknown") || ctx.Err() == nil {
			t.Fatalf("closed host: %v, %q, %v", f.PeekPhase(), f.FormError(), ctx.Err())
		}
		if f.SubmitCount() != 1 || !f.Submit(nil) {
			t.Fatal("expected an explicit retry")
		}
	})
}

func TestHostCloseUnlocksSurvivingView(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		x := form.NewField(f, 0)
		a := ui.NewTester(func() { form.BindField(x) }, 300, 200)
		var busy *ui.Memo[bool]
		b := ui.NewTester(func() {
			form.BindField(x)
			busy = ui.NewMemo(f.IsSubmitting)
		}, 300, 200)
		defer b.Close()
		started := make(chan context.Context, 1)
		done := make(chan struct{})
		defer close(done)
		f.Submit(func(ctx context.Context) error { started <- ctx; <-done; return nil })
		ctx := <-started
		if !busy.Peek() {
			t.Fatal("submission never started")
		}
		a.Close()
		b.Frame()
		if busy.Peek() || ctx.Err() == nil || f.PeekPhase() != form.FormSubmitFailed {
			t.Fatal("surviving view stayed locked after host close")
		}
		assertTesterClean(t, b)
	})
}

func TestHostClosedIgnoresLateCompletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		x := form.NewField(f, 1)
		var host *ui.Context
		tt := ui.NewTester(func() {
			host = ui.Current()
			form.BindField(x)
		}, 300, 200)
		defer tt.Close()
		release := make(chan struct{})
		f.Submit(func(context.Context) error { <-release; return nil })
		f.HostClosed(host)
		if f.PeekPhase() != form.FormSubmitFailed {
			t.Fatal("missing host failure")
		}
		x.Set(2)
		close(release)
		synctest.Wait()
		tt.Frame()
		if f.PeekPhase() != form.FormIdle || !x.PeekDirty() {
			t.Fatal("late success applied after host closure")
		}
	})
}

func TestFieldWithMatchResetRebaseAndArrayCleanup(t *testing.T) {
	f := form.New()
	src := form.NewField(f, 1)
	target := form.NewField(f, 1).WithMatch(src, "mismatch")
	target.Blur()

	// Reset on source clears mismatch.
	src.Set(2)
	if target.Error() != "mismatch" {
		t.Fatalf("expected mismatch after src edit, got %+v", target.PeekStatus())
	}
	src.Reset()
	if target.Phase() != form.FieldValid || target.Error() != "" {
		t.Fatalf("expected Reset on src to clear target error, got %+v", target.PeekStatus())
	}

	// ResetTo on source triggers revalidation.
	src.ResetTo(3)
	if target.Error() != "mismatch" {
		t.Fatalf("expected ResetTo on src to flag mismatch, got %+v", target.PeekStatus())
	}
	target.Set(3)
	if target.Phase() != form.FieldValid {
		t.Fatalf("expected valid after matching target, got %+v", target.PeekStatus())
	}
	f.Rebase()
	if f.PeekDirty() || target.Phase() != form.FieldIdle || target.Touched() {
		t.Fatalf("expected clean Idle/untouched after Rebase, dirty=%v status=%+v touched=%v", f.PeekDirty(), target.PeekStatus(), target.Touched())
	}

	// Re-blur after Rebase, then Form.Reset returns target to Idle even when source diverged.
	target.Blur()
	src.Set(4)
	if target.Error() != "mismatch" {
		t.Fatalf("expected mismatch before Form.Reset, got %+v", target.PeekStatus())
	}
	f.Reset()
	if target.Phase() != form.FieldIdle || target.Touched() || target.PeekDirty() {
		t.Fatalf("expected target Idle/untouched/clean after Form.Reset, got %+v touched=%v dirty=%v", target.PeekStatus(), target.Touched(), target.PeekDirty())
	}

	// Array row removal detaches listener; re-append restores it; removed row stays collectible.
	rows := form.NewArrayField(f, []int{3}, newRegRow)
	row := rows.PeekItems()[0]
	row.V.WithMatch(src, "row mismatch").Blur()
	rows.Remove(row.Key())
	src.Set(5)
	if row.V.Phase() == form.FieldInvalid {
		t.Fatalf("detached row validated on src change: %+v", row.V.PeekStatus())
	}
	rows.Append(row)
	row.V.Blur()
	if row.V.Error() != "row mismatch" {
		t.Fatalf("expected re-appended row mismatch, got %+v", row.V.PeekStatus())
	}
	src.Set(3)
	if row.V.Phase() != form.FieldValid {
		t.Fatalf("expected re-appended row to revalidate on src edit, got %+v", row.V.PeekStatus())
	}
}
