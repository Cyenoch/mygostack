package app

import (
	"fmt"
	"sync/atomic"

	"github.com/Cyenoch/mygostack/table"
	kit "github.com/Cyenoch/mygoui"
	"github.com/Cyenoch/mygoui/stacktable"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type tenantRecord struct {
	ID      string
	Account string
	Region  string
	Plan    string
	Status  string
	MRR     int64
}

func generateTenantRows(n int) []tenantRecord {
	accounts := []string{"Acme Corp", "Northwind", "Globex", "Initech", "Vandelay", "Soylent", "Umbrella", "Stark Ops"}
	regions := []string{"East", "West", "EU-Central", "AP-South"}
	plans := []string{"Enterprise", "Growth", "Starter", "Scale"}
	statuses := []string{"Healthy", "Critical", "Degraded", "Trial"}

	rows := make([]tenantRecord, n)
	for i := range n {
		rows[i] = tenantRecord{
			ID:      fmt.Sprintf("row-%05d", i+1),
			Account: fmt.Sprintf("%s #%d", accounts[i%len(accounts)], i+1),
			Region:  regions[(i*3+1)%len(regions)],
			Plan:    plans[(i*5+2)%len(plans)],
			Status:  statuses[(i*7+3)%len(statuses)],
			MRR:     int64(250 + ((i*137)%45)*100),
		}
	}
	return rows
}

func renderTablePlayground(state *SiteState) {
	window := ui.Current()
	tokens := kit.CurrentTokens()

	var closed atomic.Bool
	ui.OnCleanup(func() { closed.Store(true) })

	rows100 := generateTenantRows(100)
	rows10k := generateTenantRows(10000)

	datasetIdx := ui.NewSignal(0) // 0=100 rows, 1=10,000 rows
	datasetRows := ui.NewMemoFunc(func() []tenantRecord {
		if datasetIdx.Get() == 1 {
			return rows10k
		}
		return rows100
	}, nil)

	globalQuery := ui.NewSignal("")
	statusFilter := ui.NewSignal("")
	regionVisible := ui.NewSignal(true)
	accountPinned := ui.NewSignal(false)
	reordered := ui.NewSignal(false)
	wideMRR := ui.NewSignal(false)

	var savedLayout *ui.TableLayout
	savedReordered := false
	savedWideMRR := false
	savedAvailable := ui.NewSignal(false)
	var mountCount atomic.Int64
	mountCountSig := ui.NewSignal(0)
	logs := newLogBuffer("Mounted 100 rows with ColumnLayout + GlobalFilter + Faceting")

	accountField := table.Ordered("account", func(r tenantRecord) string { return r.Account })
	regionField := table.Ordered("region", func(r tenantRecord) string { return r.Region })
	planField := table.Ordered("plan", func(r tenantRecord) string { return r.Plan })
	statusField := table.Ordered("status", func(r tenantRecord) string { return r.Status })
	mrrField := table.Ordered("mrr", func(r tenantRecord) int64 { return r.MRR })

	cols := []table.Column[tenantRecord]{
		accountField.Column(table.Searchable(accountField)).Header(ui.TableColumn{Title: "Account", Width: 128, MinWidth: 105}),
		regionField.Column(table.Searchable(regionField)).Header(ui.TableColumn{Title: "Region", Width: 110}),
		planField.Column(table.Searchable(planField)).Header(ui.TableColumn{Title: "Plan", Width: 88}),
		statusField.Column(table.Searchable(statusField)).Header(ui.TableColumn{Title: "Status", Width: 102}),
		mrrField.Column(table.SearchText(mrrField, func(v int64) string { return fmt.Sprintf("$%d", v) })).
			Header(ui.TableColumn{Title: "MRR", Width: 80, Align: s.End}),
	}

	m := table.New(
		datasetRows.Get,
		func(r tenantRecord) string { return r.ID },
		cols,
		table.Filtering(),
		table.GlobalFilter(),
		table.Sorting(),
		table.Faceting(),
		table.Pagination(25),
		table.ColumnLayout(),
		table.RowSelection(),
	)

	statusFacets := table.Facet(m, statusField)
	ui.Watch(m.ColumnsVersion().Get, func(v, prev uint64) {
		if v > prev {
			logs.Add(fmt.Sprintf("ColumnsVersion bumped v%d -> v%d (remount)", prev, v))
		}
	})

	ui.Watch(globalQuery.Get, func(q, _ string) {
		m.SetGlobalFilter(q)
	})
	ui.Watch(statusFilter.Get, func(st, _ string) {
		if st == "" {
			m.SetFilters()
			return
		}
		m.SetFilters(statusField.Equals(st))
	})

	cell := func(row table.Row[tenantRecord], colID string) {
		r, ok := row.Original()
		if !ok {
			return
		}
		switch colID {
		case accountField.ID():
			ui.Text(r.Account).BaseStyle(s.FontSize(12), s.FontWeight(kit.TypeScale.LabelWeight), s.SingleLine(true))
		case regionField.ID():
			ui.Text(r.Region).BaseStyle(s.FontSize(12), s.SingleLine(true))
		case planField.ID():
			ui.Text(r.Plan).BaseStyle(s.FontSize(12), s.SingleLine(true))
		case statusField.ID():
			tone := kit.BadgeNeutral
			switch r.Status {
			case "Healthy":
				tone = kit.BadgeSuccess
			case "Critical":
				tone = kit.BadgeDanger
			case "Degraded":
				tone = kit.BadgeWarning
			case "Trial":
				tone = kit.BadgeInfo
			}
			kit.BadgeWith(r.Status, kit.BadgeOptions{Tone: tone, Size: kit.Small, Pill: true})
		case mrrField.ID():
			ui.Text(fmt.Sprintf("$%d", r.MRR)).BaseStyle(s.FontSize(12), s.FontFeatures("tnum"), s.SingleLine(true))
		}
	}

	playgroundSplit(
		func() {
			surfaceCard("Virtualized Table Pipeline & ColumnLayout", "Toggle 100 vs 10,000 rows, test multi-term search, facet chips, and compare structural ColumnsVersion bumps vs zero-remount width changes.", nil, func() {
				// Dataset & Search row
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					kit.SegmentedControl(datasetIdx, kit.Choices{
						Label: "Dataset size",
						Items: []kit.Choice{
							{Label: "100 rows"},
							{Label: "10,000 rows"},
						},
					})

					kit.SearchInput(globalQuery, kit.InputOptions{
						Label:       "Global filter",
						Placeholder: `Filter (e.g. acme west)`,
						Style:       []s.Attr{s.Grow(1), s.MinWidth(180)},
					})
				})

				// Preset search chips + multi-sort
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(6)).Children(func() {
					for _, preset := range []struct {
						label string
						query string
					}{
						{`Preset: "acme west"`, "acme west"},
						{`Preset: "enterprise critical"`, "enterprise critical"},
						{"Clear Search", ""},
					} {
						p := preset
						kit.Button(p.label, kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
							OnClick(func() {
								globalQuery.Set(p.query)
								if p.query == "" {
									logs.Add("cleared GlobalFilter")
								} else {
									logs.Add(fmt.Sprintf("GlobalFilter = %q", p.query))
								}
							})
					}

					kit.Button("Multi-Sort: Plan + MRR", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
						OnClick(func() {
							m.SortBy().Set([]ui.SortOrder{
								{Column: "plan", Descending: false},
								{Column: "mrr", Descending: true},
							})
							logs.Add("SortBy = [plan ASC, mrr DESC]")
						})
				})

				// Facet status chips
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(6)).Children(func() {
					ui.Text("Status Facet:").BaseStyle(s.FontSize(kit.TypeScale.XS), s.FontWeight(kit.TypeScale.LabelWeight)).
						Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
					for _, st := range []string{"", "Healthy", "Critical", "Degraded", "Trial"} {
						cur := st
						label := func() string {
							if cur == "" {
								return "All"
							}
							counts := statusFacets.FacetedValues()
							return fmt.Sprintf("%s (%d)", cur, counts[cur])
						}
						active := func() bool { return statusFilter.Get() == cur }
						ui.ButtonBase().Role(ui.RoleRadio).Label(label).Checked(active).
							BaseStyle(s.Height(26), s.Padding(0, 10), s.Radius(999), s.BorderWidth(1), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).
							Style(s.Dynamic(func() s.Attr {
								t := tokens()
								if active() {
									return s.Of(s.Background(t.Foreground), s.BorderColor(t.Foreground), s.TextColor(t.Background))
								}
								return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.Border), s.TextColor(t.TextSecondary))
							})).
							OnClick(func() { statusFilter.Set(cur) }).
							Children(func() {
								ui.Text(label).BaseStyle(s.FontSize(11), s.FontWeight(kit.TypeScale.LabelWeight), s.NoWrap(true))
							})
					}
				})

				// ColumnLayout controls
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(6)).Children(func() {
					kit.Button(func() string {
						if regionVisible.Get() {
							return "Hide Region Col"
						}
						return "Show Region Col"
					}, kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).OnClick(func() {
						next := !regionVisible.Peek()
						regionVisible.Set(next)
						m.SetVisible(regionField, next)
						logs.Add(fmt.Sprintf("SetVisible(region, %v)", next))
					})

					kit.Button(func() string {
						if accountPinned.Get() {
							return "Unpin Account"
						}
						return "Pin Account Left"
					}, kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).OnClick(func() {
						next := !accountPinned.Peek()
						accountPinned.Set(next)
						if next {
							m.SetPin(accountField, table.Left)
						} else {
							m.SetPin(accountField, table.Unpinned)
						}
						logs.Add(fmt.Sprintf("SetPin(account, %v)", next))
					})

					kit.Button("Reorder Columns", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).OnClick(func() {
						next := !reordered.Peek()
						reordered.Set(next)
						if next {
							m.SetOrder(mrrField, accountField, regionField, planField, statusField)
						} else {
							m.SetOrder(accountField, regionField, planField, statusField, mrrField)
						}
						logs.Add("SetOrder toggled")
					})

					kit.Button("Resize MRR Width (0-Remount)", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).OnClick(func() {
						next := !wideMRR.Peek()
						wideMRR.Set(next)
						w := float32(80)
						if next {
							w = 130
						}
						m.SetWidth(mrrField, w)
						logs.Add(fmt.Sprintf("SetWidth(mrr, %.0f) -> ColumnsVersion still v%d (0 remount)", w, m.ColumnsVersion().Peek()))
					})

					kit.Button("Save Layout", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).OnClick(func() {
						snap := m.Layout().Peek()
						savedLayout = &snap
						savedReordered = reordered.Peek()
						savedWideMRR = wideMRR.Peek()
						savedAvailable.Set(true)
						logs.Add("SaveLayout captured order & widths")
					})

					kit.Button("Restore Layout", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
						Disabled(func() bool { return !savedAvailable.Get() }).
						OnClick(func() {
							if savedLayout != nil {
								m.RestoreLayout(*savedLayout)
								reordered.Set(savedReordered)
								wideMRR.Set(savedWideMRR)
								logs.Add("RestoreLayout applied")
							}
						})
				})

				// Mounted stacktable.DataTable inside DynamicOn(m.ColumnsVersion().Get)
				ui.DynamicOn(m.ColumnsVersion().Get, func(_ uint64) {
					n := int(mountCount.Add(1))
					if !closed.Load() {
						window.Post(func() {
							if !closed.Load() {
								mountCountSig.Set(n)
							}
						})
					}
					stacktable.DataTable(m, cell, kit.TableOptions{
						Label: "Tenants data table",
						Style: []s.Attr{s.Width(s.Fill), s.Height(320)},
						Empty: func() {
							ui.Text("No rows match the active filter.").BaseStyle(s.FontSize(kit.TypeScale.SM)).
								Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
						},
					})
				})

				ui.DynamicOn(isPhone, func(compact bool) {
					stacktable.Pagination(m, kit.PaginationOptions{
						Label:   "Table pages",
						Compact: compact,
					})
				})
			})
		},
		func() {
			inspectorPanel("Runtime Inspector", "Live mygostack/table pipeline", func() {
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
					metricTile("Matched Rows", func() string { return fmt.Sprintf("%d", m.Total()) })
					metricTile("Page", func() string {
						return fmt.Sprintf("%d / %d", m.PageIndex()+1, max(1, m.PageCount()))
					})
					metricTile("ColumnsVersion", func() string {
						return fmt.Sprintf("v%d", m.ColumnsVersion().Get())
					})
					metricTile("Mount Count", func() string {
						return fmt.Sprintf("%d", mountCountSig.Get())
					})
				})
				ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(6)).Children(func() {
					kit.BadgeWith(func() string {
						return fmt.Sprintf("Selected: %d", m.Selected().Len())
					}, kit.BadgeOptions{Tone: kit.BadgeInfo, Pill: true})
					kit.BadgeWith(func() string {
						return fmt.Sprintf("Visible Cols: %d", len(m.VisibleColumns().Center)+len(m.VisibleColumns().Left)+len(m.VisibleColumns().Right))
					}, kit.BadgeOptions{Tone: kit.BadgeNeutral, Pill: true})
				})
			}, logs)
		},
	)
	_ = state
}
