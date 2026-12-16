package form_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/Cyenoch/mygostack/form"
	"github.com/egoist/mygo/ui"
)

func ExampleForm_SubmitWith() {
	f := form.New()
	title := form.NewField(f, "Hello").WithName("title").WithValidate(form.Required("Title required"))
	ok := f.SubmitWith(func() func(context.Context) error {
		value := title.Peek()
		return func(ctx context.Context) error {
			fmt.Println(value)
			return nil
		}
	})
	fmt.Println(ok, f.PeekPhase())
	// Output:
	// Hello
	// true Submitted
}

func asyncWindow(f *form.Form) *ui.Tester {
	x := form.NewField(f, 1).WithAsyncValidate(func(context.Context, int) (string, error) { return "", nil }, 0)
	return ui.NewTester(func() { form.BindField(x) }, 300, 200)
}

func TestSubmitCompletionHooks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var saved int
		var failures []error
		var win *ui.Context
		f := form.New(form.FormOptions{
			AutoRebase: true,
			OnSubmitted: func() {
				if ui.Current() != win {
					t.Error("success outside owning window")
				}
				saved++
			},
			OnSubmitError: func(err error) { failures = append(failures, err) },
		})
		x := form.NewField(f, "").WithName("name").WithValidate(form.Required("required"))
		tt := ui.NewTester(func() { win = ui.Current(); form.BindField(x) }, 300, 200)
		defer tt.Close()
		if f.Submit(nil) || len(failures) != 1 || !errors.Is(failures[0], form.ErrInvalid) {
			t.Fatal("missing validation failure", failures)
		}
		x.Set("new")
		server := fmt.Errorf("conflict: %w", validationErr{map[string]string{"name": "taken"}})
		f.Submit(func(context.Context) error { return server })
		synctest.Wait()
		tt.Frame()
		if len(failures) != 2 || failures[1] != server || x.Error() != "taken" {
			t.Fatal("lost server error", failures, x.PeekStatus())
		}
		f.Submit(func(context.Context) error { return nil })
		synctest.Wait()
		tt.Frame()
		if saved != 1 || len(failures) != 2 || f.PeekDirty() || f.PeekPhase() != form.FormSubmitted {
			t.Fatal(saved, failures, f.PeekPhase())
		}
	})
}

func TestUseSubmitWaitsForValidationAndCompletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		var submit func(context.Context) error
		server := errors.New("offline")
		name := form.NewField(f, "").WithAsyncValidate(func(ctx context.Context, s string) (string, error) {
			return form.Required("required")(s), nil
		}, 0)
		tt := ui.NewTester(func() {
			submit = f.UseSubmit(func() func(context.Context) error {
				value := name.Peek()
				return func(ctx context.Context) error {
					if value == "taken" {
						return server
					}
					return nil
				}
			})
		}, 300, 200)
		defer tt.Close()
		for _, tc := range []struct {
			value string
			want  error
		}{{"", form.ErrInvalid}, {"taken", server}, {"ok", nil}} {
			name.Set(tc.value)
			result := make(chan error, 1)
			go func() { result <- submit(t.Context()) }()
			for range 3 {
				synctest.Wait()
				tt.Frame()
			}
			if got := <-result; got != tc.want {
				t.Fatalf("%q: got %v, want %v", tc.value, got, tc.want)
			}
		}
	})
}

func TestUseSubmitCancellationAndReentry(t *testing.T) {
	for _, when := range []string{"before post", "during submit", "caller canceled", "form canceled"} {
		t.Run(when, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := form.New(form.FormOptions{OnSubmitted: func() { t.Error("stale success") }})
				var submit func(context.Context) error
				started := make(chan context.Context, 1)
				tt := ui.NewTester(func() {
					submit = f.UseSubmit(func() func(context.Context) error {
						return func(ctx context.Context) error { started <- ctx; <-ctx.Done(); return nil }
					})
				}, 300, 200)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				result := make(chan error, 1)
				go func() { result <- submit(ctx) }()
				synctest.Wait()
				if when == "before post" {
					tt.Close()
				} else {
					tt.Frame()
					request := <-started
					busy := make(chan error, 1)
					go func() { busy <- submit(ctx) }()
					synctest.Wait()
					tt.Frame()
					if err := <-busy; err != form.ErrSubmitting {
						t.Fatal(err)
					}
					switch when {
					case "caller canceled":
						cancel()
						synctest.Wait()
						tt.Frame()
					case "form canceled":
						f.CancelSubmit()
					}
					tt.Close()
					if request.Err() == nil {
						t.Fatal("request still running")
					}
				}
				if err := <-result; err != context.Canceled || f.IsSubmitting() {
					t.Fatal(err, f.PeekPhase())
				}
			})
		})
	}
}

