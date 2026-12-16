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

const preflightDuration = 450 * time.Millisecond

type deployStep struct {
	from    deployState
	event   deployEvent
	started time.Time
}

func deployGraph(m *fsm.Machine[deployState, deployEvent], step *ui.Signal[deployStep]) {
	tokens := kit.CurrentTokens()
	window := ui.Current()
	canvas := ui.Box().BaseStyle(s.Width(s.Fill), s.Height(220), s.Radius(12)).
		Style(s.Background(func() s.Color { return tokens().SurfaceMuted }))
	canvas.Draw(func(p *ui.Painter, r ui.Rect) {
		t := ui.Untrack(tokens)
		last := step.Peek()
		age := p.Now().Sub(last.started)
		x := func(percent float32) float32 { return r.X + r.W*percent/100 }
		y := r.Y + 70
		edge := func(event deployEvent, points ...ui.Point) {
			color := t.TextMuted
			if event == last.event && age < 600*time.Millisecond {
				color = t.Accent
			}
			for i := 1; i < len(points); i++ {
				a, b := points[i-1], points[i]
				p.Line(a.X, a.Y, b.X, b.Y, 2, color)
			}
			a, b := points[len(points)-2], points[len(points)-1]
			dx, dy := b.X-a.X, b.Y-a.Y
			length := max(1, max(dx, -dx, dy, -dy))
			dx, dy = dx/length, dy/length
			p.StrokePolyline([][2]float32{
				{b.X - 6*dx - 4*dy, b.Y - 6*dy - 4*dx}, {b.X, b.Y}, {b.X - 6*dx + 4*dy, b.Y - 6*dy + 4*dx},
			}, 2, color)
		}
		for i, event := range []deployEvent{evDeployValidate, evDeployPass, evDeployShip} {
			left := 22.5 + 25*float32(i)
			edge(event, ui.Point{X: x(left), Y: y}, ui.Point{X: x(left + 5), Y: y})
		}
		edge(evDeployFail, ui.Point{X: x(35), Y: y + 22}, ui.Point{X: x(35), Y: y + 78})
		edge(evDeployRetry, ui.Point{X: x(40), Y: y + 78}, ui.Point{X: x(40), Y: y + 22})
		backFrom := m.Peek()
		if last.event == evDeployBack && age < 600*time.Millisecond {
			backFrom = last.from
		}
		if backFrom == deployValidating || backFrom == deployConfirm {
			from := 12.5 + 25*float32(backFrom)
			edge(evDeployBack, ui.Point{X: x(from), Y: y + 22}, ui.Point{X: x(from), Y: y + 48}, ui.Point{X: x(12.5), Y: y + 48}, ui.Point{X: x(12.5), Y: y + 22})
		} else {
			edge(evDeployBack, ui.Point{X: x(27.5), Y: y + 100}, ui.Point{X: x(12.5), Y: y + 100}, ui.Point{X: x(12.5), Y: y + 22})
		}
		edge(evDeployReset, ui.Point{X: x(87.5), Y: y - 22}, ui.Point{X: x(87.5), Y: r.Y + 14}, ui.Point{X: x(12.5), Y: r.Y + 14}, ui.Point{X: x(12.5), Y: y - 22})
	}).Children(func() {
		for _, label := range []struct {
			text        string
			center, top float32
		}{
			{"validate", 25, 29}, {"pass", 50, 29}, {"ship", 75, 29}, {"fail", 29, 99}, {"retry", 48, 99}, {"back", 19, 128}, {"reset", 50, 5},
		} {
			ui.Box().BaseStyle(s.Position(s.Absolute), s.Top(label.top), s.Left(s.Percent(label.center-9)), s.Width(s.Percent(18)), s.Align(s.Center)).Children(func() {
				ui.Text(label.text).BaseStyle(s.FontSize(11), s.SingleLine(true), s.Padding(1, 3)).Style(s.Dynamic(func() s.Attr { return s.Of(s.Background(tokens().SurfaceMuted), s.TextColor(tokens().TextSecondary)) }))
			})
		}
		for i, st := range []deployState{deployDraft, deployValidating, deployConfirm, deployComplete, deployFailed} {
			left, top := 2.5+25*float32(i), float32(48)
			if st == deployFailed {
				left, top = 27.5, 148
			}
			action := func() deployEvent {
				switch st {
				case deployDraft:
					if m.Is(deployComplete) {
						return evDeployReset
					}
					return evDeployBack
				case deployValidating:
					if m.Is(deployFailed) {
						return evDeployRetry
					}
					return evDeployValidate
				default:
					return evDeployShip
				}
			}
			node := ui.ButtonBase().Label("Go to "+st.String()).BaseStyle(s.Position(s.Absolute), s.Top(top), s.Left(s.Percent(left)), s.Width(s.Percent(20)), s.Height(44), s.Align(s.Center), s.Justify(s.Center), s.Radius(10), s.BorderWidth(1)).
				Disabled(func() bool { return st == deployConfirm || st == deployFailed || !m.Can(action()) }).OnClick(func() { _ = m.Send(action()) }).
				Style(s.Disabled(s.Opacity(1)), s.Dynamic(func() s.Attr {
					t := tokens()
					if !m.Is(st) {
						return s.Of(s.Background(t.Surface), s.BorderColor(t.Border), s.TextColor(t.TextSecondary), s.Hover(s.BorderColor(t.Accent)))
					}
					color := t.Accent
					if st == deployFailed {
						color = t.Danger
					}
					return s.Of(s.Background(color), s.BorderColor(color), s.TextColor(t.AccentForeground))
				})).Draw(func(p *ui.Painter, r ui.Rect) {
				if m.Peek() == st {
					t := ui.Untrack(tokens)
					color := t.Accent
					if st == deployFailed {
						color = t.Danger
					}
					p.Shadow(r, 10, 0, 2, 8, 2, color.Alpha(.38))
				}
			}).Children(func() {
				ui.Text(st.String()).BaseStyle(s.FontSize(13), s.FontWeight(kit.TypeScale.LabelWeight), s.SingleLine(true)).Style(s.When(isPhone, s.FontSize(10)))
			})
			if st == deployValidating {
				node.DrawOver(func(p *ui.Painter, r ui.Rect) {
					if m.Peek() != deployValidating {
						return
					}
					u := float32(1)
					if !p.ReduceMotion() {
						u = min(1, max(0, float32(p.Now().Sub(step.Peek().started))/float32(preflightDuration)))
						if u < 1 {
							p.AnimationFrame()
						}
					}
					p.Fill(ui.Rect{X: r.X + 8, Y: r.Y + r.H - 8, W: (r.W - 16) * u, H: 3}, ui.Untrack(tokens).AccentForeground, 2)
				})
			}
		}
	})
	ui.Watch(step.Get, func(last, _ deployStep) {
		canvas.Repaint()
		if left := 600*time.Millisecond - window.Now().Sub(last.started); left > 0 {
			ui.OnCleanup(window.After(left, canvas.Repaint))
		}
	})
}

