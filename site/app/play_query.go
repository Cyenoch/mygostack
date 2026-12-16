package app

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/query"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type repoSnapshot struct {
	Name    string
	Stars   int
	Version int
	Updated string
}

func renderQueryPlayground(state *SiteState) {
	window := ui.Current()
	tokens := kit.CurrentTokens()

	var closed atomic.Bool
	var networkHits atomic.Int64
	var callerHits atomic.Int64
	var serverStars atomic.Int64
	var failFlag atomic.Bool
	serverStars.Store(420)

	hitsSig := ui.NewSignal(0)
	callersSig := ui.NewSignal(0)
	dedupedSig := ui.NewSignal(0)
	serverStarsSig := ui.NewSignal(420)
	onlineSig := ui.NewSignal(true)
	simulateFail := ui.NewSignal(false)
	ui.Watch(simulateFail.Get, func(on, _ bool) { failFlag.Store(on) })
	stalePreset := ui.NewSignal(1) // 0=0s, 1=2s, 2=15s
	logs := newLogBuffer("Initialized query.Client (StaleTime: 2s)")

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

	syncCounters := func() {
		h := int(networkHits.Load())
		c := int(callerHits.Load())
		hitsSig.Set(h)
		callersSig.Set(c)
		if c > h {
			dedupedSig.Set(c - h)
		} else {
			dedupedSig.Set(0)
		}
	}

	repoTag := query.NewTag[string]("repo")
	staleDurations := []time.Duration{1 * time.Millisecond, 2 * time.Second, 15 * time.Second}
	staleLabels := []string{"0s (Always Stale)", "2s", "15s"}

	makeDef := func(stale time.Duration) *query.QueryDef[string, repoSnapshot] {
		return query.Define(query.Spec[string, repoSnapshot]{
			Name:      "repo-snapshot",
			StaleTime: stale,
			Retry:     query.NoRetry(),
			Tags:      func(id string) []query.Tag { return []query.Tag{repoTag.Of(id)} },
			Fetch: func(ctx context.Context, id string) (repoSnapshot, error) {
				timer := time.NewTimer(60 * time.Millisecond)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-ctx.Done():
					return repoSnapshot{}, ctx.Err()
				}
				hit := networkHits.Add(1)
				stars := int(serverStars.Load())
				snap := repoSnapshot{
					Name:    id,
					Stars:   stars,
					Version: int(hit),
					Updated: fmt.Sprintf("rev #%d", hit),
				}
				postUI(func() {
					syncCounters()
					logs.Add(fmt.Sprintf("network fetch #%d -> %d stars", hit, stars))
				})
				return snap, nil
			},
		}).WithPlaceholder(func() repoSnapshot {
			return repoSnapshot{Name: "mygostack", Stars: int(serverStars.Load()), Updated: "placeholder"}
		})
	}

	defs := []*query.QueryDef[string, repoSnapshot]{
		makeDef(staleDurations[0]),
		makeDef(staleDurations[1]),
		makeDef(staleDurations[2]),
	}

	client := query.NewClient(query.ClientOptions{
		DefaultStaleTime: 2 * time.Second,
		DefaultRetry:     query.NoRetry(),
	})
	// Seed initial cached snapshot cleanly so users can explore fresh -> stale -> refetch,
	// or click Invalidate / 3x Simultaneous right away.
	activeDef := func() *query.QueryDef[string, repoSnapshot] {
		return defs[stalePreset.Get()]
	}

	ui.OnCleanup(func() {
		closed.Store(true)
		client.Close()
	})

	starMut := query.UseMutation(client, func(ctx context.Context, next repoSnapshot) (repoSnapshot, error) {
		timer := time.NewTimer(80 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return repoSnapshot{}, ctx.Err()
		}
		if failFlag.Load() {
			return repoSnapshot{}, errors.New("503 upstream write rejected")
		}
		serverStars.Store(int64(next.Stars))
		return next, nil
	}).
		OnMutate(func(next repoSnapshot) (func(), error) {
			def := defs[stalePreset.Peek()]
			logs.Add(fmt.Sprintf("optimistic OnMutate: stars -> %d", next.Stars))
			return client.SetDataRollback(def, "mygostack", next), nil
		}).
		OnSuccess(func(out repoSnapshot, _ repoSnapshot) {
			serverStarsSig.Set(out.Stars)
			logs.Add(fmt.Sprintf("mutation committed: %d stars", out.Stars))
			client.InvalidateTag(repoTag.Of("mygostack"))
		}).
		OnError(func(err error, _ repoSnapshot) {
			logs.Add("mutation failed (" + err.Error() + ") -> rolled back!")
		})

	playgroundSplit(
		func() {
			surfaceCard("Query Client Controls", "Exercise singleflight deduplication, offline pause, StaleTime presets, and optimistic rollbacks.", nil, func() {
				// StaleTime preset selector
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Text("StaleTime Preset").BaseStyle(s.FontSize(kit.TypeScale.XS), s.FontWeight(kit.TypeScale.LabelWeight)).
						Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
					choices := make([]kit.Choice, len(staleLabels))
					for i, lbl := range staleLabels {
						choices[i] = kit.Choice{Label: lbl}
					}
					kit.SegmentedControl(stalePreset, kit.Choices{
						Label: "StaleTime preset",
						Items: choices,
					})
				})

				// Primary query actions
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8)).Children(func() {
					kit.Button("Trigger Fetch", kit.ButtonOptions{
						Variant: kit.Primary,
						Size:    kit.Small,
						Override: kit.Override{
							Leading: func() { ui.Icon(lucide.RefreshCw()).BaseStyle(s.Size(13), s.NoShrink(true)).AccessHidden(true) },
						},
					}).OnClick(func() {
						def := defs[stalePreset.Peek()]
						callerHits.Add(1)
						syncCounters()
						logs.Add("caller #1 requested Ensure(mygostack)")
						client.Invalidate(def, "mygostack")
						go func() {
							_, _ = client.Ensure(context.Background(), def, "mygostack")
						}()
					})

					kit.Button("Fire 3x Simultaneous Requests", kit.ButtonOptions{
						Variant: kit.Secondary,
						Size:    kit.Small,
						Override: kit.Override{
							Leading: func() { ui.Icon(lucide.Layers()).BaseStyle(s.Size(13), s.NoShrink(true)).AccessHidden(true) },
						},
					}).OnClick(func() {
						def := defs[stalePreset.Peek()]
						client.InvalidateTag(repoTag.Of("mygostack"))
						callerHits.Add(3)
						syncCounters()
						logs.Add("dispatched 3 concurrent Ensure callers -> singleflight dedupe")
						for i := range 3 {
							idx := i + 1
							go func() {
								_, err := client.Ensure(context.Background(), def, "mygostack")
								if err == nil {
									postUI(func() {
										logs.Add(fmt.Sprintf("caller #%d resolved from shared flight", idx))
									})
								}
							}()
						}
					})

					kit.Button("Invalidate Tag", kit.ButtonOptions{
						Variant: kit.Secondary,
						Size:    kit.Small,
					}).OnClick(func() {
						logs.Add("InvalidateTag(repo:mygostack)")
						client.InvalidateTag(repoTag.Of("mygostack"))
					})

					kit.Button(func() string {
						if onlineSig.Get() {
							return "Go Offline"
						}
						return "Go Online"
					}, kit.ButtonOptions{
						Variant: kit.Ghost,
						Size:    kit.Small,
						Override: kit.Override{
							Leading: func() {
								ui.Icon(func() *ui.SVG {
									if onlineSig.Get() {
										return lucide.Wifi()
									}
									return lucide.WifiOff()
								}).BaseStyle(s.Size(13), s.NoShrink(true)).AccessHidden(true)
							},
						},
					}).OnClick(func() {
						next := !onlineSig.Peek()
						onlineSig.Set(next)
						client.SetOnline(next)
						if next {
							logs.Add("SetOnline(true) -> resuming paused queries")
						} else {
							logs.Add("SetOnline(false) -> queries pause on fetch")
						}
					})
				})

				kit.Separator()

				// Optimistic Mutation section
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(10)).Children(func() {
					ui.Text("Optimistic Mutation (UseMutation + SetDataRollback)").
						BaseStyle(s.FontSize(kit.TypeScale.SM), s.FontWeight(kit.TypeScale.LabelWeight)).
						Style(s.TextColor(func() s.Color { return tokens().Foreground }))

					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(12)).Children(func() {
						kit.Button("Star Repo (Optimistic +1)", kit.ButtonOptions{
							Variant: kit.Primary,
							Size:    kit.Small,
							Override: kit.Override{
								Leading: func() { ui.Icon(lucide.Star()).BaseStyle(s.Size(13), s.NoShrink(true)).AccessHidden(true) },
							},
						}).Disabled(starMut.IsPending).OnClick(func() {
							def := defs[stalePreset.Peek()]
							cur, ok := client.GetData(def, "mygostack")
							if !ok {
								cur = repoSnapshot{Name: "mygostack", Stars: int(serverStars.Load()), Updated: "optimistic"}
							}
							next := cur
							next.Stars++
							next.Updated = "optimistic"
							starMut.Mutate(next)
						})

						kit.Switch(simulateFail, "Simulate Failure -> Rollback", kit.CheckOptions{})
					})
				})

				kit.Separator()

				// Live query.Result.View bound to activeDef
				ui.DynamicOn(activeDef, func(def *query.QueryDef[string, repoSnapshot]) {
					res := query.UseKey(client, def, "mygostack", query.KeepPreviousData())
					res.View(query.Render[repoSnapshot]{
						Loading: func() {
							kit.Alert("Loading initial snapshot...", kit.NoticeOptions{Tone: kit.InfoTone})
						},
						Error: func(err error, retry func()) {
							kit.Alert("Query error: "+err.Error(), kit.NoticeOptions{Tone: kit.ErrorTone})
							kit.Button("Retry", kit.ButtonOptions{Size: kit.Small}).OnClick(retry)
						},
						Content: func(data ui.Reader[repoSnapshot]) ui.Element {
							return ui.Row().
								BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Padding(12, 14), s.Radius(12), s.BorderWidth(1), s.Wrap(true), s.Gap(8)).
								Style(s.Dynamic(func() s.Attr {
									t := tokens()
									return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle))
								})).
								Children(func() {
									ui.Column().BaseStyle(s.Gap(2)).Children(func() {
										ui.Text(func() string {
											d := data.Get()
											return fmt.Sprintf("%s · %d stars", d.Name, d.Stars)
										}).BaseStyle(s.FontSize(15), s.FontWeight(kit.TypeScale.HeadingWeight), s.FontFeatures("tnum")).
											Style(s.TextColor(func() s.Color { return tokens().Foreground }))
										ui.Text(func() string {
											return "Revision: " + data.Get().Updated
										}).BaseStyle(s.FontSize(kit.TypeScale.XS)).
											Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
									})
									ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Gap(6), s.Wrap(true)).Children(func() {
										kit.BadgeWith(func() string { return res.Phase().String() }, kit.BadgeOptions{Tone: kit.BadgeInfo, Pill: true})
										kit.BadgeWith(func() string { return res.FetchStatus().String() }, kit.BadgeOptions{Tone: kit.BadgeNeutral, Pill: true})
									})
								})
						},
					})
				})
			})
		},
		func() {
			inspectorPanel("Runtime Inspector", "Live query.Client state", func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					metricTile("Network Hits", func() string { return fmt.Sprintf("%d", hitsSig.Get()) })
					metricTile("Total Callers", func() string { return fmt.Sprintf("%d", callersSig.Get()) })
					metricTile("Deduped Calls", func() string { return fmt.Sprintf("%d", dedupedSig.Get()) })
					metricTile("Online", func() string {
						if onlineSig.Get() {
							return "Online"
						}
						return "Offline (Paused)"
					})
				})
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(6)).Children(func() {
					kit.BadgeWith(func() string {
						return fmt.Sprintf("Server Stars: %d", serverStarsSig.Get())
					}, kit.BadgeOptions{Tone: kit.BadgeSuccess, Pill: true})
					kit.BadgeWith(func() string {
						return "Mutation: " + mutationPhaseLabel(starMut.Phase().Get())
					}, kit.BadgeOptions{Tone: kit.BadgeNeutral, Pill: true})
				})
			}, logs)
		},
	)
	_ = state
}

func mutationPhaseLabel(p query.MutationPhase) string {
	switch p {
	case query.MutationIdle:
		return "Idle"
	case query.MutationPending:
		return "Pending"
	case query.MutationSuccess:
		return "Success"
	case query.MutationError:
		return "Error"
	default:
		return "Idle"
	}
}
