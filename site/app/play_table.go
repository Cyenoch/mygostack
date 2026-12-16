package app

import (
	"fmt"
	"time"

	"github.com/Cyenoch/mygoicons/lucide"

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
	var mountCount int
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

	flash := ui.NewSignal(kit.BadgeNeutral)
	var stopFlash func()
	pulse := func(tone kit.BadgeTone) {
		if stopFlash != nil {
			stopFlash()
		}
		flash.Set(tone)
		stopFlash = window.After(1600*time.Millisecond, func() { flash.Set(kit.BadgeNeutral) })
	}
	ui.OnCleanup(func() {
		if stopFlash != nil {
			stopFlash()
		}
	})
	statusFacets := table.Facet(m, statusField)
	ui.Watch(m.ColumnsVersion().Get, func(v, prev uint64) {
		if v > prev {
			pulse(kit.BadgeWarning)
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

	tool := func(label func() string, icon func() *ui.SVG) ui.Element {
		return kit.Button("", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small, Override: kit.Override{Content: kit.Slot{Render: func() ui.Element {
			return ui.Icon(icon).BaseStyle(s.Size(15)).AccessHidden(true)
		}}}}).Style(s.MinWidth(30), s.Width(30), s.Padding(0)).Label(label).Tooltip(label)
	}
	playgroundSplit(
		func() {
			playgroundStage("Virtualized Table Pipeline & ColumnLayout", "", func() {
				ui.Column().BaseStyle(s.Width(212), s.Align(s.Center), s.Gap(2), s.FontFeatures("tnum")).Children(func() {
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Box().BaseStyle(s.Size(8), s.Radius(4)).Style(s.Background(func() s.Color {
							switch flash.Get() {
							case kit.BadgeWarning:
								return tokens().Warning
							case kit.BadgeSuccess:
								return tokens().Success
							default:
								return tokens().TextMuted
							}
						}))
						ui.Text(func() string {
							return fmt.Sprintf("ColumnsVersion: v%d · Mounts: %d", m.ColumnsVersion().Get(), mountCountSig.Get())
						}).BaseStyle(s.FontSize(12), s.SingleLine(true))
					})
					ui.Text(func() string {
						switch flash.Get() {
						case kit.BadgeWarning:
							return "Structure changed · remounted"
						case kit.BadgeSuccess:
							return "0-remount width update!"
						default:
							return ""
						}
					}).BaseStyle(s.Height(16), s.SingleLine(true), s.FontSize(11)).Style(s.TextColor(func() s.Color {
						if flash.Get() == kit.BadgeSuccess {
							return tokens().Success
						}
						return tokens().Warning
					}))
				})
			}, func() {
				ui.Column().BaseStyle(s.Width(s.Fill), s.Gap(6), s.FontFeatures("tnum")).Children(func() {
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(4), s.Width(s.Fill)).Children(func() {
						kit.SegmentedControl(datasetIdx, kit.Choices{
							Label: "Dataset size",
							Items: []kit.Choice{
								{Label: "100 rows", Override: kit.Override{Style: []s.Attr{s.Padding(0, 6), s.FontSize(12)}}},
								{Label: "10,000 rows", Override: kit.Override{Style: []s.Attr{s.Padding(0, 6), s.FontSize(12)}}},
							},
						})
						kit.SearchInput(globalQuery, kit.InputOptions{Label: "Global filter", Placeholder: "Search…", ClearLabel: "Clear Search", Style: []s.Attr{s.Grow(1), s.Basis(116), s.MinWidth(116)}})
						for _, preset := range []string{"acme west", "enterprise critical"} {
							kit.Button(preset, kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).Style(s.Padding(0, 6), s.FontSize(12)).Label(fmt.Sprintf("Preset: %q", preset)).OnClick(func() {
								globalQuery.Set(preset)
								logs.Add(fmt.Sprintf("GlobalFilter = %q", preset))
							})
						}
						kit.Button("Multi-Sort", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).Style(s.Padding(0, 6), s.FontSize(12)).Label("Multi-Sort: Plan + MRR").Tooltip("Plan ascending, then MRR descending").OnClick(func() {
							if len(m.SortBy().Peek()) == 2 {
								m.SortBy().Set(nil)
								logs.Add("Cleared multi-sort")
								return
							}
							m.SortBy().Set([]ui.SortOrder{{Column: "plan"}, {Column: "mrr", Descending: true}})
							logs.Add("SortBy = [plan ASC, mrr DESC]")
						})
					})
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Wrap(true), s.Gap(4), s.Width(s.Fill)).Children(func() {
						for i, cur := range []string{"", "Healthy", "Critical", "Degraded", "Trial"} {
							label := func() string {
								if cur == "" {
									return "All"
								}
								counts := statusFacets.FacetedValues()
								return fmt.Sprintf("%s %d", cur, counts[cur])
							}
							active := func() bool { return statusFilter.Get() == cur }
							ui.ButtonBase().Role(ui.RoleRadio).Label(label).Checked(active).
								BaseStyle(s.Height(28), s.Width([...]float32{32, 84, 80, 94, 64}[i]), s.Radius(999), s.BorderWidth(1), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).
								Style(s.Dynamic(func() s.Attr {
									t := tokens()
									if active() {
										return s.Of(s.Background(t.Foreground), s.BorderColor(t.Foreground), s.TextColor(t.Background))
									}
									return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.Border), s.TextColor(t.TextSecondary))
								})).
								OnClick(func() { statusFilter.Set(cur) }).
								Children(func() {
									ui.Text(label).BaseStyle(s.FontSize(11), s.FontWeight(kit.TypeScale.LabelWeight), s.SingleLine(true), s.FontFeatures("tnum"))
								})
						}
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Align(s.Center), s.Padding(2), s.Radius(10)).Style(s.Background(func() s.Color { return tokens().SurfaceMuted })).Children(func() {
							tool(func() string {
								if regionVisible.Get() {
									return "Hide Region Col"
								}
								return "Show Region Col"
							}, func() *ui.SVG {
								if regionVisible.Get() {
									return lucide.Eye()
								}
								return lucide.EyeOff()
							}).OnClick(func() {
								next := !regionVisible.Peek()
								regionVisible.Set(next)
								m.SetVisible(regionField, next)
								logs.Add(fmt.Sprintf("SetVisible(region, %v)", next))
							})

							tool(func() string {
								if accountPinned.Get() {
									return "Unpin Account"
								}
								return "Pin Account Left"
							}, func() *ui.SVG {
								if accountPinned.Get() {
									return lucide.PinOff()
								}
								return lucide.Pin()
							}).OnClick(func() {
								next := !accountPinned.Peek()
								accountPinned.Set(next)
								if next {
									m.SetPin(accountField, table.Left)
								} else {
									m.SetPin(accountField, table.Unpinned)
								}
								logs.Add(fmt.Sprintf("SetPin(account, %v)", next))
							})

							tool(func() string { return "Reorder Columns" }, lucide.ArrowLeftRight).OnClick(func() {
								next := !reordered.Peek()
								reordered.Set(next)
								if next {
									m.SetOrder(mrrField, accountField, regionField, planField, statusField)
								} else {
									m.SetOrder(accountField, regionField, planField, statusField, mrrField)
								}
								logs.Add("SetOrder toggled")
							})

							tool(func() string { return "Resize MRR Width (0-Remount)" }, lucide.MoveHorizontal).OnClick(func() {
								next := !wideMRR.Peek()
								wideMRR.Set(next)
								w := float32(80)
								if next {
									w = 130
								}
								m.SetWidth(mrrField, w)
								pulse(kit.BadgeSuccess)
								logs.Add(fmt.Sprintf("SetWidth(mrr, %.0f) -> ColumnsVersion still v%d (0 remount)", w, m.ColumnsVersion().Peek()))
							})

							tool(func() string { return "Save Layout" }, lucide.Save).OnClick(func() {
								snap := m.Layout().Peek()
								savedLayout = &snap
								savedReordered = reordered.Peek()
								savedWideMRR = wideMRR.Peek()
								savedAvailable.Set(true)
								logs.Add("SaveLayout captured order & widths")
							})

							tool(func() string { return "Restore Layout" }, lucide.Undo2).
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

					})
				})
				ui.Box().BaseStyle(s.Width(s.Fill), s.Height(330), s.MinWidth(0)).Children(func() {
					ui.DynamicOn(m.ColumnsVersion().Get, func(_ uint64) {
						mountCount++
						mounted := stacktable.DataTable(m, cell, kit.TableOptions{
							Label: "Tenants data table",
							Style: []s.Attr{s.Width(s.Fill), s.Height(330)},
							Empty: func() {
								ui.Text("No rows match the active filter.").BaseStyle(s.FontSize(kit.TypeScale.SM)).
									Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
							},
						})
						window.Post(func() {
							if mounted.Valid() {
								mountCountSig.Set(mountCount)
							}
						})
					})
				})
				ui.Box().BaseStyle(s.Width(s.Fill), s.Height(36), s.FontFeatures("tnum")).Children(func() {
					stacktable.Pagination(m, kit.PaginationOptions{
						Label:   "Table pages",
						Compact: true,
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
					fixedBadge(func() string {
						return fmt.Sprintf("Selected: %d", m.Selected().Len())
					}, 120, kit.BadgeOptions{Tone: kit.BadgeInfo, Pill: true})
					fixedBadge(func() string {
						return fmt.Sprintf("Visible Cols: %d", len(m.VisibleColumns().Center)+len(m.VisibleColumns().Left)+len(m.VisibleColumns().Right))
					}, 120, kit.BadgeOptions{Tone: kit.BadgeNeutral, Pill: true})
				})
			}, logs)
		},
	)
	_ = state
}