func renderFSMPlayground(state *SiteState) {
	window := ui.Current()
	view := ui.NewSignal(0)
	step := ui.NewSignal(deployStep{})
	canceled := ui.NewSignal[uint64](0)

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
				timer := time.NewTimer(preflightDuration)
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
						canceled.Set(tr.Gen)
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
			step.Set(deployStep{tr.From, tr.Event, window.Now()})
			transitionsSig.Set(transitionsSig.Peek() + 1)
			logs.Add(fmt.Sprintf("Gen #%d: %s -[%s]-> %s", tr.Gen, tr.From, tr.Event, tr.To))
		},
		OnRejected: func(err fsm.TransitionError[deployState, deployEvent]) {
			logs.Add(fmt.Sprintf("rejected %s in %s: %v", err.Event, err.From, err.Cause))
		},
	})

	wasCanceled := func() bool { return m.Is(deployDraft) && canceled.Get()+1 == m.Gen() && canceled.Get() > 0 }
	playgroundSplit(
		func() {
			playgroundStage("Deploy Pipeline State Machine", "", nil, func() {
				kit.SegmentedControl(view, kit.Choices{Label: "Diagram", Items: []kit.Choice{{Label: "Live Graph"}, {Label: "Mermaid Export"}}})
				ui.Box().BaseStyle(s.Width(s.Fill), s.Height(220)).Children(func() {
					ui.DynamicOn(view.Get, func(idx int) {
						if idx == 0 {
							deployGraph(m, step)
							return
						}
						scrollWell("Mermaid Export", 220, func() {
							kit.CodeBlock(def.Mermaid(deployState.String, deployEvent.String), kit.CodeBlockOptions{Language: "mermaid", Filename: "deploy_fsm.mmd", NotifyToast: true})
						})
					})
				})
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(16), s.Wrap(true)).Children(func() {
					kit.Switch(readyGuard, "Preflight Guard", kit.CheckOptions{}).Label("Preflight Guard (Can Validate)")
					kit.Switch(simulateFail, "Simulate Failure", kit.CheckOptions{}).Label("Simulate Preflight Failure")
				})
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
					for _, ev := range []deployEvent{evDeployValidate, evDeployShip, evDeployBack, evDeployRetry, evDeployReset} {
						variant := kit.Secondary
						if ev == evDeployValidate || ev == evDeployShip {
							variant = kit.Primary
						}
						kit.Button(ev.String(), kit.ButtonOptions{Variant: variant, Size: kit.Small}).Style(s.When(isPhone, s.FontSize(12), s.Padding(0, 6))).Disabled(func() bool { return !m.Can(ev) }).OnClick(func() { _ = m.Send(ev) })
					}
				})
				statusBanner(36, func() kit.NoticeTone {
					switch {
					case wasCanceled():
						return kit.WarningTone
					case m.Is(deployFailed):
						return kit.ErrorTone
					case m.Is(deployComplete), m.Is(deployConfirm):
						return kit.SuccessTone
					default:
						return kit.InfoTone
					}
				}, func() string {
					if wasCanceled() {
						return fmt.Sprintf("ctx.Done() canceled Gen #%d", canceled.Get())
					}
					if m.Is(deployDraft) && !readyGuard.Get() {
						return "Preflight guard disabled · validation blocked"
					}
					return [...]string{"Ready for preflight", "Validating · Back / Cancel stops the 450 ms check", "Checks passed · ready to ship", "Deployment complete", "Preflight failed · retry or go back"}[m.Current()]
				}, nil)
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
