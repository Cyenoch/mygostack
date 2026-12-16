// Table oracles verifying memoized filter/search/group/tree/sort/page/facet
// equivalence against a from-scratch functional pipeline (crossing [8]string
// stack buffers), ColumnsVersion structural-only bumping, and Left/Center/Right
// layout partitioning, edge offsets, and pinned-flex width restoration.
//
//	g.SetGlobalFilter("t0 t1 ... t8") // -> matches 9 terms across 9 columns (heap fallback)
//	table.Facet(g, team).FacetedValues() // -> excludes team's own filter predicate
//	g.SetWidth(col, 140) // -> ColumnsVersion() unchanged; SetPin(col, Left) bumps it
//	g.SetPin(col, Left); g.SetWidth(col, 0); g.SetPin(col, Unpinned) // -> restores Width == 0 flex
package table_test

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Cyenoch/mygostack/internal/oracle"
	"github.com/Cyenoch/mygostack/table"
	"github.com/egoist/mygo/ui"
)

// =============================================================================
// L-TABLE-1: Memoized Pipeline, Hierarchy/Grouping & Self-Excluding Facets
// =============================================================================

type tblRow struct {
	ID     string
	Parent string
	Team   string
	Region string
	Cost   int
	Tags   [9]string
}

var (
	fRowID  = table.Ordered("id", func(r tblRow) string { return r.ID })
	fTeam   = table.Ordered("team", func(r tblRow) string { return r.Team })
	fRegion = table.Ordered("region", func(r tblRow) string { return r.Region })
	fCost   = table.Ordered("cost", func(r tblRow) int { return r.Cost })
	aggCost = table.Sum(fCost)
)

func buildNineSearchCols() []table.Column[tblRow] {
	cols := []table.Column[tblRow]{
		fRowID.Column(),
		fTeam.Column(table.GroupKey(fTeam, func(s string) string { return s })),
		fRegion.Column(table.GroupKey(fRegion, func(s string) string { return s })),
		fCost.Column(aggCost),
	}
	for c := range 9 {
		idx := c
		f := table.Ordered(fmt.Sprintf("tag%d", idx), func(r tblRow) string { return r.Tags[idx] })
		cols = append(cols, f.Column(table.Searchable(f)))
	}
	return cols
}

type tpMode uint8

const (
	tpFlat tpMode = iota
	tpSortThenGroup
	tpGroupThenSort
	tpTree
)

type tpOpKind uint8

const (
	tpReplaceData tpOpKind = iota
	tpSetFilters
	tpSetGlobal
	tpSetSort
	tpSetPageIndex
	tpSetPageSize
	tpToggleExpand
)

var tpKindNames = [...]string{
	"tpReplaceData", "tpSetFilters", "tpSetGlobal",
	"tpSetSort", "tpSetPageIndex", "tpSetPageSize", "tpToggleExpand",
}

type tpOp struct {
	Mode        tpMode // read from ops[0]
	Kind        tpOpKind
	DatasetSeed uint8
	TeamFilter  string // "", "Alpha", "Beta", "Gamma"
	UseCostRng  bool
	CostLo      int
	CostHi      int
	Global      string
	SortPreset  uint8
	PageIdx     int
	PageSize    int
	ExpandSlot  uint8
}

var tpGlobalQueries = []string{
	"",
	"  alpha  ",
	"ÜBER",
	"über k0",
	"m0 m1 m2 m3 m4 m5 m6 m7 m8",
	"M0\tm1\nm2 M3 m4 M5 m6 m7 M8",
	"missingterm",
	"k1 delta",
}

func makeDataset(seed uint8, treeMode bool) []tblRow {
	count := int(seed%8) + 1
	if seed == 250 {
		return nil
	}
	teams := [...]string{"Alpha", "Beta", "Gamma"}
	regions := [...]string{"East", "West"}
	words := [...]string{"über", "delta", "k0", "k1", "sigma"}
	rows := make([]tblRow, count)
	for i := range count {
		id := fmt.Sprintf("r%d", i)
		parent := ""
		if treeMode && i > 0 {
			pIdx := (int(seed) + i - 1) % i
			if (int(seed)+i)%3 != 0 {
				parent = fmt.Sprintf("r%d", pIdx)
			}
		}
		var tags [9]string
		for c := range 9 {
			if i == count-1 && seed%2 == 1 {
				// Guarantee a row carrying all 9 terms m0..m8 across the 9 searchable columns.
				tags[c] = fmt.Sprintf("val-m%d-end", c)
			} else {
				w := words[(int(seed)+i+c)%len(words)]
				if (i+c)%2 == 0 {
					w = strings.ToUpper(w)
				}
				tags[c] = fmt.Sprintf("c%d-%s", c, w)
			}
		}
		cost := ((int(seed)*3 + i*7) % 9) - 2
		rows[i] = tblRow{
			ID:     id,
			Parent: parent,
			Team:   teams[(int(seed)+i)%len(teams)],
			Region: regions[(int(seed)+i/2)%len(regions)],
			Cost:   cost,
			Tags:   tags,
		}
	}
	return rows
}

func decodeSortOrders(preset uint8) []ui.SortOrder {
	switch preset % 7 {
	case 0:
		return nil
	case 1:
		return []ui.SortOrder{{Column: "cost", Descending: false}}
	case 2:
		return []ui.SortOrder{{Column: "cost", Descending: true}}
	case 3:
		return []ui.SortOrder{{Column: "team", Descending: false}, {Column: "cost", Descending: true}}
	case 4:
		return []ui.SortOrder{{Column: "team", Descending: true}, {Column: "region", Descending: false}}
	case 5:
		return []ui.SortOrder{{Column: "region", Descending: true}, {Column: "cost", Descending: false}}
	default:
		return []ui.SortOrder{{Column: "id", Descending: true}}
	}
}

func decodeTPOps(b *oracle.ByteStream) []tpOp {
	n := b.Len(2, 18)
	mode := tpMode(b.IntRange(0, 3))
	ops := make([]tpOp, n)
	for i := range n {
		lo := b.IntRange(-2, 4)
		hi := b.IntRange(lo, 7)
		ops[i] = tpOp{
			Mode:        mode,
			Kind:        tpOpKind(b.IntRange(0, int(tpToggleExpand))),
			DatasetSeed: b.Byte(),
			TeamFilter:  oracle.Pick(b, "", "Alpha", "Beta", "Gamma"),
			UseCostRng:  b.Bool(),
			CostLo:      lo,
			CostHi:      hi,
			Global:      oracle.Pick(b, tpGlobalQueries...),
			SortPreset:  uint8(b.IntRange(0, 6)),
			PageIdx:     b.IntRange(0, 4),
			PageSize:    b.IntRange(1, 5),
			ExpandSlot:  uint8(b.IntRange(0, 5)),
		}
	}
	return ops
}

