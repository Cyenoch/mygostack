package app

import (
	"fmt"
	"time"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/pace"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type pacePair struct {
	deb *pace.Debouncer[string]
	thr *pace.Throttler[string]
}

func renderPacePlayground(_ *SiteState) {
	window := ui.Current()
	tokens := kit.CurrentTokens()
	clk := pace.ContextClock(window)
	logs := newLogBuffer("Initialized UseDebouncer + UseThrottler with ContextClock")
	delays := [...]time.Duration{150 * time.Millisecond, 300 * time.Millisecond, 600 * time.Millisecond}
	delayIdx := ui.NewSignal(1)
	textInput := ui.NewSignal("")
	counts := ui.NewSignal([3]int{})
	debouncedVal := ui.NewSignal("(idle)")
	throttledVal := ui.NewSignal("(idle)")
	var track ui.Element
	var lanes [3][]time.Time
	var waitStart time.Time
	mark := func(lane int) {
		ticks := append(lanes[lane], window.Now())
		lanes[lane] = ticks[max(0, len(ticks)-256):]
		n := counts.Peek()
		n[lane]++
		counts.Set(n)
		track.Repaint()
	}
	var pairs [len(delays)]pacePair
	var choices []kit.Choice
	for i, dur := range delays {
		choices = append(choices, kit.Choice{Label: dur.String()})
		pairs[i].deb = pace.UseDebouncer(func(val string) {
			mark(1)
			debouncedVal.Set(val)
			logs.Add(fmt.Sprintf("DEBOUNCED fired (%s): %q", dur, val))
		}, pace.DebounceOptions{Wait: dur, Clock: clk})
		pairs[i].thr = pace.UseThrottler(func(val string) {
			mark(2)
			throttledVal.Set(val)
			logs.Add(fmt.Sprintf("THROTTLED fired (%s): %q", dur, val))
		}, pace.ThrottleOptions{Interval: dur, Clock: clk})
	}
	active := func() pacePair { return pairs[delayIdx.Peek()] }
	var cancelBurst func()
	stopBurst := func() {
		if cancelBurst != nil {
			cancelBurst()
			cancelBurst = nil
		}
	}
	ui.OnCleanup(stopBurst)
	cancel := func(pair pacePair) (bool, bool) {
		stopBurst()
		track.Repaint()
		return pair.deb.Cancel(), pair.thr.Cancel()
	}
	ui.Watch(delayIdx.Get, func(idx, prev int) {
		if idx != prev {
			cancel(pairs[prev])
		}
	})
	emit := func(val string) {
		mark(0)
		logs.Add(fmt.Sprintf("RAW #%d: %q", counts.Peek()[0], val))
		waitStart = window.Now()
		active().deb.Trigger(val)
		active().thr.Trigger(val)
	}
	ui.Watch(textInput.Get, func(val, prev string) {
		if val != prev {
			emit(val)
		}
	})
	burst := func() { emit(fmt.Sprintf("burst-%d", counts.Peek()[0]+1)) }
	var repeat func(int)
	repeat = func(left int) {
		burst()
		if left > 1 {
			cancelBurst = window.After(65*time.Millisecond, func() { repeat(left - 1) })
		}
	}
	readout := func(title string, value *ui.Signal[string], pending func() bool, tone kit.BadgeTone) {
		kit.SurfaceMuted(func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(title).BaseStyle(s.FontSize(13), s.FontWeight(s.Semibold))
				ui.DynamicOn(pending, func(active bool) {
					label := "Idle"
					if active {
						label = "Pending"
					}
					fixedBadge(label, 72, kit.BadgeOptions{Tone: tone, Size: kit.Small, Pill: true})
				})
			})
			ui.Text(func() string { return "Last: " + value.Get() }).
				BaseStyle(s.Font("monospace"), s.FontSize(12), s.SingleLine(true), s.MinWidth(0), s.Width(s.Fill)).
				Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
		}, s.Grow(1), s.Basis(186), s.MinWidth(0), s.Height(68), s.Padding(10), s.Gap(5), s.Radius(10))
	}
	playgroundSplit(func() {
		playgroundStage("Burst Trigger, Debouncer & Throttler", "Type or fire a burst to compare leading and trailing edges.", nil, func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Wrap(true), s.Gap(8)).Children(func() {
				kit.TextInput(textInput, kit.InputOptions{Label: "Burst input", Placeholder: "Type rapidly…", Style: []s.Attr{s.Grow(1), s.Basis(180), s.MinWidth(0)}})
				kit.SegmentedControl(delayIdx, kit.Choices{Label: "Delay window", Items: choices}).KeepFocus()
			})
			ui.Row().
				BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(184), s.Align(s.Center), s.Padding(0, 14), s.Radius(12), s.BorderWidth(1)).
				Style(s.Dynamic(func() s.Attr { t := tokens(); return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle)) })).
				Children(func() {
					ui.Column().BaseStyle(s.Width(86)).Children(func() {
						for i, name := range []string{"RAW", "DEBOUNCED", "THROTTLED"} {
							ui.Text(name).
								BaseStyle(s.FixedLineHeight(54), s.FontSize(11), s.FontWeight(s.Semibold)).
								Style(s.TextColor(func() s.Color { t := tokens(); return [...]s.Color{t.TextSecondary, t.Tones.Violet, t.Success}[i] }))
						}
					})
					track = ui.Box().BaseStyle(s.Grow(1), s.MinWidth(0), s.Height(184)).Draw(func(p *ui.Painter, r ui.Rect) {
						t := ui.Untrack(tokens)
						pair := active()
						now := p.Now()
						// Reserve the next 600 ms to expose the full wait and cooldown, even on the first tick.
						scale := (r.W - 12) / 5.6
						cursor := r.X + 6 + 5*scale
						xAt := func(at time.Time) float32 { return cursor + float32(at.Sub(now).Seconds())*scale }
						for i := range 6 {
							x := cursor - float32(i)*scale
							p.Line(x, r.Y, x, r.Y+r.H, 1, t.BorderSubtle)
						}
						p.Line(cursor, r.Y, cursor, r.Y+r.H, 1, t.BorderStrong)
						waiting := pair.deb.PeekPending()
						moving := waiting || pair.thr.PeekPending()
						for i, ticks := range lanes {
							y := r.Y + r.H/2 + 54*float32(i-1)
							color := [...]s.Color{t.TextSecondary, t.Tones.Violet, t.Success}[i]
							p.Line(r.X, y, r.X+r.W, y, 1, t.BorderStrong)
							if i == 1 && waiting {
								p.Fill(ui.Rect{X: xAt(waitStart), Y: y - 5, W: scale * float32(delays[delayIdx.Peek()].Seconds()), H: 10}, color.Alpha(.3), 4)
							}
							if i == 2 && len(ticks) > 0 {
								if end := pair.thr.NextAllowedAt(); end.After(now) {
									x := xAt(ticks[len(ticks)-1])
									p.Fill(ui.Rect{X: x, Y: y - 5, W: xAt(end) - x, H: 10}, color.Alpha(.3), 4)
								}
							}
							for _, at := range ticks {
								if now.Sub(at) > 5500*time.Millisecond {
									continue
								}
								moving = true
								x := xAt(at)
								if x < r.X+4 {
									continue
								}
								if i == 0 {
									p.Fill(ui.Rect{X: x - 1, Y: y - 13, W: 2, H: 26}, color, 1)
									continue
								}
								p.Fill(ui.Rect{X: x - 8, Y: y - 8, W: 16, H: 16}, color.Alpha(.18), 8)
								p.Fill(ui.Rect{X: x - 4, Y: y - 4, W: 8, H: 8}, color, 4)
							}
						}
						if moving && !p.ReduceMotion() {
							p.AnimationFrame()
						}
					})
				})
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
				compact := s.Of(s.Padding(0, 8), s.FontSize(13))
				kit.Button("Burst +1", kit.ButtonOptions{Variant: kit.Primary, Size: kit.Small, Override: kit.Override{Leading: func() {
					ui.Icon(lucide.Zap()).
						BaseStyle(s.Size(13)).AccessHidden(true)
				}}}).Style(compact).OnClick(burst)
				kit.Button("Burst ×5", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).Style(compact).OnClick(func() { stopBurst(); repeat(5) })
				kit.Button("Trigger Now", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).Style(compact).OnClick(func() {
					mark(0)
					val := fmt.Sprintf("now-%d", counts.Peek()[0])
					logs.Add("Throttler.TriggerNow(" + val + ")")
					active().thr.TriggerNow(val)
				})
				kit.Button("Flush", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).Style(compact).OnClick(func() {
					logs.Add(fmt.Sprintf("Flush() -> debouncer=%v throttler=%v", active().deb.Flush(), active().thr.Flush()))
				})
				kit.Button("Cancel Pending", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).Style(compact).OnClick(func() {
					d, t := cancel(active())
					logs.Add(fmt.Sprintf("Cancel() -> debouncer=%v throttler=%v", d, t))
				})
				kit.Button("Reset", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).Style(compact).OnClick(func() {
					cancel(active())
					lanes = [3][]time.Time{}
					counts.Set([3]int{})
					debouncedVal.Set("(idle)")
					throttledVal.Set("(idle)")
					logs.Clear()
					logs.Add("Reset pace counters")
				})
			})
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Wrap(true), s.Gap(10)).Children(func() {
				readout("Debouncer", debouncedVal, func() bool { return pairs[delayIdx.Get()].deb.Pending() }, kit.BadgeViolet)
				readout("Throttler", throttledVal, func() bool { return pairs[delayIdx.Get()].thr.Pending() }, kit.BadgeSuccess)
			})
		})
	}, func() {
		inspectorPanel("Runtime Inspector", "Raw vs Debounced vs Throttled", func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
				for i, name := range []string{"Raw Events", "Debounced Fires", "Throttled Fires"} {
					metricTile(name, func() string { return fmt.Sprint(counts.Get()[i]) })
				}
				metricTile("Window", func() string { return delays[delayIdx.Get()].String() })
			})
		}, logs)
	})
}