func TestUseSubmitHostClosedBeforeUnmountCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New(form.FormOptions{OnSubmitError: func(err error) { t.Errorf("unmount reported failure: %v", err) }})
		var submit func(context.Context) error
		started := make(chan struct{})
		tt := ui.NewTester(func() {
			win := ui.Current()
			submit = f.UseSubmit(func() func(context.Context) error {
				return func(ctx context.Context) error {
					close(started)
					<-ctx.Done()
					return ctx.Err()
				}
			})
			ui.OnCleanup(func() { f.HostClosed(win) })
		}, 300, 200)
		result := make(chan error, 1)
		go func() { result <- submit(t.Context()) }()
		synctest.Wait()
		tt.Frame()
		<-started
		tt.Close()
		if err := <-result; err != context.Canceled || f.PeekPhase() != form.FormIdle {
			t.Fatal(err, f.PeekPhase())
		}
	})
}

func TestUseSubmitCancellationDuringValidation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		started := make(chan context.Context, 1)
		x := form.NewField(f, "").WithAsyncValidate(func(ctx context.Context, _ string) (string, error) {
			started <- ctx
			<-ctx.Done()
			return "", ctx.Err()
		}, 0)
		var submit func(context.Context) error
		tt := ui.NewTester(func() {
			form.BindField(x)
			submit = f.UseSubmit(nil)
		}, 300, 200)
		defer tt.Close()
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() { result <- submit(ctx) }()
		synctest.Wait()
		tt.Frame()
		check := <-started
		cancel()
		if err := <-result; err != context.Canceled {
			t.Fatal(err)
		}
		tt.Frame()
		if check.Err() == nil || x.Phase() != form.FieldIdle || f.IsSubmitting() {
			t.Fatal(check.Err(), x.PeekStatus(), f.PeekPhase())
		}
	})
}

func TestPrebuiltCallbackCanceledOnValueEdit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New(form.FormOptions{AutoRebase: true})
		x := form.NewField(f, "taken").WithAsyncValidate(func(_ context.Context, v string) (string, error) {
			if v == "taken" {
				return "taken", nil
			}
			return "", nil
		}, 0)
		tt := ui.NewTester(func() { form.BindField(x) }, 300, 200)
		defer tt.Close()
		body := x.Peek()
		sent := make(chan string, 1)
		f.Submit(func(context.Context) error { sent <- body; return nil })
		x.Set("available")
		synctest.Wait()
		tt.Frame()
		synctest.Wait()
		if len(sent) != 0 || !x.PeekDirty() || f.PeekPhase() != form.FormIdle {
			t.Fatal("sent or rebased a stale payload")
		}
	})
}

func TestSubmitWithSnapshotsValidatedValues(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New(form.FormOptions{AutoRebase: true})
		x := form.NewField(f, "before")
		tt := asyncWindow(f)
		defer tt.Close()
		sent := make(chan string, 1)
		finish := make(chan struct{})
		f.SubmitWith(func() func(context.Context) error {
			body := x.Peek()
			return func(context.Context) error { sent <- body; <-finish; return nil }
		})
		x.Set("validated")
		synctest.Wait()
		tt.Frame()
		got := <-sent
		x.Set("unsaved")
		close(finish)
		if got != "validated" {
			t.Fatalf("sent %q", got)
		}
		synctest.Wait()
		tt.Frame()
		if !x.PeekDirty() || f.PeekPhase() != form.FormSubmitted {
			t.Fatalf("phase after edit=%v dirty=%v", f.PeekPhase(), x.PeekDirty())
		}
		x.Reset()
		if x.Peek() != "validated" {
			t.Fatalf("baseline: %s", x.Peek())
		}
	})
}

