package history

import (
	"errors"
	"time"

	"github.com/egoist/mygo/ui"
)

// Command represents a reversible domain operation.
type Command interface {
	Label() string
	Do() error
	Undo() error
}

// MergeableCommand is an optional zero-reflection upgrade for Command
// implementations that coalesce consecutive edits sharing the same MergeKey.
type MergeableCommand interface {
	Command
	MergeKey() string
	Merge(next Command) bool // mutates receiver in place if merged, returns true
}

type funcCmd struct {
	label string
	do    func() error
	undo  func() error
}

func (f funcCmd) Label() string { return f.label }

func (f funcCmd) Do() error {
	if f.do == nil {
		return nil
	}
	return f.do()
}

func (f funcCmd) Undo() error {
	if f.undo == nil {
		return nil
	}
	return f.undo()
}

// FuncCommand wraps plain do and undo closures into a Command.
func FuncCommand(label string, do, undo func() error) Command {
	return funcCmd{label: label, do: do, undo: undo}
}

type cmdEntry struct {
	cmd      Command
	rev      uint64
	mergeKey string
	at       time.Time
}

// Commands manages a command-pattern undo/redo history stack.
type Commands struct {
	core     historyCore
	baseRev  uint64
	entries  []cmdEntry
	head     int
	cursor   int
	activeTx *CommandTx
}

// NewCommands creates a command history stack configured with opts.
func NewCommands(opts ...Option) *Commands {
	cfg := defaultConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &Commands{
		core:    newHistoryCore(cfg),
		baseRev: 1,
	}
}

func (c *Commands) count() int {
	return len(c.entries) - c.head
}

func (c *Commands) entryAt(idx int) *cmdEntry {
	return &c.entries[c.head+idx]
}

func (c *Commands) currentRev() uint64 {
	if c.cursor == 0 {
		return c.baseRev
	}
	return c.entryAt(c.cursor - 1).rev
}

func (c *Commands) buildMeta() Meta {
	n := c.count()
	var undoLabel, redoLabel string
	if c.cursor > 0 {
		undoLabel = c.entryAt(c.cursor - 1).cmd.Label()
	}
	if c.cursor < n {
		redoLabel = c.entryAt(c.cursor).cmd.Label()
	}
	return Meta{
		CanUndo:   c.cursor > 0,
		CanRedo:   c.cursor < n,
		Dirty:     c.currentRev() != c.core.savedRev,
		UndoLabel: undoLabel,
		RedoLabel: redoLabel,
		Len:       n,
		Index:     c.cursor,
	}
}

// Execute runs cmd.Do() and pushes cmd onto the history stack only if Do returns nil.
func (c *Commands) Execute(cmd Command) error {
	if c.core.phase != phaseIdle {
		return ErrReentrant
	}
	if cmd == nil {
		return ErrNilCommand
	}

	c.core.phase = phaseApplying
	defer func() { c.core.phase = phaseIdle }()

	if err := cmd.Do(); err != nil {
		return err
	}
	c.pushCommitted(cmd, true)
	return nil
}

// Record pushes an already-applied command onto the history stack without calling cmd.Do().
func (c *Commands) Record(cmd Command) error {
	if c.core.phase != phaseIdle {
		return ErrReentrant
	}
	if cmd == nil {
		return ErrNilCommand
	}

	c.core.phase = phaseApplying
	defer func() { c.core.phase = phaseIdle }()

	c.pushCommitted(cmd, true)
	return nil
}

func (c *Commands) pushCommitted(cmd Command, allowMerge bool) {
	var mergeKey string
	var now time.Time
	if allowMerge && c.core.cfg.mergeWindow > 0 {
		if mc, ok := cmd.(MergeableCommand); ok {
			mergeKey = mc.MergeKey()
		}
	}

	if mergeKey != "" {
		now = c.core.now()
		if c.cursor > 0 {
			top := c.entryAt(c.cursor - 1)
			if top.rev != c.core.savedRev &&
				c.core.lastMergeRev == top.rev &&
				top.mergeKey == mergeKey &&
				c.core.withinMergeWindow(top.at, now) {
				if topMergeable, ok := top.cmd.(MergeableCommand); ok && topMergeable.Merge(cmd) {
					rev := c.core.allocRev()
					top.at = now
					top.rev = rev
					c.core.lastMergeRev = rev
					c.core.sync(c.buildMeta())
					return
				}
			}
		}
	}

	if c.cursor < c.count() {
		end := c.head + c.cursor
		clear(c.entries[end:])
		c.entries = c.entries[:end]
	}

	if n := c.count(); len(c.entries) == cap(c.entries) && c.head >= n && c.head > 0 {
		copy(c.entries[:n], c.entries[c.head:])
		clear(c.entries[n:])
		c.entries = c.entries[:n]
		c.head = 0
	}

	rev := c.core.allocRev()
	c.entries = append(c.entries, cmdEntry{
		cmd:      cmd,
		rev:      rev,
		mergeKey: mergeKey,
		at:       now,
	})

	if c.core.cfg.limit > 0 && c.count() > c.core.cfg.limit {
		drop := c.count() - c.core.cfg.limit
		c.baseRev = c.entries[c.head+drop-1].rev
		clear(c.entries[c.head : c.head+drop])
		c.head += drop
	}

	c.cursor = c.count()
	if mergeKey != "" && c.core.cfg.mergeWindow > 0 {
		c.core.lastMergeRev = rev
	} else {
		c.core.lastMergeRev = 0
	}

	c.core.sync(c.buildMeta())
}

