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

func renderPacePlayground(state *SiteState) {
	window := ui.Current()
	tokens := kit.CurrentTokens()

	delayPresets := []time.Duration{150 * time.Millisecond, 300 * time.Millisecond, 600 * time.Millisecond}
	delayLabels := []string{"150ms", "300ms", "600ms"}
	delayIdx := ui.NewSignal(1) // default 300ms

	rawCount := ui.NewSignal(0)
	debouncedCount := ui.NewSignal(0)
	throttledCount := ui.NewSignal(0)
	debouncedVal := ui.NewSignal("(idle)")
	throttledVal := ui.NewSignal("(idle)")
	textInput := ui.NewSignal("")

	logs := newLogBuffer("Initialized UseDebouncer + UseThrottler with ContextClock")

	ui.DynamicOn(delayIdx.Get, func(idx int) {
		dur := delayPresets[idx]
		clk := pace.ContextClock(window)

		deb := pace.UseDebouncer(func(val string) {
			debouncedCount.Set(debouncedCount.Peek() + 1)
			debouncedVal.Set(val)
			logs.Add(fmt.Sprintf("DEBOUNCED fired (%s): %q", dur, val))
		}, pace.DebounceOptions{
			Wait:  dur,
			Clock: clk,
		})

		thr := pace.UseThrottler(func(val string) {
			throttledCount.Set(throttledCount.Peek() + 1)
			throttledVal.Set(val)
			logs.Add(fmt.Sprintf("THROTTLED fired (%s): %q", dur, val))
		}, pace.ThrottleOptions{
			Interval: dur,
			Clock:    clk,
		})

		emitEvent := func(val string) {
			n := rawCount.Peek() + 1
			rawCount.Set(n)
			logs.Add(fmt.Sprintf("RAW #%d: %q", n, val))
			deb.Trigger(val)
			thr.Trigger(val)
		}

		firstText := true
		ui.Watch(textInput.Get, func(val, _ string) {
			if firstText {
				firstText = false
				return
			}
			emitEvent(val)
		})

		playgroundSplit(
			func() {
				surfaceCard("Burst Trigger, Debouncer & Throttler", "Click 'Burst +1' rapidly or type below to compare Raw, Debounced (trailing), and Throttled (leading+trailing) execution.", nil, func() {
					// Delay/Interval selector
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(8)).Children(func() {
						ui.Text("Window:").BaseStyle(s.FontSize(kit.TypeScale.XS), s.FontWeight(kit.TypeScale.LabelWeight)).
							Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
						choices := make([]kit.Choice, len(delayLabels))
						for i, lbl := range delayLabels {
							choices[i] = kit.Choice{Label: lbl}
						}
						kit.SegmentedControl(delayIdx, kit.Choices{
							Label: "Delay window",
							Items: choices,
						})
					})

					// Live input wired to Raw + Debouncer + Throttler
					kit.TextInput(textInput, kit.InputOptions{
						Label:       "Burst input",
						Placeholder: "Type rapidly to watch Debounced vs Throttled...",
					})

					// Burst & Control buttons
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(6)).Children(func() {
						kit.Button("Burst +1", kit.ButtonOptions{
							Variant: kit.Primary,
							Size:    kit.Small,
							Override: kit.Override{
								Leading: func() { ui.Icon(lucide.Zap()).BaseStyle(s.Size(13), s.NoShrink(true)).AccessHidden(true) },
							},
						}).OnClick(func() {
							emitEvent(fmt.Sprintf("burst-%d", rawCount.Peek()+1))
						})

						kit.Button("TriggerNow (Throttler)", kit.ButtonOptions{
							Variant: kit.Secondary,
							Size:    kit.Small,
						}).OnClick(func() {
							val := fmt.Sprintf("now-%d", rawCount.Peek()+1)
							rawCount.Set(rawCount.Peek() + 1)
							logs.Add("Throttler.TriggerNow(" + val + ")")
							thr.TriggerNow(val)
						})

						kit.Button("Flush Both", kit.ButtonOptions{
							Variant: kit.Secondary,
							Size:    kit.Small,
						}).OnClick(func() {
							dFlushed := deb.Flush()
							tFlushed := thr.Flush()
							logs.Add(fmt.Sprintf("Flush() -> debouncer=%v throttler=%v", dFlushed, tFlushed))
						})

						kit.Button("Cancel Pending", kit.ButtonOptions{
							Variant: kit.Ghost,
							Size:    kit.Small,
						}).OnClick(func() {
							dCanceled := deb.Cancel()
							tCanceled := thr.Cancel()
							logs.Add(fmt.Sprintf("Cancel() -> debouncer=%v throttler=%v", dCanceled, tCanceled))
						})

						kit.Button("Reset Counters", kit.ButtonOptions{
							Variant: kit.Ghost,
							Size:    kit.Small,
						}).OnClick(func() {
							_ = deb.Cancel()
							_ = thr.Cancel()
							rawCount.Set(0)
							debouncedCount.Set(0)
							throttledCount.Set(0)
							debouncedVal.Set("(idle)")
							throttledVal.Set("(idle)")
							logs.Clear()
							logs.Add("Reset pace counters")
						})
					})

					// Side-by-side live values & pending badges
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(10), s.Width(s.Fill)).Children(func() {
						ui.Column().
							BaseStyle(s.Grow(1), s.Basis(180), s.Padding(12), s.Gap(6), s.Radius(12), s.BorderWidth(1)).
							Style(s.Dynamic(func() s.Attr {
								t := tokens()
								return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle))
							})).
							Children(func() {
								ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill)).Children(func() {
									ui.Text("Debouncer").BaseStyle(s.FontSize(13), s.FontWeight(kit.TypeScale.HeadingWeight))
									kit.BadgeWith(func() string {
										if deb.PendingSignal().Get() {
											return "Pending"
										}
										return "Idle"
									}, kit.BadgeOptions{Tone: kit.BadgeInfo, Size: kit.Small, Pill: true})
								})
								ui.Text(func() string { return "Last: " + debouncedVal.Get() }).
									BaseStyle(s.FontSize(12), s.Font("monospace")).
									Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
							})

						ui.Column().
							BaseStyle(s.Grow(1), s.Basis(180), s.Padding(12), s.Gap(6), s.Radius(12), s.BorderWidth(1)).
							Style(s.Dynamic(func() s.Attr {
								t := tokens()
								return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle))
							})).
							Children(func() {
								ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill)).Children(func() {
									ui.Text("Throttler").BaseStyle(s.FontSize(13), s.FontWeight(kit.TypeScale.HeadingWeight))
									kit.BadgeWith(func() string {
										if thr.PendingSignal().Get() {
											return "Pending"
										}
										return "Idle"
									}, kit.BadgeOptions{Tone: kit.BadgeInfo, Size: kit.Small, Pill: true})
								})
								ui.Text(func() string { return "Last: " + throttledVal.Get() }).
									BaseStyle(s.FontSize(12), s.Font("monospace")).
									Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
							})
					})
				})
			},
			func() {
				inspectorPanel("Runtime Inspector", "Raw vs Debounced vs Throttled", func() {
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
						metricTile("Raw Events", func() string { return fmt.Sprintf("%d", rawCount.Get()) })
						metricTile("Debounced Fires", func() string { return fmt.Sprintf("%d", debouncedCount.Get()) })
						metricTile("Throttled Fires", func() string { return fmt.Sprintf("%d", throttledCount.Get()) })
						metricTile("Window", func() string { return dur.String() })
					})
				}, logs)
			},
		)
	})
	_ = state
}
