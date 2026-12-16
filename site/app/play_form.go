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
	vatCanceled := ui.NewSignal(false)
	ui.Watch(vatCanceled.Get, func(show, _ bool) {
		if show {
			ui.OnCleanup(window.After(2*time.Second, func() { vatCanceled.Set(false) }))
		}
	})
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
				postUI(func() {
					if !needsBilling.Peek() {
						vatCanceled.Set(true)
						logs.Add("async VAT verification canceled by Scope.ActiveWhen")
					}
				})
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

	inactive := func() bool { return !needsBilling.Get() }
	field := func(label, placeholder, hint string, f *form.Field[string]) {
		stableBoundField(label, f, hint, func() {
			ui.Show(func() bool { return f.Phase() == form.FieldValidating }, func() {
				kit.SpinnerWith(kit.Small, "Validating")
			})
			fixedBadge(func() string {
				if f == vatField && inactive() {
					if vatCanceled.Get() {
						return "In-flight VAT ctx.Done() canceled!"
					}
					return "Skipped"
				}
				st := f.Status()
				switch st.Phase {
				case form.FieldDebouncing, form.FieldValidating:
					return "Checking…"
				case form.FieldValid:
					if f == handleField {
						return "Available"
					}
				case form.FieldInvalid:
					if st.Source == form.ErrorAsync && f == handleField {
						return "Taken"
					}
				}
				return st.Phase.String()
			}, 92, kit.BadgeOptions{Size: kit.Small, Pill: true, Override: kit.Override{Style: []s.Attr{s.Dynamic(func() s.Attr {
				t := tokens()
				color := t.TextMuted
				switch f.Phase() {
				case form.FieldValidating, form.FieldDebouncing:
					color = t.Info
				case form.FieldInvalid:
					color = t.Danger
				case form.FieldValid:
					color = t.Success
				}
				if f == vatField && inactive() {
					color = t.Warning
				}
				return s.Of(s.Background(color.Alpha(.1)), s.TextColor(color))
			})}}})
		}, func(sig *ui.Signal[string]) {
			input := kit.TextInput(sig, kit.InputOptions{Label: label + " input", Placeholder: placeholder, Style: []s.Attr{s.Width(s.Fill)}})
			if f == vatField {
				input.Disabled(inactive)
			}
		})
	}

	playgroundSplit(
		func() {
			playgroundStage("Typed Form & Scoped Async Validation", "", nil, func() {
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(8), s.MinWidth(0)).Children(func() {
					field("Handle", "Try admin, taken, or gopher", "At least 3 characters · checks availability", handleField)
					field("Email", "dev@example.com", "Leading and trailing spaces are trimmed", emailField)
					ui.Column().BaseStyle(s.Width(s.Fill), s.Height(134), s.Gap(4), s.Justify(s.Center), s.Radius(12)).
						Style(s.Background(func() s.Color {
							if inactive() {
								return tokens().SurfaceMuted
							}
							return tokens().Accent.Alpha(.05)
						})).Children(func() {
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
							kit.Switch(needsBilling, "Billing Scope", kit.CheckOptions{}).Label("Enable Billing Scope").OnChange(func() { vatCanceled.Set(false) })
							sectionLabel("Scope.ActiveWhen").Hidden(isPhone)
							fixedBadge(func() string {
								if inactive() {
									return "CANCELED & SKIPPED"
								}
								return "ACTIVE"
							}, 146, kit.BadgeOptions{Tone: kit.BadgeInfo, Pill: true, Size: kit.Small}).Style(s.When(inactive, s.Opacity(.65)))
						})
						field("VAT ID", "EU12345", "Billing only · 240 ms verification", vatField)
					})
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Wrap(true), s.Gap(8)).Children(func() {
						kit.ConfirmMorph("Save Changes", submit, kit.ConfirmMorphOptions{
							ConfirmLabel: "Confirm Save", PendingLabel: "Saving…", DoneLabel: "Saved", ErrorLabel: "Check Errors", Size: kit.Small,
							Style: []s.Attr{s.MinWidth(212), s.Justify(s.Center)},
						})
						kit.Button("Test Async VAT", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).Style(s.FontSize(12), s.Padding(0, 8)).Label("Start Async VAT Check").Disabled(inactive).OnClick(func() {
							vatField.Set("EU99887")
							vatField.Validate()
						})
						kit.Switch(simulate422, "Simulate 422", kit.CheckOptions{}).Label("Simulate Server 422 Error")
						kit.Button("Reset", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).Style(s.Padding(0, 6)).OnClick(func() {
							f.Reset()
							logs.Add("f.Reset() restored baseline values")
						})
					})
					ui.Text(f.FormError).BaseStyle(s.Height(20), s.FontSize(12), s.SingleLine(true), s.Width(s.Fill)).Style(s.TextColor(func() s.Color { return tokens().Danger })).Tooltip(f.FormError)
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

				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
					for _, item := range []struct {
						label string
						value func() string
					}{
						{"Handle", func() string { return handleField.Phase().String() }},
						{"Email", func() string { return emailField.Phase().String() }},
						{"VAT ID", func() string {
							if inactive() {
								return "Skipped"
							}
							return vatField.Phase().String()
						}},
						{"Billing", func() string {
							if inactive() {
								return "Inactive"
							}
							return "Active"
						}},
					} {
						ui.Column().BaseStyle(s.Basis(s.Percent(45)), s.Grow(1), s.Gap(4), s.Align(s.Center)).Children(func() {
							sectionLabel(item.label)
							fixedBadge(item.value, 104, kit.BadgeOptions{Pill: true, Size: kit.Small})
						})
					}
				})
			}, logs)
		},
	)
	_ = state
}

type demoFieldErrorMap map[string]string

func (e demoFieldErrorMap) Error() string                  { return "422 Unprocessable Entity" }
func (e demoFieldErrorMap) FieldErrors() map[string]string { return e }