func TestRowPathsFollowPayloadCapture(t *testing.T) {
	for _, prepare := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			f := form.New()
			rows := form.NewArrayField(f, []int{1, 2}, newRegRow).WithName("rows")
			a, b := rows.PeekItems()[0], rows.PeekItems()[1]
			a.V.WithName("id")
			b.V.WithName("id")
			tt := asyncWindow(f)
			defer tt.Close()
			build := func() func(context.Context) error {
				id := rows.PeekItems()[0].V.Peek()
				return func(context.Context) error { return validationErr{map[string]string{"rows[0].id": fmt.Sprint(id)}} }
			}
			if prepare {
				f.SubmitWith(build)
			} else {
				f.Submit(build())
			}
			rows.MoveMany(func(items []*regRow) []*regRow { return []*regRow{items[1], items[0]} })
			for range 2 {
				synctest.Wait()
				tt.Frame()
			}
			if prepare && (b.V.Error() != "2" || a.V.Error() != "") || !prepare && (a.V.Error() != "1" || b.V.Error() != "") {
				t.Fatalf("wrong error targets: %q, %q", a.V.Error(), b.V.Error())
			}
		})
	}
}

func TestRejoinedFieldsNeedFreshValidation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		rows := form.NewArrayField(f, []int{1}, newRegRow)
		r := rows.PeekItems()[0]
		r.V.WithValidate(form.Range(1, 2, "range"))
		s := f.Scope("optional")
		x := form.NewField(f, 1)
		y := form.NewField(s, 1).WithListenTo(x).WithValidate(form.MatchField(x, "mismatch"))
		y.Blur()
		s.SetActive(false)
		x.Set(2)
		tt := asyncWindow(f)
		defer tt.Close()
		f.Submit(nil)
		rows.Remove(r.Key())
		r.V.Set(0)
		rows.Append(r)
		if r.V.Phase() == form.FieldValid {
			t.Fatal("reused detached result")
		}
		s.SetActive(true)
		synctest.Wait()
		tt.Frame()
		if f.PeekPhase() != form.FormIdle || r.V.Error() != "range" || y.Error() != "mismatch" {
			t.Fatalf("rejoined fields: %v %v", r.V.PeekStatus(), y.PeekStatus())
		}
	})
}

func TestUnboundSignalInvalidatesAsyncResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		x := form.NewField(f, "good").WithAsyncValidate(func(_ context.Context, v string) (string, error) {
			if v == "bad" {
				return "invalid", nil
			}
			return "", nil
		}, 0)
		y := form.NewField(f, 0)
		tt := ui.NewTester(func() { form.BindField(y) }, 300, 200)
		defer tt.Close()
		f.Submit(nil)
		f.CancelSubmit()
		x.Signal().Set("bad")
		f.Submit(nil)
		synctest.Wait()
		tt.Frame()
		if f.PeekPhase() != form.FormIdle || x.Error() != "invalid" {
			t.Fatal("reused validation for a different value")
		}
	})
}

func TestExplicitValidationCannotAuthorizeOldPayload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		x := form.NewField(f, "taken").WithAsyncValidate(func(_ context.Context, v string) (string, error) {
			if v == "taken" {
				return "unavailable", nil
			}
			return "", nil
		}, 0)
		tt := asyncWindow(f)
		defer tt.Close()
		sent := make(chan string, 1)
		body := x.Peek()
		f.Submit(func(context.Context) error { sent <- body; return nil })
		x.Signal().Set("available")
		x.Validate()
		synctest.Wait()
		tt.Frame()
		synctest.Wait()
		if len(sent) != 0 || f.PeekPhase() != form.FormIdle || x.Phase() != form.FieldValid {
			t.Fatalf("sent %d, form %v, field %v", len(sent), f.PeekPhase(), x.PeekStatus())
		}
	})
}

