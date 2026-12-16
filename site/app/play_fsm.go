package app

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/Cyenoch/mygostack/fsm"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type deployState uint8

const (
	deployDraft deployState = iota
	deployValidating
	deployConfirm
	deployComplete
	deployFailed
)

func (st deployState) String() string {
	switch st {
	case deployDraft:
		return "Draft"
	case deployValidating:
		return "Validating"
	case deployConfirm:
		return "Confirm"
	case deployComplete:
		return "Complete"
	case deployFailed:
		return "Failed"
	default:
		return "Unknown"
	}
}

type deployEvent uint8

const (
	evDeployValidate deployEvent = iota
	evDeployPass
	evDeployFail
	evDeployShip
	evDeployBack
	evDeployRetry
	evDeployReset
)

func (ev deployEvent) String() string {
	switch ev {
	case evDeployValidate:
		return "Validate"
	case evDeployPass:
		return "Pass"
	case evDeployFail:
		return "Fail"
	case evDeployShip:
		return "Ship"
	case evDeployBack:
		return "Back / Cancel"
	case evDeployRetry:
		return "Retry"
	case evDeployReset:
		return "Reset"
	default:
		return "Unknown"
	}
}

func renderFSMPlayground(state *SiteState) {
	window := ui.Current()
	tokens := kit.CurrentTokens()

	var closed atomic.Bool
	var failFlag atomic.Bool
	simulateFail := ui.NewSignal(false)
	ui.Watch(simulateFail.Get, func(on, _ bool) { failFlag.Store(on) })
	readyGuard := ui.NewSignal(true)
	cancellationsSig := ui.NewSignal(0)
	transitionsSig := ui.NewSignal(0)
	logs := newLogBuffer("Machine started in Draft (Gen #1)")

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
	ui.OnCleanup(func() { closed.Store(true) })

	b := fsm.New[deployState, deployEvent](deployDraft)

	b.State(deployDraft).
		On(evDeployValidate, deployValidating).Guard(readyGuard.Get)

	b.State(deployValidating).
		OnEnter(func(_ context.Context, tr fsm.Transition[deployState, deployEvent]) {
			postUI(func() {
				logs.Add(fmt.Sprintf("OnEnter(Validating) Gen #%d -> starting async preflight", tr.Gen))
			})
			tr.Run(func(ctx context.Context) deployEvent {
				timer := time.NewTimer(450 * time.Millisecond)
				defer timer.Stop()
				select {
				case <-timer.C:
					if failFlag.Load() {
						return evDeployFail
					}
					return evDeployPass
				case <-ctx.Done():
					postUI(func() {
						cancellationsSig.Set(cancellationsSig.Peek() + 1)
						logs.Add(fmt.Sprintf("ctx.Done() canceled preflight for Gen #%d", tr.Gen))
					})
					return evDeployFail
				}
			})
		}).
		On(evDeployPass, deployConfirm).
		On(evDeployFail, deployFailed).
		On(evDeployBack, deployDraft)

	b.State(deployConfirm).
		On(evDeployShip, deployComplete).
		On(evDeployBack, deployDraft)

	b.State(deployFailed).
		On(evDeployRetry, deployValidating).
		On(evDeployBack, deployDraft)

	b.State(deployComplete).
		On(evDeployReset, deployDraft)

	def := b.MustBuild()
	m := fsm.UseMachine(def, fsm.MachineOptions[deployState, deployEvent]{
		OnTransition: func(tr fsm.Transition[deployState, deployEvent]) {
			transitionsSig.Set(transitionsSig.Peek() + 1)
			logs.Add(fmt.Sprintf("Gen #%d: %s -[%s]-> %s", tr.Gen, tr.From, tr.Event, tr.To))
		},
		OnRejected: func(err fsm.TransitionError[deployState, deployEvent]) {
			logs.Add(fmt.Sprintf("rejected %s in %s: %v", err.Event, err.From, err.Cause))
		},
	})

	allStates := []deployState{deployDraft, deployValidating, deployConfirm, deployComplete, deployFailed}
	events := []struct {
		ev      deployEvent
		variant kit.ButtonVariant
	}{
		{evDeployValidate, kit.Primary},
		{evDeployShip, kit.Primary},
		{evDeployBack, kit.Secondary},
		{evDeployRetry, kit.Secondary},
		{evDeployReset, kit.Ghost},
	}

	playgroundSplit(
		func() {
			surfaceCard("Deploy Pipeline State Machine", "Buttons bind directly to m.Can(ev). Click 'Back / Cancel' during Validating to cancel the in-flight Transition.Run worker.", nil, func() {
				// Visual state pills
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					for _, st := range allStates {
						cur := st
						active := func() bool { return m.Is(cur) }
						ui.Box().
							BaseStyle(s.Padding(7, 12), s.Radius(999), s.BorderWidth(1), s.Align(s.Center), s.Justify(s.Center)).
							Style(s.Dynamic(func() s.Attr {
								t := tokens()
								if active() {
									if cur == deployFailed {
										return s.Of(s.Background(t.Danger), s.BorderColor(t.Danger), s.TextColor(t.AccentForeground))
									}
									return s.Of(s.Background(t.Accent), s.BorderColor(t.Accent), s.TextColor(t.AccentForeground))
								}
								return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.Border), s.TextColor(t.TextSecondary))
							})).
							Children(func() {
								ui.Text(cur.String()).BaseStyle(s.FontSize(kit.TypeScale.XS), s.FontWeight(kit.TypeScale.LabelWeight), s.NoWrap(true))
							})
					}
				})

				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(12), s.Align(s.Center)).Children(func() {
					kit.Switch(readyGuard, "Preflight Guard (Can Validate)", kit.CheckOptions{})
					kit.Switch(simulateFail, "Simulate Preflight Failure", kit.CheckOptions{})
				})

				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8)).Children(func() {
					for _, item := range events {
						e := item
						kit.Button(e.ev.String(), kit.ButtonOptions{
							Variant: e.variant,
							Size:    kit.Small,
						}).
							Disabled(func() bool { return !m.Can(e.ev) }).
							OnClick(func() { _ = m.Send(e.ev) })
					}
				})

				kit.Separator()

				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(6), s.MinWidth(0)).Children(func() {
					ui.Text("Exported Mermaid Graph (def.Mermaid)").
						BaseStyle(s.FontSize(kit.TypeScale.XS), s.FontWeight(kit.TypeScale.LabelWeight)).
						Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
					kit.CodeBlock(def.Mermaid(deployState.String, deployEvent.String), kit.CodeBlockOptions{
						Language:    "mermaid",
						Filename:    "deploy_fsm.mmd",
						MaxLines:    10,
						NotifyToast: true,
					})
				})
			})
		},
		func() {
			inspectorPanel("Runtime Inspector", "Live fsm.Machine state & Gen guards", func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					metricTile("Active State", func() string { return m.Current().String() })
					metricTile("Entry Gen", func() string {
						_ = m.Current()
						return fmt.Sprintf("#%d", m.Gen())
					})
					metricTile("Transitions", func() string { return fmt.Sprintf("%d", transitionsSig.Get()) })
					metricTile("Canceled Runs", func() string { return fmt.Sprintf("%d", cancellationsSig.Get()) })
				})
			}, logs)
		},
	)
	_ = state
}
