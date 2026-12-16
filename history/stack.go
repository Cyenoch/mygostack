package history

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// Snapshots configures typed defensive cloning and equality deduplication
// for constructing a Stack[S] via WithClone / WithEqual chains.
type Snapshots[S any] struct {
	clone func(S) S
	equal func(a, b S) bool
}

// WithClone configures a defensive clone function used when storing or
// reading snapshots, protecting slice, map, or pointer models from aliasing.
func WithClone[S any](clone func(S) S) Snapshots[S] {
	return Snapshots[S]{clone: clone}
}

// WithEqual configures an equality predicate to skip no-op Push and Update calls.
func WithEqual[S any](equal func(a, b S) bool) Snapshots[S] {
	return Snapshots[S]{equal: equal}
}

// WithClone returns a copy of p with clone configured.
func (p Snapshots[S]) WithClone(clone func(S) S) Snapshots[S] {
	p.clone = clone
	return p
}

// WithEqual returns a copy of p with equal configured.
func (p Snapshots[S]) WithEqual(equal func(a, b S) bool) Snapshots[S] {
	p.equal = equal
	return p
}

// NewStack creates a snapshot history initialized at initial with the
// configured clone/equal callbacks and shared history options.
func (p Snapshots[S]) NewStack(initial S, opts ...Option) *Stack[S] {
	core := newHistoryCore(applyOptions(opts))
	return &Stack[S]{
		core:  core,
		clone: p.clone,
		equal: p.equal,
		entries: []stackEntry[S]{
			{state: cloneValue(p.clone, initial), rev: 1},
		},
		state: ui.NewSignalFunc(cloneValue(p.clone, initial), p.equal),
	}
}

type stackEntry[S any] struct {
	state    S
	label    string
	mergeKey string
	at       time.Time
	rev      uint64
}

// Stack manages an immutable snapshot undo/redo timeline for state S.
type Stack[S any] struct {
	core     historyCore
	clone    func(S) S
	equal    func(a, b S) bool
	entries  []stackEntry[S]
	head     int
	cursor   int
	state    *ui.Signal[S]
	activeTx *StackTx[S]
}

// NewStack creates a snapshot history initialized at initial with shared options.
func NewStack[S any](initial S, opts ...Option) *Stack[S] {
	var zero Snapshots[S]
	return zero.NewStack(initial, opts...)
}

func cloneValue[S any](clone func(S) S, v S) S {
	if clone != nil {
		return clone(v)
	}
	return v
}

func (s *Stack[S]) cloneVal(v S) S {
	return cloneValue(s.clone, v)
}

func (s *Stack[S]) count() int {
	return len(s.entries) - s.head
}

func (s *Stack[S]) entryAt(idx int) *stackEntry[S] {
	return &s.entries[s.head+idx]
}

func (s *Stack[S]) buildMeta() Meta {
	n := s.count()
	var undoLabel, redoLabel string
	if s.cursor > 0 {
		undoLabel = s.entryAt(s.cursor).label
	}
	if s.cursor < n-1 {
		redoLabel = s.entryAt(s.cursor + 1).label
	}
	return Meta{
		CanUndo:   s.cursor > 0,
		CanRedo:   s.cursor < n-1,
		Dirty:     s.entryAt(s.cursor).rev != s.core.savedRev,
		UndoLabel: undoLabel,
		RedoLabel: redoLabel,
		Len:       n - 1,
		Index:     s.cursor,
	}
}

// State returns the current state reactively, subscribing any active effect or memo.
func (s *Stack[S]) State() S {
	return s.cloneVal(s.state.Get())
}

// Peek returns the current state without creating a reactive subscription.
// WithClone makes Peek return a defensive copy, just like State.
func (s *Stack[S]) Peek() S {
	return s.cloneVal(s.state.Peek())
}

// StateSignal returns a read-only reactive reader for the current state.
// Its Get and Peek methods return the stored snapshot directly, even with
// WithClone. Treat slices, pointers and other shared data as immutable or
// clone them before editing.
func (s *Stack[S]) StateSignal() ui.Reader[S] {
	return reader[S]{s.state}
}

func applyPushOptions(opts []PushOption) pushConfig {
	var pc pushConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&pc)
		}
	}
	return pc
}

// Push records next as a new state entry (or merges it with the top entry when
// configured). Returns false if next equals the current state (when WithEqual is
// set) or if called re-entrantly while a mutation is already in progress.
func (s *Stack[S]) Push(next S, opts ...PushOption) bool {
	if s.core.phase != phaseIdle {
		return false
	}
	var pc pushConfig
	if len(opts) > 0 {
		pc = applyPushOptions(opts)
	}
	return s.commit(next, pc)
}

