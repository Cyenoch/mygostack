// Router oracles verifying QueryWriter PreserveOrder/SafeChars, SearchCodec
// canonical round-trips, and Navigator guards, blockers, and KeepAlive LRU bounds.
//
//	w := router.NewQueryWriter(router.QueryWriterOptions{PreserveOrder: true})
//	w.String("a", "1"); w.String("b", "2"); w.Raw().Del("a"); w.String("a", "3")
//	w.Encode() // -> "b=2&a=3" (deleting a key drops its stale insertion slot)
//
//	codec.Decode(NewQueryReader(ParseQuery(codec.EncodeQuery(s)))) // -> normalize(s)
//	nav.Push(loopRoute) // -> Phase()==NavIdle, LastError()==ErrTooManyRedirects
package router_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/internal/oracle"
	"github.com/Cyenoch/mygostack/router"
	"github.com/egoist/mygo/ui"
)

// =============================================================================
// L-ROUTER-1: QueryWriter PreserveOrder & SafeChars Fidelity
// =============================================================================

type qwOpKind uint8

const (
	qwSet qwOpKind = iota
	qwOmit
	qwStrings
	qwCSV
	qwRawSet
	qwRawDel
)

var qwOpNames = [...]string{"qwSet", "qwOmit", "qwStrings", "qwCSV", "qwRawSet", "qwRawDel"}

type qwOp struct {
	Kind       qwOpKind
	Key        string
	Val        string
	Val2       string
	SafePreset int // read from ops[0] to configure SafeChars
	SkipObs    bool
}

var (
	qwKeys        = []string{"a", "b", "c", "d"}
	qwVals        = []string{"1", "2", "x,y", "p:q/r", "a&b=c#d?e+f;g h", "", "  go , wasm , go "}
	qwSafePresets = []string{"", ",", ",:/", ",&=#?+; "}
)

func decodeQWOps(b *oracle.ByteStream) []qwOp {
	n := b.Len(1, 18)
	ops := make([]qwOp, n)
	preset := b.IntRange(0, len(qwSafePresets)-1)
	rawDeleted := make(map[string]bool)
	for i := range ops {
		kind := qwOpKind(b.IntRange(0, int(qwRawDel)))
		key := oracle.Pick(b, qwKeys...)
		// Avoid back-to-back Raw().Del(k) -> Raw().Set(k, v) without an intervening
		// QueryWriter call; Raw() exposes the underlying Go map directly (stated limit).
		if kind == qwRawSet && rawDeleted[key] {
			kind = qwSet
		}
		skipObs := kind == qwRawDel && b.Bool()
		switch kind {
		case qwRawDel:
			if skipObs {
				rawDeleted[key] = true
			} else {
				clear(rawDeleted)
			}
		case qwSet, qwOmit, qwStrings, qwCSV:
			clear(rawDeleted)
		}
		ops[i] = qwOp{
			Kind:       kind,
			Key:        key,
			Val:        oracle.Pick(b, qwVals...),
			Val2:       oracle.Pick(b, qwVals...),
			SafePreset: preset,
			SkipObs:    skipObs,
		}
	}
	return ops
}

func shrinkQWOp(op qwOp) []qwOp {
	var out []qwOp
	if op.SkipObs {
		c := op
		c.SkipObs = false
		out = append(out, c)
	}
	if op.SafePreset != 0 {
		c := op
		c.SafePreset = 0
		out = append(out, c)
	}
	if op.Val != "1" && op.Val != "" {
		c := op
		c.Val = "1"
		out = append(out, c)
	}
	return out
}

func formatQWOp(op qwOp) string {
	return fmt.Sprintf("{Kind: %s, Key: %q, Val: %q, Val2: %q, SafePreset: %d, SkipObs: %v}",
		qwOpNames[op.Kind], op.Key, op.Val, op.Val2, op.SafePreset, op.SkipObs)
}

type qwObs struct {
	Encoded  string
	KeyOrder []string
	Values   map[string][]string
	ParseErr string
}

func digestQWObs(o qwObs) string {
	return o.Encoded + "|" + strings.Join(o.KeyOrder, ",") + "|" + o.ParseErr
}

type qwExpect struct {
	KeyOrder []string
	Values   map[string][]string
	Safe     string
}

