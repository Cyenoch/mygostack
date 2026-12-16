// Selection oracles verifying reconciliation with external ui.Set writes,
// zero-key focus disambiguation with multi-owner BindFocus/DynamicOn lifecycles,
// and Shift-range anchor span isolation across disabled items.
//
//   sel.Sync([]int{0, 1, 2}); sel.Focus(0) // -> Focused() == (0, true)
//   sel.ClearFocus()                       // -> Focused() == (0, false), BindFocus(-1).Get() == -1
//   sel.Click(0, 0); sel.Click(4, Cmd); sel.Click(2, Cmd|Shift) // -> preserves disjoint key 4
package selection_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Cyenoch/mygostack/internal/oracle"
	"github.com/Cyenoch/mygostack/selection"
	"github.com/egoist/mygo/ui"
)

// =============================================================================
// L-SEL-1: List Reconciliation, Modes, PrunePolicy & External Set() Equivalence
// =============================================================================

type selRecKind uint8

const (
	srSync selRecKind = iota
	srReset
	srSelect
	srReplace
	srDeselect
	srSelectOnly
	srToggle
	srSelectAll
	srToggleAll
	srClear
	srExtSetAdd
	srExtSetDel
	srExtSetClear
)

var srKindNames = [...]string{
	"srSync", "srReset", "srSelect", "srReplace", "srDeselect",
	"srSelectOnly", "srToggle", "srSelectAll", "srToggleAll", "srClear",
	"srExtSetAdd", "srExtSetDel", "srExtSetClear",
}

type selRecOp struct {
	CfgMask  uint8 // read from ops[0]: Mode(0..2), Prune(bit2), DisallowEmpty(bit3)
	Kind     selRecKind
	Keys     []int
	DisMask  uint8
	KeyA     int
	KeyB     int
}

func decodeSelRecOps(b *oracle.ByteStream) []selRecOp {
	n := b.Len(1, 18)
	cfg := b.Byte()
	out := make([]selRecOp, n)
	for i := range out {
		m := b.IntRange(0, 5)
		keys := make([]int, m)
		for j := range keys {
			keys[j] = b.IntRange(0, 5)
		}
		out[i] = selRecOp{
			CfgMask: cfg,
			Kind:    selRecKind(b.IntRange(0, int(srExtSetClear))),
			Keys:    keys,
			DisMask: b.Byte() & 0x3f,
			KeyA:    b.IntRange(0, 6), // 6 is an off-list key
			KeyB:    b.IntRange(0, 6),
		}
	}
	return out
}

func formatSelRecOp(op selRecOp) string {
	var ks []string
	for _, k := range op.Keys {
		ks = append(ks, strconv.Itoa(k))
	}
	return fmt.Sprintf("{CfgMask: %d, Kind: %s, Keys: []int{%s}, DisMask: %d, KeyA: %d, KeyB: %d}",
		op.CfgMask, srKindNames[op.Kind], strings.Join(ks, ","), op.DisMask, op.KeyA, op.KeyB)
}

type selRecObs struct {
	InOrder  []int
	Count    int
	VisCount int
	Check    selection.CheckState
}

func formatSelRecObs(o selRecObs) string {
	var ks []string
	for _, k := range o.InOrder {
		ks = append(ks, strconv.Itoa(k))
	}
	return fmt.Sprintf("{InOrder:[%s] Count:%d Vis:%d Check:%s}",
		strings.Join(ks, ","), o.Count, o.VisCount, o.Check)
}

func decodeSelOpts(mask uint8) selection.Options {
	mode := selection.Mode(mask % 3)
	prune := selection.PruneMissing
	if (mask & 4) != 0 {
		prune = selection.KeepMissing
	}
	disallow := (mask & 8) != 0
	return selection.Options{
		Mode:          mode,
		Prune:         prune,
		DisallowEmpty: disallow,
	}
}

