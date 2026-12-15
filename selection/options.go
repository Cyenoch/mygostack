package selection

import "github.com/egoist/mygo/ui"

const defaultPageSize = 10

// Mode defines how items can be selected in a Model.
type Mode uint8

const (
	// Multiple allows selecting zero or more items via plain click, Cmd+click,
	// Shift+click range extension, and Cmd+A (default).
	Multiple Mode = iota
	// Single allows at most one selected item at a time.
	Single
	// None disables selection and allows focus navigation only.
	None
)

// String returns the human-readable name of the selection mode.
func (m Mode) String() string {
	switch m {
	case Multiple:
		return "Multiple"
	case Single:
		return "Single"
	case None:
		return "None"
	default:
		return "Mode(unknown)"
	}
}

// PrunePolicy defines how Sync reconciles selected keys that are absent from
// the latest visible key list.
type PrunePolicy uint8

const (
	// PruneMissing drops selected keys absent from the latest Sync (default).
	PruneMissing PrunePolicy = iota
	// KeepMissing retains off-list selected keys across filter changes so they
	// reappear when the filter is cleared.
	KeepMissing
)

// String returns the human-readable name of the prune policy.
func (p PrunePolicy) String() string {
	switch p {
	case PruneMissing:
		return "PruneMissing"
	case KeepMissing:
		return "KeepMissing"
	default:
		return "PrunePolicy(unknown)"
	}
}

// FocusRepair defines how Sync repairs focus when the focused key disappears
// or becomes disabled.
type FocusRepair uint8

const (
	// RepairNearest moves focus to the nearest surviving enabled neighbor
	// when the focused key disappears or becomes disabled (default).
	RepairNearest FocusRepair = iota
	// RepairClear clears focus when the focused key disappears or becomes disabled.
	RepairClear
)

// String returns the human-readable name of the focus repair policy.
func (r FocusRepair) String() string {
	switch r {
	case RepairNearest:
		return "RepairNearest"
	case RepairClear:
		return "RepairClear"
	default:
		return "FocusRepair(unknown)"
	}
}

// CheckState represents the tri-state status of a "Select All" header checkbox
// over currently visible enabled items.
type CheckState uint8

const (
	// Unchecked indicates no visible enabled items are selected.
	Unchecked CheckState = iota
	// Indeterminate indicates some, but not all, visible enabled items are selected.
	Indeterminate
	// Checked indicates all visible enabled items are selected (and at least one exists).
	Checked
)

// String returns the human-readable name of the check state.
func (c CheckState) String() string {
	switch c {
	case Unchecked:
		return "Unchecked"
	case Indeterminate:
		return "Indeterminate"
	case Checked:
		return "Checked"
	default:
		return "CheckState(unknown)"
	}
}

// Options configures a selection Model.
type Options struct {
	Mode          Mode
	Prune         PrunePolicy
	FocusRepair   FocusRepair
	DisallowEmpty bool // keep >= 1 visible enabled item selected when list non-empty (ignored in Mode None)
	PageSize      int  // PageUp/PageDown step size (default 10)
	Columns       int  // <= 1 for 1D list; > 1 enables 2D Left/Right/Up/Down grid stepping
	Wrap          bool // whether navigation wraps around list/grid ends
}

// New constructs a selection Model with zero or one Options value.
func New[K comparable](opts ...Options) *Model[K] {
	if len(opts) > 1 {
		panic("selection.New: expected at most one options value")
	}
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.PageSize <= 0 {
		cfg.PageSize = defaultPageSize
	}
	if cfg.Columns <= 0 {
		cfg.Columns = 1
	}

	var zero K
	focusSig := ui.NewSignal(zero)
	focusVer := ui.NewSignal(uint64(0))
	selected := ui.NewSet[K]()

	m := &Model[K]{
		opts:       cfg,
		selected:   selected,
		focusSig:   focusSig,
		focusVer:   focusVer,
		visibleCnt: ui.NewSignal(0),
		listGen:    ui.NewSignal(0),
		index:      make(map[K]int),
		focusIdx:   -1,
	}

	var (
		init           bool
		lastVer        uint64
		lastSig        K
		lastSelfSetVer uint64
		cur            focusState[K]
	)
	m.focusMemo = ui.NewMemo(func() focusState[K] {
		ver := focusVer.Get()
		k := focusSig.Get()
		selLen := selected.Len()
		if !init {
			init = true
			lastVer = ver
			lastSig = k
			lastSelfSetVer = m.selfSetVer
			if m.modelFocusActive {
				cur = focusState[K]{key: m.modelFocusKey, has: true}
			} else {
				cur = focusState[K]{}
			}
			return cur
		}
		if ver != lastVer {
			lastVer = ver
			lastSig = k
			lastSelfSetVer = m.selfSetVer
			if m.modelFocusActive {
				cur = focusState[K]{key: m.modelFocusKey, has: true}
			} else {
				cur = focusState[K]{}
			}
			return cur
		}
		if k != lastSig {
			lastSig = k
			lastSelfSetVer = m.selfSetVer
			cur = focusState[K]{key: k, has: true}
			return cur
		}
		if m.selfSetVer != lastSelfSetVer {
			lastSelfSetVer = m.selfSetVer
			return cur
		}
		if !cur.has && selLen > 0 && selected.PeekHas(k) {
			if idx, ok := m.index[k]; ok && !m.disabled[idx] {
				cur = focusState[K]{key: k, has: true}
			}
		}
		return cur
	})
	m.focusSel = ui.NewSelector[focusState[K]](m.focusMemo)
	return m
}

// SetColumns updates the column count for 2D grid keyboard navigation.
// Values <= 1 switch back to 1D list navigation.
func (m *Model[K]) SetColumns(cols int) {
	if cols <= 1 {
		m.opts.Columns = 1
		return
	}
	m.opts.Columns = cols
}
