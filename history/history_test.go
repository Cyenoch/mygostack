package history_test

import (
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"testing"
	"time"
	"weak"

	"github.com/Cyenoch/mygostack/history"
	"github.com/egoist/mygo/ui"
)

type manualClock struct {
	now time.Time
}

func (c *manualClock) Now() time.Time { return c.now }

func (c *manualClock) Advance(d time.Duration) {
	c.now = c.now.Add(d)
}

func assertTesterClean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.OwnedWrites(); len(got) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", got)
	}
	if got := tt.Untracked(); len(got) > 0 {
		t.Fatalf("unexpected Untracked reads: %v", got)
	}
	if got := tt.StaticEffects(); len(got) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", got)
	}
}

func TestStackBasicNavigationAndLabels(t *testing.T) {
	s := history.NewStack("init")

	if got := s.Peek(); got != "init" {
		t.Fatalf("initial Peek = %q, want %q", got, "init")
	}
	if got := s.State(); got != "init" {
		t.Fatalf("initial State = %q, want %q", got, "init")
	}
	if got := s.StateSignal().Peek(); got != "init" {
		t.Fatalf("initial StateSignal.Peek = %q, want %q", got, "init")
	}

	m := s.PeekMeta()
	if m != (history.Meta{}) {
		t.Fatalf("initial Meta = %+v, want zero Meta", m)
	}
	if s.Undo() || s.Redo() || s.Jump(0) || s.Jump(-1) || s.Jump(1) {
		t.Fatal("expected initial Undo/Redo/Jump to return false")
	}

	if !s.Push("v1", history.WithLabel("edit 1")) {
		t.Fatal("Push v1 returned false")
	}
	if !s.Update(func(cur string) string { return cur + "+v2" }, history.WithLabel("edit 2")) {
		t.Fatal("Update v2 returned false")
	}

	m = s.PeekMeta()
	want := history.Meta{
		CanUndo:   true,
		CanRedo:   false,
		Dirty:     true,
		UndoLabel: "edit 2",
		RedoLabel: "",
		Len:       2,
		Index:     2,
	}
	if m != want {
		t.Fatalf("after pushes Meta = %+v, want %+v", m, want)
	}

	if !s.Undo() {
		t.Fatal("Undo 1 failed")
	}
	if got := s.Peek(); got != "v1" {
		t.Fatalf("after Undo 1 state = %q, want %q", got, "v1")
	}
	m = s.PeekMeta()
	if !m.CanUndo || !m.CanRedo || !m.Dirty || m.UndoLabel != "edit 1" || m.RedoLabel != "edit 2" || m.Len != 2 || m.Index != 1 {
		t.Fatalf("after Undo 1 Meta = %+v", m)
	}

	if !s.Undo() {
		t.Fatal("Undo 2 failed")
	}
	if got := s.Peek(); got != "init" {
		t.Fatalf("after Undo 2 state = %q, want %q", got, "init")
	}
	if s.IsDirty() {
		t.Fatal("expected clean after undoing back to baseline")
	}
	if s.CanUndo() || !s.CanRedo() {
		t.Fatalf("unexpected CanUndo=%v CanRedo=%v at baseline", s.CanUndo(), s.CanRedo())
	}

	if !s.Jump(2) {
		t.Fatal("Jump(2) failed")
	}
	if got := s.Peek(); got != "v1+v2" || !s.IsDirty() {
		t.Fatalf("after Jump(2) state=%q dirty=%v", got, s.IsDirty())
	}
	if s.Jump(2) {
		t.Fatal("Jump to current index should return false")
	}
	if !s.Jump(0) || s.Peek() != "init" || s.IsDirty() {
		t.Fatalf("Jump(0) failed: state=%q dirty=%v", s.Peek(), s.IsDirty())
	}
	if !s.Redo() || s.Peek() != "v1" {
		t.Fatalf("Redo after Jump(0) failed: state=%q", s.Peek())
	}

	// Pushing on non-tip truncates forward branch.
	if !s.Push("branch", history.WithLabel("branch")) {
		t.Fatal("Push branch failed")
	}
	m = s.PeekMeta()
	if m.CanRedo || m.Len != 2 || m.Index != 2 || m.UndoLabel != "branch" {
		t.Fatalf("after branch Meta = %+v", m)
	}
}

func TestStackCloneAndEqual(t *testing.T) {
	initial := map[string]int{"a": 1}
	s := history.WithClone(maps.Clone[map[string]int]).
		WithEqual(maps.Equal[map[string]int]).
		NewStack(initial, history.WithLimit(10))

	// Mutating initial after construction must not affect baseline.
	initial["a"] = 999
	if got := s.Peek()["a"]; got != 1 {
		t.Fatalf("baseline corrupted by external mutation: got %d, want 1", got)
	}

	// Mutating Peek result must not corrupt internal snapshot.
	peeked := s.Peek()
	peeked["a"] = 888
	if got := s.State()["a"]; got != 1 {
		t.Fatalf("internal snapshot corrupted via Peek: got %d, want 1", got)
	}

	// Equal push is a no-op and returns false.
	if s.Push(map[string]int{"a": 1}) {
		t.Fatal("equal Push should return false")
	}
	if s.PeekMeta().Len != 0 || s.IsDirty() {
		t.Fatalf("equal Push mutated history: %+v", s.PeekMeta())
	}

	// Push, undo, then equal push must NOT truncate redo branch.
	if !s.Push(map[string]int{"a": 2}) {
		t.Fatal("Push a=2 failed")
	}
	if !s.Undo() {
		t.Fatal("Undo failed")
	}
	if s.Update(func(cur map[string]int) map[string]int { return cur }) {
		t.Fatal("no-op Update should return false")
	}
	if !s.CanRedo() {
		t.Fatal("no-op Update truncated redo branch")
	}

	if !s.Redo() || s.Peek()["a"] != 2 {
		t.Fatalf("Redo failed after no-op Update: %v", s.Peek())
	}
}