func formatTPOp(op tpOp) string {
	k := "tpOpKind(255)"
	if int(op.Kind) < len(tpKindNames) {
		k = tpKindNames[op.Kind]
	}
	return fmt.Sprintf("{Mode: %d, Kind: %s, DatasetSeed: %d, TeamFilter: %q, UseCostRng: %v, CostLo: %d, CostHi: %d, Global: %q, SortPreset: %d, PageIdx: %d, PageSize: %d, ExpandSlot: %d}",
		op.Mode, k, op.DatasetSeed, op.TeamFilter, op.UseCostRng, op.CostLo, op.CostHi, op.Global, op.SortPreset, op.PageIdx, op.PageSize, op.ExpandSlot)
}

type tpObs struct {
	Total       int
	PageCount   int
	PageIndex   int
	PageSize    int
	RowsSpec    string
	TeamFacet   string
	CostBounds  string
	SortRoundOK bool
}

func formatTPObs(o tpObs) string {
	return fmt.Sprintf("tot=%d pc=%d pi=%d ps=%d rows=[%s] facet={%s} cost=%s sortOK=%v",
		o.Total, o.PageCount, o.PageIndex, o.PageSize, o.RowsSpec, o.TeamFacet, o.CostBounds, o.SortRoundOK)
}

type naiveOutRow struct {
	id        string
	depth     int
	isGroup   bool
	groupKey  string
	sumCost   int
	canExpand bool
}

func naiveSegment(s string) string { return strconv.Itoa(len(s)) + ":" + s }

func formatFacetMap(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%s:%d", k, m[k])
	}
	return b.String()
}

