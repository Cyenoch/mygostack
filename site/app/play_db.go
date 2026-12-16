package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/db"
	"github.com/Cyenoch/mygostack/db/persist"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type taskRecord struct {
	ID     string
	Title  string
	Status string // "Todo", "In Progress", "Done"
}

func defaultTaskRecords() []taskRecord {
	return []taskRecord{
		{ID: "t-1", Title: "Wire persist.OpenApp store", Status: "Done"},
		{ID: "t-2", Title: "Migrate hub.UseLive queries", Status: "In Progress"},
		{ID: "t-3", Title: "Verify sqltx.Tx rollback", Status: "Todo"},
	}
}

func dbStateLabel(st db.State) string {
	switch st {
	case db.Loading:
		return "Loading"
	case db.Ready:
		return "Ready"
	case db.Dirty:
		return "Dirty"
	case db.Saving:
		return "Saving"
	case db.Failed:
		return "Failed"
	case db.Blocked:
		return "Blocked"
	default:
		return "Unknown"
	}
}

func dbLiveStateLabel(st db.LiveState) string {
	switch st {
	case db.Idle:
		return "Idle"
	case db.Running:
		return "Running"
	case db.RunningDirty:
		return "RunningDirty"
	case db.Paused:
		return "Paused"
	case db.Closed:
		return "Closed"
	default:
		return "Idle"
	}
}