func TestStackSavepointAndLimitEviction(t *testing.T) {
	s := history.NewStack(0, history.WithLimit(2))

	s.Push(1)
	s.MarkSaved()
	if s.IsDirty() {
		t.Fatal("expected clean immediately after MarkSaved")
	}

	s.Push(2)
	if !s.IsDirty() {
		t.Fatal("expected dirty after push")
	}
	if !s.Undo() || s.Peek() != 1 || s.IsDirty() {
		t.Fatalf("undo to savepoint failed: state=%d dirty=%v", s.Peek(), s.IsDirty())
	}
	if !s.Undo() || s.Peek() != 0 || !s.IsDirty() {
		t.Fatalf("undo before savepoint should be dirty: state=%d dirty=%v", s.Peek(), s.IsDirty())
	}
	if !s.Redo() || s.Peek() != 1 || s.IsDirty() {
		t.Fatalf("redo back to savepoint should be clean: state=%d dirty=%v", s.Peek(), s.IsDirty())
	}

	// Undo before savepoint and branch: original savepoint truncated -> stays dirty.
	s.Undo()
	s.Push(99)
	if !s.IsDirty() {
		t.Fatal("expected dirty on new branch after truncating savepoint")
	}
	s.Undo()
	if !s.IsDirty() {
		t.Fatal("expected dirty even at baseline because savedRev was at truncated branch")
	}

	// Reset creates new clean baseline.
	s.Reset(10)
	if s.IsDirty() || s.Peek() != 10 || s.PeekMeta().Len != 0 {
		t.Fatalf("Reset failed: state=%d dirty=%v meta=%+v", s.Peek(), s.IsDirty(), s.PeekMeta())
	}

	// Savepoint evicted by Limit -> stays dirty across all reachable states.
	s.Push(11) // rev A (savepoint is 10)
	s.Push(12) // rev B
	s.Push(13) // evicts 10 -> baseline becomes 11!
	if s.PeekMeta().Len != 2 {
		t.Fatalf("expected Len=2 with Limit=2, got %d", s.PeekMeta().Len)
	}
	for s.Undo() {
	}
	if s.Peek() != 11 || !s.IsDirty() {
		t.Fatalf("evicted savepoint must remain dirty at baseline: state=%d dirty=%v", s.Peek(), s.IsDirty())
	}

	// Savepoint at entry that becomes baseline via Limit eviction stays clean at index 0.
	s.Reset(20)
	s.Push(21)
	s.MarkSaved() // savepoint is 21
	s.Push(22)
	s.Push(23) // evicts 20 -> baseline becomes 21 (the savepoint!)
	for s.Undo() {
	}
	if s.Peek() != 21 || s.IsDirty() {
		t.Fatalf("savepoint promoted to baseline should be clean: state=%d dirty=%v", s.Peek(), s.IsDirty())
	}
}

func TestStackMergeWindowAndSavepointProtection(t *testing.T) {
	clk := &manualClock{now: time.Unix(1000, 0)}
	s := history.NewStack(
		"",
		history.WithMergeWindow(500*time.Millisecond),
		history.WithClock(clk),
	)

	s.Push("a", history.WithMergeKey("type"), history.WithLabel("type a"))
	clk.Advance(200 * time.Millisecond)
	s.Push("ab", history.WithMergeKey("type"), history.WithLabel("type ab"))
	clk.Advance(200 * time.Millisecond)
	s.Push("abc", history.WithMergeKey("type"), history.WithLabel("type abc"))

	if m := s.PeekMeta(); m.Len != 1 || m.Index != 1 || m.UndoLabel != "type abc" {
		t.Fatalf("expected 3 edits to coalesce into 1 entry, got %+v", m)
	}

	// Savepoint MUST prevent subsequent same-key edit from overwriting saved state.
	s.MarkSaved()
	clk.Advance(100 * time.Millisecond)
	s.Push("abcd", history.WithMergeKey("type"), history.WithLabel("type abcd"))

	if m := s.PeekMeta(); m.Len != 2 || !m.Dirty {
		t.Fatalf("expected new entry after savepoint, got %+v", m)
	}
	if !s.Undo() || s.Peek() != "abc" || s.IsDirty() {
		t.Fatalf("Undo should return to exact saved snapshot 'abc' and clean: state=%q dirty=%v", s.Peek(), s.IsDirty())
	}

	// Undo breaks merge chain; next edit within window must not merge into prior entry.
	s.Redo()
	s.Undo()
	clk.Advance(50 * time.Millisecond)
	s.Push("abc!", history.WithMergeKey("type"))
	if s.PeekMeta().Len != 2 {
		t.Fatalf("expected non-merged entry after Undo, got Len=%d", s.PeekMeta().Len)
	}

	// Advancing past merge window creates a new entry.
	clk.Advance(500 * time.Millisecond)
	s.Push("abc!?", history.WithMergeKey("type"))
	if s.PeekMeta().Len != 3 {
		t.Fatalf("expected new entry after merge window expired, got Len=%d", s.PeekMeta().Len)
	}
}