// Undo reverses the command at the current cursor.
// Returns nil if nothing can be undone. If cmd.Undo() fails, the cursor is unchanged.
func (c *Commands) Undo() error {
	if c.core.phase != phaseIdle {
		return ErrReentrant
	}
	if c.cursor <= 0 {
		return nil
	}

	c.core.phase = phaseApplying
	defer func() { c.core.phase = phaseIdle }()

	if err := c.entryAt(c.cursor - 1).cmd.Undo(); err != nil {
		return err
	}
	c.cursor--
	c.core.lastMergeRev = 0
	c.core.sync(c.buildMeta())
	return nil
}

// Redo re-applies the command ahead of the current cursor.
// Returns nil if nothing can be redone. If cmd.Do() fails, the cursor is unchanged.
func (c *Commands) Redo() error {
	if c.core.phase != phaseIdle {
		return ErrReentrant
	}
	if c.cursor >= c.count() {
		return nil
	}

	c.core.phase = phaseApplying
	defer func() { c.core.phase = phaseIdle }()

	if err := c.entryAt(c.cursor).cmd.Do(); err != nil {
		return err
	}
	c.cursor++
	c.core.lastMergeRev = 0
	c.core.sync(c.buildMeta())
	return nil
}

// Transaction groups multiple commands executed or recorded in fn into a single
// composite undo entry. Nested transactions flatten into the outermost transaction.
// Any returned error or panic rolls back executed/recorded commands in reverse order;
// rollback errors are joined with the trigger error via errors.Join, and panics are re-panicked.
func (c *Commands) Transaction(label string, fn func(tx *CommandTx) error) (err error) {
	if c.core.phase == phaseApplying {
		return ErrReentrant
	}
	if fn == nil {
		return nil
	}

	if c.core.phase == phaseTransaction && c.activeTx != nil {
		startLen := len(c.activeTx.ops)
		completed := false
		defer func() {
			if !completed || err != nil {
				sub := c.activeTx.ops[startLen:]
				c.activeTx.ops = c.activeTx.ops[:startLen]
				defer clear(sub)
				rbErr := c.rollbackSlice(sub)
				if err != nil && rbErr != nil {
					err = errors.Join(err, rbErr)
				}
			}
		}()
		err = fn(c.activeTx)
		completed = true
		return err
	}

	tx := &CommandTx{c: c}
	c.activeTx = tx
	c.core.phase = phaseTransaction

	completed := false
	defer func() {
		if !completed || err != nil {
			ops := tx.ops
			tx.ops = nil
			tx.closed = true
			c.activeTx = nil
			defer func() {
				clear(ops)
				c.core.phase = phaseIdle
			}()
			rbErr := c.rollbackSlice(ops)
			if err != nil && rbErr != nil {
				err = errors.Join(err, rbErr)
			}
		}
	}()

	err = fn(tx)
	completed = true
	if err != nil {
		return err
	}

	ops := tx.ops
	tx.ops = nil
	tx.closed = true
	c.activeTx = nil

	if len(ops) == 0 {
		c.core.phase = phaseIdle
		return nil
	}

	c.core.phase = phaseApplying
	defer func() { c.core.phase = phaseIdle }()
	c.pushCommitted(&txCommand{label: label, cmds: ops}, false)
	return nil
}

