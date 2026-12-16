package app

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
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

func renderDBPlayground(state *SiteState) {
	tokens := kit.CurrentTokens()
	logs := newLogBuffer("Initialized db.Collection + isolated persist.OpenMemory()")

	col := db.NewCollection(func(t taskRecord) string { return t.ID })
	col.Upsert(defaultTaskRecords()...)

	var nextSeq atomic.Int64
	nextSeq.Store(3)

	demoStore := persist.OpenMemory()
	ui.OnCleanup(func() { _ = demoStore.Close(context.Background()) })

	autoArchivePref := db.Persist(demoStore, "auto_archive", false, db.Debounce(40*time.Millisecond))
	prefStatus := db.UseStatus(demoStore, "auto_archive")

	filterChoices := []string{"All", "Todo", "In Progress", "Done"}
	filterIdx := ui.NewSignal(0)
	statusFilter := func() string { return filterChoices[filterIdx.Get()] }

	newTitle := ui.NewSignal("")
	txCount := ui.NewSignal(0)

	live := db.UseLive(
		col.Hub(),
		statusFilter,
		func(_ string) db.Dependency { return col.Table().All() },
		func(_ context.Context, filter string) ([]taskRecord, error) {
			all := col.Rows()
			if filter == "All" {
				return all, nil
			}
			var out []taskRecord
			for _, r := range all {
				if r.Status == filter {
					out = append(out, r)
				}
			}
			return out, nil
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

	playgroundSplit(
		func() {
			surfaceCard("Reactive Collection, Batch Tx & Persist", "Mutations on Collection or Batch Tx notify Hub subscribers atomically. Preference toggles persist to an isolated db.Store.", nil, func() {
				// Add Task row
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					kit.TextInput(newTitle, kit.InputOptions{
						Label:       "New task title",
						Placeholder: "Add reactive task...",
						Style:       []s.Attr{s.Grow(1), s.MinWidth(180)},
					})
					kit.Button("Add Task", kit.ButtonOptions{
						Variant: kit.Primary,
						Size:    kit.Small,
						Override: kit.Override{
							Leading: func() { ui.Icon(lucide.Plus()).BaseStyle(s.Size(13), s.NoShrink(true)).AccessHidden(true) },
						},
					}).OnClick(func() {
						seq := nextSeq.Add(1)
						title := strings.TrimSpace(newTitle.Peek())
						if title == "" {
							title = fmt.Sprintf("Task #%d", seq)
						}
						id := fmt.Sprintf("t-%d", seq)
						col.Upsert(taskRecord{ID: id, Title: title, Status: "Todo"})
						newTitle.Set("")
						txCount.Set(txCount.Peek() + 1)
						logs.Add(fmt.Sprintf("Upsert(%s: %q) -> Hub notified", id, title))
					})
				})

				// Atomic Batch Tx & Reset controls
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(8)).Children(func() {
					kit.Button("Run Atomic Batch Tx (2 ops)", kit.ButtonOptions{
						Variant: kit.Secondary,
						Size:    kit.Small,
					}).OnClick(func() {
						n1 := nextSeq.Add(1)
						n2 := nextSeq.Add(1)
						err := col.Tx(func(b *db.Batch[string, taskRecord]) error {
							b.Upsert(
								taskRecord{ID: fmt.Sprintf("t-%d", n1), Title: fmt.Sprintf("Batch Sync #%d", n1), Status: "In Progress"},
								taskRecord{ID: fmt.Sprintf("t-%d", n2), Title: fmt.Sprintf("Audit Log #%d", n2), Status: "Todo"},
							)
							return nil
						})
						if err == nil {
							txCount.Set(txCount.Peek() + 1)
							logs.Add(fmt.Sprintf("Tx committed 2 upserts (t-%d, t-%d) in 1 Hub pulse", n1, n2))
						}
					})

					kit.Button("Reset Demo", kit.ButtonOptions{
						Variant: kit.Ghost,
						Size:    kit.Small,
					}).OnClick(func() {
						_ = col.Tx(func(b *db.Batch[string, taskRecord]) error {
							for _, existing := range b.Rows() {
								b.Delete(existing.ID)
							}
							b.Upsert(defaultTaskRecords()...)
							return nil
						})
						autoArchivePref.Set(false)
						txCount.Set(txCount.Peek() + 1)
						logs.Add("Reset Demo collection & preference")
					})
				})

				// Isolated db.Persist preference toggle
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Wrap(true), s.Gap(10)).Children(func() {
					kit.Switch(autoArchivePref, "db.Persist Preference: Auto-Archive Done", kit.CheckOptions{})
					kit.BadgeWith(func() string {
						st := prefStatus.Get()
						return fmt.Sprintf("Store: %s (rev %d)", dbStateLabel(st.State), st.Revision)
					}, kit.BadgeOptions{Tone: kit.BadgeNeutral, Size: kit.Small, Pill: true})
				})

				// Filter bar for db.UseLive
				choices := make([]kit.Choice, len(filterChoices))
				for i, c := range filterChoices {
					choices[i] = kit.Choice{Label: c}
				}
				kit.SegmentedControl(filterIdx, kit.Choices{
					Label: "UseLive status filter",
					Items: choices,
				})

				// Live rows from db.UseLive
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(6), s.MinWidth(0)).Children(func() {
					ui.Show(func() bool { return len(live.Get().Value) == 0 }, func() {
						kit.Alert("No tasks in this UseLive filter", kit.NoticeOptions{Tone: kit.InfoTone})
					})

					ui.For(func() []taskRecord { return live.Get().Value }, func(r taskRecord) string { return r.ID }, func(r taskRecord) {
						rec := r
						ui.Row().
							BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Width(s.Fill), s.Padding(8, 12), s.Radius(10), s.BorderWidth(1), s.Wrap(true), s.Gap(8)).
							Style(s.Dynamic(func() s.Attr {
								t := tokens()
								return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle))
							})).
							Children(func() {
								ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
									tone := kit.BadgeNeutral
									switch rec.Status {
									case "Done":
										tone = kit.BadgeSuccess
									case "In Progress":
										tone = kit.BadgeInfo
									}
									kit.BadgeWith(rec.Status, kit.BadgeOptions{Tone: tone, Size: kit.Small, Pill: true})
									ui.Text(rec.Title).BaseStyle(s.FontSize(13), s.FontWeight(kit.TypeScale.LabelWeight)).
										Style(s.TextColor(func() s.Color { return tokens().Foreground }))
								})

								ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
									kit.Button("Cycle Status", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
										OnClick(func() {
											updated := rec
											updated.Status = nextStatus(rec.Status)
											col.Upsert(updated)
											txCount.Set(txCount.Peek() + 1)
											logs.Add(fmt.Sprintf("Upsert(%s) -> %s", rec.ID, updated.Status))
										})
									kit.Button("Delete", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
										OnClick(func() {
											col.Delete(rec.ID)
											txCount.Set(txCount.Peek() + 1)
											logs.Add(fmt.Sprintf("Delete(%s)", rec.ID))
										})
								})
							})
					})
				})

				kit.Separator()

				// Cross-platform OpenApp + sqltx architecture note
				kit.Alert(
					"Cross-Platform Persist & SQLite Isolation",
					kit.NoticeOptions{
						Tone:        kit.InfoTone,
						Description: `persist.OpenApp("my-app") uses UserConfigDir on desktop/mobile and localStorage in WASM. Desktop SQL bridges live in db/sqltx (sqltx.Tx) so db & db/persist keep zero database/sql imports.`,
					},
				)
			})
		},
		func() {
			inspectorPanel("Runtime Inspector", "Live db.UseLive & db.Persist state", func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					metricTile("UseLive Count", func() string {
						return fmt.Sprintf("%d", len(live.Get().Value))
					})
					metricTile("Live State", func() string {
						return dbLiveStateLabel(live.Get().State)
					})
					metricTile("Commits", func() string {
						return fmt.Sprintf("%d", txCount.Get())
					})
					metricTile("Auto-Archive", func() string {
						if autoArchivePref.Get() {
							return "ON"
						}
						return "OFF"
					})
				})
			}, logs)
		},
	)
	_ = state
}