func TestStackTransactions(t *testing.T) {
	s := history.WithClone(slices.Clone[[]int]).
		WithEqual(slices.Equal[[]int]).
		NewStack([]int{1})

	// Empty transaction pushes nothing.
	if err := s.Transaction("noop", func(tx *history.StackTx[[]int]) error {
		_ = tx.State()
		return nil
	}); err != nil {
		t.Fatalf("empty Transaction error: %v", err)
	}
	if s.PeekMeta().Len != 0 {
		t.Fatalf("empty Transaction pushed entry: %+v", s.PeekMeta())
	}

	// Nested transaction flattens into single entry; inner error caught by outer rolls back inner only.
	sentinel := errors.New("inner fail")
	err := s.Transaction("outer", func(tx *history.StackTx[[]int]) error {
		tx.Update(func(cur []int) []int { return append(cur, 2) })
		innerErr := s.Transaction("inner-fail", func(tx2 *history.StackTx[[]int]) error {
			tx2.Set([]int{99, 100})
			return sentinel
		})
		if !errors.Is(innerErr, sentinel) {
			return fmt.Errorf("unexpected inner error: %w", innerErr)
		}
		if !slices.Equal(tx.State(), []int{1, 2}) {
			return fmt.Errorf("inner rollback failed, got %v", tx.State())
		}
		return s.Transaction("inner-ok", func(tx2 *history.StackTx[[]int]) error {
			tx2.Update(func(cur []int) []int { return append(cur, 3) })
			return nil
		})
	})
	if err != nil {
		t.Fatalf("outer Transaction failed: %v", err)
	}
	if m := s.PeekMeta(); m.Len != 1 || m.UndoLabel != "outer" {
		t.Fatalf("flattened Transaction meta = %+v", m)
	}
	if !slices.Equal(s.Peek(), []int{1, 2, 3}) {
		t.Fatalf("unexpected state after Transaction: %v", s.Peek())
	}

	// Outer error rolls back completely.
	failErr := errors.New("boom")
	err = s.Transaction("bad", func(tx *history.StackTx[[]int]) error {
		tx.Set([]int{7, 8, 9})
		return failErr
	})
	if !errors.Is(err, failErr) {
		t.Fatalf("expected %v, got %v", failErr, err)
	}
	if !slices.Equal(s.Peek(), []int{1, 2, 3}) || s.PeekMeta().Len != 1 {
		t.Fatalf("failed Transaction mutated stack: state=%v meta=%+v", s.Peek(), s.PeekMeta())
	}

	// Panic rolls back and re-panics.
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_ = s.Transaction("panic", func(tx *history.StackTx[[]int]) error {
			tx.Set([]int{42})
			return s.Transaction("nested-panic", func(tx2 *history.StackTx[[]int]) error {
				tx2.Set([]int{43})
				panic("kaboom")
			})
		})
	}()
	if recovered != "kaboom" {
		t.Fatalf("expected re-panicked 'kaboom', got %v", recovered)
	}
	if !slices.Equal(s.Peek(), []int{1, 2, 3}) || s.PeekMeta().Len != 1 {
		t.Fatalf("panicking Transaction mutated stack: state=%v meta=%+v", s.Peek(), s.PeekMeta())
	}

	// Reentrant calls inside Transaction or Update are blocked.
	err = s.Transaction("reentrant-check", func(tx *history.StackTx[[]int]) error {
		if s.Push([]int{0}) || s.Undo() || s.Redo() || s.Jump(0) {
			t.Fatal("reentrant Stack operations should return false inside Transaction")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("reentrant-check failed: %v", err)
	}
}

type addCmd struct {
	label  string
	key    string
	target *int
	delta  int
	reject bool
}

func (c *addCmd) Label() string    { return c.label }
func (c *addCmd) MergeKey() string { return c.key }

func (c *addCmd) Do() error {
	*c.target += c.delta
	return nil
}

func (c *addCmd) Undo() error {
	*c.target -= c.delta
	return nil
}

func (c *addCmd) Merge(next history.Command) bool {
	if c.reject {
		return false
	}
	o, ok := next.(*addCmd)
	if !ok || o.target != c.target {
		return false
	}
	c.delta += o.delta
	if o.label != "" {
		c.label = o.label
	}
	return true
}

func TestCommandsLifecycleMergeAndSavepoint(t *testing.T) {
	clk := &manualClock{now: time.Unix(2000, 0)}
	c := history.NewCommands(
		history.WithLimit(2),
		history.WithMergeWindow(300*time.Millisecond),
		history.WithClock(clk),
	)

	val := 0
	if err := c.Execute(nil); !errors.Is(err, history.ErrNilCommand) {
		t.Fatalf("Execute(nil) = %v, want ErrNilCommand", err)
	}
	if err := c.Record(nil); !errors.Is(err, history.ErrNilCommand) {
		t.Fatalf("Record(nil) = %v, want ErrNilCommand", err)
	}

	// Failed Do leaves history untouched.
	doFail := errors.New("do failed")
	err := c.Execute(history.FuncCommand("fail", func() error { return doFail }, nil))
	if !errors.Is(err, doFail) || c.PeekMeta().Len != 0 || c.IsDirty() {
		t.Fatalf("failed Execute polluted history: err=%v meta=%+v", err, c.PeekMeta())
	}

	// MergeableCommand coalescing within merge window.
	if err := c.Execute(&addCmd{label: "+1", key: "nudge", target: &val, delta: 1}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(100 * time.Millisecond)
	if err := c.Execute(&addCmd{label: "+3", key: "nudge", target: &val, delta: 2}); err != nil {
		t.Fatal(err)
	}
	if val != 3 || c.PeekMeta().Len != 1 || c.PeekMeta().UndoLabel != "+3" {
		t.Fatalf("unexpected merged state: val=%d meta=%+v", val, c.PeekMeta())
	}

	// Savepoint blocks merge even within window.
	c.MarkSaved()
	if c.IsDirty() {
		t.Fatal("expected clean after MarkSaved")
	}
	clk.Advance(50 * time.Millisecond)
	if err := c.Execute(&addCmd{label: "+4", key: "nudge", target: &val, delta: 4}); err != nil {
		t.Fatal(err)
	}
	if val != 7 || c.PeekMeta().Len != 2 || !c.IsDirty() {
		t.Fatalf("savepoint merge protection failed: val=%d meta=%+v", val, c.PeekMeta())
	}
	if err := c.Undo(); err != nil {
		t.Fatal(err)
	}
	if val != 3 || c.IsDirty() {
		t.Fatalf("Undo should return to saved val=3 and clean: val=%d dirty=%v", val, c.IsDirty())
	}

	// Record already-applied edit and test Limit eviction preserving savepoint on baseline.
	if err := c.Redo(); err != nil {
		t.Fatal(err)
	}
	val += 10
	if err := c.Record(history.FuncCommand("drag", func() error { val += 10; return nil }, func() error { val -= 10; return nil })); err != nil {
		t.Fatal(err)
	}
	// Limit=2 evicted the "+3" entry (savepoint), so val=3 is now the baseline!
	if c.PeekMeta().Len != 2 {
		t.Fatalf("expected Len=2 after eviction, got %d", c.PeekMeta().Len)
	}
	if err := c.Undo(); err != nil {
		t.Fatal(err)
	}
	if err := c.Undo(); err != nil {
		t.Fatal(err)
	}
	if val != 3 || c.IsDirty() || c.CanUndo() {
		t.Fatalf("after undoing to evicted savepoint baseline: val=%d dirty=%v canUndo=%v", val, c.IsDirty(), c.CanUndo())
	}

	// Clear keeps dirty when dirty, keeps clean when clean.
	c.Clear()
	if c.IsDirty() || c.PeekMeta().Len != 0 {
		t.Fatalf("Clear from clean should stay clean: meta=%+v", c.PeekMeta())
	}
	if err := c.Execute(&addCmd{label: "+5", target: &val, delta: 5}); err != nil {
		t.Fatal(err)
	}
	c.Clear()
	if !c.IsDirty() || c.PeekMeta().Len != 0 {
		t.Fatalf("Clear from dirty must remain dirty: meta=%+v", c.PeekMeta())
	}

	// MergeableCommand returning false creates a separate entry.
	c.MarkSaved()
	if err := c.Execute(&addCmd{label: "locked", key: "k", target: &val, delta: 1, reject: true}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(10 * time.Millisecond)
	if err := c.Execute(&addCmd{label: "next", key: "k", target: &val, delta: 2}); err != nil {
		t.Fatal(err)
	}
	if c.PeekMeta().Len != 2 {
		t.Fatalf("rejected Merge should create 2 entries, got Len=%d", c.PeekMeta().Len)
	}
}

func TestStackUnlimitedAndClosedTxSafety(t *testing.T) {
	s := history.NewStack(0, history.WithLimit(0))
	for i := 1; i <= 150; i++ {
		s.Push(i)
	}
	if m := s.PeekMeta(); m.Len != 150 || m.Index != 150 {
		t.Fatalf("unlimited stack expected Len=150, got %+v", m)
	}

	var leakedTx *history.StackTx[int]
	if err := s.Transaction("ok", func(tx *history.StackTx[int]) error {
		leakedTx = tx
		tx.Set(999)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Mutating closed tx must be a safe no-op.
	leakedTx.Set(12345)
	leakedTx.Update(func(x int) int { return x + 1 })
	if s.Peek() != 999 {
		t.Fatalf("closed StackTx mutated stack: %d", s.Peek())
	}
}

func TestCommandsTxCommandPartialUndoRedoFailure(t *testing.T) {
	c := history.NewCommands()
	val := 0
	failOnSecondDo := false
	failOnFirstUndo := false
	doErr := errors.New("redo step 2 failed")
	undoErr := errors.New("undo step 1 failed")

	err := c.Transaction("two-step", func(tx *history.CommandTx) error {
		if err := tx.Execute(history.FuncCommand("s1",
			func() error { val += 10; return nil },
			func() error {
				if failOnFirstUndo {
					return undoErr
				}
				val -= 10
				return nil
			},
		)); err != nil {
			return err
		}
		return tx.Execute(history.FuncCommand("s2",
			func() error {
				if failOnSecondDo {
					return doErr
				}
				val += 20
				return nil
			},
			func() error { val -= 20; return nil },
		))
	})
	if err != nil || val != 30 {
		t.Fatalf("setup failed: val=%d err=%v", val, err)
	}

	// Undo succeeds, then Redo fails at s2 -> rolls back s1, cursor stays at 0.
	if err := c.Undo(); err != nil || val != 0 {
		t.Fatalf("Undo failed: val=%d err=%v", val, err)
	}
	failOnSecondDo = true
	if err := c.Redo(); !errors.Is(err, doErr) {
		t.Fatalf("expected doErr, got %v", err)
	}
	if val != 0 || c.PeekMeta().Index != 0 {
		t.Fatalf("failed Redo did not roll back s1 or moved cursor: val=%d meta=%+v", val, c.PeekMeta())
	}

	// Now Redo succeeds, then Undo fails at s1 -> rolls back s2.Do(), cursor stays at 1.
	failOnSecondDo = false
	if err := c.Redo(); err != nil || val != 30 {
		t.Fatalf("Redo failed: val=%d err=%v", val, err)
	}
	failOnFirstUndo = true
	if err := c.Undo(); !errors.Is(err, undoErr) {
		t.Fatalf("expected undoErr, got %v", err)
	}
	if val != 30 || c.PeekMeta().Index != 1 {
		t.Fatalf("failed Undo did not restore s2 or moved cursor: val=%d meta=%+v", val, c.PeekMeta())
	}
}

func TestCommandsTransactionRollbackAndJoinErrors(t *testing.T) {
	c := history.NewCommands()
	val := 0

	// Error during transaction joins rollback undo errors with trigger error.
	causeErr := errors.New("step 3 failed")
	undoErr := errors.New("step 1 undo failed")
	err := c.Transaction("batch", func(tx *history.CommandTx) error {
		if err := tx.Execute(history.FuncCommand("s1",
			func() error { val += 1; return nil },
			func() error { val -= 1; return undoErr },
		)); err != nil {
			return err
		}
		val += 10
		tx.Record(history.FuncCommand("s2",
			func() error { val += 10; return nil },
			func() error { val -= 10; return nil },
		))
		return causeErr
	})
	if !errors.Is(err, causeErr) || !errors.Is(err, undoErr) {
		t.Fatalf("expected joined causeErr and undoErr, got %v", err)
	}
	if val != 0 || c.PeekMeta().Len != 0 || c.IsDirty() {
		t.Fatalf("rollback state mismatch: val=%d meta=%+v", val, c.PeekMeta())
	}

	// Nested transaction: inner failure caught by outer rolls back only inner.
	innerFail := errors.New("inner fail")
	err = c.Transaction("outer", func(tx *history.CommandTx) error {
		if err := tx.Execute(&addCmd{label: "a", target: &val, delta: 2}); err != nil {
			return err
		}
		subErr := c.Transaction("inner", func(tx2 *history.CommandTx) error {
			if err := tx2.Execute(&addCmd{label: "b", target: &val, delta: 100}); err != nil {
				return err
			}
			return innerFail
		})
		if !errors.Is(subErr, innerFail) {
			return subErr
		}
		return c.Transaction("inner-ok", func(tx2 *history.CommandTx) error {
			return tx2.Execute(&addCmd{label: "c", target: &val, delta: 3})
		})
	})
	if err != nil {
		t.Fatalf("outer Transaction failed: %v", err)
	}
	if val != 5 || c.PeekMeta().Len != 1 || c.PeekMeta().UndoLabel != "outer" {
		t.Fatalf("flattened Commands.Transaction mismatch: val=%d meta=%+v", val, c.PeekMeta())
	}

	if err := c.Undo(); err != nil || val != 0 {
		t.Fatalf("Undo transaction failed: val=%d err=%v", val, err)
	}
	if err := c.Redo(); err != nil || val != 5 {
		t.Fatalf("Redo transaction failed: val=%d err=%v", val, err)
	}

	// Panic inside nested transaction rolls back all and re-panics.
	var panicked any
	func() {
		defer func() { panicked = recover() }()
		_ = c.Transaction("panic-outer", func(tx *history.CommandTx) error {
			_ = tx.Execute(&addCmd{target: &val, delta: 50})
			return c.Transaction("panic-inner", func(tx2 *history.CommandTx) error {
				_ = tx2.Execute(&addCmd{target: &val, delta: 50})
				panic("tx-panic")
			})
		})
	}()
	if panicked != "tx-panic" {
		t.Fatalf("expected tx-panic, got %v", panicked)
	}
	if val != 5 || c.PeekMeta().Len != 1 {
		t.Fatalf("panic rollback corrupted state: val=%d meta=%+v", val, c.PeekMeta())
	}
}

func TestReentrantErrors(t *testing.T) {
	c := history.NewCommands()
	var reentrantErrs []error

	err := c.Execute(history.FuncCommand("reentrant", func() error {
		reentrantErrs = append(reentrantErrs,
			c.Execute(history.FuncCommand("inner", nil, nil)),
			c.Record(history.FuncCommand("inner", nil, nil)),
			c.Undo(),
			c.Redo(),
			c.Transaction("nested", func(tx *history.CommandTx) error { return nil }),
		)
		return nil
	}, func() error {
		reentrantErrs = append(reentrantErrs,
			c.Execute(history.FuncCommand("undo-inner", nil, nil)),
			c.Undo(),
			c.Redo(),
		)
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Undo(); err != nil {
		t.Fatal(err)
	}
	for i, re := range reentrantErrs {
		if !errors.Is(re, history.ErrReentrant) {
			t.Fatalf("reentrant check #%d = %v, want ErrReentrant", i, re)
		}
	}

	// Inside Transaction, direct c.Execute/Record/Undo/Redo return ErrReentrant,
	// and inside tx.Execute's Do(), tx.Execute and c.Transaction return ErrReentrant.
	err = c.Transaction("tx-reentrant", func(tx *history.CommandTx) error {
		for _, re := range []error{
			c.Execute(history.FuncCommand("x", nil, nil)),
			c.Record(history.FuncCommand("x", nil, nil)),
			c.Undo(),
			c.Redo(),
		} {
			if !errors.Is(re, history.ErrReentrant) {
				return fmt.Errorf("expected ErrReentrant, got %w", re)
			}
		}
		return tx.Execute(history.FuncCommand("sub", func() error {
			if !errors.Is(tx.Execute(history.FuncCommand("sub2", nil, nil)), history.ErrReentrant) {
				return errors.New("tx.Execute inside Do did not return ErrReentrant")
			}
			if !errors.Is(c.Transaction("sub-tx", func(*history.CommandTx) error { return nil }), history.ErrReentrant) {
				return errors.New("c.Transaction inside Do did not return ErrReentrant")
			}
			return nil
		}, nil))
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNoMemoryLeakOnEvictionAndTruncation(t *testing.T) {
	type payload struct {
		data [1024]byte
	}
	var wpEvicted, wpTruncated weak.Pointer[payload]

	s := history.NewStack(&payload{}, history.WithLimit(2))
	p1 := &payload{}
	wpEvicted = weak.Make(p1)
	s.Push(p1)
	p1 = nil
	s.Push(&payload{})
	s.Push(&payload{}) // evicts p1

	s.Undo()
	pBranch := &payload{}
	wpTruncated = weak.Make(pBranch)
	s.Push(pBranch) // pBranch becomes tip
	pBranch = nil
	s.Undo()
	s.Push(&payload{}) // truncates pBranch

	// Weak pointer check for Commands eviction & truncation.
	cmdEvicted := &payload{}
	wpCmdEvicted := weak.Make(cmdEvicted)
	cmdTruncated := &payload{}
	wpCmdTruncated := weak.Make(cmdTruncated)

	c := history.NewCommands(history.WithLimit(2))
	makeCmd := func(label string, p *payload) history.Command {
		return history.FuncCommand(label, nil, func() error {
			_ = p.data[0]
			return nil
		})
	}
	_ = c.Record(makeCmd("p1", cmdEvicted))
	cmdEvicted = nil
	_ = c.Record(history.FuncCommand("p2", nil, nil))
	_ = c.Record(history.FuncCommand("p3", nil, nil)) // evicts p1

	_ = c.Undo()
	_ = c.Record(makeCmd("pBranch", cmdTruncated))
	cmdTruncated = nil
	_ = c.Undo()
	_ = c.Record(history.FuncCommand("p4", nil, nil)) // truncates pBranch

	for range 5 {
		runtime.GC()
	}
	if wpEvicted.Value() != nil {
		t.Fatal("evicted snapshot was retained in memory")
	}
	if wpTruncated.Value() != nil {
		t.Fatal("truncated redo snapshot was retained in memory")
	}
	if wpCmdEvicted.Value() != nil {
		t.Fatal("evicted command was retained in memory")
	}
	if wpCmdTruncated.Value() != nil {
		t.Fatal("truncated redo command was retained in memory")
	}
}

func TestCommandsTransactionRollbackPanicRecovery(t *testing.T) {
	c := history.NewCommands()
	val := 0

	// Outer rollback panic: Execute, Undo, Redo, and new Transaction must still work after recovery.
	var outerRecovered any
	func() {
		defer func() { outerRecovered = recover() }()
		_ = c.Transaction("outer-panic", func(tx *history.CommandTx) error {
			_ = tx.Execute(history.FuncCommand("s1",
				func() error { val += 10; return nil },
				func() error { panic("undo-boom") },
			))
			return errors.New("trigger-rollback")
		})
	}()
	if outerRecovered != "undo-boom" {
		t.Fatalf("expected undo-boom panic, got %v", outerRecovered)
	}
	if val != 10 {
		t.Fatalf("unexpected val=%d", val)
	}
	if err := c.Execute(&addCmd{label: "after", target: &val, delta: 5}); err != nil {
		t.Fatalf("Commands stuck after rollback panic: %v", err)
	}
	if val != 15 || c.PeekMeta().Len != 1 {
		t.Fatalf("unexpected post-recovery state: val=%d meta=%+v", val, c.PeekMeta())
	}

	// Nested rollback panic: inner ops must be detached before Undo so outer does not re-run inner Undo.
	innerUndoCalls := 0
	outerUndoCalls := 0
	var nestedRecovered any
	func() {
		defer func() { nestedRecovered = recover() }()
		_ = c.Transaction("outer", func(tx *history.CommandTx) error {
			_ = tx.Execute(history.FuncCommand("outer-op",
				func() error { return nil },
				func() error { outerUndoCalls++; return nil },
			))
			_ = c.Transaction("inner", func(tx2 *history.CommandTx) error {
				_ = tx2.Execute(history.FuncCommand("inner-op",
					func() error { return nil },
					func() error {
						innerUndoCalls++
						panic("inner-undo-boom")
					},
				))
				return errors.New("inner-fail")
			})
			return nil
		})
	}()
	if nestedRecovered != "inner-undo-boom" {
		t.Fatalf("expected inner-undo-boom, got %v", nestedRecovered)
	}
	if innerUndoCalls != 1 || outerUndoCalls != 1 {
		t.Fatalf("expected each Undo called once (inner=%d, outer=%d)", innerUndoCalls, outerUndoCalls)
	}
	// Verify Commands is back in phaseIdle and a subsequent Transaction commits cleanly.
	if err := c.Transaction("healthy", func(tx *history.CommandTx) error {
		return tx.Execute(&addCmd{label: "+2", target: &val, delta: 2})
	}); err != nil {
		t.Fatalf("post-nested-panic Transaction failed: %v", err)
	}
	if val != 17 || c.PeekMeta().Len != 2 {
		t.Fatalf("post-nested-panic Transaction did not commit: val=%d meta=%+v", val, c.PeekMeta())
	}
}

func TestMarkSavedAndClearReentrancyProtection(t *testing.T) {
	// Stack.MarkSaved reentrancy guard: Watch listener attempting Push must be blocked and signals stay synced.
	s := history.NewStack(0)
	s.Push(1)
	stackWatchCalls := 0
	ui.Watch(s.Meta, func(m, _ history.Meta) {
		stackWatchCalls++
		if stackWatchCalls > 1 && s.Push(999) {
			t.Error("reentrant Push succeeded inside Stack.MarkSaved")
		}
	})
	s.MarkSaved()
	if s.Peek() != 1 || s.IsDirty() != s.PeekMeta().Dirty || s.IsDirty() {
		t.Fatalf("Stack desynced after MarkSaved: state=%d dirty=%v meta=%+v", s.Peek(), s.IsDirty(), s.PeekMeta())
	}

	// Commands.MarkSaved and Commands.Clear reentrancy guard.
	c := history.NewCommands()
	val := 0
	_ = c.Execute(&addCmd{label: "+1", target: &val, delta: 1})

	var reentrantResults []error
	watchCalls := 0
	ui.Watch(c.Meta, func(m, _ history.Meta) {
		watchCalls++
		if watchCalls > 1 {
			reentrantResults = append(reentrantResults,
				c.Execute(&addCmd{target: &val, delta: 100}),
				c.Transaction("re", func(*history.CommandTx) error { return nil }),
			)
		}
	})
	c.MarkSaved()
	_ = c.Execute(&addCmd{label: "+2", target: &val, delta: 2})
	c.Clear()

	if len(reentrantResults) < 4 {
		t.Fatalf("expected reentrant Watch callbacks during MarkSaved and Clear, got %d", len(reentrantResults))
	}
	for i, err := range reentrantResults {
		if !errors.Is(err, history.ErrReentrant) {
			t.Fatalf("reentrant result #%d = %v, want ErrReentrant", i, err)
		}
	}
	m := c.PeekMeta()
	if c.IsDirty() != m.Dirty || c.CanUndo() != m.CanUndo || c.CanRedo() != m.CanRedo {
		t.Fatalf("Commands bool signals desynced from Meta: dirty=%v undo=%v redo=%v meta=%+v",
			c.IsDirty(), c.CanUndo(), c.CanRedo(), m)
	}
}

func TestLimitOneEdgeCase(t *testing.T) {
	s := history.NewStack("a", history.WithLimit(1))
	s.Push("b")
	s.Push("c")
	if m := s.PeekMeta(); m.Len != 1 || m.Index != 1 {
		t.Fatalf("Stack Limit=1 meta = %+v", m)
	}
	if !s.Undo() || s.Peek() != "b" || s.CanUndo() || !s.CanRedo() {
		t.Fatalf("Stack Limit=1 Undo failed: state=%q meta=%+v", s.Peek(), s.PeekMeta())
	}

	c := history.NewCommands(history.WithLimit(1))
	v := 0
	_ = c.Execute(&addCmd{target: &v, delta: 1})
	_ = c.Execute(&addCmd{target: &v, delta: 2})
	if m := c.PeekMeta(); m.Len != 1 || m.Index != 1 {
		t.Fatalf("Commands Limit=1 meta = %+v", m)
	}
	if err := c.Undo(); err != nil || v != 1 || c.CanUndo() || !c.CanRedo() {
		t.Fatalf("Commands Limit=1 Undo failed: v=%d err=%v meta=%+v", v, err, c.PeekMeta())
	}
}

func TestUITesterVirtualClockAndReactiveBindings(t *testing.T) {
	var s *history.Stack[string]
	var dirtyShown int
	var metaObserved []history.Meta

	tt := ui.NewTester(func() {
		s = history.NewStack(
			"doc0",
			history.WithMergeWindow(500*time.Millisecond),
			history.WithClock(ui.Current()),
		)

		ui.Watch(s.Meta, func(m, _ history.Meta) {
			metaObserved = append(metaObserved, m)
		})

		ui.Show(s.IsDirty, func() {
			dirtyShown++
			ui.Text("Unsaved")
		})
		ui.Show(s.DirtySignal().Get, func() {
			ui.Text("DirtySignal")
		})
		ui.Show(s.CanUndoSignal().Get, func() {
			ui.Text("CanUndo")
		})
		ui.Show(s.CanRedoSignal().Get, func() {
			ui.Text("CanRedo")
		})
		ui.Text(func() string {
			m := s.Meta()
			return fmt.Sprintf("%s|%v|%v", s.State(), m.CanUndo, m.CanRedo)
		})
		ui.Shortcut(ui.Cmd, ui.KeyZ, func() {
			s.Undo()
		})
		ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyZ, func() {
			s.Redo()
		})
	}, 400, 300)
	defer assertTesterClean(t, tt)

	if dirtyShown != 0 {
		t.Fatalf("expected dirty indicator hidden initially, shown %d times", dirtyShown)
	}

	// Two edits separated by 200ms (total < 500ms) coalesce under ui.Tester virtual clock.
	s.Push("doc1", history.WithMergeKey("edit"), history.WithLabel("edit 1"))
	tt.Frame() // +16ms
	if dirtyShown != 1 {
		t.Fatalf("expected dirty indicator shown once after Push, got %d", dirtyShown)
	}

	tt.Advance(200 * time.Millisecond)
	s.Push("doc2", history.WithMergeKey("edit"), history.WithLabel("edit 2"))
	tt.Frame()
	if m := s.PeekMeta(); m.Len != 1 || m.UndoLabel != "edit 2" {
		t.Fatalf("expected virtual-clock coalesced entry, got %+v", m)
	}

	// Advance past 500ms merge window -> next edit starts a new entry.
	tt.Advance(600 * time.Millisecond)
	s.Push("doc3", history.WithMergeKey("edit"), history.WithLabel("edit 3"))
	tt.Frame()
	if m := s.PeekMeta(); m.Len != 2 || m.Index != 2 {
		t.Fatalf("expected new entry after Advance(600ms), got %+v", m)
	}

	// Shortcuts Cmd+Z / Cmd+Shift+Z drive Undo / Redo.
	tt.Key(ui.Cmd, ui.KeyZ)
	if s.Peek() != "doc2" || !s.CanRedo() || !s.IsDirty() {
		t.Fatalf("Cmd+Z failed: state=%q meta=%+v", s.Peek(), s.PeekMeta())
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	if s.Peek() != "doc0" || s.IsDirty() || s.CanUndo() {
		t.Fatalf("second Cmd+Z should return clean baseline: state=%q meta=%+v", s.Peek(), s.PeekMeta())
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyZ)
	if s.Peek() != "doc2" || !s.IsDirty() {
		t.Fatalf("Cmd+Shift+Z Redo failed: state=%q meta=%+v", s.Peek(), s.PeekMeta())
	}

	s.MarkSaved()
	tt.Frame()
	if s.IsDirty() || s.DirtySignal().Peek() || dirtyShown != 2 {
		t.Fatalf("MarkSaved failed in UI tester: dirty=%v sig=%v dirtyShown=%d", s.IsDirty(), s.DirtySignal().Peek(), dirtyShown)
	}

	if len(metaObserved) == 0 {
		t.Fatal("expected Meta Watch to observe updates")
	}
}

func TestSignalAccessorsReadOnly(t *testing.T) {
	s := history.NewStack("init")
	c := history.NewCommands()

	checkBoolReader := func(name string, r ui.Reader[bool]) {
		t.Helper()
		if _, ok := any(r).(*ui.Signal[bool]); ok {
			t.Fatalf("%s unexpectedly exposed *ui.Signal[bool]", name)
		}
		if _, ok := any(r).(interface{ Set(bool) }); ok {
			t.Fatalf("%s unexpectedly exposed Set(bool)", name)
		}
	}

	checkBoolReader("Stack.CanUndoSignal", s.CanUndoSignal())
	checkBoolReader("Stack.CanRedoSignal", s.CanRedoSignal())
	checkBoolReader("Stack.DirtySignal", s.DirtySignal())
	checkBoolReader("Commands.CanUndoSignal", c.CanUndoSignal())
	checkBoolReader("Commands.CanRedoSignal", c.CanRedoSignal())
	checkBoolReader("Commands.DirtySignal", c.DirtySignal())

	stateSig := s.StateSignal()
	if _, ok := any(stateSig).(*ui.Signal[string]); ok {
		t.Fatal("Stack.StateSignal unexpectedly exposed *ui.Signal[string]")
	}
	if _, ok := any(stateSig).(interface{ Set(string) }); ok {
		t.Fatal("Stack.StateSignal unexpectedly exposed Set(string)")
	}
	if stateSig.Peek() != "init" {
		t.Fatalf("StateSignal.Peek() = %q, want %q", stateSig.Peek(), "init")
	}

	s.Push("next")
	if !s.CanUndoSignal().Peek() || s.CanRedoSignal().Peek() || !s.DirtySignal().Peek() || stateSig.Peek() != "next" {
		t.Fatalf("Stack readers out of sync after Push: undo=%v redo=%v dirty=%v state=%q",
			s.CanUndoSignal().Peek(), s.CanRedoSignal().Peek(), s.DirtySignal().Peek(), stateSig.Peek())
	}
	s.Undo()
	if s.CanUndoSignal().Peek() || !s.CanRedoSignal().Peek() || s.DirtySignal().Peek() || stateSig.Peek() != "init" {
		t.Fatalf("Stack readers out of sync after Undo: undo=%v redo=%v dirty=%v state=%q",
			s.CanUndoSignal().Peek(), s.CanRedoSignal().Peek(), s.DirtySignal().Peek(), stateSig.Peek())
	}

	val := 0
	if err := c.Execute(&addCmd{label: "+1", target: &val, delta: 1}); err != nil {
		t.Fatal(err)
	}
	if !c.CanUndoSignal().Peek() || c.CanRedoSignal().Peek() || !c.DirtySignal().Peek() {
		t.Fatalf("Commands readers out of sync after Execute: undo=%v redo=%v dirty=%v",
			c.CanUndoSignal().Peek(), c.CanRedoSignal().Peek(), c.DirtySignal().Peek())
	}
	c.MarkSaved()
	if c.DirtySignal().Peek() {
		t.Fatal("Commands.DirtySignal().Peek() should be false after MarkSaved")
	}
}

func TestSnapshotsBuilderChainingAndOptions(t *testing.T) {
	buildBoth := []struct {
		name string
		make func(initial []int, clk *manualClock, opts ...history.Option) *history.Stack[[]int]
	}{
		{
			name: "WithClone.WithEqual",
			make: func(initial []int, clk *manualClock, opts ...history.Option) *history.Stack[[]int] {
				all := append([]history.Option{
					history.WithMergeWindow(500 * time.Millisecond),
					history.WithClock(clk),
				}, opts...)
				return history.WithClone(slices.Clone[[]int]).
					WithEqual(slices.Equal[[]int]).
					NewStack(initial, all...)
			},
		},
		{
			name: "WithEqual.WithClone",
			make: func(initial []int, clk *manualClock, opts ...history.Option) *history.Stack[[]int] {
				all := append([]history.Option{
					history.WithMergeWindow(500 * time.Millisecond),
					history.WithClock(clk),
				}, opts...)
				return history.WithEqual(slices.Equal[[]int]).
					WithClone(slices.Clone[[]int]).
					NewStack(initial, all...)
			},
		},
	}

	for _, tc := range buildBoth {
		t.Run(tc.name, func(t *testing.T) {
			clk := &manualClock{now: time.Unix(5000, 0)}
			init := []int{1, 2}
			s := tc.make(init, clk, history.WithLimit(2))
			init[0] = 999
			if !slices.Equal(s.Peek(), []int{1, 2}) {
				t.Fatalf("baseline was aliased to initial slice: %v", s.Peek())
			}

			// Equal push is skipped.
			if s.Push([]int{1, 2}) {
				t.Fatal("expected equal Push to return false")
			}

			// Merge window coalesces within 500ms.
			s.Push([]int{1, 2, 3}, history.WithMergeKey("edit"), history.WithLabel("m1"))
			clk.Advance(200 * time.Millisecond)
			s.Push([]int{1, 2, 3, 4}, history.WithMergeKey("edit"), history.WithLabel("m2"))
			if m := s.PeekMeta(); m.Len != 1 || m.UndoLabel != "m2" {
				t.Fatalf("expected merged entry, got %+v", m)
			}

			// Advancing past merge window + pushing more tests WithLimit(2).
			clk.Advance(600 * time.Millisecond)
			s.Push([]int{5}, history.WithMergeKey("edit"))
			clk.Advance(600 * time.Millisecond)
			s.Push([]int{6}, history.WithMergeKey("edit"))
			if m := s.PeekMeta(); m.Len != 2 {
				t.Fatalf("expected Limit=2 to cap Len at 2, got %+v", m)
			}

			// WithLimit(0) preserves unlimited history.
			unlim := tc.make([]int{0}, clk, history.WithLimit(0))
			for i := 1; i <= 120; i++ {
				clk.Advance(time.Second)
				unlim.Push([]int{i})
			}
			if m := unlim.PeekMeta(); m.Len != 120 {
				t.Fatalf("WithLimit(0) expected Len=120, got %+v", m)
			}
		})
	}

	// Value-receiver chaining must not mutate an earlier builder copy.
	cloneOnly := history.WithClone(slices.Clone[[]int])
	_ = cloneOnly.WithEqual(slices.Equal[[]int])
	sNoEq := cloneOnly.NewStack([]int{1})
	if !sNoEq.Push([]int{1}) {
		t.Fatal("cloneOnly builder should not have inherited equal callback from derived copy")
	}
}

func TestCommandsUITesterReactiveBindings(t *testing.T) {
	var c *history.Commands
	val := 0
	var dirtyShown, undoShown, redoShown int
	var metaObserved []history.Meta

	tt := ui.NewTester(func() {
		c = history.NewCommands(
			history.WithMergeWindow(500*time.Millisecond),
			history.WithClock(ui.Current()),
		)

		ui.Watch(c.Meta, func(m, _ history.Meta) {
			metaObserved = append(metaObserved, m)
		})

		ui.Show(c.IsDirty, func() {
			dirtyShown++
			ui.Text("CmdDirty")
		})
		ui.Show(c.DirtySignal().Get, func() {
			ui.Text("CmdDirtySig")
		})
		ui.Show(c.CanUndoSignal().Get, func() {
			undoShown++
			ui.Text("CmdUndo")
		})
		ui.Show(c.CanRedoSignal().Get, func() {
			redoShown++
			ui.Text("CmdRedo")
		})
		ui.Text(func() string {
			m := c.Meta()
			return fmt.Sprintf("%d|%v|%v|%v", val, m.Dirty, m.CanUndo, m.CanRedo)
		})
	}, 400, 300)
	defer assertTesterClean(t, tt)

	if dirtyShown != 0 || undoShown != 0 || redoShown != 0 {
		t.Fatalf("expected all indicators hidden initially, got dirty=%d undo=%d redo=%d",
			dirtyShown, undoShown, redoShown)
	}

	if err := c.Execute(&addCmd{label: "+1", key: "nudge", target: &val, delta: 1}); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if dirtyShown != 1 || undoShown != 1 || redoShown != 0 {
		t.Fatalf("unexpected counts after Execute: dirty=%d undo=%d redo=%d",
			dirtyShown, undoShown, redoShown)
	}

	c.MarkSaved()
	tt.Frame()
	if c.IsDirty() {
		t.Fatal("expected clean after Commands.MarkSaved")
	}

	if err := c.Undo(); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !c.IsDirty() || c.CanUndo() || !c.CanRedo() || redoShown != 1 {
		t.Fatalf("unexpected state after Undo past savepoint: meta=%+v redoShown=%d", c.PeekMeta(), redoShown)
	}

	if err := c.Redo(); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if c.IsDirty() || !c.CanUndo() || c.CanRedo() {
		t.Fatalf("expected clean at savepoint after Redo: meta=%+v", c.PeekMeta())
	}
	if len(metaObserved) == 0 {
		t.Fatal("expected Meta Watch to observe Commands updates")
	}
}

func BenchmarkStackPush(b *testing.B) {
	s := history.NewStack(0, history.WithLimit(100))
	for i := range 200 {
		s.Push(i + 1)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		s.Push(i + 1000)
	}
}

func BenchmarkStackPushLimit1000(b *testing.B) {
	s := history.NewStack(0, history.WithLimit(1000))
	for i := range 2000 {
		s.Push(i + 1)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		s.Push(i + 3000)
	}
}

func BenchmarkStackUndoRedo(b *testing.B) {
	s := history.NewStack(0, history.WithLimit(100))
	s.Push(1)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		s.Undo()
		s.Redo()
	}
}

func BenchmarkCommandsExecute(b *testing.B) {
	c := history.NewCommands(history.WithLimit(100))
	v := 0
	cmd := &addCmd{target: &v, delta: 1}
	for range 200 {
		_ = c.Execute(cmd)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = c.Execute(cmd)
	}
}

func BenchmarkCommandsExecuteLimit1000(b *testing.B) {
	c := history.NewCommands(history.WithLimit(1000))
	v := 0
	cmd := &addCmd{target: &v, delta: 1}
	for range 2000 {
		_ = c.Execute(cmd)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = c.Execute(cmd)
	}
}

func BenchmarkCommandsUndoRedo(b *testing.B) {
	c := history.NewCommands(history.WithLimit(100))
	v := 0
	_ = c.Execute(&addCmd{target: &v, delta: 1})
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = c.Undo()
		_ = c.Redo()
	}
}