func (c *Commands) rollbackSlice(ops []Command) error {
	if len(ops) == 0 {
		return nil
	}
	prevPhase := c.core.phase
	c.core.phase = phaseApplying
	defer func() { c.core.phase = prevPhase }()

	var errs []error
	for i := len(ops) - 1; i >= 0; i-- {
		if uErr := ops[i].Undo(); uErr != nil {
			errs = append(errs, uErr)
		}
	}
	return errors.Join(errs...)
}

// CommandTx collects commands inside Commands.Transaction.
type CommandTx struct {
	c      *Commands
	ops    []Command
	closed bool
}

// Execute runs cmd.Do() and appends cmd to the transaction if Do returns nil.
func (tx *CommandTx) Execute(cmd Command) error {
	if tx.closed || tx.c.core.phase != phaseTransaction {
		return ErrReentrant
	}
	if cmd == nil {
		return ErrNilCommand
	}

	tx.c.core.phase = phaseApplying
	defer func() { tx.c.core.phase = phaseTransaction }()

	if err := cmd.Do(); err != nil {
		return err
	}
	tx.ops = append(tx.ops, cmd)
	return nil
}

// Record appends an already-applied command to the transaction without calling cmd.Do().
func (tx *CommandTx) Record(cmd Command) {
	if tx.closed || cmd == nil || tx.c.core.phase != phaseTransaction {
		return
	}
	tx.ops = append(tx.ops, cmd)
}

type txCommand struct {
	label string
	cmds  []Command
}

func (t *txCommand) Label() string { return t.label }

func (t *txCommand) Do() error {
	for i := range t.cmds {
		if err := t.cmds[i].Do(); err != nil {
			var errs []error
			errs = append(errs, err)
			for j := i - 1; j >= 0; j-- {
				if uErr := t.cmds[j].Undo(); uErr != nil {
					errs = append(errs, uErr)
				}
			}
			return errors.Join(errs...)
		}
	}
	return nil
}

func (t *txCommand) Undo() error {
	for i := len(t.cmds) - 1; i >= 0; i-- {
		if err := t.cmds[i].Undo(); err != nil {
			var errs []error
			errs = append(errs, err)
			for j := i + 1; j < len(t.cmds); j++ {
				if dErr := t.cmds[j].Do(); dErr != nil {
					errs = append(errs, dErr)
				}
			}
			return errors.Join(errs...)
		}
	}
	return nil
}

// MarkSaved marks the current revision as clean (saved).
func (c *Commands) MarkSaved() {
	if c.core.phase != phaseIdle {
		return
	}
	c.core.phase = phaseApplying
	defer func() { c.core.phase = phaseIdle }()

	c.core.savedRev = c.currentRev()
	c.core.lastMergeRev = 0
	c.core.sync(c.buildMeta())
}

// Clear drops all command entries while preserving dirty status relative to the
// current revision and any active savepoint.
func (c *Commands) Clear() {
	if c.core.phase != phaseIdle {
		return
	}
	c.core.phase = phaseApplying
	defer func() { c.core.phase = phaseIdle }()

	c.baseRev = c.currentRev()
	c.core.lastMergeRev = 0
	clear(c.entries)
	c.entries = c.entries[:0]
	c.head = 0
	c.cursor = 0
	c.core.sync(c.buildMeta())
}

// CanUndo reactively reports whether at least one command can be undone.
func (c *Commands) CanUndo() bool { return c.core.canUndo.Get() }

// CanRedo reactively reports whether at least one command can be redone.
func (c *Commands) CanRedo() bool { return c.core.canRedo.Get() }

// IsDirty reactively reports whether the current state differs from the last savepoint.
func (c *Commands) IsDirty() bool { return c.core.dirty.Get() }

// DirtySignal returns the underlying reactive bool signal for dirty state.
// Treat the returned signal as read-only; do not call Set on it directly.
func (c *Commands) DirtySignal() *ui.Signal[bool] { return c.core.dirty }

// CanUndoSignal returns the underlying reactive bool signal for undo availability.
// Treat the returned signal as read-only; do not call Set on it directly.
func (c *Commands) CanUndoSignal() *ui.Signal[bool] { return c.core.canUndo }

// CanRedoSignal returns the underlying reactive bool signal for redo availability.
// Treat the returned signal as read-only; do not call Set on it directly.
func (c *Commands) CanRedoSignal() *ui.Signal[bool] { return c.core.canRedo }

// Meta reactively returns the current history navigation snapshot.
func (c *Commands) Meta() Meta { return c.core.meta.Get() }

// PeekMeta returns the current history navigation snapshot without subscribing.
func (c *Commands) PeekMeta() Meta { return c.core.meta.Peek() }
