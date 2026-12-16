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
	Updated time.Time
}

func renderQueryPlayground(state *SiteState) {
	window := ui.Current()
	tokens := kit.CurrentTokens()
	const latency = 360 * time.Millisecond

	var closed atomic.Bool
	var networkHits atomic.Int64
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

	repoTag := query.NewTag[string]("repo")
	staleDurations := []time.Duration{0, 2 * time.Second, 15 * time.Second}
	flight := ui.NewSignal(query.FetchIdle)

	makeDef := func(stale time.Duration) *query.QueryDef[string, repoSnapshot] {
		return query.Define(query.Spec[string, repoSnapshot]{
			Name:      "repo-snapshot",
			StaleTime: stale,
			Retry:     query.NoRetry(),
			Tags:      func(id string) []query.Tag { return []query.Tag{repoTag.Of(id)} },
			Fetch: func(ctx context.Context, id string) (repoSnapshot, error) {
				timer := time.NewTimer(latency)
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
					Updated: time.Now(),
				}
				postUI(func() {
					hitsSig.Set(int(hit))
					logs.Add(fmt.Sprintf("network fetch #%d -> %d stars", hit, stars))
				})
				return snap, nil
			},
		}).WithPlaceholder(func() repoSnapshot {
			return repoSnapshot{Name: "mygostack", Stars: int(serverStars.Load())}
		})
	}

	defs := []*query.QueryDef[string, repoSnapshot]{
		makeDef(staleDurations[0]),
		makeDef(staleDurations[1]),
		makeDef(staleDurations[2]),
	}

	client := query.NewClient(query.ClientOptions{DefaultRetry: query.NoRetry()})
	seed := repoSnapshot{Name: "mygostack", Stars: 420, Updated: time.Now()}
	client.SeedIfAbsent(defs[1], seed.Name, seed, seed.Updated)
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

	request := func(n int) {
		def := defs[stalePreset.Peek()]
		callersSig.Set(callersSig.Peek() + n)
		if n == 3 {
			logs.Add("dispatched 3 concurrent Ensure callers -> singleflight dedupe")
		} else {
			logs.Add("caller #1 requested Ensure(mygostack)")
		}
		client.Invalidate(def, "mygostack")
		resolved := 0
		for i := range n {
			go func() {
				_, err := client.Ensure(context.Background(), def, "mygostack")
				postUI(func() {
					if err != nil {
						logs.Add(fmt.Sprintf("caller #%d: %v", i+1, err))
						return
					}
					resolved++
					if resolved > 1 {
						dedupedSig.Set(dedupedSig.Peek() + 1)
					}
					logs.Add(fmt.Sprintf("caller #%d resolved from shared flight", i+1))
				})
			}()
		}
	}

	playgroundSplit(
		func() {
			playgroundStage("Query Client Controls", "", func() {
				sectionLabel("StaleTime")
				kit.SegmentedControl(stalePreset, kit.Choices{Label: "StaleTime preset", Items: []kit.Choice{{Label: "0s"}, {Label: "2s"}, {Label: "15s"}}})
			}, func() {
				queryPipeline(flight, hitsSig, latency)
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					kit.Button("Fire 3× Simultaneous", kit.ButtonOptions{Variant: kit.Primary, Size: kit.Small}).Label("Fire 3x Simultaneous Requests").OnClick(func() { request(3) })
					kit.Button("Fetch", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).Label("Trigger Fetch").OnClick(func() { request(1) })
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
					}).Style(s.MinWidth(112)).OnClick(func() {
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

				kit.SurfaceMuted(func() {
					ui.DynamicOn(activeDef, func(def *query.QueryDef[string, repoSnapshot]) {
						res := query.UseKey(client, def, "mygostack", query.KeepPreviousData())
						ui.Watch(res.FetchStatus, func(next, _ query.FetchStatus) { flight.Set(next) })
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Width(s.Fill), s.Gap(6)).Children(func() {
							ui.Icon(lucide.Star()).BaseStyle(s.Size(22)).Style(s.TextColor(func() s.Color { return tokens().Warning })).AccessHidden(true)
							ui.Text(func() string {
								d := res.Data()
								return fmt.Sprintf("%s · %d stars", d.Name, d.Stars)
							}).BaseStyle(s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.FontSize(25), s.FontWeight(kit.TypeScale.HeadingWeight), s.FontFeatures("tnum")).Style(s.When(isPhone, s.FontSize(17)))
							fixedBadge(func() string { return fmt.Sprintf("rev #%d", res.Data().Version) }, 76, kit.BadgeOptions{Pill: true})
						})
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Gap(4)).Children(func() {
							fixedBadge(func() string { return res.Phase().String() }, 94, kit.BadgeOptions{Tone: kit.BadgeInfo, Pill: true, Size: kit.Small})
							fixedBadge(func() string { return res.FetchStatus().String() }, 76, kit.BadgeOptions{Pill: true, Size: kit.Small})
							cacheFreshness(res, staleDurations[stalePreset.Peek()])
						})
					})
				}, s.Width(s.Fill), s.Height(118), s.Padding(12), s.Gap(10), s.Justify(s.Center), s.Radius(12))

				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(12)).Children(func() {
					kit.Button("Star Repo (+1)", kit.ButtonOptions{Variant: kit.Primary, Size: kit.Small, Override: kit.Override{
						Leading: func() { ui.Icon(lucide.Star()).BaseStyle(s.Size(14)).AccessHidden(true) },
					}}).Label("Star Repo (Optimistic +1)").Disabled(starMut.IsPending).OnClick(func() {
						next, ok := client.GetData(defs[stalePreset.Peek()], "mygostack")
						if !ok {
							next = repoSnapshot{Name: "mygostack", Stars: int(serverStars.Load())}
						}
						next.Stars++
						next.Updated = time.Now()
						starMut.Mutate(next)
					})
					kit.Switch(simulateFail, "Simulate 503 rollback", kit.CheckOptions{}).Label("Simulate Failure -> Rollback")
				})
				statusBanner(28, func() kit.NoticeTone {
					switch starMut.Phase().Get() {
					case query.MutationError:
						return kit.ErrorTone
					case query.MutationSuccess:
						return kit.SuccessTone
					default:
						return kit.InfoTone
					}
				}, func() string {
					switch starMut.Phase().Get() {
					case query.MutationPending:
						return "Optimistic +1 applied → confirming…"
					case query.MutationError:
						return fmt.Sprintf("503 rejected → rolled back to %d stars", serverStarsSig.Get())
					case query.MutationSuccess:
						return fmt.Sprintf("Confirmed · %d stars", serverStarsSig.Get())
					default:
						return "Ready for an optimistic update"
					}
				}, nil)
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
					fixedBadge(func() string {
						return fmt.Sprintf("Server Stars: %d", serverStarsSig.Get())
					}, 130, kit.BadgeOptions{Tone: kit.BadgeSuccess, Pill: true, Size: kit.Small})
					fixedBadge(func() string {
						return "Mutation: " + mutationPhaseLabel(starMut.Phase().Get())
					}, 130, kit.BadgeOptions{Tone: kit.BadgeNeutral, Pill: true, Size: kit.Small})
				})
			}, logs)
		},
	)
	_ = state
}