func TestSubmitWithRechecksListenersBeforePrepare(t *testing.T) {
	for _, edit := range []string{"Signal", "Reappend", "Rebase", "ResetTo", "FormRebase"} {
		t.Run(edit, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := form.New()
				confirm := form.NewField(f, 1)
				rows := form.NewArrayField(f, []int{1}, newRegRow)
				r := rows.PeekItems()[0]
				confirm.WithListenTo(r.V).WithValidate(form.MatchField(r.V, "mismatch"))
				tt := asyncWindow(f)
				defer tt.Close()
				prepared := false
				f.SubmitWith(func() func(context.Context) error {
					prepared = true
					return nil
				})
				if edit == "Reappend" {
					rows.Remove(r.Key())
					r.V.Set(2)
					rows.Append(r)
				} else {
					r.V.Signal().Set(2)
					switch edit {
					case "Rebase":
						r.V.Rebase()
					case "ResetTo":
						r.V.ResetTo(2)
					case "FormRebase":
						f.Rebase()
					}
				}
				synctest.Wait()
				tt.Frame()
				if prepared || confirm.Error() != "mismatch" || f.PeekPhase() != form.FormIdle {
					t.Fatalf("prepared %v, listener %v, form %v", prepared, confirm.PeekStatus(), f.PeekPhase())
				}
			})
		})
	}
}

func TestBaselineChangesCancelStalePayload(t *testing.T) {
	for _, op := range []string{"Rebase", "ResetTo", "FormRebase"} {
		t.Run(op, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := form.New()
				x := form.NewField(f, 1)
				tt := asyncWindow(f)
				defer tt.Close()
				sent := make(chan int, 1)
				body := x.Peek()
				f.Submit(func(context.Context) error { sent <- body; return nil })
				x.Signal().Set(2)
				switch op {
				case "Rebase":
					x.Rebase()
				case "ResetTo":
					x.ResetTo(2)
				case "FormRebase":
					f.Rebase()
				}
				synctest.Wait()
				tt.Frame()
				synctest.Wait()
				if len(sent) != 0 || f.PeekPhase() != form.FormIdle || x.PeekDirty() {
					t.Fatalf("sent %d, phase %v, dirty %v", len(sent), f.PeekPhase(), x.PeekDirty())
				}
			})
		})
	}
}

func TestNaNRetainsAsyncError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		var calls atomic.Int32
		x := form.NewField(f, math.NaN()).WithAsyncValidate(func(context.Context, float64) (string, error) {
			calls.Add(1)
			return "invalid number", nil
		}, 0)
		tt := ui.NewTester(func() { form.BindField(x) }, 300, 200)
		defer tt.Close()
		f.Submit(nil)
		synctest.Wait()
		tt.Frame()
		synctest.Wait()
		if calls.Load() != 1 || x.Error() != "invalid number" || f.PeekPhase() != form.FormIdle {
			t.Fatalf("calls %d, result %v, form %v", calls.Load(), x.PeekStatus(), f.PeekPhase())
		}
	})
}

func TestSignalEditCancelsLastPendingListener(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		x := form.NewField(f, 1)
		y := form.NewField(f, 1).WithListenTo(x).WithValidate(form.MatchField(x, "mismatch"))
		y.WithAsyncValidate(func(ctx context.Context, _ int) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		}, 0)
		tt := ui.NewTester(func() { form.BindField(y) }, 300, 200)
		defer tt.Close()
		f.Submit(nil)
		x.Signal().Set(2)
		x.Validate()
		if f.PeekPhase() != form.FormIdle || y.Error() != "mismatch" {
			t.Fatalf("form %v, listener %v", f.PeekPhase(), y.PeekStatus())
		}
	})
}

func TestAutomaticRevalidationBorrowsWindowAfterCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		release := make(chan struct{})
		x := form.NewField(f, 1).WithAsyncValidate(func(_ context.Context, v int) (string, error) {
			if v == 2 {
				<-release
			}
			return "", nil
		}, 0)
		y := form.NewField(f, 0)
		tt := ui.NewTester(func() {
			form.BindField(y)
			ui.Button("Edit").OnClick(func() {
				f.Submit(func(context.Context) error { return nil })
				x.Set(2)
			})
		}, 300, 200)
		defer tt.Close()
		if err := tt.Click("Edit"); err != nil {
			t.Fatal(err)
		}
		close(release)
		if f.PeekPhase() != form.FormIdle || x.Phase() != form.FieldValidating {
			t.Fatal("expected a background check after cancellation")
		}
		synctest.Wait()
		tt.Frame()
		if x.Phase() != form.FieldValid {
			t.Fatal(x.PeekStatus())
		}
	})
}