// Update computes the next state from the current state and pushes it.
// Returns false if fn is nil, the result equals the current state, or called re-entrantly.
func (s *Stack[S]) Update(fn func(cur S) S, opts ...PushOption) bool {
	if s.core.phase != phaseIdle || fn == nil {
		return false
	}
	var pc pushConfig
	if len(opts) > 0 {
		pc = applyPushOptions(opts)
	}
	s.core.phase = phaseApplying
	var next S
	completed := false
	defer func() {
		if !completed {
			s.core.phase = phaseIdle
		}
	}()
	next = fn(s.cloneVal(s.entryAt(s.cursor).state))
	completed = true
	s.core.phase = phaseIdle
	return s.commit(next, pc)
}

func (s *Stack[S]) commit(next S, pc pushConfig) bool {
	cur := s.entryAt(s.cursor).state
	if s.equal != nil && s.equal(cur, next) {
		return false
	}

	s.core.phase = phaseApplying
	defer func() { s.core.phase = phaseIdle }()

	var now time.Time
	if s.core.cfg.mergeWindow > 0 && pc.mergeKey != "" {
		now = s.core.now()
		if s.cursor > 0 {
			top := s.entryAt(s.cursor)
			if top.rev != s.core.savedRev &&
				s.core.lastMergeRev == top.rev &&
				top.mergeKey == pc.mergeKey &&
				s.core.withinMergeWindow(top.at, now) {
				rev := s.core.allocRev()
				top.state = s.cloneVal(next)
				if pc.label != "" {
					top.label = pc.label
				}
				top.at = now
				top.rev = rev
				s.core.lastMergeRev = rev
				s.state.Set(s.cloneVal(next))
				s.core.sync(s.buildMeta())
				return true
			}
		}
	}

	if s.cursor < s.count()-1 {
		end := s.head + s.cursor + 1
		clear(s.entries[end:])
		s.entries = s.entries[:end]
	}

	if n := s.count(); len(s.entries) == cap(s.entries) && s.head >= n && s.head > 0 {
		copy(s.entries[:n], s.entries[s.head:])
		clear(s.entries[n:])
		s.entries = s.entries[:n]
		s.head = 0
	}

	rev := s.core.allocRev()
	s.entries = append(s.entries, stackEntry[S]{
		state:    s.cloneVal(next),
		label:    pc.label,
		mergeKey: pc.mergeKey,
		at:       now,
		rev:      rev,
	})

	if s.core.cfg.limit > 0 && s.count()-1 > s.core.cfg.limit {
		drop := (s.count() - 1) - s.core.cfg.limit
		clear(s.entries[s.head : s.head+drop])
		s.head += drop
		s.entries[s.head].label = ""
		s.entries[s.head].mergeKey = ""
	}

	s.cursor = s.count() - 1
	if pc.mergeKey != "" && s.core.cfg.mergeWindow > 0 {
		s.core.lastMergeRev = rev
	} else {
		s.core.lastMergeRev = 0
	}

	s.state.Set(s.cloneVal(next))
	s.core.sync(s.buildMeta())
	return true
}

// Undo moves one step backward in the history timeline.
// Returns false if already at the baseline or called re-entrantly.
func (s *Stack[S]) Undo() bool {
	if s.core.phase != phaseIdle || s.cursor <= 0 {
		return false
	}
	s.core.phase = phaseApplying
	defer func() { s.core.phase = phaseIdle }()

	s.cursor--
	s.core.lastMergeRev = 0
	s.state.Set(s.cloneVal(s.entryAt(s.cursor).state))
	s.core.sync(s.buildMeta())
	return true
}

// Redo moves one step forward in the history timeline.
// Returns false if already at the latest entry or called re-entrantly.
func (s *Stack[S]) Redo() bool {
	if s.core.phase != phaseIdle || s.cursor >= s.count()-1 {
		return false
	}
	s.core.phase = phaseApplying
	defer func() { s.core.phase = phaseIdle }()

	s.cursor++
	s.core.lastMergeRev = 0
	s.state.Set(s.cloneVal(s.entryAt(s.cursor).state))
	s.core.sync(s.buildMeta())
	return true
}

// Jump moves directly to index in [0, Len].
// Returns false if index is out of range, equals the current index, or called re-entrantly.
func (s *Stack[S]) Jump(index int) bool {
	if s.core.phase != phaseIdle || index < 0 || index >= s.count() || index == s.cursor {
		return false
	}
	s.core.phase = phaseApplying
	defer func() { s.core.phase = phaseIdle }()

	s.cursor = index
	s.core.lastMergeRev = 0
	s.state.Set(s.cloneVal(s.entryAt(s.cursor).state))
	s.core.sync(s.buildMeta())
	return true
}