func modelSelRec(ops []selRecOp) []selRecObs {
	var opts selection.Options
	if len(ops) > 0 {
		opts = decodeSelOpts(ops[0].CfgMask)
	}
	type row struct {
		k   int
		dis bool
	}
	var list []row
	sel := make(map[int]bool)
	hasFocus := false
	focusKey := 0

	indexOf := func(k int) int {
		for i, r := range list {
			if r.k == k {
				return i
			}
		}
		return -1
	}
	isVisEnabled := func(k int) bool {
		idx := indexOf(k)
		return idx >= 0 && !list[idx].dis
	}
	visTotal := func() int {
		c := 0
		for _, r := range list {
			if !r.dis {
				c++
			}
		}
		return c
	}
	visSelCount := func() int {
		c := 0
		for _, r := range list {
			if !r.dis && sel[r.k] {
				c++
			}
		}
		return c
	}
	firstEnabled := func() (int, bool) {
		for _, r := range list {
			if !r.dis {
				return r.k, true
			}
		}
		return 0, false
	}
	nearestEnabled := func(from int) (int, bool) {
		n := len(list)
		if n == 0 {
			return 0, false
		}
		from = max(0, min(from, n-1))
		for d := 0; from+d < n || from-d >= 0; d++ {
			if j := from + d; j < n && !list[j].dis {
				return list[j].k, true
			}
			if j := from - d; d > 0 && j >= 0 && !list[j].dis {
				return list[j].k, true
			}
		}
		return 0, false
	}
	reconcileList := func(rawKeys []int, disMask uint8, reset bool) {
		prevFocusIdx := -1
		if hasFocus {
			prevFocusIdx = indexOf(focusKey)
		}
		if reset {
			clear(sel)
			hasFocus = false
			prevFocusIdx = -1
		}
		seen := make(map[int]bool)
		list = list[:0]
		for _, k := range rawKeys {
			if seen[k] {
				continue
			}
			seen[k] = true
			dis := !reset && (disMask&(1<<uint(k%6))) != 0
			list = append(list, row{k: k, dis: dis})
		}
		if opts.Mode == selection.None {
			clear(sel)
		} else if len(sel) > 0 {
			for k := range sel {
				idx := indexOf(k)
				if idx < 0 {
					if opts.Prune == selection.PruneMissing {
						delete(sel, k)
					}
				} else if list[idx].dis {
					delete(sel, k)
				}
			}
			if opts.Mode == selection.Single && len(sel) > 1 {
				keep := 0
				picked := false
				if hasFocus && isVisEnabled(focusKey) && sel[focusKey] {
					keep, picked = focusKey, true
				}
				if !picked {
					for _, r := range list {
						if !r.dis && sel[r.k] {
							keep, picked = r.k, true
							break
						}
					}
				}
				if !picked {
					for k := range sel {
						keep = k
						break
					}
				}
				clear(sel)
				sel[keep] = true
			}
		}
		if hasFocus {
			if !isVisEnabled(focusKey) {
				if visTotal() == 0 {
					hasFocus = false
				} else if nk, ok := nearestEnabled(prevFocusIdx); ok {
					focusKey = nk
				} else {
					hasFocus = false
				}
			}
		}
		if opts.DisallowEmpty && opts.Mode != selection.None && visTotal() > 0 && visSelCount() == 0 {
			pick := 0
			ok := false
			if hasFocus && isVisEnabled(focusKey) {
				pick, ok = focusKey, true
			} else {
				pick, ok = firstEnabled()
			}
			if ok {
				if opts.Mode == selection.Single {
					clear(sel)
				}
				sel[pick] = true
			}
		}
	}
	doClear := func() {
		if opts.Mode == selection.None {
			clear(sel)
			return
		}
		if opts.DisallowEmpty && visTotal() > 0 {
			vs := visSelCount()
			if vs == 1 && len(sel) == 1 {
				return
			}
			var keep int
			ok := false
			if hasFocus && isVisEnabled(focusKey) && (vs == 0 || sel[focusKey]) {
				keep, ok = focusKey, true
			} else if vs > 0 {
				for _, r := range list {
					if !r.dis && sel[r.k] {
						keep, ok = r.k, true
						break
					}
				}
			} else {
				keep, ok = firstEnabled()
			}
			if ok {
				clear(sel)
				sel[keep] = true
				return
			}
		}
		clear(sel)
	}

	out := make([]selRecObs, len(ops))
	for i, op := range ops {
		switch op.Kind {
		case srSync:
			reconcileList(op.Keys, op.DisMask, false)
		case srReset:
			reconcileList(op.Keys, 0, true)
		case srSelectOnly:
			if isVisEnabled(op.KeyA) {
				if opts.Mode != selection.None {
					clear(sel)
					sel[op.KeyA] = true
				}
				focusKey, hasFocus = op.KeyA, true
			}
		case srToggle:
			if isVisEnabled(op.KeyA) {
				if opts.Mode == selection.Single {
					if sel[op.KeyA] {
						if !opts.DisallowEmpty {
							delete(sel, op.KeyA)
						}
					} else {
						clear(sel)
						sel[op.KeyA] = true
					}
				} else if opts.Mode == selection.Multiple {
					if sel[op.KeyA] {
						if !opts.DisallowEmpty || visSelCount() > 1 {
							delete(sel, op.KeyA)
						}
					} else {
						sel[op.KeyA] = true
					}
				}
				focusKey, hasFocus = op.KeyA, true
			}
		case srSelect:
			if opts.Mode == selection.Single {
				last, ok := 0, false
				for _, k := range []int{op.KeyA, op.KeyB} {
					if isVisEnabled(k) {
						last, ok = k, true
					}
				}
				if ok {
					clear(sel)
					sel[last] = true
					focusKey, hasFocus = last, true
				}
			} else if opts.Mode == selection.Multiple {
				for _, k := range []int{op.KeyA, op.KeyB} {
					if isVisEnabled(k) {
						sel[k] = true
					}
				}
			}
		case srReplace:
			if opts.Mode != selection.None {
				var valid []int
				for _, k := range []int{op.KeyA, op.KeyB} {
					if isVisEnabled(k) {
						valid = append(valid, k)
						if opts.Mode == selection.Single {
							break
						}
					}
				}
				if len(valid) == 0 {
					doClear()
				} else {
					clear(sel)
					for _, k := range valid {
						sel[k] = true
					}
				}
			}
		case srDeselect:
			if opts.Mode != selection.None && len(sel) > 0 {
				if op.KeyA == op.KeyB {
					if sel[op.KeyA] && (!opts.DisallowEmpty || !isVisEnabled(op.KeyA) || visSelCount() > 1) {
						delete(sel, op.KeyA)
					}
				} else {
					vs := visSelCount()
					for _, k := range []int{op.KeyA, op.KeyB} {
						if !sel[k] {
							continue
						}
						if opts.DisallowEmpty && isVisEnabled(k) {
							if vs <= 1 {
								continue
							}
							vs--
						}
						delete(sel, k)
					}
				}
			}
		case srSelectAll:
			if opts.Mode == selection.Multiple && visTotal() > 0 {
				if opts.Prune != selection.KeepMissing {
					clear(sel)
				} else {
					for k := range sel {
						if indexOf(k) >= 0 {
							delete(sel, k)
						}
					}
				}
				for _, r := range list {
					if !r.dis {
						sel[r.k] = true
					}
				}
			}
		case srToggleAll:
			if opts.Mode == selection.Multiple && visTotal() > 0 {
				vt := visTotal()
				if visSelCount() < vt {
					if opts.Prune != selection.KeepMissing {
						clear(sel)
					} else {
						for k := range sel {
							if indexOf(k) >= 0 {
								delete(sel, k)
							}
						}
					}
					for _, r := range list {
						if !r.dis {
							sel[r.k] = true
						}
					}
				} else {
					next := make(map[int]bool)
					if opts.Prune == selection.KeepMissing {
						for k := range sel {
							if indexOf(k) < 0 {
								next[k] = true
							}
						}
					}
					if opts.DisallowEmpty {
						if hasFocus && isVisEnabled(focusKey) {
							next[focusKey] = true
						} else if fk, ok := firstEnabled(); ok {
							next[fk] = true
						}
					}
					sel = next
				}
			}
		case srClear:
			doClear()
		case srExtSetAdd:
			if opts.Mode == selection.Single {
				clear(sel)
			}
			sel[op.KeyA] = true
		case srExtSetDel:
			delete(sel, op.KeyA)
		case srExtSetClear:
			clear(sel)
		}

		var inOrder []int
		for _, r := range list {
			if !r.dis && sel[r.k] {
				inOrder = append(inOrder, r.k)
			}
		}
		vt := visTotal()
		vs := len(inOrder)
		cs := selection.Unchecked
		if vt > 0 && vs > 0 {
			if vs >= vt {
				cs = selection.Checked
			} else {
				cs = selection.Indeterminate
			}
		}
		out[i] = selRecObs{
			InOrder:  inOrder,
			Count:    len(sel),
			VisCount: vs,
			Check:    cs,
		}
	}
	return out
}