func TestDynamicMountSettlesAfterConstruction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		f := form.New(form.FormOptions{InitialMode: form.ValidateOnMount, OnInvalid: func(form.FieldInfo) { calls++ }})
		a := asyncWindow(f)
		defer a.Close()
		f.Submit(nil)
		b := ui.NewTester(func() { form.NewField(f, 0).WithValidate(form.Range(1, 2, "range")) }, 300, 200)
		defer b.Close()
		assertTesterClean(t, b)
		if calls != 0 || f.PeekPhase() != form.FormValidating {
			t.Fatal("construction settled validation")
		}
		synctest.Wait()
		a.Frame()
		if calls != 1 || f.PeekPhase() != form.FormIdle {
			t.Fatal("missed new field error")
		}
	})
}

func TestCrossErrorsOnlyTargetActiveMembers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		s := f.Scope("optional")
		x := form.NewField(s, 1)
		s.SetActive(false)
		rows := form.NewArrayField(f, []int{1}, newRegRow)
		r := rows.PeekItems()[0]
		rows.Remove(r.Key())
		other := form.NewField(form.New(), 1)
		f.AddValidator(func(sink *form.ErrorSink) {
			sink.Set(x, "inactive")
			sink.Set(r.V, "removed")
			sink.Set(other, "foreign")
		})
		if !f.Submit(nil) || f.PeekPhase() != form.FormSubmitted {
			t.Fatal("unmatched cross error blocked inline submit")
		}
		y := form.NewField(f, 1).WithAsyncValidate(func(context.Context, int) (string, error) { return "", nil }, 0)
		tt := ui.NewTester(func() { form.BindField(y) }, 300, 200)
		defer tt.Close()
		f.Submit(nil)
		synctest.Wait()
		tt.Frame()
		if f.PeekPhase() != form.FormSubmitted || x.Error() != "" || other.Error() != "" || r.V.Error() != "" {
			t.Fatal("unmatched cross error changed the form or its target")
		}
	})
}

func TestCrossValidationUsesLatestValues(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := form.New()
		x := form.NewField(f, 0)
		y := form.NewField(f, "ok").WithValidate(form.Required("required"))
		calls := 0
		f.AddValidator(func(s *form.ErrorSink) {
			calls++
			if x.Peek() == 0 {
				s.Set(y, "cross")
			}
		})
		if f.Submit(nil) || y.PeekStatus().Source != form.ErrorCross {
			t.Fatal("missing cross error")
		}
		z := form.NewField(f, 0).WithAsyncValidate(func(context.Context, int) (string, error) { return "", nil }, 0)
		tt := ui.NewTester(func() { form.BindField(z) }, 300, 200)
		defer tt.Close()
		f.Submit(nil)
		x.Set(1)
		synctest.Wait()
		tt.Frame()
		if f.PeekPhase() != form.FormSubmitted || y.Error() != "" || calls != 2 {
			t.Fatalf("stale error: %v, %v, %d calls", f.PeekPhase(), y.PeekStatus(), calls)
		}
		x.Set(0)
		y.Set("")
		if f.Submit(nil) || y.PeekStatus().Source != form.ErrorSync || f.IsSubmitting() {
			t.Fatal("sync failure lost priority")
		}
	})
}