func naiveCSV(vals []string) []string {
	var out []string
	for _, raw := range vals {
		for part := range strings.SplitSeq(raw, ",") {
			p := strings.TrimSpace(part)
			if p != "" && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

func modelQueryWriter(ops []qwOp) []qwExpect {
	var recorded []string
	values := make(map[string][]string)
	safe := ""
	if len(ops) > 0 {
		safe = qwSafePresets[ops[0].SafePreset%len(qwSafePresets)]
	}
	pruneDead := func() {
		recorded = slices.DeleteFunc(recorded, func(k string) bool { return len(values[k]) == 0 })
	}
	record := func(k string) {
		pruneDead()
		if !slices.Contains(recorded, k) {
			recorded = append(recorded, k)
		}
	}

	out := make([]qwExpect, len(ops))
	for i, op := range ops {
		switch op.Kind {
		case qwSet:
			record(op.Key)
			values[op.Key] = []string{op.Val}
		case qwOmit:
			if op.Val != "1" {
				record(op.Key)
				values[op.Key] = []string{op.Val}
			}
		case qwStrings:
			var s []string
			if op.Val != "" {
				s = append(s, op.Val)
			}
			if op.Val2 != "" {
				s = append(s, op.Val2)
			}
			if len(s) > 0 {
				record(op.Key)
				values[op.Key] = s
			}
		case qwCSV:
			norm := naiveCSV([]string{op.Val, op.Val2})
			if len(norm) > 0 {
				record(op.Key)
				values[op.Key] = []string{strings.Join(norm, ",")}
			}
		case qwRawSet:
			values[op.Key] = []string{op.Val}
		case qwRawDel:
			delete(values, op.Key)
		}

		// Snapshot expected active key emission order and values.
		if !op.SkipObs || i == len(ops)-1 {
			pruneDead()
		}
		var order []string
		for _, k := range recorded {
			if vs := values[k]; len(vs) > 0 {
				for range vs {
					order = append(order, k)
				}
			}
		}
		var extra []string
		for k, vs := range values {
			if len(vs) > 0 && !slices.Contains(recorded, k) {
				extra = append(extra, k)
			}
		}
		slices.Sort(extra)
		for _, k := range extra {
			for range values[k] {
				order = append(order, k)
			}
		}
		snapVals := make(map[string][]string, len(values))
		for k, vs := range values {
			if len(vs) > 0 {
				snapVals[k] = slices.Clone(vs)
			}
		}
		out[i] = qwExpect{KeyOrder: order, Values: snapVals, Safe: safe}
	}
	return out
}

func parseEncodedOrder(encoded string) (keys []string, vals map[string][]string, errStr string) {
	vals = make(map[string][]string)
	if encoded == "" {
		return nil, vals, ""
	}
	parsed, err := url.ParseQuery(encoded)
	if err != nil {
		return nil, nil, err.Error()
	}
	for k, vs := range parsed {
		vals[k] = vs
	}
	for pair := range strings.SplitSeq(encoded, "&") {
		eq := strings.IndexByte(pair, '=')
		rawKey := pair
		if eq >= 0 {
			rawKey = pair[:eq]
		}
		k, err := url.QueryUnescape(rawKey)
		if err != nil {
			return nil, nil, err.Error()
		}
		keys = append(keys, k)
	}
	return keys, vals, ""
}

func equalStringMultiMap(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if !slices.Equal(va, b[k]) {
			return false
		}
	}
	return true
}

func formatMultiMap(m map[string][]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, k+"=["+strings.Join(m[k], "|")+"]")
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func propQueryWriter() oracle.Property[qwOp, qwObs, qwExpect] {
	const lawID = "query-writer-preserve-order-and-safechars"
	return oracle.Property[qwOp, qwObs, qwExpect]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "For every sequence of QueryWriter writes and Raw() mutations under PreserveOrder, Encode() emits active keys in post-deletion first-insertion order (followed by sorted unrecorded Raw() keys), round-trips losslessly via url.ParseQuery, and never leaves structural delimiters unescaped.",
			Authority: "router/search.go QueryWriterOptions GoDoc + Owner Decision (Wen Ryu, 2026-12-17, Item 372)",
			Limits:    "Direct back-to-back Raw().Del(k) followed by Raw().Set(k, v) with no intervening QueryWriter call mutates the underlying url.Values map without passing through QueryWriter.",
		},
		Owns:       []string{"router/search.go#QueryWriter.Encode", "router/search.go#NewQueryWriter"},
		Decode:     decodeQWOps,
		ShrinkOp:   shrinkQWOp,
		FormatOp:   formatQWOp,
		DigestObs:  digestQWObs,
		FixedSeeds: []uint64{0x51A1, 0x51A2},
		Runs:       120,
		States:     []string{"raw-del-then-reinsert", "unrecorded-raw-extra", "safechars-delimiter-guard"},
		Fixed: []oracle.Fixed[qwOp]{{
			Name:   "repro_query-writer-preserve-order-and-safechars",
			Enters: []string{"raw-del-then-reinsert"},
			Ops: []qwOp{
				{Kind: qwSet, Key: "a", Val: "1"},
				{Kind: qwSet, Key: "b", Val: "1"},
				{Kind: qwRawDel, Key: "a"},
				{Kind: qwSet, Key: "a", Val: "1"},
			},
		}},
		Constructed: []oracle.Constructed[qwOp]{
			{
				Name:   "raw-del-then-typed-reinsert",
				Enters: []string{"raw-del-then-reinsert"},
				Build: func(base []qwOp) []qwOp {
					preset := 0
					if len(base) > 0 {
						preset = base[0].SafePreset
					}
					tail := []qwOp{
						{Kind: qwSet, Key: "a", Val: "1", SafePreset: preset},
						{Kind: qwSet, Key: "b", Val: "2", SafePreset: preset},
						{Kind: qwRawDel, Key: "a", SafePreset: preset, SkipObs: true},
						{Kind: qwSet, Key: "a", Val: "3", SafePreset: preset},
					}
					return append(slices.Clone(base[:min(len(base), 4)]), tail...)
				},
			},
			{
				Name:   "raw-extra-and-safechars-delimiters",
				Enters: []string{"unrecorded-raw-extra", "safechars-delimiter-guard"},
				Build: func(_ []qwOp) []qwOp {
					return []qwOp{
						{Kind: qwSet, Key: "a", Val: "1", SafePreset: 3},
						{Kind: qwSet, Key: "b", Val: "x,y&z=1#2+3 4", SafePreset: 3},
						// Encode() on qwRawDel(SkipObs:false) prunes "a" from w.order so subsequent Raw().Set("a") sorts into extra tail.
						{Kind: qwRawDel, Key: "a", SafePreset: 3, SkipObs: false},
						{Kind: qwRawSet, Key: "d", Val: "raw1", SafePreset: 3},
						{Kind: qwRawSet, Key: "a", Val: "raw2", SafePreset: 3},
					}
				},
			},
		},
		Model: modelQueryWriter,
		Reached: func(ops []qwOp, _ []oracle.Record[qwObs], _ []qwExpect) []string {
			var states []string
			seenSet := make(map[string]bool)
			deleted := make(map[string]bool)
			reInserted := false
			rawExtra := false
			delimGuard := false
			preset := 0
			if len(ops) > 0 {
				preset = ops[0].SafePreset % len(qwSafePresets)
			}
			for _, op := range ops {
				switch op.Kind {
				case qwSet, qwOmit, qwStrings, qwCSV:
					if deleted[op.Key] && (op.Kind != qwOmit || op.Val != "1") {
						reInserted = true
					}
					seenSet[op.Key] = true
					delete(deleted, op.Key)
					if preset == 3 && strings.ContainsAny(op.Val, "&=#+") && strings.Contains(op.Val, ",") {
						delimGuard = true
					}
				case qwRawDel:
					if seenSet[op.Key] {
						deleted[op.Key] = true
					}
				case qwRawSet:
					if !seenSet[op.Key] {
						rawExtra = true
					}
				}
			}
			if reInserted {
				states = append(states, "raw-del-then-reinsert")
			}
			if rawExtra {
				states = append(states, "unrecorded-raw-extra")
			}
			if delimGuard {
				states = append(states, "safechars-delimiter-guard")
			}
			return states
		},
		Driver: func(_ *oracle.Env, ops []qwOp, observe func(int, string, qwObs)) {
			safe := ""
			if len(ops) > 0 {
				safe = qwSafePresets[ops[0].SafePreset%len(qwSafePresets)]
			}
			w := router.NewQueryWriter(router.QueryWriterOptions{
				PreserveOrder: true,
				SafeChars:     safe,
			})
			for i, op := range ops {
				switch op.Kind {
				case qwSet:
					w.String(op.Key, op.Val)
				case qwOmit:
					w.StringOmit(op.Key, op.Val, "1")
				case qwStrings:
					var s []string
					if op.Val != "" {
						s = append(s, op.Val)
					}
					if op.Val2 != "" {
						s = append(s, op.Val2)
					}
					w.Strings(op.Key, s)
				case qwCSV:
					w.CSV(op.Key, []string{op.Val, op.Val2}, router.CSVOptions{Trim: true, Dedupe: true})
				case qwRawSet:
					w.Raw().Set(op.Key, op.Val)
				case qwRawDel:
					w.Raw().Del(op.Key)
				}
				if op.SkipObs && i < len(ops)-1 {
					continue
				}
				enc := w.Encode()
				keys, vals, errStr := parseEncodedOrder(enc)
				observe(i, "encode", qwObs{
					Encoded:  enc,
					KeyOrder: keys,
					Values:   vals,
					ParseErr: errStr,
				})
			}
		},
		Check: func(_ []qwOp, trace []oracle.Record[qwObs], exp []qwExpect) oracle.Verdict {
			for _, rec := range trace {
				got := rec.Value
				want := exp[rec.Step]
				if got.ParseErr != "" {
					return oracle.Violate(rec.Step, "encode", lawID, "url.ParseQuery failed: "+got.ParseErr+" on "+strconv.Quote(got.Encoded))
				}
				if v := oracle.DiffersSlice(rec.Step, "key-order", lawID, got.KeyOrder, want.KeyOrder, func(s []string) string {
					return "[" + strings.Join(s, ",") + "]"
				}); !v.Pass {
					return v
				}
				if v := oracle.DiffersFunc(rec.Step, "values", lawID, got.Values, want.Values, equalStringMultiMap, formatMultiMap); !v.Pass {
					return v
				}
				if strings.Contains(want.Safe, ",") && got.Encoded != "" {
					for pair := range strings.SplitSeq(got.Encoded, "&") {
						_, rawVal, _ := strings.Cut(pair, "=")
						if strings.ContainsAny(rawVal, "#?; ") {
							return oracle.Violate(rec.Step, "safechars", lawID, "unescaped structural delimiter in "+strconv.Quote(rawVal))
						}
						if strings.Contains(rawVal, "%2C") {
							return oracle.Violate(rec.Step, "safechars", lawID, "expected comma to stay unescaped under SafeChars in "+strconv.Quote(got.Encoded))
						}
					}
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[qwOp, qwObs]{{
			Name:            "swapped-key-order-rejected",
			ConstructedName: "raw-del-then-typed-reinsert",
			Corrupt: func(_ []qwOp, trace []oracle.Record[qwObs]) ([]oracle.Record[qwObs], bool) {
				last := &trace[len(trace)-1]
				if len(last.Value.KeyOrder) < 2 {
					return nil, false
				}
				swapped := slices.Clone(last.Value.KeyOrder)
				swapped[0], swapped[1] = swapped[1], swapped[0]
				last.Value.KeyOrder = swapped
				return trace, true
			},
		}},
	}
}

func TestOracleRouterQueryWriter(t *testing.T) {
	prop := propQueryWriter()
	prop.RunTest(t)
}

func FuzzOracleRouterQueryWriter(f *testing.F) {
	prop := propQueryWriter()
	prop.RunFuzz(f)
}

// =============================================================================
// L-ROUTER-2: SearchCodec Canonical Round-Trip & Default Omission
// =============================================================================

type oracleSearch struct {
	Query    string
	Tab      string
	Limit    int
	Archived bool
	Filter   string
	Tags     []string
}

var oracleSearchCodec = router.Search[oracleSearch]().
	StrNorm("q", func(s *oracleSearch) *string { return &s.Query }, "all", func(v string) string {
		return strings.ToLower(strings.TrimSpace(v))
	}).
	Enum("tab", func(s *oracleSearch) *string { return &s.Tab }, "overview", "comments", "activity").
	IntClamp("limit", func(s *oracleSearch) *int { return &s.Limit }, 10, 1, 100).
	Bool("arch", func(s *oracleSearch) *bool { return &s.Archived }, false).
	StrCSV("filter", func(s *oracleSearch) *string { return &s.Filter }, router.CSVOptions{
		Trim: true, Sort: true, Dedupe: true,
	}).
	StringsCSV("tag", func(s *oracleSearch) *[]string { return &s.Tags }, router.CSVOptions{
		Trim: true, Dedupe: true,
	}).
	Transform(func(s oracleSearch) oracleSearch {
		if s.Archived {
			s.Tab = "activity"
		}
		return s
	}).
	WithWriterOptions(router.QueryWriterOptions{PreserveOrder: true, SafeChars: ","})

type scInput struct {
	FromRaw bool
	State   oracleSearch
	Raw     map[string][]string
}

func decodeSCInputs(b *oracle.ByteStream) []scInput {
	n := b.Len(1, 8)
	out := make([]scInput, n)
	queries := []string{"all", "  ALL ", "  MyGo  ", "", "Search & Filter"}
	tabs := []string{"overview", "comments", "activity", "invalid", ""}
	csvTokens := []string{"", " b , a , b ", "go,wasm", " , , ", "ui,db,ui"}

	for i := range out {
		if b.Bool() {
			raw := make(map[string][]string)
			if b.Bool() {
				raw["q"] = []string{oracle.Pick(b, queries...)}
			}
			if b.Bool() {
				raw["tab"] = []string{oracle.Pick(b, tabs...)}
			}
			if b.Bool() {
				raw["limit"] = []string{oracle.Pick(b, "-5", "0", "10", "42", "999", "nan", "")}
			}
			if b.Bool() {
				raw["arch"] = []string{oracle.Pick(b, "true", "1", "YES", "false", "0", "NO", "junk")}
			}
			if b.Bool() {
				raw["filter"] = []string{oracle.Pick(b, csvTokens...), oracle.Pick(b, csvTokens...)}
			}
			if b.Bool() {
				raw["tag"] = []string{oracle.Pick(b, csvTokens...)}
			}
			out[i] = scInput{FromRaw: true, Raw: raw}
			continue
		}
		var tags []string
		for range b.IntRange(0, 3) {
			tags = append(tags, oracle.Pick(b, "go", " ui ", "", "go", "a,b"))
		}
		out[i] = scInput{
			State: oracleSearch{
				Query:    oracle.Pick(b, queries...),
				Tab:      oracle.Pick(b, tabs...),
				Limit:    b.IntRange(-20, 150),
				Archived: b.Bool(),
				Filter:   oracle.Pick(b, csvTokens...),
				Tags:     tags,
			},
		}
	}
	return out
}

func canonicalizeOracleSearch(in scInput) oracleSearch {
	var s oracleSearch
	normCSV := func(vals []string, sortItems bool) []string {
		var items []string
		for _, raw := range vals {
			for item := range strings.SplitSeq(raw, ",") {
				item = strings.TrimSpace(item)
				if item != "" && !slices.Contains(items, item) {
					items = append(items, item)
				}
			}
		}
		if len(items) == 0 {
			return nil
		}
		if sortItems {
			slices.Sort(items)
		}
		return items
	}
	if in.FromRaw {
		first := func(k, def string) string {
			if vs := in.Raw[k]; len(vs) > 0 {
				return vs[0]
			}
			return def
		}
		s.Query = strings.ToLower(strings.TrimSpace(first("q", "all")))
		tab := first("tab", "overview")
		if tab != "overview" && tab != "comments" && tab != "activity" {
			tab = "overview"
		}
		s.Tab = tab
		lim := 10
		if rawLim := first("limit", ""); rawLim != "" {
			if parsed, err := strconv.Atoi(rawLim); err == nil {
				lim = parsed
			}
		}
		s.Limit = max(1, min(100, lim))
		switch strings.ToLower(first("arch", "")) {
		case "1", "true", "t", "yes":
			s.Archived = true
		default:
			s.Archived = false
		}
		s.Filter = strings.Join(normCSV(in.Raw["filter"], true), ",")
		s.Tags = normCSV(in.Raw["tag"], false)
	} else {
		s = in.State
		if s.Archived {
			s.Tab = "activity"
		}
		s.Query = strings.ToLower(strings.TrimSpace(s.Query))
		if s.Tab != "comments" && s.Tab != "activity" {
			s.Tab = "overview"
		}
		s.Limit = max(1, min(100, s.Limit))
		if s.Filter != "" {
			s.Filter = strings.Join(normCSV([]string{s.Filter}, true), ",")
		}
		s.Tags = normCSV(s.Tags, false)
	}
	if s.Archived {
		s.Tab = "activity"
	}
	return s
}

type scObs struct {
	Encoded   string
	ReEncoded string
	Decoded   oracleSearch
	IsDefault bool
}

func formatOracleSearch(s oracleSearch) string {
	return fmt.Sprintf("{Query:%q Tab:%q Limit:%d Archived:%v Filter:%q Tags:[%s]}",
		s.Query, s.Tab, s.Limit, s.Archived, s.Filter, strings.Join(s.Tags, ","))
}

func equalOracleSearch(a, b oracleSearch) bool {
	return a.Query == b.Query && a.Tab == b.Tab && a.Limit == b.Limit &&
		a.Archived == b.Archived && a.Filter == b.Filter && slices.Equal(a.Tags, b.Tags)
}

func propSearchCodec() oracle.Property[scInput, scObs, oracleSearch] {
	const lawID = "search-codec-canonical-roundtrip"
	defaultCanonical := oracleSearch{Query: "all", Tab: "overview", Limit: 10}
	return oracle.Property[scInput, scObs, oracleSearch]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "For every typed struct or raw query map, SearchCodec normalizes, clamps, transforms, omits default fields to an empty string, and round-trips idempotently under EncodeQuery -> Decode.",
			Authority: "router/search.go SearchCodec GoDoc",
		},
		Owns:       []string{"router/search.go#Search", "router/search.go#SearchCodec.EncodeQuery", "router/search.go#SearchCodec.Transform"},
		Decode:     decodeSCInputs,
		DigestObs:  func(o scObs) string { return o.Encoded + "|" + o.ReEncoded + "|" + formatOracleSearch(o.Decoded) },
		FixedSeeds: []uint64{0x52B1, 0x52B2},
		Runs:       100,
		States:     []string{"all-defaults-omitted", "archived-transform-overrides-tab", "raw-multi-csv-normalized"},
		Constructed: []oracle.Constructed[scInput]{
			{
				Name:   "default-equivalent-struct",
				Enters: []string{"all-defaults-omitted"},
				Build: func(_ []scInput) []scInput {
					return []scInput{{State: oracleSearch{Query: "  ALL ", Tab: "invalid", Limit: 10, Filter: " , "}}}
				},
			},
			{
				Name:   "archived-forces-activity-and-raw-csv",
				Enters: []string{"archived-transform-overrides-tab", "raw-multi-csv-normalized"},
				Build: func(_ []scInput) []scInput {
					return []scInput{
						{State: oracleSearch{Query: "notes", Tab: "comments", Limit: 200, Archived: true, Tags: []string{" b,a ", "b"}}},
						{FromRaw: true, Raw: map[string][]string{"filter": {" z,a ", "m,a"}, "arch": {"YES"}, "tab": {"comments"}}},
					}
				},
			},
		},
		Model: func(ops []scInput) []oracleSearch {
			out := make([]oracleSearch, len(ops))
			for i, op := range ops {
				out[i] = canonicalizeOracleSearch(op)
			}
			return out
		},
		Reached: func(ops []scInput, _ []oracle.Record[scObs], exp []oracleSearch) []string {
			var st []string
			for i, e := range exp {
				if equalOracleSearch(e, defaultCanonical) {
					st = append(st, "all-defaults-omitted")
				}
				if e.Archived && e.Tab == "activity" {
					st = append(st, "archived-transform-overrides-tab")
				}
				if ops[i].FromRaw && len(ops[i].Raw["filter"]) > 1 {
					st = append(st, "raw-multi-csv-normalized")
				}
			}
			return st
		},
		Driver: func(_ *oracle.Env, ops []scInput, observe func(int, string, scObs)) {
			if err := oracleSearchCodec.Err(); err != nil {
				panic(err)
			}
			for i, op := range ops {
				var enc string
				var dec oracleSearch
				if op.FromRaw {
					dec = oracleSearchCodec.Decode(router.NewQueryReader(url.Values(op.Raw)))
					enc = oracleSearchCodec.EncodeQuery(dec)
				} else {
					enc = oracleSearchCodec.EncodeQuery(op.State)
					parsed, err := url.ParseQuery(enc)
					if err != nil {
						panic(err)
					}
					dec = oracleSearchCodec.Decode(router.NewQueryReader(parsed))
				}
				reEnc := oracleSearchCodec.EncodeQuery(dec)
				observe(i, "roundtrip", scObs{
					Encoded:   enc,
					ReEncoded: reEnc,
					Decoded:   dec,
					IsDefault: oracleSearchCodec.Equal(dec, defaultCanonical),
				})
			}
		},
		Check: func(_ []scInput, trace []oracle.Record[scObs], exp []oracleSearch) oracle.Verdict {
			for _, rec := range trace {
				got, want := rec.Value, exp[rec.Step]
				if v := oracle.DiffersFunc(rec.Step, "decoded", lawID, got.Decoded, want, equalOracleSearch, formatOracleSearch); !v.Pass {
					return v
				}
				if !oracleSearchCodec.Equal(got.Decoded, want) {
					return oracle.Violate(rec.Step, "codec-equal", lawID, "codec.Equal disagreed with structural equality")
				}
				if v := oracle.Differs(rec.Step, "idempotent-encode", lawID, got.ReEncoded, got.Encoded, strconv.Quote); !v.Pass {
					return v
				}
				if equalOracleSearch(want, defaultCanonical) && got.Encoded != "" {
					return oracle.Violate(rec.Step, "default-omission", lawID, "expected empty query for defaults, got "+strconv.Quote(got.Encoded))
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[scInput, scObs]{{
			Name:            "non-empty-default-query-rejected",
			ConstructedName: "default-equivalent-struct",
			Corrupt: func(_ []scInput, trace []oracle.Record[scObs]) ([]oracle.Record[scObs], bool) {
				trace[0].Value.Encoded = "limit=10"
				trace[0].Value.ReEncoded = "limit=10"
				return trace, true
			},
		}},
	}
}

func TestOracleRouterSearchCodec(t *testing.T) {
	prop := propSearchCodec()
	prop.RunTest(t)
}

func FuzzOracleRouterSearchCodec(f *testing.F) {
	prop := propSearchCodec()
	prop.RunFuzz(f)
}

// =============================================================================
// L-ROUTER-3: Navigator Phase, Guards, Redirect Budget, Blocker & KeepAlive LRU
// =============================================================================

type navOpKind uint8

const (
	navPushNote navOpKind = iota
	navReplaceNote
	navPushHome
	navPushGuardAllow
	navPushGuardDeny
	navPushGuardRedirect
	navPushLoop9
	navAsyncGuardSuperseded
	navBack
	navForward
	navSetDirty
	navBlockerProceed
	navBlockerReset
	navUpdateTag
)

var navOpNames = [...]string{
	"navPushNote", "navReplaceNote", "navPushHome",
	"navPushGuardAllow", "navPushGuardDeny", "navPushGuardRedirect", "navPushLoop9",
	"navAsyncGuardSuperseded", "navBack", "navForward",
	"navSetDirty", "navBlockerProceed", "navBlockerReset", "navUpdateTag",
}

type navOp struct {
	Kind navOpKind
	ID   int // note ID in 1..4
	Tag  string
	Flag bool
}

func decodeNavOps(b *oracle.ByteStream) []navOp {
	n := b.Len(1, 16)
	out := make([]navOp, n)
	tags := []string{"", "alpha", "beta"}
	for i := range out {
		out[i] = navOp{
			Kind: navOpKind(b.IntRange(0, int(navUpdateTag))),
			ID:   b.IntRange(1, 4),
			Tag:  oracle.Pick(b, tags...),
			Flag: b.Bool(),
		}
	}
	return out
}

func formatNavOp(op navOp) string {
	return fmt.Sprintf("{Kind: %s, ID: %d, Tag: %q, Flag: %v}", navOpNames[op.Kind], op.ID, op.Tag, op.Flag)
}

type navObs struct {
	Location           string
	Phase              router.NavPhase
	ErrKind            string
	Blocked            bool
	HiddenCached       int
	LastGuardIsReplace bool
	InactiveRecomput   int
	ActiveBalanceErr   bool
}

func digestNavObs(o navObs) string {
	return fmt.Sprintf("%s|%s|%s|%v|%d|%v|%d|%v",
		o.Location, o.Phase, o.ErrKind, o.Blocked, o.HiddenCached, o.LastGuardIsReplace, o.InactiveRecomput, o.ActiveBalanceErr)
}

type navExpect struct {
	Location           string
	Phase              router.NavPhase
	ErrKind            string
	Blocked            bool
	LastGuardIsReplace bool
}

func noteLoc(id int, tag string) string {
	base := "/notes/" + strconv.Itoa(id)
	if tag != "" {
		return base + "?t=" + tag
	}
	return base
}

func pathOnly(loc string) string {
	if q := strings.IndexByte(loc, '?'); q >= 0 {
		return loc[:q]
	}
	return loc
}

func modelNavigator(ops []navOp) []navExpect {
	type pending struct {
		loc       string
		isReplace bool
		isGo      bool
		delta     int
	}
	history := []string{"/"}
	at := 0
	lastGuardReplace := false
	dirty := false
	guardMode := "allow"
	lastErr := ""
	var held *pending

	commit := func(loc string, isReplace, isGo bool, delta int) {
		if isGo {
			at += delta
		} else if isReplace {
			history[at] = loc
		} else {
			history = append(history[:at+1], loc)
			at = len(history) - 1
		}
	}

	var evaluate func(p pending, redirects int, approved map[string]bool)
	evaluate = func(p pending, redirects int, approved map[string]bool) {
		cur := history[at]
		if !p.isGo && p.loc == cur {
			held = nil
			return
		}
		held = nil
		if redirects > 8 {
			lastErr = "redirects"
			return
		}
		if !approved[p.loc] {
			lastGuardReplace = p.isReplace && !p.isGo
		}
		if dirty && pathOnly(cur) != pathOnly(p.loc) && !approved[p.loc] {
			cp := p
			held = &cp
			return
		}
		lastErr = ""
		switch pathOnly(p.loc) {
		case "/loop":
			evaluate(pending{loc: "/loop", isReplace: p.isReplace && !p.isGo}, redirects+1, nil)
		case "/guarded":
			switch guardMode {
			case "deny":
				lastErr = "denied"
			case "redirect":
				evaluate(pending{loc: "/notes/99", isReplace: p.isReplace && !p.isGo}, redirects+1, nil)
			default:
				commit(p.loc, p.isReplace, p.isGo, p.delta)
			}
		default:
			commit(p.loc, p.isReplace, p.isGo, p.delta)
		}
	}

	out := make([]navExpect, len(ops))
	for i, op := range ops {
		switch op.Kind {
		case navPushNote:
			evaluate(pending{loc: noteLoc(op.ID, op.Tag)}, 0, nil)
		case navReplaceNote:
			evaluate(pending{loc: noteLoc(op.ID, op.Tag), isReplace: true}, 0, nil)
		case navPushHome:
			evaluate(pending{loc: "/"}, 0, nil)
		case navPushGuardAllow:
			guardMode = "allow"
			evaluate(pending{loc: "/guarded"}, 0, nil)
		case navPushGuardDeny:
			guardMode = "deny"
			evaluate(pending{loc: "/guarded"}, 0, nil)
		case navPushGuardRedirect:
			guardMode = "redirect"
			evaluate(pending{loc: "/guarded"}, 0, nil)
		case navPushLoop9:
			evaluate(pending{loc: "/loop"}, 0, nil)
		case navAsyncGuardSuperseded:
			lastGuardReplace = false
			if dirty {
				held = &pending{loc: "/async"}
			} else {
				held = nil
				lastErr = ""
			}
			evaluate(pending{loc: noteLoc(op.ID, op.Tag)}, 0, nil)
		case navBack:
			if at > 0 {
				evaluate(pending{loc: history[at-1], isGo: true, delta: -1}, 0, nil)
			}
		case navForward:
			if at+1 < len(history) {
				evaluate(pending{loc: history[at+1], isGo: true, delta: 1}, 0, nil)
			}
		case navSetDirty:
			dirty = op.Flag
		case navBlockerProceed:
			if held != nil {
				p := *held
				held = nil
				evaluate(p, 0, map[string]bool{p.loc: true})
			}
		case navBlockerReset:
			if held != nil {
				held = nil
			}
		case navUpdateTag:
			cur := history[at]
			if strings.HasPrefix(cur, "/notes/") {
				idStr := strings.TrimPrefix(pathOnly(cur), "/notes/")
				if id, err := strconv.Atoi(idStr); err == nil {
					evaluate(pending{loc: noteLoc(id, op.Tag)}, 0, nil)
				}
			}
		}

		phase := router.NavIdle
		if held != nil {
			phase = router.NavBlocking
		}
		out[i] = navExpect{
			Location:           history[at],
			Phase:              phase,
			ErrKind:            lastErr,
			Blocked:            held != nil,
			LastGuardIsReplace: lastGuardReplace,
		}
	}
	return out
}

type simpleTagSearch struct {
	Tag string
}

var simpleTagCodec = router.Search[simpleTagSearch]().
	Str("t", func(s *simpleTagSearch) *string { return &s.Tag }, "")

func classifyNavErr(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, router.ErrTooManyRedirects):
		return "redirects"
	case errors.Is(err, router.ErrNavigationDenied):
		return "denied"
	default:
		return err.Error()
	}
}

func propNavigator() oracle.Property[navOp, navObs, navExpect] {
	const lawID = "navigator-guards-blockers-keepalive"
	return oracle.Property[navOp, navObs, navExpect]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "For every navigation, guard decision, redirect chain, leave blocker action, and KeepAlive page switch, Navigator commits locations and phases atomically, aborts redirect chains past 8 hops, cancels superseded async guards, freezes inactive page Search memos, and bounds cached hidden pages to WithMaxKeepAlive.",
			Authority: "router/nav.go & router/keepalive.go GoDoc",
		},
		Owns:       []string{"router/nav.go#Navigator", "router/keepalive.go#WithMaxKeepAlive"},
		Decode:     decodeNavOps,
		FormatOp:   formatNavOp,
		DigestObs:  digestNavObs,
		FixedSeeds: []uint64{0x53C1, 0x53C2},
		Runs:       45,
		States: []string{
			"redirect-limit-exceeded",
			"async-guard-superseded",
			"blocker-held-and-proceeded",
			"keepalive-evicted-past-limit",
		},
		Constructed: []oracle.Constructed[navOp]{
			{
				Name:   "redirect-loop-and-async-supersede",
				Enters: []string{"redirect-limit-exceeded", "async-guard-superseded"},
				Build: func(_ []navOp) []navOp {
					return []navOp{
						{Kind: navPushLoop9},
						{Kind: navAsyncGuardSuperseded, ID: 2, Tag: "alpha"},
					}
				},
			},
			{
				Name:   "blocker-and-keepalive-lru-cap",
				Enters: []string{"blocker-held-and-proceeded", "keepalive-evicted-past-limit"},
				Build: func(_ []navOp) []navOp {
					return []navOp{
						{Kind: navPushNote, ID: 1, Tag: "alpha"},
						{Kind: navPushNote, ID: 2, Tag: "beta"},
						{Kind: navPushNote, ID: 3, Tag: "alpha"},
						{Kind: navPushNote, ID: 4, Tag: "beta"},
						{Kind: navSetDirty, Flag: true},
						{Kind: navPushHome},
						{Kind: navBlockerProceed},
					}
				},
			},
		},
		Fixed: []oracle.Fixed[navOp]{
			{
				Name:   "repro_same-location-push-cancels-inflight-async-guard",
				Enters: []string{"async-guard-superseded"},
				Ops: []navOp{
					{Kind: navPushNote, ID: 1, Tag: ""},
					{Kind: navAsyncGuardSuperseded, ID: 1, Tag: ""},
				},
			},
		},
		Model: modelNavigator,
		Reached: func(ops []navOp, trace []oracle.Record[navObs], _ []navExpect) []string {
			var st []string
			sawBlock := false
			sawProceed := false
			distinctNotes := make(map[int]bool)
			for i, rec := range trace {
				if rec.Value.ErrKind == "redirects" {
					st = append(st, "redirect-limit-exceeded")
				}
				if ops[i].Kind == navAsyncGuardSuperseded {
					st = append(st, "async-guard-superseded")
				}
				if rec.Value.Blocked {
					sawBlock = true
				}
				if sawBlock && ops[i].Kind == navBlockerProceed && !rec.Value.Blocked {
					sawProceed = true
				}
				if strings.HasPrefix(rec.Value.Location, "/notes/") {
					id, _ := strconv.Atoi(strings.TrimPrefix(pathOnly(rec.Value.Location), "/notes/"))
					if id >= 1 && id <= 4 {
						distinctNotes[id] = true
					}
				}
			}
			if sawProceed {
				st = append(st, "blocker-held-and-proceeded")
			}
			if len(distinctNotes) >= 4 {
				st = append(st, "keepalive-evicted-past-limit")
			}
			return st
		},
		Driver: func(_ *oracle.Env, ops []navOp, observe func(int, string, navObs)) {
			guardMode := "allow"
			dirty := false
			lastGuardReplace := false
			asyncStarted := make(chan struct{}, 1)
			asyncCanceled := make(chan struct{}, 1)

			home := router.Route("home", router.Path[router.NoParams]())
			note := router.RouteWithSearch("note", router.IntPath("/notes/:id"), simpleTagCodec)
			guarded := router.Route("guarded", router.Path[router.NoParams]().Lit("guarded")).
				WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
					switch guardMode {
					case "deny":
						return router.Deny(nil)
					case "redirect":
						return router.Redirect(note.To(99))
					default:
						return router.Allow()
					}
				})
			var loopRoute *router.RouteDef[router.NoParams, router.NoSearch]
			loopBase := router.Route("loop", router.Path[router.NoParams]().Lit("loop"))
			loopRoute = loopBase.WithGuard(func(context.Context, *router.GuardContext) router.GuardResult {
				return router.Redirect(loopRoute.Target())
			})
			asyncRoute := router.Route("async", router.Path[router.NoParams]().Lit("async")).
				WithAsyncGuard(func(ctx context.Context, _ *router.GuardContext) router.GuardResult {
					select {
					case asyncStarted <- struct{}{}:
					default:
					}
					<-ctx.Done()
					select {
					case asyncCanceled <- struct{}{}:
					default:
					}
					return router.Allow()
				})

			type pageTrack struct {
				mounted       bool
				active        bool
				balance       int // OnActivated increments, OnDeactivated decrements
				inactiveReads int
				rc            *router.Context[int, simpleTagSearch]
			}
			tracks := make(map[int]*pageTrack)
			var blockers []*router.Blocker
			activeNoteRC := func() *router.Context[int, simpleTagSearch] {
				for _, tr := range tracks {
					if tr.mounted && tr.rc != nil && tr.rc.Active().Peek() {
						return tr.rc
					}
				}
				return nil
			}
			bindBlocker := func(rc router.PageContext) {
				b := router.UseBlocker(rc, func(tx router.Transition) bool {
					lastGuardReplace = tx.IsReplace
					return dirty && tx.FromPath != tx.ToPath
				})
				blockers = append(blockers, b)
				ui.OnCleanup(func() {
					if idx := slices.Index(blockers, b); idx >= 0 {
						blockers = slices.Delete(blockers, idx, idx+1)
					}
				})
			}

			var nav *router.Navigator
			myPath := func(id int) string { return fmt.Sprintf("/notes/%d", id) }
			tree, err := router.NewTree(
				router.Node(home, func(rc *plainContext) {
					bindBlocker(rc)
					ui.Text("home")
				}),
				router.Node(note, func(rc *router.Context[int, simpleTagSearch]) {
					bindBlocker(rc)
					tr := &pageTrack{mounted: true, active: true, balance: 1, rc: rc}
					tracks[rc.Params] = tr
					rc.OnActivated(func() {
						tr.active = true
						tr.balance++
					})
					rc.OnDeactivated(func() {
						tr.active = false
						tr.balance--
					})
					ui.OnCleanup(func() {
						tr.mounted = false
					})
					sel := rc.Select(func(s simpleTagSearch) string {
						if !tr.rc.Active().Peek() && (nav == nil || pathOnly(nav.Location()) != myPath(rc.Params)) {
							tr.inactiveReads++
						}
						return s.Tag
					})
					ui.Text(func() string { return fmt.Sprintf("note-%d-%s", rc.Params, sel.Get()) })
				}),
				router.Node(guarded, func(rc *plainContext) {
					bindBlocker(rc)
					ui.Text("guarded")
				}),
				router.Node(loopRoute, func(*plainContext) { ui.Text("loop") }),
				router.Node(asyncRoute, func(*plainContext) { ui.Text("async") }),
			)
			if err != nil {
				panic(err)
			}

			nav = router.NewNavigator(tree, router.WithMaxKeepAlive(2))
			tt := ui.NewTester(func() { nav.View() }, 320, 200)
			defer func() {
				nav.Close()
				if got := tt.OwnedWrites(); len(got) > 0 {
					panic(fmt.Sprintf("unexpected OwnedWrites: %v", got))
				}
				if got := tt.Untracked(); len(got) > 0 {
					panic(fmt.Sprintf("unexpected Untracked: %v", got))
				}
				if got := tt.StaticEffects(); len(got) > 0 {
					panic(fmt.Sprintf("unexpected StaticEffects: %v", got))
				}
			}()

			activeBlocker := func() *router.Blocker {
				for _, b := range blockers {
					if b.BlockedReader().Peek() {
						return b
					}
				}
				return nil
			}

			for i, op := range ops {
				switch op.Kind {
				case navPushNote:
					nav.Push(note.To(op.ID, router.WithSearch(simpleTagSearch{Tag: op.Tag})))
				case navReplaceNote:
					nav.Replace(note.To(op.ID, router.WithSearch(simpleTagSearch{Tag: op.Tag})))
				case navPushHome:
					nav.Push(home.Target())
				case navPushGuardAllow:
					guardMode = "allow"
					nav.Push(guarded.Target())
				case navPushGuardDeny:
					guardMode = "deny"
					nav.Push(guarded.Target())
				case navPushGuardRedirect:
					guardMode = "redirect"
					nav.Push(guarded.Target())
				case navPushLoop9:
					nav.Push(loopRoute.Target())
				case navAsyncGuardSuperseded:
					for len(asyncStarted) > 0 {
						<-asyncStarted
					}
					for len(asyncCanceled) > 0 {
						<-asyncCanceled
					}
					nav.Push(asyncRoute.Target())
					if nav.Phase() == router.NavCheckingGuards {
						<-asyncStarted
					}
					nav.Push(note.To(op.ID, router.WithSearch(simpleTagSearch{Tag: op.Tag})))
					if nav.Phase() != router.NavBlocking {
						// If async guard had started, canceling it via superseding navigation unblocks ctx.Done().
						select {
						case <-asyncCanceled:
						default:
							runtime.Gosched()
						}
					}
				case navBack:
					nav.Back()
				case navForward:
					nav.Forward()
				case navSetDirty:
					dirty = op.Flag
				case navBlockerProceed:
					if b := activeBlocker(); b != nil {
						b.Proceed()
					}
				case navBlockerReset:
					if b := activeBlocker(); b != nil {
						b.Reset()
					}
				case navUpdateTag:
					if rc := activeNoteRC(); rc != nil {
						rc.UpdateSearch(func(s *simpleTagSearch) { s.Tag = op.Tag })
					}
				}
				tt.Advance(250 * time.Millisecond)

				hiddenCached := 0
				inactiveReads := 0
				balanceErr := false
				for _, tr := range tracks {
					inactiveReads += tr.inactiveReads
					if tr.mounted && !tr.rc.Active().Peek() {
						hiddenCached++
					}
					wantBal := 0
					if tr.mounted && tr.rc.Active().Peek() {
						wantBal = 1
					}
					if tr.mounted && tr.balance != wantBal {
						balanceErr = true
					}
				}
				observe(i, "nav", navObs{
					Location:           nav.Location(),
					Phase:              nav.Phase(),
					ErrKind:            classifyNavErr(nav.LastError()),
					Blocked:            activeBlocker() != nil,
					HiddenCached:       hiddenCached,
					LastGuardIsReplace: lastGuardReplace,
					InactiveRecomput:   inactiveReads,
					ActiveBalanceErr:   balanceErr,
				})
			}
		},
		Check: func(_ []navOp, trace []oracle.Record[navObs], exp []navExpect) oracle.Verdict {
			for _, rec := range trace {
				got, want := rec.Value, exp[rec.Step]
				if v := oracle.Differs(rec.Step, "location", lawID, got.Location, want.Location, strconv.Quote); !v.Pass {
					return v
				}
				if v := oracle.Differs(rec.Step, "phase", lawID, got.Phase, want.Phase, router.NavPhase.String); !v.Pass {
					return v
				}
				if v := oracle.Differs(rec.Step, "error", lawID, got.ErrKind, want.ErrKind, strconv.Quote); !v.Pass {
					return v
				}
				if v := oracle.Differs(rec.Step, "blocked", lawID, got.Blocked, want.Blocked, strconv.FormatBool); !v.Pass {
					return v
				}
				if got.HiddenCached > 2 {
					return oracle.Violate(rec.Step, "keepalive-cap", lawID, fmt.Sprintf("hidden cached pages=%d exceeds MaxKeepAlive(2)", got.HiddenCached))
				}
				if v := oracle.Differs(rec.Step, "guard-is-replace", lawID, got.LastGuardIsReplace, want.LastGuardIsReplace, strconv.FormatBool); !v.Pass {
					return v
				}
				if got.InactiveRecomput > 0 {
					return oracle.Violate(rec.Step, "inactive-search-frozen", lawID, "inactive KeepAlive page recomputed Search memo")
				}
				if got.ActiveBalanceErr {
					return oracle.Violate(rec.Step, "activity-hook-balance", lawID, "OnActivated/OnDeactivated balance mismatch with Active()")
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[navOp, navObs]{{
			Name:            "keepalive-cap-overflow-rejected",
			ConstructedName: "blocker-and-keepalive-lru-cap",
			Corrupt: func(_ []navOp, trace []oracle.Record[navObs]) ([]oracle.Record[navObs], bool) {
				trace[len(trace)-1].Value.HiddenCached = 3
				return trace, true
			},
		}},
	}
}

func TestOracleRouterNavigator(t *testing.T) {
	prop := propNavigator()
	prop.RunTest(t)
}

func FuzzOracleRouterNavigator(f *testing.F) {
	prop := propNavigator()
	prop.RunFuzz(f)
}