func equalSelRecObs(a, b selRecObs) bool {
	return slices.Equal(a.InOrder, b.InOrder) && a.Count == b.Count && a.VisCount == b.VisCount && a.Check == b.Check
}

func propSelectionReconcile() oracle.Property[selRecOp, selRecObs, selRecObs] {
	const lawID = "reconcile-and-external-set-equivalence"
	return oracle.Property[selRecOp, selRecObs, selRecObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "For every sequence of SyncDisabled, Reset, selection mutations, and direct external ui.Set edits across Multiple/Single/None, PruneMissing/KeepMissing, and DisallowEmpty, SelectedInOrder, Count, VisibleSelectedCount, and CheckState match a naive slice-and-set reference model.",
			Authority: "selection/model.go & selection/ops.go GoDoc",
		},
		Owns:       []string{"selection/model.go#Model.SyncDisabled", "selection/model.go#Model.Reset", "selection/ops.go#Model.Replace"},
		Decode:     decodeSelRecOps,
		FormatOp:   formatSelRecOp,
		DigestObs:  formatSelRecObs,
		FixedSeeds: []uint64{0x6101, 0x6102},
		Runs:       120,
		States:     []string{"external-offlist-then-replace", "keep-missing-across-filter", "disallow-empty-guard"},
		Constructed: []oracle.Constructed[selRecOp]{
			{
				Name:   "external-offlist-key-cleaned-by-replace",
				Enters: []string{"external-offlist-then-replace"},
				Build: func(_ []selRecOp) []selRecOp {
					return []selRecOp{
						{CfgMask: 0, Kind: srSync, Keys: []int{0, 1, 2, 3}},
						{CfgMask: 0, Kind: srExtSetAdd, KeyA: 6}, // off-list external key
						{CfgMask: 0, Kind: srReplace, KeyA: 1, KeyB: 2},
					}
				},
			},
			{
				Name:   "keep-missing-and-disallow-empty",
				Enters: []string{"keep-missing-across-filter", "disallow-empty-guard"},
				Build: func(_ []selRecOp) []selRecOp {
					const cfg = 4 | 8 // Multiple + KeepMissing + DisallowEmpty
					return []selRecOp{
						{CfgMask: cfg, Kind: srSync, Keys: []int{0, 1, 2}},
						{CfgMask: cfg, Kind: srSelect, KeyA: 0, KeyB: 2},
						{CfgMask: cfg, Kind: srSync, Keys: []int{1}},
						{CfgMask: cfg, Kind: srDeselect, KeyA: 1, KeyB: 1},
						{CfgMask: cfg, Kind: srSync, Keys: []int{0, 1, 2}},
					}
				},
			},
		},
		Fixed: []oracle.Fixed[selRecOp]{
			{
				Name: "repro_selectall-prunes-external-offlist-keys",
				Ops: []selRecOp{
					{CfgMask: 57, Kind: srSync, Keys: []int{0}, DisMask: 48, KeyA: 6, KeyB: 6},
					{CfgMask: 57, Kind: srExtSetAdd, Keys: []int{}, DisMask: 48, KeyA: 6, KeyB: 6},
					{CfgMask: 57, Kind: srSelectAll, Keys: []int{}, DisMask: 0, KeyA: 0, KeyB: 0},
				},
			},
			{
				Name: "repro_toggleall-prunes-external-offlist-keys",
				Ops: []selRecOp{
					{CfgMask: 57, Kind: srSync, Keys: []int{0, 4}, DisMask: 1, KeyA: 6, KeyB: 6},
					{CfgMask: 57, Kind: srExtSetAdd, Keys: []int{}, DisMask: 48, KeyA: 6, KeyB: 6},
					{CfgMask: 57, Kind: srToggleAll, Keys: []int{}, DisMask: 0, KeyA: 0, KeyB: 0},
				},
			},
			{
				Name: "repro_selectall-keepmissing-prunes-external-disabled-key",
				Ops: []selRecOp{
					{CfgMask: 36, Kind: srSync, Keys: []int{3, 4}, DisMask: 40, KeyA: 6, KeyB: 6},
					{CfgMask: 36, Kind: srSelectAll, Keys: []int{}, DisMask: 48, KeyA: 6, KeyB: 6},
					{CfgMask: 36, Kind: srExtSetAdd, Keys: []int{0}, DisMask: 48, KeyA: 3, KeyB: 6},
					{CfgMask: 36, Kind: srSelectAll, Keys: []int{0}, DisMask: 0, KeyA: 0, KeyB: 0},
				},
			},
			{
				Name: "repro_toggleall-keepmissing-disallowempty-prunes-disabled-key",
				Ops: []selRecOp{
					{CfgMask: 255, Kind: srSync, Keys: []int{1, 1, 1, 0, 4}, DisMask: 50},
					{CfgMask: 255, Kind: srExtSetAdd, KeyA: 1},
					{CfgMask: 255, Kind: srToggleAll},
				},
			},
		},
		Model: modelSelRec,
		Reached: func(ops []selRecOp, trace []oracle.Record[selRecObs], _ []selRecObs) []string {
			var st []string
			opts := selection.Options{}
			if len(ops) > 0 {
				opts = decodeSelOpts(ops[0].CfgMask)
			}
			sawExtOff := false
			for i, op := range ops {
				if op.Kind == srExtSetAdd && op.KeyA == 6 {
					sawExtOff = true
				}
				if sawExtOff && op.Kind == srReplace {
					st = append(st, "external-offlist-then-replace")
				}
				if opts.Prune == selection.KeepMissing && i < len(trace) && trace[i].Value.Count > trace[i].Value.VisCount {
					st = append(st, "keep-missing-across-filter")
				}
				if opts.DisallowEmpty && (op.Kind == srClear || op.Kind == srDeselect) && i < len(trace) && trace[i].Value.VisCount >= 1 {
					st = append(st, "disallow-empty-guard")
				}
			}
			return st
		},
		Driver: func(_ *oracle.Env, ops []selRecOp, observe func(int, string, selRecObs)) {
			var opts selection.Options
			if len(ops) > 0 {
				opts = decodeSelOpts(ops[0].CfgMask)
			}
			m := selection.New[int](opts)
			for i, op := range ops {
				switch op.Kind {
				case srSync:
					mask := op.DisMask
					m.SyncDisabled(op.Keys, func(_ int, k int) bool {
						return (mask & (1 << uint(k%6))) != 0
					})
				case srReset:
					m.Reset(op.Keys)
				case srSelectOnly:
					m.SelectOnly(op.KeyA)
				case srToggle:
					m.Toggle(op.KeyA)
				case srSelect:
					m.Select(op.KeyA, op.KeyB)
				case srReplace:
					m.Replace(op.KeyA, op.KeyB)
				case srDeselect:
					if op.KeyA == op.KeyB {
						m.Deselect(op.KeyA)
					} else {
						m.Deselect(op.KeyA, op.KeyB)
					}
				case srSelectAll:
					m.SelectAll()
				case srToggleAll:
					m.ToggleAllVisible()
				case srClear:
					m.Clear()
				case srExtSetAdd:
					if opts.Mode == selection.Single {
						m.Set().Replace(op.KeyA)
					} else {
						m.Set().Add(op.KeyA)
					}
				case srExtSetDel:
					m.Set().Delete(op.KeyA)
				case srExtSetClear:
					m.Set().Clear()
				}
				observe(i, "state", selRecObs{
					InOrder:  m.SelectedInOrder(),
					Count:    m.Count(),
					VisCount: m.VisibleSelectedCount(),
					Check:    m.CheckState(),
				})
			}
		},
		Check: func(_ []selRecOp, trace []oracle.Record[selRecObs], exp []selRecObs) oracle.Verdict {
			for _, rec := range trace {
				if v := oracle.DiffersFunc(rec.Step, "reconcile", lawID, rec.Value, exp[rec.Step], equalSelRecObs, formatSelRecObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[selRecOp, selRecObs]{{
			Name:            "leaked-external-offlist-key-rejected",
			ConstructedName: "external-offlist-key-cleaned-by-replace",
			Corrupt: func(_ []selRecOp, trace []oracle.Record[selRecObs]) ([]oracle.Record[selRecObs], bool) {
				trace[len(trace)-1].Value.Count++
				return trace, true
			},
		}},
	}
}

func TestOracleSelectionReconcile(t *testing.T) {
	prop := propSelectionReconcile()
	prop.RunTest(t)
}

func FuzzOracleSelectionReconcile(f *testing.F) {
	prop := propSelectionReconcile()
	prop.RunFuzz(f)
}

// =============================================================================
// L-SEL-2: Zero-Key Focus & Multi-Owner BindFocus / DynamicOn Lifecycle
// =============================================================================

type bfOpKind uint8

const (
	bfFocus bfOpKind = iota
	bfClearFocus
	bfClick
	bfWriteSig
	bfToggleOwner
	bfBumpDynamic
	bfSyncDropZero
	bfSyncRestoreAll
	bfRebindAltSentinel
)

var bfKindNames = [...]string{
	"bfFocus", "bfClearFocus", "bfClick", "bfWriteSig",
	"bfToggleOwner", "bfBumpDynamic", "bfSyncDropZero", "bfSyncRestoreAll", "bfRebindAltSentinel",
}

type bfOp struct {
	RepairClear bool // read from ops[0]
	Kind        bfOpKind
	Slot        int // 0..2
	Key         int // -1 (sentinel) or 0..3
}

func decodeBFOps(b *oracle.ByteStream) []bfOp {
	n := b.Len(1, 18)
	rc := b.Bool()
	out := make([]bfOp, n)
	for i := range out {
		out[i] = bfOp{
			RepairClear: rc,
			Kind:        bfOpKind(b.IntRange(0, int(bfRebindAltSentinel))),
			Slot:        b.IntRange(0, 2),
			Key:         b.IntRange(-1, 3),
		}
	}
	return out
}

func formatBFOp(op bfOp) string {
	return fmt.Sprintf("{RepairClear: %v, Kind: %s, Slot: %d, Key: %d}",
		op.RepairClear, bfKindNames[op.Kind], op.Slot, op.Key)
}

type bfObs struct {
	HasFocus       bool
	FocusKey       int
	IsZeroFocused  bool
	AllSigsMatch   bool
	AltSentinelOK  bool
}

func formatBFObs(o bfObs) string {
	return fmt.Sprintf("{Has:%v Key:%d Zero:%v SigsMatch:%v AltOK:%v}",
		o.HasFocus, o.FocusKey, o.IsZeroFocused, o.AllSigsMatch, o.AltSentinelOK)
}

func modelBindFocus(ops []bfOp) []bfObs {
	repairClear := len(ops) > 0 && ops[0].RepairClear
	keys := []int{0, 1, 2, 3}
	mounted := [3]bool{true, false, false}
	has := false
	fkey := 0

	inList := func(k int) int {
		return slices.Index(keys, k)
	}
	out := make([]bfObs, len(ops))
	for i, op := range ops {
		switch op.Kind {
		case bfFocus, bfClick:
			if inList(op.Key) >= 0 {
				has, fkey = true, op.Key
			}
		case bfClearFocus:
			has, fkey = false, 0
		case bfWriteSig:
			if mounted[op.Slot] {
				if op.Key == -1 {
					has, fkey = false, 0
				} else if inList(op.Key) >= 0 {
					has, fkey = true, op.Key
				} else {
					// Native signal write of an off-list key sets raw focus memo until next Sync.
					has, fkey = true, op.Key
				}
			}
		case bfToggleOwner:
			mounted[op.Slot] = !mounted[op.Slot]
		case bfBumpDynamic:
			// DynamicOn remounts live BindFocus owners without altering focus state.
		case bfSyncDropZero:
			prevIdx := -1
			if has {
				prevIdx = inList(fkey)
			}
			keys = []int{1, 2, 3}
			if has && inList(fkey) < 0 {
				if repairClear {
					has, fkey = false, 0
				} else {
					_ = prevIdx
					has, fkey = true, 1
				}
			}
		case bfSyncRestoreAll:
			keys = []int{0, 1, 2, 3}
		case bfRebindAltSentinel:
			// When all -1 owners are unmounted, briefly binding sentinel -2 must succeed cleanly.
		}
		out[i] = bfObs{
			HasFocus:      has,
			FocusKey:      fkey,
			IsZeroFocused: has && fkey == 0,
			AllSigsMatch:  true,
			AltSentinelOK: true,
		}
	}
	return out
}

func propSelectionBindFocus() oracle.Property[bfOp, bfObs, bfObs] {
	const lawID = "zero-key-focus-and-multi-owner-bindfocus"
	return oracle.Property[bfOp, bfObs, bfObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "Across zero-value keys (0) and multiple dynamically mounted, unmounted, and DynamicOn-swapped BindFocus(-1) owners, Focused(), IsFocused(0), and every live bound signal agree on (0, false) vs (0, true), and unmounting all owners releases sentinelRefs completely.",
			Authority: "selection/model.go BindFocus & Focused GoDoc",
		},
		Owns:       []string{"selection/model.go#Model.BindFocus", "selection/model.go#Model.Focused", "selection/model.go#Model.ClearFocus"},
		Decode:     decodeBFOps,
		FormatOp:   formatBFOp,
		DigestObs:  formatBFObs,
		FixedSeeds: []uint64{0x6201, 0x6202},
		Runs:       50,
		States: []string{
			"zero-key-focused-then-pruned",
			"multi-owner-dynamic-swap",
			"all-unmounted-alt-sentinel-rebound",
		},
		Constructed: []oracle.Constructed[bfOp]{
			{
				Name:   "zero-focus-prune-and-multi-owner-swap",
				Enters: []string{"zero-key-focused-then-pruned", "multi-owner-dynamic-swap"},
				Build: func(_ []bfOp) []bfOp {
					return []bfOp{
						{RepairClear: true, Kind: bfToggleOwner, Slot: 1}, // mount slot 1 alongside slot 0
						{RepairClear: true, Kind: bfFocus, Key: 0},
						{RepairClear: true, Kind: bfBumpDynamic},
						{RepairClear: true, Kind: bfSyncDropZero},
						{RepairClear: true, Kind: bfSyncRestoreAll},
						{RepairClear: true, Kind: bfWriteSig, Slot: 1, Key: 0},
					}
				},
			},
			{
				Name:   "full-unmount-releases-sentinel-refcount",
				Enters: []string{"all-unmounted-alt-sentinel-rebound"},
				Build: func(_ []bfOp) []bfOp {
					return []bfOp{
						{Kind: bfToggleOwner, Slot: 1}, // mount slot 1
						{Kind: bfFocus, Key: 0},
						{Kind: bfToggleOwner, Slot: 0}, // unmount slot 0
						{Kind: bfToggleOwner, Slot: 1}, // unmount slot 1 (all unmounted!)
						{Kind: bfRebindAltSentinel},
					}
				},
			},
		},
		Fixed: []oracle.Fixed[bfOp]{
			{
				Name: "repro_external-offlist-focus-clears-stale-focusidx",
				Ops: []bfOp{
					{RepairClear: false, Kind: bfFocus, Slot: 0, Key: 2},
					{RepairClear: false, Kind: bfSyncDropZero, Slot: 0, Key: 1},
					{RepairClear: false, Kind: bfWriteSig, Slot: 0, Key: 0},
					{RepairClear: false, Kind: bfSyncDropZero, Slot: 0, Key: -1},
				},
			},
		},
		Model: modelBindFocus,
		Reached: func(ops []bfOp, trace []oracle.Record[bfObs], _ []bfObs) []string {
			var st []string
			mounted := [3]bool{true, false, false}
			zeroFocused := false
			for i, op := range ops {
				if i < len(trace) && trace[i].Value.IsZeroFocused {
					zeroFocused = true
				}
				if zeroFocused && op.Kind == bfSyncDropZero {
					st = append(st, "zero-key-focused-then-pruned")
				}
				if op.Kind == bfToggleOwner {
					mounted[op.Slot] = !mounted[op.Slot]
				}
				liveCnt := 0
				for _, m := range mounted {
					if m {
						liveCnt++
					}
				}
				if op.Kind == bfBumpDynamic && liveCnt >= 2 {
					st = append(st, "multi-owner-dynamic-swap")
				}
				if op.Kind == bfRebindAltSentinel && liveCnt == 0 {
					st = append(st, "all-unmounted-alt-sentinel-rebound")
				}
			}
			return st
		},
		Driver: func(_ *oracle.Env, ops []bfOp, observe func(int, string, bfObs)) {
			repair := selection.RepairNearest
			if len(ops) > 0 && ops[0].RepairClear {
				repair = selection.RepairClear
			}
			sel := selection.New[int](selection.Options{FocusRepair: repair})
			sel.Sync([]int{0, 1, 2, 3})

			showSlot := [3]*ui.Signal[bool]{ui.NewSignal(true), ui.NewSignal(false), ui.NewSignal(false)}
			dynVer := ui.NewSignal(uint64(0))
			altProbe := ui.NewSignal(false)
			var liveSigs [3]*ui.Signal[int]

			tt := ui.NewTester(func() {
				for idx := range 3 {
					slot := idx
					ui.Show(showSlot[slot].Get, func() {
						ui.DynamicOn(dynVer.Get, func(_ uint64) {
							sig := sel.BindFocus(-1)
							liveSigs[slot] = sig
							ui.OnCleanup(func() {
								if liveSigs[slot] == sig {
									liveSigs[slot] = nil
								}
							})
							ui.Text(func() string { return strconv.Itoa(sig.Get()) })
						})
					})
				}
				ui.Show(altProbe.Get, func() {
					sig2 := sel.BindFocus(-2)
					ui.Text(func() string { return strconv.Itoa(sig2.Get()) })
				})
			}, 240, 120)
			defer func() {
				if got := tt.OwnedWrites(); len(got) > 0 {
					panic(fmt.Sprintf("OwnedWrites: %v", got))
				}
				if got := tt.Untracked(); len(got) > 0 {
					panic(fmt.Sprintf("Untracked: %v", got))
				}
				if got := tt.StaticEffects(); len(got) > 0 {
					panic(fmt.Sprintf("StaticEffects: %v", got))
				}
			}()

			for i, op := range ops {
				altOK := true
				switch op.Kind {
				case bfFocus:
					sel.Focus(op.Key)
				case bfClearFocus:
					sel.ClearFocus()
				case bfClick:
					sel.Click(op.Key, 0)
				case bfWriteSig:
					if sig := liveSigs[op.Slot]; sig != nil {
						sig.Set(op.Key)
					}
				case bfToggleOwner:
					showSlot[op.Slot].Set(!showSlot[op.Slot].Peek())
				case bfBumpDynamic:
					dynVer.Set(dynVer.Peek() + 1)
				case bfSyncDropZero:
					sel.Sync([]int{1, 2, 3})
				case bfSyncRestoreAll:
					sel.Sync([]int{0, 1, 2, 3})
				case bfRebindAltSentinel:
					if liveSigs[0] == nil && liveSigs[1] == nil && liveSigs[2] == nil {
						altProbe.Set(true)
						tt.Frame()
						altProbe.Set(false)
					}
				}
				tt.Frame()

				fk, has := sel.Focused()
				wantSig := -1
				if has {
					wantSig = fk
				}
				allMatch := true
				for _, sig := range liveSigs {
					if sig != nil && sig.Peek() != wantSig {
						allMatch = false
					}
				}
				observe(i, "focus", bfObs{
					HasFocus:      has,
					FocusKey:      fk,
					IsZeroFocused: sel.IsFocused(0),
					AllSigsMatch:  allMatch,
					AltSentinelOK: altOK,
				})
			}
		},
		Check: func(_ []bfOp, trace []oracle.Record[bfObs], exp []bfObs) oracle.Verdict {
			for _, rec := range trace {
				if v := oracle.Differs(rec.Step, "focus", lawID, rec.Value, exp[rec.Step], formatBFObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[bfOp, bfObs]{{
			Name:            "zero-key-false-positive-focus-rejected",
			ConstructedName: "zero-focus-prune-and-multi-owner-swap",
			Corrupt: func(_ []bfOp, trace []oracle.Record[bfObs]) ([]oracle.Record[bfObs], bool) {
				// Step 3 drops key 0 under RepairClear -> HasFocus must be false.
				for i := range trace {
					if !trace[i].Value.HasFocus {
						trace[i].Value.HasFocus = true
						trace[i].Value.IsZeroFocused = true
						return trace, true
					}
				}
				return nil, false
			},
		}},
	}
}

func TestOracleSelectionBindFocus(t *testing.T) {
	prop := propSelectionBindFocus()
	prop.RunTest(t)
}

func FuzzOracleSelectionBindFocus(f *testing.F) {
	prop := propSelectionBindFocus()
	prop.RunFuzz(f)
}

// =============================================================================
// L-SEL-3: Shift-Range Span Rollback, Anchor Repair & Disabled Skipping
// =============================================================================

type rngOpKind uint8

const (
	roClickPlain rngOpKind = iota
	roClickCmd
	roClickShift
	roClickCmdShift
	roKeyDown
	roKeyUp
	roKeyShiftDown
	roKeyShiftUp
	roSelectRange
	roSyncDis
)

var roKindNames = [...]string{
	"roClickPlain", "roClickCmd", "roClickShift", "roClickCmdShift",
	"roKeyDown", "roKeyUp", "roKeyShiftDown", "roKeyShiftUp", "roSelectRange", "roSyncDis",
}

type rngOp struct {
	Kind    rngOpKind
	Key     int
	Key2    int
	DisMask uint8
}

func decodeRngOps(b *oracle.ByteStream) []rngOp {
	n := b.Len(1, 18)
	out := make([]rngOp, n)
	for i := range out {
		out[i] = rngOp{
			Kind:    rngOpKind(b.IntRange(0, int(roSyncDis))),
			Key:     b.IntRange(0, 5),
			Key2:    b.IntRange(0, 5),
			DisMask: b.Byte() & 0x15, // subset of {0, 2, 4} possibly disabled
		}
	}
	return out
}

func formatRngOp(op rngOp) string {
	return fmt.Sprintf("{Kind: %s, Key: %d, Key2: %d, DisMask: %d}",
		roKindNames[op.Kind], op.Key, op.Key2, op.DisMask)
}

type rngObs struct {
	Selected []int
	HasFocus bool
	Focus    int
}

func formatRngObs(o rngObs) string {
	var ks []string
	for _, k := range o.Selected {
		ks = append(ks, strconv.Itoa(k))
	}
	return fmt.Sprintf("{Sel:[%s] Has:%v Focus:%d}", strings.Join(ks, ","), o.HasFocus, o.Focus)
}

func equalRngObs(a, b rngObs) bool {
	return slices.Equal(a.Selected, b.Selected) && a.HasFocus == b.HasFocus && a.Focus == b.Focus
}

func modelSelRange(ops []rngOp) []rngObs {
	keys := []int{0, 1, 2, 3, 4, 5}
	dis := make([]bool, 6)
	sel := make(map[int]bool)
	hasFocus, focusIdx := false, -1
	hasAnchor, anchorKey := false, 0
	hasSpan, span := false, 0

	firstEnabled := func() int {
		for i := range keys {
			if !dis[i] {
				return i
			}
		}
		return -1
	}
	lastEnabled := func() int {
		for i := len(keys) - 1; i >= 0; i-- {
			if !dis[i] {
				return i
			}
		}
		return -1
	}
	stepOne := func(cur, dir int) int {
		for j := cur + dir; j >= 0 && j < len(keys); j += dir {
			if !dis[j] {
				return j
			}
		}
		return -1
	}
	nearestInRange := func(from, toward int) int {
		step := 1
		if toward < from {
			step = -1
		}
		for i := from; ; i += step {
			if !dis[i] {
				return i
			}
			if i == toward {
				break
			}
		}
		return -1
	}
	selectOnlyAt := func(idx int) {
		clear(sel)
		sel[keys[idx]] = true
		hasAnchor, anchorKey = true, keys[idx]
		hasSpan, span = false, 0
		hasFocus, focusIdx = true, idx
	}
	extendTo := func(idx int, keep bool) {
		if !hasAnchor || dis[anchorKey] {
			selectOnlyAt(idx)
			return
		}
		p := anchorKey // keys[i] == i
		lo, hi := min(p, idx), max(p, idx)
		if keep || ui.Cmd == ui.Super {
			if hasSpan {
				last := max(0, min(p+span, len(keys)-1))
				rLo, rHi := min(p, last), max(p, last)
				for k := range sel {
					if k >= rLo && k <= rHi && (k < lo || k > hi) {
						delete(sel, k)
					}
				}
			}
		} else {
			for k := range sel {
				if k < lo || k > hi {
					delete(sel, k)
				}
			}
		}
		for j := lo; j <= hi; j++ {
			if !dis[j] {
				sel[keys[j]] = true
			}
		}
		span = idx - p
		hasSpan = true
		hasFocus, focusIdx = true, idx
	}

	out := make([]rngObs, len(ops))
	for i, op := range ops {
		switch op.Kind {
		case roClickPlain:
			if !dis[op.Key] {
				selectOnlyAt(op.Key)
			}
		case roClickCmd:
			if !dis[op.Key] {
				if sel[op.Key] {
					delete(sel, op.Key)
				} else {
					sel[op.Key] = true
				}
				hasAnchor, anchorKey = true, op.Key
				hasSpan, span = false, 0
				hasFocus, focusIdx = true, op.Key
			}
		case roClickShift:
			if !dis[op.Key] {
				extendTo(op.Key, false)
			}
		case roClickCmdShift:
			if !dis[op.Key] {
				extendTo(op.Key, true)
			}
		case roKeyDown, roKeyUp:
			target := -1
			if !hasFocus {
				if op.Kind == roKeyDown {
					target = firstEnabled()
				} else {
					target = lastEnabled()
				}
			} else if op.Kind == roKeyDown {
				target = stepOne(focusIdx, 1)
			} else {
				target = stepOne(focusIdx, -1)
			}
			if target >= 0 {
				selectOnlyAt(target)
			}
		case roKeyShiftDown, roKeyShiftUp:
			target := -1
			if !hasFocus {
				if op.Kind == roKeyShiftDown {
					target = firstEnabled()
				} else {
					target = lastEnabled()
				}
			} else if op.Kind == roKeyShiftDown {
				target = stepOne(focusIdx, 1)
			} else {
				target = stepOne(focusIdx, -1)
			}
			if target >= 0 {
				if !hasAnchor {
					anc := focusIdx
					if anc < 0 {
						anc = target
					}
					hasAnchor, anchorKey = true, keys[anc]
					hasSpan, span = false, 0
				}
				extendTo(target, false)
			}
		case roSelectRange:
			lo, hi := min(op.Key, op.Key2), max(op.Key, op.Key2)
			for j := lo; j <= hi; j++ {
				if !dis[j] {
					sel[j] = true
				}
			}
			ft := op.Key2
			if dis[ft] {
				ft = nearestInRange(op.Key2, op.Key)
			}
			if !dis[op.Key] {
				hasAnchor, anchorKey = true, op.Key
			} else if first := nearestInRange(op.Key, op.Key2); first >= 0 {
				hasAnchor, anchorKey = true, first
			}
			hasSpan, span = false, 0
			if ft >= 0 {
				hasFocus, focusIdx = true, ft
			}
		case roSyncDis:
			changed := false
			for j := range 6 {
				nd := (op.DisMask & (1 << uint(j))) != 0
				if dis[j] != nd {
					changed = true
				}
				dis[j] = nd
			}
			if changed {
				hasSpan, span = false, 0
			}
			for k := range sel {
				if dis[k] {
					delete(sel, k)
				}
			}
			if hasFocus && dis[focusIdx] {
				// RepairNearest
				repaired := -1
				for d := 0; focusIdx+d < 6 || focusIdx-d >= 0; d++ {
					if j := focusIdx + d; j < 6 && !dis[j] {
						repaired = j
						break
					}
					if j := focusIdx - d; d > 0 && j >= 0 && !dis[j] {
						repaired = j
						break
					}
				}
				if repaired >= 0 {
					focusIdx = repaired
				} else {
					hasFocus, focusIdx = false, -1
				}
			}
			if hasAnchor && dis[anchorKey] {
				if hasFocus && focusIdx >= 0 && !dis[focusIdx] {
					anchorKey = focusIdx
				} else {
					hasAnchor = false
				}
				hasSpan, span = false, 0
			}
		}

		var inOrder []int
		for j := range 6 {
			if !dis[j] && sel[j] {
				inOrder = append(inOrder, j)
			}
		}
		fk := 0
		if hasFocus {
			fk = focusIdx
		}
		out[i] = rngObs{Selected: inOrder, HasFocus: hasFocus, Focus: fk}
	}
	return out
}

func propSelectionRange() oracle.Property[rngOp, rngObs, rngObs] {
	const lawID = "shift-range-span-and-anchor-isolation"
	return oracle.Property[rngOp, rngObs, rngObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "For every sequence of plain/Cmd/Shift clicks, keyboard Shift extensions, SelectRange calls, and disabled-item Sync changes, shrinking a Shift range removes only items from the active [anchor..prevFocus] span while preserving disjoint Cmd selections and skipping disabled items.",
			Authority: "selection/ops.go Click & HandleKey GoDoc",
		},
		Owns:       []string{"selection/ops.go#Model.Click", "selection/ops.go#Model.HandleKey", "selection/ops.go#Model.SelectRange"},
		Decode:     decodeRngOps,
		FormatOp:   formatRngOp,
		DigestObs:  formatRngObs,
		FixedSeeds: []uint64{0x6301, 0x6302},
		Runs:       120,
		States:     []string{"disjoint-preserved-on-shift-shrink", "disabled-anchor-repaired-to-focus"},
		Constructed: []oracle.Constructed[rngOp]{
			{
				Name:   "cmd-disjoint-then-shift-expand-and-shrink",
				Enters: []string{"disjoint-preserved-on-shift-shrink"},
				Build: func(_ []rngOp) []rngOp {
					return []rngOp{
						{Kind: roClickPlain, Key: 5},
						{Kind: roClickCmd, Key: 1},
						{Kind: roClickCmdShift, Key: 3},
						{Kind: roClickCmdShift, Key: 2},
					}
				},
			},
			{
				Name:   "anchor-disabled-repairs-to-repaired-focus",
				Enters: []string{"disabled-anchor-repaired-to-focus"},
				Build: func(_ []rngOp) []rngOp {
					return []rngOp{
						{Kind: roClickPlain, Key: 2},
						{Kind: roSyncDis, DisMask: 1 << 2}, // disable key 2 -> focus & anchor repair to 3
						{Kind: roClickCmdShift, Key: 5},
					}
				},
			},
		},
		Model: modelSelRange,
		Reached: func(ops []rngOp, trace []oracle.Record[rngObs], _ []rngObs) []string {
			var st []string
			for i, op := range ops {
				if i > 0 && op.Kind == roClickCmdShift && i < len(trace) && slices.Contains(trace[i].Value.Selected, 5) && slices.Contains(trace[i].Value.Selected, 1) && !slices.Contains(trace[i].Value.Selected, 3) {
					st = append(st, "disjoint-preserved-on-shift-shrink")
				}
				if op.Kind == roSyncDis && (op.DisMask&(1<<2)) != 0 {
					st = append(st, "disabled-anchor-repaired-to-focus")
				}
			}
			return st
		},
		Driver: func(_ *oracle.Env, ops []rngOp, observe func(int, string, rngObs)) {
			sel := selection.New[int]()
			sel.Sync([]int{0, 1, 2, 3, 4, 5})
			for i, op := range ops {
				switch op.Kind {
				case roClickPlain:
					sel.Click(op.Key, 0)
				case roClickCmd:
					sel.Click(op.Key, ui.Cmd)
				case roClickShift:
					sel.Click(op.Key, ui.Shift)
				case roClickCmdShift:
					sel.Click(op.Key, ui.Cmd|ui.Shift)
				case roKeyDown:
					sel.HandleKey(ui.KeyEvent{Key: ui.KeyDown})
				case roKeyUp:
					sel.HandleKey(ui.KeyEvent{Key: ui.KeyUp})
				case roKeyShiftDown:
					sel.HandleKey(ui.KeyEvent{Key: ui.KeyDown, Mods: ui.Shift})
				case roKeyShiftUp:
					sel.HandleKey(ui.KeyEvent{Key: ui.KeyUp, Mods: ui.Shift})
				case roSelectRange:
					sel.SelectRange(op.Key, op.Key2)
				case roSyncDis:
					mask := op.DisMask
					sel.SyncDisabled([]int{0, 1, 2, 3, 4, 5}, func(idx int, _ int) bool {
						return (mask & (1 << uint(idx))) != 0
					})
				}
				fk, has := sel.Focused()
				observe(i, "range", rngObs{
					Selected: sel.SelectedInOrder(),
					HasFocus: has,
					Focus:    fk,
				})
			}
		},
		Check: func(_ []rngOp, trace []oracle.Record[rngObs], exp []rngObs) oracle.Verdict {
			for _, rec := range trace {
				if v := oracle.DiffersFunc(rec.Step, "range", lawID, rec.Value, exp[rec.Step], equalRngObs, formatRngObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[rngOp, rngObs]{{
			Name:            "dropped-disjoint-selection-rejected",
			ConstructedName: "cmd-disjoint-then-shift-expand-and-shrink",
			Corrupt: func(_ []rngOp, trace []oracle.Record[rngObs]) ([]oracle.Record[rngObs], bool) {
				last := &trace[len(trace)-1]
				last.Value.Selected = []int{1, 2} // drops disjoint key 5!
				return trace, true
			},
		}},
	}
}

func TestOracleSelectionRange(t *testing.T) {
	prop := propSelectionRange()
	prop.RunTest(t)
}

func FuzzOracleSelectionRange(f *testing.F) {
	prop := propSelectionRange()
	prop.RunFuzz(f)
}