func renderDBPlayground(_ *SiteState) {
	tokens := kit.CurrentTokens()
	logs := newLogBuffer("Initialized db.Collection + isolated persist.OpenMemory()")

	col := db.NewCollection(func(t taskRecord) string { return t.ID })
	col.Upsert(defaultTaskRecords()...)

	nextSeq := 3

	demoStore := persist.OpenMemory()
	ui.OnCleanup(func() { _ = demoStore.Close(context.Background()) })

	autoArchivePref := db.Persist(demoStore, "auto_archive", false, db.Debounce(40*time.Millisecond))
	prefStatus := db.UseStatus(demoStore, "auto_archive")

	filterChoices := []string{"All", "Todo", "In Progress", "Done"}
	filterIdx := ui.NewSignal(0)
	statusFilter := func() string { return filterChoices[filterIdx.Get()] }

	newTitle := ui.NewSignal("")
	pulse := ui.NewSignal(0)
	flashing := ui.NewSignal(false)
	window := ui.Current()
	var stopFlash func()
	ui.OnCleanup(func() {
		if stopFlash != nil {
			stopFlash()
		}
	})
	ui.OnCleanup(col.Hub().Subscribe(col.Table().All(), func() {
		pulse.Set(pulse.Peek() + 1)
		if stopFlash != nil {
			stopFlash()
		}
		flashing.Set(true)
		stopFlash = window.After(450*time.Millisecond, func() { flashing.Set(false) })
	}))
	source := ui.NewMemoFunc(func() []taskRecord {
		pulse.Get()
		return col.Rows()
	}, slices.Equal)

	live := db.UseLive(
		col.Hub(),
		statusFilter,
		func(_ string) db.Dependency { return col.Table().All() },
		func(_ context.Context, filter string) ([]taskRecord, error) {
			all := col.Rows()
			if filter == "All" {
				return all, nil
			}
			return slices.DeleteFunc(all, func(r taskRecord) bool { return r.Status != filter }), nil
		},
	)

	nextStatus := func(cur string) string {
		switch cur {
		case "Todo":
			return "In Progress"
		case "In Progress":
			return "Done"
		default:
			return "Todo"
		}
	}

	renderPane := func(title string, rows func() []taskRecord, editable bool) {
		ui.Column().BaseStyle(s.MinWidth(0), s.Gap(6), s.Padding(6), s.Radius(14), s.BorderWidth(1)).Style(s.Dynamic(func() s.Attr {
			if !flashing.Get() {
				return s.Of(s.BorderColor(s.Transparent), s.Background(s.Transparent))
			}
			color := tokens().Success
			return s.Of(s.BorderColor(color), s.Background(color.Alpha(.06)))
		}), s.When(func() bool { return ui.Current().Size().Get().Width >= 760 }, s.Grow(1), s.Basis(0))).Children(func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Height(24)).Children(func() {
				sectionLabel(title)
				if !editable {
					ui.DynamicOn(pulse.Get, func(n int) {
						fixedBadge(fmt.Sprintf("Hub Pulse #%d", n), 116, kit.BadgeOptions{Size: kit.Small, Dot: true, Tone: kit.BadgeSuccess, Pill: true})
					})
				}
			})
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Height(44), s.Width(s.Fill)).Children(func() {
				if editable {
					sectionLabel("Click a status to cycle it")
					return
				}
				var choices []kit.Choice
				for _, label := range filterChoices {
					choices = append(choices, kit.Choice{Label: label, Override: kit.Override{Style: []s.Attr{s.Padding(0, 8), s.FontSize(12)}}})
				}
				kit.SegmentedControl(filterIdx, kit.Choices{Label: "Status filter", Items: choices})
			})
			scrollWell(title, 220, func() {
				ui.Column().BaseStyle(s.Width(s.Fill), s.MinWidth(0), s.Padding(4)).Children(func() {
					ui.Show(func() bool { return len(rows()) == 0 }, func() {
						ui.Column().BaseStyle(s.Width(s.Fill), s.Height(210), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							if editable {
								sectionLabel("Add a task to get started")
							} else {
								sectionLabel("No tasks in this UseLive filter")
							}
						})
					})
					ui.For(rows, func(rec taskRecord) string { return rec.ID }, func(rec taskRecord) {
						ui.Row().
							BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Height(42), s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Padding(0, 5)).
							Children(func() {
								tone := kit.BadgeNeutral
								switch rec.Status {
								case "Done":
									tone = kit.BadgeSuccess
								case "In Progress":
									tone = kit.BadgeInfo
								}
								badge := func() {
									fixedBadge(rec.Status, 86, kit.BadgeOptions{Tone: tone, Size: kit.Small, Pill: true}).Style(s.Width(86))
								}
								if editable {
									ui.ButtonBase().Role(ui.RoleButton).Label("Cycle Status: "+rec.Title).Tooltip("Cycle Status").
										BaseStyle(s.Width(86), s.NoShrink(true), s.Height(32), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).
										OnClick(func() {
											updated := rec
											updated.Status = nextStatus(rec.Status)
											col.Upsert(updated)
											logs.Add(fmt.Sprintf("Upsert(%s) -> %s", rec.ID, updated.Status))
										}).Children(badge)
								} else {
									badge()
								}
								ui.Text(rec.Title).
									BaseStyle(s.FontSize(13), s.FontWeight(kit.TypeScale.LabelWeight), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.FontFeatures("tnum")).Tooltip(rec.Title)
								if editable {
									ui.ButtonBase().Role(ui.RoleButton).Label("Delete "+rec.Title).Tooltip("Delete").
										BaseStyle(s.Size(28), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).OnClick(func() {
										col.Delete(rec.ID)
										logs.Add(fmt.Sprintf("Delete(%s)", rec.ID))
									}).Children(func() {
										ui.Icon(lucide.Trash2()).BaseStyle(s.Size(14)).Style(s.TextColor(func() s.Color { return tokens().TextSecondary })).AccessHidden(true)
									})
								}
							})
					})
				})
			})
		})
	}
	playgroundStage("Reactive Collection, Batch Tx & Persist", "One Hub notification publishes both writes to the live query.", nil, func() {
		ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Wrap(true), s.Gap(8)).Children(func() {
			kit.TextInput(newTitle, kit.InputOptions{Label: "New task title", Placeholder: "Add a task…", Style: []s.Attr{s.Grow(1), s.Basis(180), s.MinWidth(0)}})
			kit.Button("Add Task", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small, Override: kit.Override{Leading: func() {
				ui.Icon(lucide.Plus()).
					BaseStyle(s.Size(13)).AccessHidden(true)
			}}}).OnClick(func() {
				nextSeq++
				title := strings.TrimSpace(newTitle.Peek())
				if title == "" {
					title = fmt.Sprintf("Task #%d", nextSeq)
				}
				id := fmt.Sprintf("t-%d", nextSeq)
				col.Upsert(taskRecord{ID: id, Title: title, Status: "Todo"})
				newTitle.Set("")
				logs.Add(fmt.Sprintf("Upsert(%s: %q) -> Hub notified", id, title))
			})
			kit.Button("Run Atomic Batch Tx (2 ops)", kit.ButtonOptions{Variant: kit.Primary, Size: kit.Small}).OnClick(func() {
				n1, n2 := nextSeq+1, nextSeq+2
				err := col.Tx(func(b *db.Batch[string, taskRecord]) error {
					b.Upsert(
						taskRecord{ID: fmt.Sprintf("t-%d", n1), Title: fmt.Sprintf("Batch Sync #%d", n1), Status: "In Progress"},
						taskRecord{ID: fmt.Sprintf("t-%d", n2), Title: fmt.Sprintf("Audit Log #%d", n2), Status: "Todo"},
					)
					return nil
				})
				if err != nil {
					logs.Add("Batch Tx failed: " + err.Error())
					return
				}
				nextSeq = n2
				logs.Add(fmt.Sprintf("Tx committed 2 upserts (t-%d, t-%d) in 1 Hub pulse", n1, n2))
			})
			kit.Button("Reset", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).Label("Reset Demo").OnClick(func() {
				err := col.Tx(func(b *db.Batch[string, taskRecord]) error {
					for _, existing := range b.Rows() {
						b.Delete(existing.ID)
					}
					b.Upsert(defaultTaskRecords()...)
					return nil
				})
				if err != nil {
					logs.Add("Reset Tx failed: " + err.Error())
					return
				}
				autoArchivePref.Set(false)
				filterIdx.Set(0)
				newTitle.Set("")
				logs.Add("Reset Demo collection & preference")
			})
		})
		ui.Row().
			BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.MinWidth(0), s.Align(s.Stretch), s.Gap(8)).
			Style(s.When(func() bool { return ui.Current().Size().Get().Width < 760 }, s.Direction(s.Vertical))).Children(func() {
			renderPane("Collection Source", source.Get, true)
			renderPane("db.UseLive", func() []taskRecord { return live.Get().Value }, false)
		})
		ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Width(s.Fill), s.Wrap(true), s.Gap(10)).Children(func() {
			kit.Switch(autoArchivePref, "Auto-Archive Done Tasks", kit.CheckOptions{})
			fixedBadge(func() string {
				st := prefStatus.Get()
				return fmt.Sprintf("Store: %s (rev %d)", dbStateLabel(st.State), st.Revision)
			}, 154, kit.BadgeOptions{Tone: kit.BadgeNeutral, Size: kit.Small, Pill: true}).Style(s.Width(154))
			sectionLabel("db.Persist · Isolated memory store")
		})
	})
	inspectorPanel("Runtime Inspector", "Live db.UseLive & db.Persist state", func() {
		ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
			metricTile("UseLive Count", func() string { return fmt.Sprint(len(live.Get().Value)) })
			metricTile("Live State", func() string { return dbLiveStateLabel(live.Get().State) })
			metricTile("Commits", func() string { return fmt.Sprint(pulse.Get()) })
			metricTile("Auto-Archive", func() string {
				if autoArchivePref.Get() {
					return "ON"
				}
				return "OFF"
			})
		})
	}, logs)
}