func queryPipeline(flight *ui.Signal[query.FetchStatus], hits *ui.Signal[int], latency time.Duration) {
	tokens := kit.CurrentTokens()
	window := ui.Current()
	ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Height(112), s.Padding(0, 10), s.Align(s.Center), s.Radius(12)).
		Style(s.Background(func() s.Color { return tokens().SurfaceMuted })).Children(func() {
		ui.Column().BaseStyle(s.Gap(6)).Children(func() {
			for _, name := range []string{"Widget A", "Widget B", "Widget C"} {
				kit.BadgeWith(name, kit.BadgeOptions{Size: kit.Small, Pill: true}).Style(s.Height(24), s.Dynamic(func() s.Attr {
					if flight.Get() == query.FetchFetching {
						return s.Of(s.Background(tokens().Accent), s.TextColor(tokens().AccentForeground))
					}
					return s.Background(tokens().Surface)
				}))
			}
		})
		var started time.Time
		track := ui.Box().BaseStyle(s.Height(100), s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Justify(s.Center)).Draw(func(p *ui.Painter, r ui.Rect) {
			t := ui.Untrack(tokens)
			mid := r.Y + r.H/2
			progress := float32(1)
			if flight.Peek() == query.FetchFetching && !p.ReduceMotion() {
				progress = min(1, max(0, float32(p.Now().Sub(started))/float32(latency)))
				if progress < 1 {
					p.AnimationFrame()
				}
			}
			for i := range 3 {
				offset := float32(i-1) * 30
				var path ui.Path
				path.MoveTo(r.X, mid+offset).CubeTo(r.X+r.W/6, mid+offset, r.X+r.W/3, mid, r.X+r.W/2, mid)
				p.StrokePath(&path, 1.5, t.Accent.Alpha(.45))
				if progress < 1 {
					u := min(1, 2*progress)
					y := mid + offset*(1-u)*(1-u)*(1+2*u)
					p.Fill(ui.Rect{X: r.X + r.W*progress - 4, Y: y - 4, W: 8, H: 8}, t.Accent, 4)
				}
			}
			p.Line(r.X+r.W/2, mid, r.X+r.W, mid, 2, t.Accent.Alpha(.5))
		}).Children(func() {
			ui.Column().BaseStyle(s.Padding(6, 8), s.Gap(3), s.Radius(10), s.Align(s.Center)).Style(s.Background(func() s.Color { return tokens().Surface })).Children(func() {
				sectionLabel("3 → 1 Deduped")
				ui.Text(func() string { return [...]string{"Idle", "In-Flight", "Paused Offline"}[flight.Get()] }).BaseStyle(s.FontSize(12), s.SingleLine(true))
			})
		})
		ui.Watch(flight.Get, func(next, _ query.FetchStatus) {
			if next == query.FetchFetching {
				started = window.Now()
			}
			track.Repaint()
		})
		ui.Column().BaseStyle(s.Align(s.Center), s.Gap(4)).Children(func() {
			sectionLabel("Origin API")
			fixedBadge(func() string { return fmt.Sprintf("Hits %d", hits.Get()) }, 70, kit.BadgeOptions{Tone: kit.BadgeSuccess, Pill: true})
		})
	})
}