func modelTablePipeline(ops []tpOp) []tpObs {
	mode := tpFlat
	if len(ops) > 0 {
		mode = ops[0].Mode % 4
	}
	data := makeDataset(1, mode == tpTree)
	teamFilter := ""
	useCost := false
	costLo, costHi := 0, 0
	global := ""
	var orders []ui.SortOrder
	pageSize := 3
	rawPage := 0
	expanded := make(map[string]bool)

	matchRow := func(r tblRow, except string) bool {
		if except != "team" && teamFilter != "" && r.Team != teamFilter {
			return false
		}
		if except != "cost" && useCost && (r.Cost < costLo || r.Cost > costHi) {
			return false
		}
		terms := strings.Fields(strings.ToLower(strings.TrimSpace(global)))
		for _, term := range terms {
			found := false
			for _, col := range r.Tags {
				if strings.Contains(strings.ToLower(col), term) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}

	compareLeaf := func(aIdx, bIdx int) int {
		for _, o := range orders {
			l, r := data[aIdx], data[bIdx]
			if o.Descending {
				l, r = r, l
			}
			var d int
			switch o.Column {
			case "id":
				d = cmp.Compare(l.ID, r.ID)
			case "team":
				d = cmp.Compare(l.Team, r.Team)
			case "region":
				d = cmp.Compare(l.Region, r.Region)
			case "cost":
				d = cmp.Compare(l.Cost, r.Cost)
			}
			if d != 0 {
				return d
			}
		}
		return cmp.Compare(aIdx, bIdx)
	}

	buildVisible := func() []naiveOutRow {
		var matched []int
		for i, r := range data {
			if matchRow(r, "") {
				matched = append(matched, i)
			}
		}
		switch mode {
		case tpFlat:
			sorted := slices.Clone(matched)
			if len(orders) > 0 {
				slices.SortFunc(sorted, compareLeaf)
			}
			out := make([]naiveOutRow, len(sorted))
			for i, idx := range sorted {
				out[i] = naiveOutRow{id: data[idx].ID}
			}
			return out

		case tpSortThenGroup, tpGroupThenSort:
			working := slices.Clone(matched)
			if mode == tpSortThenGroup && len(orders) > 0 {
				slices.SortFunc(working, compareLeaf)
			}
			type grpNode struct {
				id       string
				key      string
				depth    int
				leaves   []int
				children []*grpNode
			}
			groupCols := [2]string{"team", "region"}
			groupVal := func(r tblRow, depth int) string {
				if depth == 0 {
					return r.Team
				}
				return r.Region
			}
			var buildGroups func(indices []int, depth int, prefix string) []*grpNode
			buildGroups = func(indices []int, depth int, prefix string) []*grpNode {
				byKey := make(map[string]*grpNode)
				var list []*grpNode
				colID := groupCols[depth]
				for _, idx := range indices {
					kv := groupVal(data[idx], depth)
					g, ok := byKey[kv]
					if !ok {
						gid := prefix + naiveSegment(colID) + naiveSegment(kv)
						g = &grpNode{id: gid, key: kv, depth: depth}
						byKey[kv] = g
						list = append(list, g)
					}
					g.leaves = append(g.leaves, idx)
				}
				if depth+1 < len(groupCols) {
					for _, g := range list {
						g.children = buildGroups(g.leaves, depth+1, g.id)
					}
				}
				return list
			}
			roots := buildGroups(working, 0, "\x00group:")

			sumLeaves := func(leaves []int) int {
				s := 0
				for _, idx := range leaves {
					s += data[idx].Cost
				}
				return s
			}
			compareGroup := func(a, b *grpNode) int {
				for _, o := range orders {
					x, y := a, b
					if o.Descending {
						x, y = y, x
					}
					var d int
					if o.Column == "cost" {
						d = cmp.Compare(sumLeaves(x.leaves), sumLeaves(y.leaves))
					} else if groupCols[x.depth] == o.Column {
						d = cmp.Compare(groupVal(data[x.leaves[0]], x.depth), groupVal(data[y.leaves[0]], y.depth))
					}
					if d != 0 {
						return d
					}
				}
				return 0
			}
			if mode == tpGroupThenSort && len(orders) > 0 {
				slices.SortStableFunc(roots, compareGroup)
				for _, r := range roots {
					slices.SortStableFunc(r.children, compareGroup)
					for _, ch := range r.children {
						slices.SortFunc(ch.leaves, compareLeaf)
					}
				}
			}

			var out []naiveOutRow
			var emitGroup func(g *grpNode)
			emitGroup = func(g *grpNode) {
				out = append(out, naiveOutRow{
					id:        g.id,
					depth:     g.depth,
					isGroup:   true,
					groupKey:  g.key,
					sumCost:   sumLeaves(g.leaves),
					canExpand: true,
				})
				if !expanded[g.id] {
					return
				}
				if len(g.children) > 0 {
					for _, ch := range g.children {
						emitGroup(ch)
					}
					return
				}
				for _, idx := range g.leaves {
					out = append(out, naiveOutRow{id: data[idx].ID, depth: 2})
				}
			}
			for _, r := range roots {
				emitGroup(r)
			}
			return out

		default: // tpTree
			byID := make(map[string]int, len(data))
			for i, r := range data {
				byID[r.ID] = i
			}
			keep := make([]bool, len(data))
			for _, idx := range matched {
				for cur := idx; cur >= 0 && !keep[cur]; {
					keep[cur] = true
					pID := data[cur].Parent
					if pID == "" {
						break
					}
					cur = byID[pID]
				}
			}
			var roots []int
			children := make(map[int][]int)
			for i, r := range data {
				if !keep[i] {
					continue
				}
				if r.Parent == "" {
					roots = append(roots, i)
				} else {
					p := byID[r.Parent]
					children[p] = append(children[p], i)
				}
			}
			if len(orders) > 0 {
				slices.SortFunc(roots, compareLeaf)
				for p, ch := range children {
					cp := slices.Clone(ch)
					slices.SortFunc(cp, compareLeaf)
					children[p] = cp
				}
			}
			var out []naiveOutRow
			var walk func(idx, depth int)
			walk = func(idx, depth int) {
				id := data[idx].ID
				hasCh := len(children[idx]) > 0
				out = append(out, naiveOutRow{id: id, depth: depth, canExpand: hasCh})
				if hasCh && expanded[id] {
					for _, ch := range children[idx] {
						walk(ch, depth+1)
					}
				}
			}
			for _, root := range roots {
				walk(root, 0)
			}
			return out
		}
	}

	pageWindow := func(vis []naiveOutRow) (int, int, int, []naiveOutRow) {
		total := len(vis)
		pageCount := 0
		if total > 0 {
			pageCount = 1 + (total-1)/pageSize
		}
		pageIndex := max(0, min(rawPage, pageCount-1))
		var pageRows []naiveOutRow
		if total > 0 {
			start := pageIndex * pageSize
			end := min(len(vis), start+pageSize)
			pageRows = vis[start:end]
		}
		return total, pageCount, pageIndex, pageRows
	}

	out := make([]tpObs, len(ops))
	for step, op := range ops {
		switch op.Kind {
		case tpReplaceData:
			data = makeDataset(op.DatasetSeed, mode == tpTree)
		case tpSetFilters:
			teamFilter = op.TeamFilter
			useCost = op.UseCostRng
			costLo, costHi = op.CostLo, op.CostHi
			rawPage = 0
		case tpSetGlobal:
			if global != op.Global {
				global = op.Global
				rawPage = 0
			}
		case tpSetSort:
			next := decodeSortOrders(op.SortPreset)
			if !slices.Equal(orders, next) {
				orders = next
				rawPage = 0
			}
		case tpSetPageIndex:
			rawPage = max(0, op.PageIdx)
		case tpSetPageSize:
			sz := max(1, op.PageSize)
			if pageSize != sz {
				pageSize = sz
				rawPage = 0
			}
		case tpToggleExpand:
			if mode != tpFlat {
				_, _, _, pageRows := pageWindow(buildVisible())
				var cands []string
				for _, r := range pageRows {
					if r.canExpand {
						cands = append(cands, r.id)
					}
				}
				if len(cands) > 0 {
					id := cands[int(op.ExpandSlot)%len(cands)]
					if expanded[id] {
						delete(expanded, id)
					} else {
						expanded[id] = true
					}
				}
			}
		}

		total, pageCount, pageIndex, pageRows := pageWindow(buildVisible())
		var rowSpec strings.Builder
		for i, r := range pageRows {
			if i > 0 {
				rowSpec.WriteByte('|')
			}
			if r.isGroup {
				fmt.Fprintf(&rowSpec, "G(%s,d=%d,sum=%d)", r.groupKey, r.depth, r.sumCost)
			} else {
				fmt.Fprintf(&rowSpec, "L(%s,d=%d)", r.id, r.depth)
			}
		}

		teamCounts := make(map[string]int)
		for _, r := range data {
			if matchRow(r, "team") {
				teamCounts[r.Team]++
			}
		}
		costOK := false
		cMin, cMax := 0, 0
		for _, r := range data {
			if matchRow(r, "cost") {
				if !costOK || r.Cost < cMin {
					cMin = r.Cost
				}
				if !costOK || r.Cost > cMax {
					cMax = r.Cost
				}
				costOK = true
			}
		}
		costStr := "empty"
		if costOK {
			costStr = fmt.Sprintf("%d..%d", cMin, cMax)
		}

		out[step] = tpObs{
			Total:       total,
			PageCount:   pageCount,
			PageIndex:   pageIndex,
			PageSize:    pageSize,
			RowsSpec:    rowSpec.String(),
			TeamFacet:   formatFacetMap(teamCounts),
			CostBounds:  costStr,
			SortRoundOK: true,
		}
	}
	return out
}

func driveTablePipeline(ops []tpOp, observe func(int, string, tpObs), corruptSelfFacet bool) {
	mode := tpFlat
	if len(ops) > 0 {
		mode = ops[0].Mode % 4
	}
	curData := makeDataset(1, mode == tpTree)
	dataSig := ui.NewSignalFunc(curData, nil)
	parentMap := make(map[string]string)
	rebuildParents := func(rows []tblRow) {
		clear(parentMap)
		for _, r := range rows {
			parentMap[r.ID] = r.Parent
		}
	}
	rebuildParents(curData)

	features := []table.Feature{
		table.Filtering(),
		table.GlobalFilter(),
		table.Faceting(),
		table.Sorting(),
		table.Pagination(3),
	}
	switch mode {
	case tpSortThenGroup:
		features = append(features, table.Grouping(fTeam, fRegion), table.Expanding())
	case tpGroupThenSort:
		features = append(features, table.Grouping(fTeam, fRegion), table.GroupThenSort(), table.Expanding())
	case tpTree:
		features = append(features, table.Tree(func(id string) string { return parentMap[id] }), table.Expanding())
	}

	g := table.New(dataSig.Get, func(r tblRow) string { return r.ID }, buildNineSearchCols(), features...)
	teamFacet := table.Facet(g, fTeam)
	costFacet := table.Facet(g, fCost)
	allowedSort := []string{"id", "team", "region", "cost"}

	for step, op := range ops {
		sortRoundOK := true
		switch op.Kind {
		case tpReplaceData:
			curData = makeDataset(op.DatasetSeed, mode == tpTree)
			rebuildParents(curData)
			dataSig.Set(curData)
		case tpSetFilters:
			var fs []table.Filter[tblRow]
			if op.TeamFilter != "" {
				fs = append(fs, fTeam.Equals(op.TeamFilter))
			}
			if op.UseCostRng {
				fs = append(fs, fCost.Range(op.CostLo, op.CostHi))
			}
			g.SetFilters(fs...)
		case tpSetGlobal:
			g.SetGlobalFilter(op.Global)
		case tpSetSort:
			orders := decodeSortOrders(op.SortPreset)
			specs := table.FormatSortSpecs(orders)
			parsed, err := table.ParseSortSpecs(specs, allowedSort)
			if err != nil || !slices.Equal(parsed, orders) {
				sortRoundOK = false
			}
			g.SortBy().Set(orders)
		case tpSetPageIndex:
			g.SetPageIndex(op.PageIdx)
		case tpSetPageSize:
			g.SetPageSize(max(1, op.PageSize))
		case tpToggleExpand:
			if mode != tpFlat {
				rows := g.Rows()
				var cands []string
				for _, r := range rows {
					if r.CanExpand() {
						cands = append(cands, r.ID())
					}
				}
				if len(cands) > 0 {
					id := cands[int(op.ExpandSlot)%len(cands)]
					g.Expanded().Toggle(id)
				}
			}
		}

		rows := g.Rows()
		var rowSpec strings.Builder
		for i, r := range rows {
			if i > 0 {
				rowSpec.WriteByte('|')
			}
			if r.IsGroup() {
				sum, _ := aggCost.Value(r)
				fmt.Fprintf(&rowSpec, "G(%s,d=%d,sum=%d)", r.GroupKey(), r.Depth(), sum)
			} else {
				fmt.Fprintf(&rowSpec, "L(%s,d=%d)", r.ID(), r.Depth())
			}
		}

		fv := maps.Clone(teamFacet.FacetedValues())
		if corruptSelfFacet && op.Kind == tpSetFilters && op.TeamFilter != "" {
			for k := range fv {
				if k != op.TeamFilter {
					delete(fv, k)
				}
			}
		}
		lo, hi, ok := costFacet.MinMax()
		costStr := "empty"
		if ok {
			costStr = fmt.Sprintf("%d..%d", lo, hi)
		}

		observe(step, "pipeline", tpObs{
			Total:       g.Total(),
			PageCount:   g.PageCount(),
			PageIndex:   g.PageIndex(),
			PageSize:    g.PageSize(),
			RowsSpec:    rowSpec.String(),
			TeamFacet:   formatFacetMap(fv),
			CostBounds:  costStr,
			SortRoundOK: sortRoundOK,
		})
	}
}

func propTablePipeline() oracle.Property[tpOp, tpObs, tpObs] {
	const lawID = "memoized-pipeline-and-facet-equivalence"
	return oracle.Property[tpOp, tpObs, tpObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "Across data replacements, column filters, multi-term case-folded GlobalFilter (1..9 terms x 9 searchable columns crossing [8]string stack buffers), GroupThenSort/sort-then-group/Tree hierarchies, multi-column sorting, and pagination, Rows, Total, PageCount, PageIndex, and self-excluding Facet match a from-scratch pipeline.",
			Authority: "table/table.go, table/hierarchy.go, table/facet.go GoDoc",
		},
		Owns:       []string{"table/table.go#New", "table/hierarchy.go#Grouping", "table/facet.go#Facet"},
		Decode:     decodeTPOps,
		FormatOp:   formatTPOp,
		DigestObs:  formatTPObs,
		FixedSeeds: []uint64{0x9101, 0x9102},
		Runs:       80,
		States: []string{
			"nine-terms-nine-cols-heap-fallback",
			"facet-excludes-own-column-filter",
			"group-then-sort-aggregate-order",
			"tree-descendant-match-retains-ancestors",
		},
		Constructed: []oracle.Constructed[tpOp]{
			{
				Name:   "nine-terms-nine-cols-and-self-excluding-facet",
				Enters: []string{"nine-terms-nine-cols-heap-fallback", "facet-excludes-own-column-filter"},
				Build: func(_ []tpOp) []tpOp {
					return []tpOp{
						{Mode: tpFlat, Kind: tpReplaceData, DatasetSeed: 7},
						{Mode: tpFlat, Kind: tpSetGlobal, Global: "m0 m1 m2 m3 m4 m5 m6 m7 m8"},
						{Mode: tpFlat, Kind: tpSetGlobal, Global: ""},
						{Mode: tpFlat, Kind: tpSetFilters, TeamFilter: "Alpha"},
					}
				},
			},
			{
				Name:   "group-then-sort-by-sum-aggregate",
				Enters: []string{"group-then-sort-aggregate-order"},
				Build: func(_ []tpOp) []tpOp {
					return []tpOp{
						{Mode: tpGroupThenSort, Kind: tpReplaceData, DatasetSeed: 5},
						{Mode: tpGroupThenSort, Kind: tpSetSort, SortPreset: 2},
						{Mode: tpGroupThenSort, Kind: tpToggleExpand, ExpandSlot: 0},
					}
				},
			},
			{
				Name:   "tree-descendant-retains-ancestors",
				Enters: []string{"tree-descendant-match-retains-ancestors"},
				Build: func(_ []tpOp) []tpOp {
					return []tpOp{
						{Mode: tpTree, Kind: tpReplaceData, DatasetSeed: 5},
						{Mode: tpTree, Kind: tpToggleExpand, ExpandSlot: 0},
						{Mode: tpTree, Kind: tpSetGlobal, Global: "m0 m1 m2 m3 m4 m5 m6 m7 m8"},
					}
				},
			},
		},
		Model: modelTablePipeline,
		Reached: func(ops []tpOp, trace []oracle.Record[tpObs], _ []tpObs) []string {
			var out []string
			sawNine, sawFacet, sawGroupAgg, sawTree := false, false, false, false
			mode := tpFlat
			if len(ops) > 0 {
				mode = ops[0].Mode % 4
			}
			for i := range len(trace) {
				op := ops[i]
				cur := trace[i].Value
				if !sawNine && op.Kind == tpSetGlobal && len(strings.Fields(op.Global)) >= 9 && cur.Total >= 1 {
					sawNine = true
					out = append(out, "nine-terms-nine-cols-heap-fallback")
				}
				if !sawFacet && op.Kind == tpSetFilters && op.TeamFilter != "" && strings.Contains(cur.TeamFacet, ",") {
					sawFacet = true
					out = append(out, "facet-excludes-own-column-filter")
				}
				if !sawGroupAgg && mode == tpGroupThenSort && strings.Contains(cur.RowsSpec, "G(") && strings.Contains(cur.RowsSpec, ",d=1,") {
					sawGroupAgg = true
					out = append(out, "group-then-sort-aggregate-order")
				}
				if !sawTree && mode == tpTree && strings.Contains(cur.RowsSpec, "d=1") {
					sawTree = true
					out = append(out, "tree-descendant-match-retains-ancestors")
				}
			}
			return out
		},
		Driver: func(_ *oracle.Env, ops []tpOp, observe func(int, string, tpObs)) {
			driveTablePipeline(ops, observe, false)
		},
		Check: func(_ []tpOp, trace []oracle.Record[tpObs], expected []tpObs) oracle.Verdict {
			for _, rec := range trace {
				e, a := expected[rec.Step], rec.Value
				if !a.SortRoundOK {
					return oracle.Violate(rec.Step, "sort-spec-roundtrip", lawID, "ParseSortSpecs(FormatSortSpecs) roundtrip failed")
				}
				if e.TeamFacet != a.TeamFacet || e.CostBounds != a.CostBounds {
					return oracle.Violate(rec.Step, "facet-self-exclusion", lawID,
						fmt.Sprintf("got facet=(%s / %s), want (%s / %s)", a.TeamFacet, a.CostBounds, e.TeamFacet, e.CostBounds))
				}
				if v := oracle.Differs(rec.Step, "pipeline", lawID, a, e, formatTPObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[tpOp, tpObs]{
			{
				Name:            "facet-erroneously-applies-own-column-filter",
				LawID:           lawID,
				ConstructedName: "nine-terms-nine-cols-and-self-excluding-facet",
				MutantDriver: func(_ *oracle.Env, ops []tpOp, observe func(int, string, tpObs)) {
					driveTablePipeline(ops, observe, true)
				},
			},
		},
	}
}

func TestOracleTablePipeline(t *testing.T) {
	prop := propTablePipeline()
	prop.RunTest(t)
}

func FuzzOracleTablePipeline(f *testing.F) {
	prop := propTablePipeline()
	prop.RunFuzz(f)
}

// =============================================================================
// Shared Layout Model & Operations for L-TABLE-2 & L-TABLE-3
// =============================================================================

type loOpKind uint8

const (
	loSetWidth loOpKind = iota
	loNativeWidthDrag
	loSetPin
	loSetVisible
	loSetOrder
	loNativeOrderDrag
	loRestoreLayout
)

var loKindNames = [...]string{
	"loSetWidth", "loNativeWidthDrag", "loSetPin", "loSetVisible",
	"loSetOrder", "loNativeOrderDrag", "loRestoreLayout",
}

var loColIDs = [5]string{"c0", "c1", "c2", "c3", "c4"}

type loColSpec struct {
	id       string
	width    float32
	minWidth float32
	maxWidth float32
	frozen   bool
	fixed    bool
}

var loColSpecs = [5]loColSpec{
	{id: "c0", width: 80, minWidth: 40, maxWidth: 200, frozen: true},
	{id: "c1", width: 100, minWidth: 50, maxWidth: 250},
	{id: "c2", width: 0, minWidth: 70},
	{id: "c3", width: 0},
	{id: "c4", width: 50, fixed: true},
}

func buildLayoutColumns() []table.Column[tblRow] {
	cols := make([]table.Column[tblRow], len(loColSpecs))
	for i, sp := range loColSpecs {
		id := sp.id
		f := table.Ordered(id, func(r tblRow) string { return r.ID })
		cols[i] = f.Column().Header(ui.TableColumn{
			Title:    id,
			Width:    sp.width,
			MinWidth: sp.minWidth,
			MaxWidth: sp.maxWidth,
			Frozen:   sp.frozen,
			Fixed:    sp.fixed,
		})
	}
	return cols
}

type loOp struct {
	Kind      loOpKind
	Col       uint8     // 0..4
	Pin       table.Pin // 0..2
	Visible   bool
	Width     float32 // 0, 12, 65, 130, 300
	PermSeed  uint8
	WidthMask uint8 // bitmask of columns included in RestoreLayout Widths
}

var loWidthChoices = []float32{0, 12, 65, 130, 300}

func permFromSeed(seed uint8) []string {
	arr := slices.Clone(loColIDs[:])
	s := int(seed)
	for i := len(arr) - 1; i > 0; i-- {
		j := (s + i*3) % (i + 1)
		arr[i], arr[j] = arr[j], arr[i]
		s = (s*5 + 1) & 0xff
	}
	count := (int(seed>>5) % 5) + 1
	return arr[:count]
}

func decodeLOOps(b *oracle.ByteStream) []loOp {
	n := b.Len(2, 20)
	ops := make([]loOp, n)
	for i := range n {
		ops[i] = loOp{
			Kind:      loOpKind(b.IntRange(0, int(loRestoreLayout))),
			Col:       uint8(b.IntRange(0, 4)),
			Pin:       table.Pin(b.IntRange(0, 2)),
			Visible:   b.Bool(),
			Width:     oracle.Pick(b, loWidthChoices...),
			PermSeed:  b.Byte(),
			WidthMask: b.Byte() & 0x1f,
		}
	}
	return ops
}

func formatLOOp(op loOp) string {
	k := "loOpKind(255)"
	if int(op.Kind) < len(loKindNames) {
		k = loKindNames[op.Kind]
	}
	return fmt.Sprintf("{Kind: %s, Col: %d, Pin: %d, Visible: %v, Width: %g, PermSeed: %d, WidthMask: %d}",
		k, op.Col, op.Pin, op.Visible, op.Width, op.PermSeed, op.WidthMask)
}

type loObs struct {
	ColVer     uint64
	LeftSpec   string
	CenterSpec string
	RightSpec  string
	NativeSpec string
}

func formatLOObs(o loObs) string {
	return fmt.Sprintf("ver=%d L=[%s] C=[%s] R=[%s] N=[%s]",
		o.ColVer, o.LeftSpec, o.CenterSpec, o.RightSpec, o.NativeSpec)
}

func specByID(id string) loColSpec {
	for _, sp := range loColSpecs {
		if sp.id == id {
			return sp
		}
	}
	panic("unknown col " + id)
}

func naiveColumnWidth(sp loColSpec, w float32, pin table.Pin) float32 {
	if w == 0 {
		if pin == table.Unpinned {
			return 0
		}
		if sp.width != 0 {
			w = sp.width
		} else if sp.minWidth != 0 {
			w = sp.minWidth
		} else {
			w = 60
		}
	}
	if sp.maxWidth > 0 && w > sp.maxWidth {
		w = sp.maxWidth
	}
	if pin != table.Unpinned && w < 16 {
		w = 16
	}
	if w < sp.minWidth {
		w = sp.minWidth
	}
	return w
}

func buildSavedWidths(mask uint8, base float32) map[string]float32 {
	m := make(map[string]float32)
	for i, id := range loColIDs {
		if (mask & (1 << uint(i))) != 0 {
			w := base
			if i%2 == 1 && base == 0 {
				w = 95
			}
			m[id] = w
		}
	}
	return m
}

func modelTableLayout(ops []loOp) []loObs {
	preferred := slices.Clone(loColIDs[:])
	pins := map[string]table.Pin{"c0": table.Left}
	hidden := make(map[string]bool)
	widths := make(map[string]float32)
	pinnedFlex := make(map[string]bool)
	var colVer uint64

	visOrderAndPins := func() ([]string, []table.Pin) {
		var order []string
		var vp []table.Pin
		for _, side := range []table.Pin{table.Left, table.Unpinned, table.Right} {
			for _, id := range preferred {
				if pins[id] == side && !hidden[id] {
					order = append(order, id)
					vp = append(vp, side)
				}
			}
		}
		return order, vp
	}
	prevOrder, prevPins := visOrderAndPins()

	reconcileFlex := func() {
		for id := range pinnedFlex {
			if _, ok := widths[id]; ok {
				delete(pinnedFlex, id)
			} else if pins[id] == table.Unpinned {
				delete(pinnedFlex, id)
				widths[id] = 0
			}
		}
		for id, side := range pins {
			if side != table.Unpinned {
				if w, ok := widths[id]; ok && w == 0 {
					pinnedFlex[id] = true
					delete(widths, id)
				}
			}
		}
	}
	applyPreferred := func(req []string) {
		seen := make(map[string]bool, len(loColIDs))
		next := make([]string, 0, len(loColIDs))
		for _, src := range [][]string{req, preferred} {
			for _, id := range src {
				if !seen[id] {
					seen[id] = true
					next = append(next, id)
				}
			}
		}
		preferred = next
	}
	maybeBumpVer := func() {
		vo, vp := visOrderAndPins()
		if !slices.Equal(vo, prevOrder) || !slices.Equal(vp, prevPins) {
			prevOrder = vo
			prevPins = vp
			colVer++
		}
	}

	out := make([]loObs, len(ops))
	for step, op := range ops {
		colID := loColIDs[int(op.Col)%len(loColIDs)]
		sp := specByID(colID)
		switch op.Kind {
		case loSetWidth:
			w := op.Width
			if w != 0 {
				w = naiveColumnWidth(sp, w, pins[colID])
			}
			widths[colID] = w
			reconcileFlex()
		case loNativeWidthDrag:
			dragW := max(float32(30), op.Width)
			widths[colID] = dragW
			reconcileFlex()
		case loSetPin:
			if op.Pin == table.Unpinned {
				delete(pins, colID)
			} else {
				pins[colID] = op.Pin
			}
			reconcileFlex()
			maybeBumpVer()
		case loSetVisible:
			hidden[colID] = !op.Visible
			maybeBumpVer()
		case loSetOrder:
			applyPreferred(permFromSeed(op.PermSeed))
			maybeBumpVer()
		case loNativeOrderDrag:
			// Native header reorder only reorders currently visible columns; if identical to published, no-op.
			curVis, _ := visOrderAndPins()
			req := permFromSeed(op.PermSeed)
			if !slices.Equal(req, curVis) {
				applyPreferred(req)
				maybeBumpVer()
			}
		case loRestoreLayout:
			savedW := buildSavedWidths(op.WidthMask, op.Width)
			nextW := maps.Clone(savedW)
			for id := range widths {
				if _, ok := nextW[id]; ok || pins[id] != table.Unpinned {
					continue
				}
				csp := specByID(id)
				if !csp.fixed {
					nextW[id] = naiveColumnWidth(csp, csp.width, table.Unpinned)
				}
			}
			clear(pinnedFlex)
			widths = nextW
			applyPreferred(permFromSeed(op.PermSeed))
			reconcileFlex()
			maybeBumpVer()
		}

		vo, _ := visOrderAndPins()
		type posCol struct {
			id     string
			width  float32
			offset float32
			frozen bool
		}
		var leftCols, centerCols, rightCols, nativeCols []posCol
		var leftOff float32
		for _, id := range vo {
			csp := specByID(id)
			rawW, ok := widths[id]
			if !ok {
				rawW = csp.width
			}
			effW := naiveColumnWidth(csp, rawW, pins[id])
			frozen := pins[id] == table.Left
			nativeCols = append(nativeCols, posCol{id: id, width: effW, frozen: frozen})
			switch pins[id] {
			case table.Left:
				leftCols = append(leftCols, posCol{id: id, width: effW, offset: leftOff, frozen: true})
				leftOff += effW
			case table.Unpinned:
				centerCols = append(centerCols, posCol{id: id, width: effW})
			case table.Right:
				rightCols = append(rightCols, posCol{id: id, width: effW})
			}
		}
		var rightOff float32
		for i := len(rightCols) - 1; i >= 0; i-- {
			rightCols[i].offset = rightOff
			rightOff += rightCols[i].width
		}
		fmtPart := func(cs []posCol, withOff bool) string {
			var b strings.Builder
			for i, c := range cs {
				if i > 0 {
					b.WriteByte(',')
				}
				if withOff {
					fmt.Fprintf(&b, "%s:%g@%g", c.id, c.width, c.offset)
				} else {
					fmt.Fprintf(&b, "%s:%g(fr=%v)", c.id, c.width, c.frozen)
				}
			}
			return b.String()
		}
		out[step] = loObs{
			ColVer:     colVer,
			LeftSpec:   fmtPart(leftCols, true),
			CenterSpec: fmtPart(centerCols, true),
			RightSpec:  fmtPart(rightCols, true),
			NativeSpec: fmtPart(nativeCols, false),
		}
	}
	return out
}

func driveTableLayout(ops []loOp, observe func(int, string, loObs), corruptBumpOnWidth, corruptDropPinnedFlex bool) {
	rows := makeDataset(2, false)
	g := table.New(
		func() []tblRow { return rows },
		func(r tblRow) string { return r.ID },
		buildLayoutColumns(),
		table.Sorting(),
		table.ColumnLayout(),
	)
	var extraVer uint64
	for step, op := range ops {
		colID := loColIDs[int(op.Col)%len(loColIDs)]
		switch op.Kind {
		case loSetWidth:
			g.SetWidth(table.ID(colID), op.Width)
			if corruptBumpOnWidth {
				extraVer++
			}
		case loNativeWidthDrag:
			dragW := max(float32(30), op.Width)
			l := g.Layout().Peek()
			w := maps.Clone(l.Widths)
			if w == nil {
				w = make(map[string]float32)
			}
			w[colID] = dragW
			l.Widths = w
			g.Layout().Set(l)
		case loSetPin:
			g.SetPin(table.ID(colID), op.Pin)
			if corruptDropPinnedFlex && op.Pin == table.Unpinned {
				sp := specByID(colID)
				if sp.width > 0 {
					g.SetWidth(table.ID(colID), sp.width)
				}
			}
		case loSetVisible:
			g.SetVisible(table.ID(colID), op.Visible)
		case loSetOrder:
			perm := permFromSeed(op.PermSeed)
			refs := make([]table.ColumnRef, len(perm))
			for i, id := range perm {
				refs[i] = table.ID(id)
			}
			g.SetOrder(refs...)
		case loNativeOrderDrag:
			l := g.Layout().Peek()
			l.Order = permFromSeed(op.PermSeed)
			g.Layout().Set(l)
		case loRestoreLayout:
			g.RestoreLayout(ui.TableLayout{
				Order:  permFromSeed(op.PermSeed),
				Widths: buildSavedWidths(op.WidthMask, op.Width),
			})
		}

		vis := g.VisibleColumns()
		uiCols := g.UIColumns()
		fmtPos := func(cs []table.PositionedColumn) string {
			var b strings.Builder
			for i, c := range cs {
				if i > 0 {
					b.WriteByte(',')
				}
				fmt.Fprintf(&b, "%s:%g@%g", c.ID, c.Width, c.Offset)
			}
			return b.String()
		}
		var nb strings.Builder
		for i, c := range uiCols {
			if i > 0 {
				nb.WriteByte(',')
			}
			fmt.Fprintf(&nb, "%s:%g(fr=%v)", c.ID, c.Width, c.Frozen)
		}
		observe(step, "layout", loObs{
			ColVer:     g.ColumnsVersion().Get() + extraVer,
			LeftSpec:   fmtPos(vis.Left),
			CenterSpec: fmtPos(vis.Center),
			RightSpec:  fmtPos(vis.Right),
			NativeSpec: nb.String(),
		})
	}
}

// =============================================================================
// L-TABLE-2: ColumnsVersion Structural-Only Increment Iff
// =============================================================================

func propTableColumnsVersion() oracle.Property[loOp, loObs, loObs] {
	const lawID = "columns-version-structural-iff"
	return oracle.Property[loOp, loObs, loObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "Across SetWidth, direct Layout().Set width-drag mutations, SetPin, SetVisible, SetOrder, and RestoreLayout, ColumnsVersion().Get() increments if and only if the effective visible column ID sequence or any visible column's Pin side changes, and never on width-only changes.",
			Authority: "table/layout.go#Table.ColumnsVersion GoDoc",
		},
		Owns:       []string{"table/layout.go#Table.ColumnsVersion", "table/layout.go#Table.SetWidth", "table/layout.go#Table.SetPin"},
		Decode:     decodeLOOps,
		FormatOp:   formatLOOp,
		DigestObs:  formatLOObs,
		FixedSeeds: []uint64{0x9201, 0x9202},
		Runs:       100,
		States: []string{
			"width-drag-only-no-colver-bump",
			"hidden-pin-change-no-colver-bump",
			"visible-pin-change-bumps-colver",
		},
		Constructed: []oracle.Constructed[loOp]{
			{
				Name:   "width-mutations-and-hidden-pin-keep-colver-stable",
				Enters: []string{"width-drag-only-no-colver-bump", "hidden-pin-change-no-colver-bump", "visible-pin-change-bumps-colver"},
				Build: func(_ []loOp) []loOp {
					return []loOp{
						{Kind: loSetWidth, Col: 1, Width: 130},
						{Kind: loNativeWidthDrag, Col: 1, Width: 180},
						{Kind: loSetVisible, Col: 2, Visible: false}, // bumps colVer (c2 hidden)
						{Kind: loSetPin, Col: 2, Pin: table.Right},   // c2 is hidden -> NO colVer bump!
						{Kind: loSetPin, Col: 1, Pin: table.Left},    // c1 is visible -> bumps colVer!
					}
				},
			},
		},
		Model: modelTableLayout,
		Reached: func(ops []loOp, trace []oracle.Record[loObs], _ []loObs) []string {
			var out []string
			sawWidthStable, sawHiddenPinStable, sawVisPinBump := false, false, false
			hidden := make(map[uint8]bool)
			for i := range len(trace) {
				op := ops[i]
				cur := trace[i].Value
				prevVer := uint64(0)
				if i > 0 {
					prevVer = trace[i-1].Value.ColVer
				}
				col := op.Col % 5
				if op.Kind == loSetVisible {
					hidden[col] = !op.Visible
				}
				if !sawWidthStable && (op.Kind == loSetWidth || op.Kind == loNativeWidthDrag) && cur.ColVer == prevVer {
					sawWidthStable = true
					out = append(out, "width-drag-only-no-colver-bump")
				}
				if !sawHiddenPinStable && op.Kind == loSetPin && hidden[col] && cur.ColVer == prevVer {
					sawHiddenPinStable = true
					out = append(out, "hidden-pin-change-no-colver-bump")
				}
				if !sawVisPinBump && op.Kind == loSetPin && !hidden[col] && cur.ColVer == prevVer+1 {
					sawVisPinBump = true
					out = append(out, "visible-pin-change-bumps-colver")
				}
			}
			return out
		},
		Driver: func(_ *oracle.Env, ops []loOp, observe func(int, string, loObs)) {
			driveTableLayout(ops, observe, false, false)
		},
		Check: func(_ []loOp, trace []oracle.Record[loObs], expected []loObs) oracle.Verdict {
			for _, rec := range trace {
				e, a := expected[rec.Step], rec.Value
				if v := oracle.Differs(rec.Step, "columns-version", lawID, a.ColVer, e.ColVer, func(u uint64) string { return strconv.FormatUint(u, 10) }); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[loOp, loObs]{
			{
				Name:            "bump-columns-version-on-setwidth",
				LawID:           lawID,
				ConstructedName: "width-mutations-and-hidden-pin-keep-colver-stable",
				MutantDriver: func(_ *oracle.Env, ops []loOp, observe func(int, string, loObs)) {
					driveTableLayout(ops, observe, true, false)
				},
			},
		},
	}
}

func TestOracleTableColumnsVersion(t *testing.T) {
	prop := propTableColumnsVersion()
	prop.RunTest(t)
}

func FuzzOracleTableColumnsVersion(f *testing.F) {
	prop := propTableColumnsVersion()
	prop.RunFuzz(f)
}

// =============================================================================
// L-TABLE-3: Partition Order, Edge Offsets & Pinned-Flex Restoration
// =============================================================================

func propTableLayoutPartitions() oracle.Property[loOp, loObs, loObs] {
	const lawID = "partition-order-offsets-and-pinned-flex"
	return oracle.Property[loOp, loObs, loObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "VisibleColumns partitions visible columns into [Left..., Center..., Right...] preserving preferred order across pin/hide/unhide cycles, accumulates Left offsets left-to-right and Right offsets right-to-left from 0, clamps SetWidth(col, 0) while pinned to cmp.Or(declWidth, minWidth, 60), and restores Width == 0 flex on subsequent unpin.",
			Authority: "table/layout.go#Table.VisibleColumns, table/layout.go#Table.SetWidth GoDoc",
		},
		Owns:       []string{"table/layout.go#Table.VisibleColumns", "table/layout.go#Table.UIColumns", "table/layout.go#Table.RestoreLayout"},
		Decode:     decodeLOOps,
		FormatOp:   formatLOOp,
		DigestObs:  formatLOObs,
		FixedSeeds: []uint64{0x9301, 0x9302},
		Runs:       100,
		States: []string{
			"pin-setwidth-zero-then-unpin-restores-flex",
			"multi-right-pinned-reverse-offsets",
		},
		Constructed: []oracle.Constructed[loOp]{
			{
				Name:   "pinned-flex-restoration-and-right-offsets",
				Enters: []string{"pin-setwidth-zero-then-unpin-restores-flex", "multi-right-pinned-reverse-offsets"},
				Build: func(_ []loOp) []loOp {
					return []loOp{
						{Kind: loSetPin, Col: 1, Pin: table.Left},     // c1 has declared Width: 100
						{Kind: loSetWidth, Col: 1, Width: 0},          // pinned flex -> clamped to 100 while pinned
						{Kind: loSetPin, Col: 1, Pin: table.Unpinned}, // unpin c1 -> restores Width == 0 flex!
						{Kind: loSetPin, Col: 2, Pin: table.Right},    // c2 (MinWidth 70) -> pinned width 70
						{Kind: loSetPin, Col: 3, Pin: table.Right},    // c3 (flex 0) -> pinned width 60; c3@0, c2@60!
					}
				},
			},
		},
		Model: modelTableLayout,
		Reached: func(ops []loOp, trace []oracle.Record[loObs], _ []loObs) []string {
			var out []string
			sawFlexRestore, sawMultiRight := false, false
			for i := range len(trace) {
				op := ops[i]
				cur := trace[i].Value
				if !sawFlexRestore && op.Kind == loSetPin && op.Pin == table.Unpinned && (op.Col%5) == 1 &&
					strings.Contains(cur.CenterSpec, "c1:0@0") {
					sawFlexRestore = true
					out = append(out, "pin-setwidth-zero-then-unpin-restores-flex")
				}
				if !sawMultiRight && strings.Contains(cur.RightSpec, ",") {
					sawMultiRight = true
					out = append(out, "multi-right-pinned-reverse-offsets")
				}
			}
			return out
		},
		Driver: func(_ *oracle.Env, ops []loOp, observe func(int, string, loObs)) {
			driveTableLayout(ops, observe, false, false)
		},
		Check: func(_ []loOp, trace []oracle.Record[loObs], expected []loObs) oracle.Verdict {
			for _, rec := range trace {
				e, a := expected[rec.Step], rec.Value
				if e.LeftSpec != a.LeftSpec || e.CenterSpec != a.CenterSpec || e.RightSpec != a.RightSpec || e.NativeSpec != a.NativeSpec {
					return oracle.Violate(rec.Step, "layout-partitions", lawID,
						fmt.Sprintf("got L=[%s] C=[%s] R=[%s] N=[%s], want L=[%s] C=[%s] R=[%s] N=[%s]",
							a.LeftSpec, a.CenterSpec, a.RightSpec, a.NativeSpec,
							e.LeftSpec, e.CenterSpec, e.RightSpec, e.NativeSpec))
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[loOp, loObs]{
			{
				Name:            "lose-pinned-flex-preference-on-unpin",
				LawID:           lawID,
				ConstructedName: "pinned-flex-restoration-and-right-offsets",
				MutantDriver: func(_ *oracle.Env, ops []loOp, observe func(int, string, loObs)) {
					driveTableLayout(ops, observe, false, true)
				},
			},
		},
	}
}

func TestOracleTableLayoutPartitions(t *testing.T) {
	prop := propTableLayoutPartitions()
	prop.RunTest(t)
}

func FuzzOracleTableLayoutPartitions(f *testing.F) {
	prop := propTableLayoutPartitions()
	prop.RunFuzz(f)
}