// Transaction groups multiple mutations into a single undo entry.
// Nested transactions flatten into the outermost transaction.
// Any returned error or panic rolls back to pre-transaction state (panics are re-panicked).
func (s *Stack[S]) Transaction(label string, fn func(tx *StackTx[S]) error) (err error) {
	if s.core.phase == phaseApplying {
		return ErrReentrant
	}
	if fn == nil {
		return nil
	}

	if s.core.phase == phaseTransaction && s.activeTx != nil {
		prevCur := s.cloneVal(s.activeTx.cur)
		prevModified := s.activeTx.modified
		completed := false
		defer func() {
			if !completed || err != nil {
				s.activeTx.cur = prevCur
				s.activeTx.modified = prevModified
			}
		}()
		err = fn(s.activeTx)
		completed = true
		return err
	}

	tx := &StackTx[S]{
		stack: s,
		cur:   s.cloneVal(s.entryAt(s.cursor).state),
	}
	s.activeTx = tx
	s.core.phase = phaseTransaction

	completed := false
	defer func() {
		if !completed || err != nil {
			var zero S
			tx.cur = zero
			tx.closed = true
			s.activeTx = nil
			s.core.phase = phaseIdle
		}
	}()

	err = fn(tx)
	completed = true
	if err != nil {
		return err
	}

	finalState := tx.cur
	modified := tx.modified
	var zero S
	tx.cur = zero
	tx.closed = true
	s.activeTx = nil
	s.core.phase = phaseIdle

	if !modified {
		return nil
	}
	s.commit(finalState, pushConfig{label: label})
	s.core.lastMergeRev = 0
	return nil
}

// StackTx represents an active Stack.Transaction working copy.
type StackTx[S any] struct {
	stack    *Stack[S]
	cur      S
	modified bool
	closed   bool
}

// State returns the current working state inside the transaction.
func (tx *StackTx[S]) State() S {
	return tx.stack.cloneVal(tx.cur)
}

// Set replaces the working state inside the transaction.
func (tx *StackTx[S]) Set(next S) {
	if tx.closed {
		return
	}
	tx.cur = tx.stack.cloneVal(next)
	tx.modified = true
}

// Update transforms the working state inside the transaction.
func (tx *StackTx[S]) Update(fn func(cur S) S) {
	if tx.closed || fn == nil {
		return
	}
	tx.cur = tx.stack.cloneVal(fn(tx.stack.cloneVal(tx.cur)))
	tx.modified = true
}

// MarkSaved marks the current revision as clean (saved).
func (s *Stack[S]) MarkSaved() {
	if s.core.phase != phaseIdle {
		return
	}
	s.core.phase = phaseApplying
	defer func() { s.core.phase = phaseIdle }()

	s.core.savedRev = s.entryAt(s.cursor).rev
	s.core.lastMergeRev = 0
	s.core.sync(s.buildMeta())
}

// Reset clears the history timeline and sets initial as a new clean baseline.
func (s *Stack[S]) Reset(initial S) {
	if s.core.phase != phaseIdle {
		return
	}
	s.core.phase = phaseApplying
	defer func() { s.core.phase = phaseIdle }()

	rev := s.core.allocRev()
	s.core.savedRev = rev
	s.core.lastMergeRev = 0

	clear(s.entries)
	s.head = 0
	s.entries = append(s.entries[:0], stackEntry[S]{
		state: s.cloneVal(initial),
		rev:   rev,
	})
	s.cursor = 0
	s.state.Set(s.cloneVal(initial))
	s.core.sync(s.buildMeta())
}

// CanUndo reactively reports whether at least one entry can be undone.
func (s *Stack[S]) CanUndo() bool { return s.core.canUndo.Get() }

// CanRedo reactively reports whether at least one entry can be redone.
func (s *Stack[S]) CanRedo() bool { return s.core.canRedo.Get() }

// IsDirty reactively reports whether the current state differs from the last savepoint.
func (s *Stack[S]) IsDirty() bool { return s.core.dirty.Get() }

// DirtySignal returns a read-only reactive bool reader for dirty state.
// Pass s.IsDirty or s.DirtySignal().Get to ui.Show and other ui.BoolValue bindings.
func (s *Stack[S]) DirtySignal() ui.Reader[bool] { return reader[bool]{s.core.dirty} }

// CanUndoSignal returns a read-only reactive bool reader for undo availability.
// Pass s.CanUndo or s.CanUndoSignal().Get to ui.Show and other ui.BoolValue bindings.
func (s *Stack[S]) CanUndoSignal() ui.Reader[bool] { return reader[bool]{s.core.canUndo} }

// CanRedoSignal returns a read-only reactive bool reader for redo availability.
// Pass s.CanRedo or s.CanRedoSignal().Get to ui.Show and other ui.BoolValue bindings.
func (s *Stack[S]) CanRedoSignal() ui.Reader[bool] { return reader[bool]{s.core.canRedo} }

// Meta reactively returns the current history navigation snapshot.
func (s *Stack[S]) Meta() Meta { return s.core.meta.Get() }

// PeekMeta returns the current history navigation snapshot without subscribing.
func (s *Stack[S]) PeekMeta() Meta { return s.core.meta.Peek() }