func TestUnmatchedFieldErrors(t *testing.T) {
	for _, fields := range []map[string]string{nil, {"missing": "bad"}, {"items[0].id": ""}, {"items[0].id": "bad"}, {"inactive.id": "bad"}} {
		f := form.New()
		rows := form.NewArrayField(f, []int{1, 2}, newRegRow).WithName("items")
		first, second := rows.PeekItems()[0], rows.PeekItems()[1]
		first.V.WithName("id")
		second.V.WithName("id")
		s := f.Scope("inactive")
		x := form.NewField(s, 0).WithName("id")
		err := fmt.Errorf("save: %w", validationErr{fields})
		ok := f.Submit(func(context.Context) error {
			s.SetActive(false)
			rows.Remove(first.Key())
			return err
		})
		if ok || f.PeekPhase() != form.FormSubmitFailed || f.FormError() != err.Error() {
			t.Errorf("%v: phase %v, banner %q", fields, f.PeekPhase(), f.FormError())
		}
		if second.V.FullName() != "items[0].id" || second.V.Name() != "id" || second.V.Error() != "" || first.V.Error() != "" || x.Error() != "" {
			t.Fatal("mapped error to wrong field")
		}
	}
}

func TestFieldErrorsUseSubmittedNames(t *testing.T) {
	f := form.New()
	original := form.NewField(f, "a").WithName("mail")
	var added *form.Field[string]
	f.Submit(func(context.Context) error {
		original.WithName("renamed")
		added = form.NewField(f, "b").WithName("mail")
		return validationErr{map[string]string{"mail": "invalid address"}}
	})
	if original.Error() != "invalid address" || added.Error() != "" {
		t.Fatalf("original %q, added %q", original.Error(), added.Error())
	}
}

func TestFieldErrorsExcludeNewParticipants(t *testing.T) {
	for _, change := range []string{"Register", "SetActive", "ActiveWhen"} {
		t.Run(change, func(t *testing.T) {
			f := form.New()
			s := f.Scope("extra")
			var x *form.Field[int]
			active := false
			if change != "Register" {
				x = form.NewField(s, 1).WithName("id")
				if change == "ActiveWhen" {
					s.ActiveWhen(func() bool { return active })
				} else {
					s.SetActive(false)
				}
			}
			f.Submit(func(context.Context) error {
				switch change {
				case "Register":
					x = form.NewField(s, 1).WithName("id")
				case "SetActive":
					s.SetActive(true)
				case "ActiveWhen":
					active = true
				}
				return validationErr{map[string]string{"extra.id": "invalid ID"}}
			})
			if x.Error() != "" || f.FormError() != "validation failed" {
				t.Fatalf("field %q, banner %q", x.Error(), f.FormError())
			}
		})
	}
}

func TestSubmitBannerClearsOnEdit(t *testing.T) {
	f := form.New()
	x := form.NewField(f, 0)
	fail := func(context.Context) error { return errors.New("offline") }
	f.Submit(fail)
	x.Set(1)
	if f.FormError() != "" || f.PeekPhase() != form.FormIdle {
		t.Fatal("stale submit banner")
	}
	f.Submit(fail)
	f.SetFormError("manual")
	x.Set(2)
	if f.FormError() != "manual" {
		t.Fatal("edit cleared manual banner")
	}
}

func TestInvalidConfiguration(t *testing.T) {
	for name, fn := range map[string]func(){
		"Options":    func() { form.New(form.FormOptions{}, form.FormOptions{}) },
		"Controls":   func() { form.BindField(form.NewField(form.New(), 1), ui.Element{}, ui.Element{}) },
		"Comparator": func() { form.NewFieldFunc(form.New(), []string{}, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("accepted invalid configuration")
				}
			}()
			fn()
		})
	}
}

func TestFluentValidationModes(t *testing.T) {
	f := form.New(form.FormOptions{InitialMode: form.ValidateOnChange, RevalidateMode: form.ValidateOnChange})
	x := form.NewField(f, 1).WithInitialMode(0).WithRevalidateMode(0).WithValidate(form.Range(1, 2, "outside"))
	x.Set(0)
	if x.Error() != "outside" {
		t.Fatal("initial mode did not inherit")
	}
	x.Set(2)
	if x.Phase() != form.FieldValid {
		t.Fatal("revalidation mode did not inherit")
	}
	x.WithValidate(form.Range(3, 5, "small"))
	if x.Phase() == form.FieldValid {
		t.Fatal("new rule left stale success")
	}
	y := form.NewField(f, 0).WithInitialMode(form.ValidateOnMount).WithValidate(form.Range(1, 2, "invalid"))
	if y.Error() != "invalid" {
		t.Fatal("new rule bypassed mount validation")
	}
}