func cacheFreshness(res *query.Result[repoSnapshot], ttl time.Duration) {
	window := ui.Current()
	tokens := kit.CurrentTokens()
	fresh := ui.NewSignal(false)
	var deadline time.Time
	bar := ui.Box().BaseStyle(s.Height(7), s.Grow(1), s.Radius(4)).Draw(func(p *ui.Painter, r ui.Rect) {
		t := ui.Untrack(tokens)
		if !fresh.Peek() {
			p.Fill(r, t.Warning.Alpha(.55), 4)
			return
		}
		p.Fill(r, t.Border, 4)
		if !p.ReduceMotion() {
			r.W *= max(0, min(1, float32(deadline.Sub(p.Now()))/float32(ttl)))
			if r.W > 0 {
				p.AnimationFrame()
			}
		}
		p.Fill(r, t.Success, 4)
	})
	ui.Watch(func() time.Time {
		if res.FetchStatus() != query.FetchIdle {
			return time.Time{}
		}
		return res.Data().Updated
	}, func(updated, _ time.Time) {
		left := time.Until(updated.Add(ttl))
		fresh.Set(left > 0)
		if left > 0 {
			deadline = window.Now().Add(left)
			ui.OnCleanup(window.After(left, func() { fresh.Set(false); bar.Repaint() }))
		}
		bar.Repaint()
	})
	ui.Text(func() string {
		if fresh.Get() {
			return "Fresh"
		}
		return "Stale"
	}).BaseStyle(s.Width(40), s.SingleLine(true), s.FontSize(12)).Style(s.TextColor(func() s.Color {
		if fresh.Get() {
			return tokens().Success
		}
		return tokens().Warning
	}))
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
