package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Cyenoch/mygostack/form"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderFormPlayground(state *SiteState) {
	window := ui.Current()
	tokens := kit.CurrentTokens()

	var closed atomic.Bool
	logs := newLogBuffer("Initialized form.Form (AutoRebase: true)")
	needsBilling := ui.NewSignal(true)
	simulate422 := ui.NewSignal(false)

	postUI := func(fn func()) {
		if closed.Load() {
			return
		}
		window.Post(func() {
			if !closed.Load() {
				fn()
			}
		})
	}

	var f *form.Form
	f = form.New(form.FormOptions{
		AutoRebase: true,
		OnSubmitted: func() {
			logs.Add(fmt.Sprintf("OnSubmitted -> FormSubmitted (count=%d)", f.SubmitCount()))
			window.AddToast(ui.Toast{
				Title:       "Profile saved",
				Description: fmt.Sprintf("Submission #%d accepted by form.UseSubmit", f.SubmitCount()),
			})
		},
		OnSubmitError: func(err error) {
			if errors.Is(err, form.ErrInvalid) {
				logs.Add("OnSubmitError -> blocked by validation (ErrInvalid)")
				window.AddToast(ui.Toast{
					Title:       "Validation failed",
					Description: "Fix highlighted fields before submitting.",
				})
				return
			}
			logs.Add("OnSubmitError -> " + err.Error())
			window.AddToast(ui.Toast{
				Title:       "Submission rejected",
				Description: err.Error(),
			})
		},
	})

	handleField := form.NewField(f, "").
		WithName("handle").
		WithInitialMode(form.ValidateOnChange).
		WithValidate(form.Trimmed(
			form.Required("Handle is required"),
			form.MinLen(3, "At least 3 characters"),
		)).
		WithAsyncValidate(func(ctx context.Context, val string) (string, error) {
			trimmed := strings.ToLower(strings.TrimSpace(val))
			postUI(func() { logs.Add(fmt.Sprintf("async handle check started for %q", trimmed)) })
			timer := time.NewTimer(160 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				postUI(func() { logs.Add(fmt.Sprintf("async handle check canceled for %q", trimmed)) })
				return "", ctx.Err()
			}
			if trimmed == "admin" || trimmed == "taken" {
				postUI(func() { logs.Add(fmt.Sprintf("async handle rejected: %q is reserved", trimmed)) })
				return fmt.Sprintf("Handle %q is already taken", trimmed), nil
			}
			postUI(func() { logs.Add(fmt.Sprintf("async handle available: %q", trimmed)) })
			return "", nil
		}, 30*time.Millisecond)

	emailField := form.NewField(f, "").
		WithName("email").
		WithInitialMode(form.ValidateOnChange).
		WithValidate(form.Trimmed(
			form.Required("Email is required"),
			form.Email("Enter a valid email address"),
		))

	billingScope := f.Scope("billing")
	billingScope.ActiveWhen(needsBilling.Get)

	vatField := form.NewField(billingScope, "").
		WithName("vat").
		WithInitialMode(form.ValidateOnChange).
		WithValidate(form.Trimmed(
			form.Required("VAT ID is required when billing is enabled"),
		)).
		WithAsyncValidate(func(ctx context.Context, val string) (string, error) {
			trimmed := strings.TrimSpace(val)
			postUI(func() { logs.Add(fmt.Sprintf("async VAT verification started (%q)", trimmed)) })
			timer := time.NewTimer(240 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				postUI(func() { logs.Add("async VAT verification canceled by Scope.ActiveWhen") })
				return "", ctx.Err()
			}
			if len(trimmed) < 5 {
				return "VAT ID must be at least 5 characters", nil
			}
			postUI(func() { logs.Add("async VAT verification passed") })
			return "", nil
		}, 30*time.Millisecond)

	ui.OnCleanup(func() {
		closed.Store(true)
		f.HostClosed(window)
	})

	submit := f.UseSubmit(func() func(context.Context) error {
		hVal := strings.TrimSpace(handleField.Peek())
		eVal := strings.TrimSpace(emailField.Peek())
		vVal := strings.TrimSpace(vatField.Peek())
		billingOn := needsBilling.Peek()
		fail422 := simulate422.Peek()
		return func(ctx context.Context) error {
			timer := time.NewTimer(90 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				return ctx.Err()
			}
			if fail422 {
				return demoFieldErrorMap{
					"handle": "Server rejected handle (422 FieldErrors)",
				}
			}
			_ = hVal
			_ = eVal
			_ = vVal
			_ = billingOn
			return nil
		}
	})

	isValid := func() bool {
		if handleField.Status().Phase != form.FieldValid {
			return false
		}
		if emailField.Status().Phase != form.FieldValid {
			return false
		}
		if needsBilling.Get() && vatField.Status().Phase != form.FieldValid {
			return false
		}
		return true
	}

	isValidating := func() bool {
		if handleField.Phase() == form.FieldValidating {
			return true
		}
		return needsBilling.Get() && vatField.Phase() == form.FieldValidating
	}

	playgroundSplit(
		func() {
			surfaceCard("Typed Form & Scoped Async Validation", `Try typing "admin" or "taken" in Handle, or toggle Billing OFF mid-VAT-check to cancel in-flight validation.`, nil, func() {
				ui.Form(func() {
					ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(12), s.MinWidth(0)).Children(func() {
						kit.BoundField("Handle", handleField, `Trimmed + Required + MinLen(3) + Async ("admin"/"taken" rejected)`, func(sig *ui.Signal[string]) {
							kit.TextInput(sig, kit.InputOptions{
								Label:       "Handle input",
								Placeholder: "Try 'admin', 'taken', or 'gopher'",
							})
						})

						kit.BoundField("Email", emailField, "Trimmed + Required + Email", func(sig *ui.Signal[string]) {
							kit.TextInput(sig, kit.InputOptions{
								Label:       "Email input",
								Placeholder: "dev@example.com",
							})
						})

						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Wrap(true), s.Gap(10)).Children(func() {
							kit.Switch(needsBilling, "Enable Billing Scope (Scope.ActiveWhen)", kit.CheckOptions{})
							kit.Switch(simulate422, "Simulate Server 422 FieldErrors", kit.CheckOptions{})
						})

						kit.BoundField("VAT ID", vatField, "Active only when Billing scope is ON (240ms async check)", func(sig *ui.Signal[string]) {
							kit.TextInput(sig, kit.InputOptions{
								Label:       "VAT ID input",
								Placeholder: "EU12345",
							})
						}).Hidden(func() bool { return !needsBilling.Get() })

						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(8)).Children(func() {
							kit.ConfirmMorph("Save Profile", submit, kit.ConfirmMorphOptions{
								Prompt:       "Run form.UseSubmit?",
								ConfirmLabel: "Confirm Submit",
								PendingLabel: "Submitting...",
								DoneLabel:    "Saved",
								ErrorLabel:   "Check Errors",
							})

							kit.Button("Start Async VAT Check", kit.ButtonOptions{
								Variant: kit.Secondary,
								Size:    kit.Small,
							}).Disabled(func() bool { return !needsBilling.Get() }).OnClick(func() {
								vatField.Set("EU99887")
								vatField.Validate()
							})

							kit.Button("Reset", kit.ButtonOptions{
								Variant: kit.Ghost,
								Size:    kit.Small,
							}).OnClick(func() {
								f.Reset()
								logs.Add("f.Reset() restored baseline values")
							})
						})
					})
				})
			})
		},
		func() {
			inspectorPanel("Runtime Inspector", "Live form.Form & Field state", func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					metricTile("Form Phase", func() string { return f.Phase().String() })
					metricTile("SubmitCount", func() string { return fmt.Sprintf("%d", f.SubmitCount()) })
					metricTile("Dirty", func() string {
						if f.Dirty() {
							return "Yes"
						}
						return "No"
					})
					metricTile("Valid", func() string {
						if isValid() {
							return "Valid"
						}
						return "Invalid"
					})
				})

				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(6)).Children(func() {
					kit.BadgeWith(func() string {
						if isValidating() {
							return "Validating..."
						}
						return "Validators Idle"
					}, kit.BadgeOptions{Tone: kit.BadgeInfo, Dot: true, Pill: true})

					kit.BadgeWith(func() string {
						if needsBilling.Get() {
							return "Scopes: root, billing"
						}
						return "Scopes: root (billing off)"
					}, kit.BadgeOptions{Tone: kit.BadgeNeutral, Pill: true})

					kit.BadgeWith(func() string {
						return "Handle: " + handleField.Phase().String()
					}, kit.BadgeOptions{Tone: kit.BadgeNeutral, Pill: true})

					kit.BadgeWith(func() string {
						return "VAT: " + vatField.Phase().String()
					}, kit.BadgeOptions{Tone: kit.BadgeNeutral, Pill: true})
				})

				ui.Show(func() bool { return f.FormError() != "" }, func() {
					ui.Text(f.FormError).BaseStyle(s.FontSize(kit.TypeScale.XS)).
						Style(s.TextColor(func() s.Color { return tokens().Danger }))
				})
			}, logs)
		},
	)
	_ = state
}

type demoFieldErrorMap map[string]string

func (e demoFieldErrorMap) Error() string               { return "422 Unprocessable Entity" }
func (e demoFieldErrorMap) FieldErrors() map[string]string { return e }
