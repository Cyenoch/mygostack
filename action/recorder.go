package action

import (
	"errors"
	"fmt"
	"slices"

	"github.com/egoist/mygo/ui"
)

// RecordPhase identifies the state of a [Recorder].
type RecordPhase uint8

const (
	RecordIdle RecordPhase = iota
	RecordListening
	RecordConflict
)

// RecordState is the reactive state of a [Recorder].
type RecordState struct {
	Phase     RecordPhase
	TargetID  ID
	Draft     Chord
	Conflicts []Conflict
	Err       error
}

// RecorderOptions configures a [Recorder].
type RecorderOptions struct {
	// MaxSteps bounds how many strokes a recorded chord may contain.
	// Zero defaults to 1.
	MaxSteps int
	// AutoCommit commits automatically when Draft reaches MaxSteps without
	// blocking conflicts.
	AutoCommit bool
	// AllowConflicts permits committing a Draft that conflicts with another action.
	AllowConflicts bool
	// AllowUnbind lets unmodified Backspace or Delete clear the target's bindings.
	AllowUnbind bool
}

// Recorder captures multi-step shortcut chords into a [Registry] while pausing
// normal shortcut dispatch and swallowing finishing KeyUp releases.
type Recorder struct {
	r     *Registry
	opts  RecorderOptions
	state *ui.Signal[RecordState]
}

// NewRecorder creates a headless shortcut recorder bound to r.
func NewRecorder(r *Registry, opts ...RecorderOptions) *Recorder {
	if r == nil {
		panic("action: nil registry")
	}
	var o RecorderOptions
	if len(opts) > 1 {
		panic("action: expected at most one RecorderOptions")
	}
	if len(opts) != 0 {
		o = opts[0]
	}
	if o.MaxSteps <= 0 {
		o.MaxSteps = 1
	}
	return &Recorder{
		r:     r,
		opts:  o,
		state: ui.NewSignalFunc(RecordState{}, recordStateEqual).OwnedWrite(),
	}
}

// UseRecorder creates a [Recorder] whose active session cancels automatically
// when the current UI component unmounts.
func UseRecorder(r *Registry, opts ...RecorderOptions) *Recorder {
	rec := NewRecorder(r, opts...)
	ui.OnCleanup(rec.Cancel)
	return rec
}

// State returns a reactive snapshot of the recorder's current state.
// Callers own the returned slices and cannot mutate internal state.
func (rec *Recorder) State() ui.Reader[RecordState] {
	return recordStateReader{rec}
}

type recordStateReader struct{ rec *Recorder }

func (s recordStateReader) Get() RecordState {
	if s.rec == nil {
		return RecordState{}
	}
	return cloneRecordState(s.rec.state.Get())
}

func (s recordStateReader) Peek() RecordState {
	if s.rec == nil {
		return RecordState{}
	}
	return cloneRecordState(s.rec.state.Peek())
}

// Start begins recording a shortcut for forID, cancelling any other active
// recorder on the registry and pausing normal shortcut dispatch.
func (rec *Recorder) Start(forID ID) {
	if rec.r.byID[forID] == nil {
		panic(fmt.Sprintf("action: unknown ID %q", forID))
	}
	if prev := rec.r.activeRecorder.Peek(); prev != nil && prev != rec {
		prev.Cancel()
	}
	rec.r.activeRecorder.Set(rec)
	rec.state.Set(RecordState{Phase: RecordListening, TargetID: forID})
}

// Commit applies the recorded draft to TargetID and returns to [RecordIdle].
// It returns false when idle, empty, or blocked by conflicts.
func (rec *Recorder) Commit() bool {
	cur := rec.state.Peek()
	if cur.Phase == RecordIdle || len(cur.Draft) == 0 {
		return false
	}
	target := rec.r.byID[cur.TargetID]
	if target == nil {
		rec.Cancel()
		return false
	}
	found := slices.Collect(conflicts(rec.r.order, target, cur.Draft))
	if len(found) > 0 && !rec.opts.AllowConflicts {
		rec.state.Set(RecordState{
			Phase:     RecordConflict,
			TargetID:  cur.TargetID,
			Draft:     cur.Draft,
			Conflicts: found,
			Err:       fmt.Errorf("%s conflicts with %s", cur.Draft, found[0].ExistingID),
		})
		return false
	}
	draft := slices.Clone(cur.Draft)
	rec.finish()
	rec.r.SetShortcuts(cur.TargetID, draft)
	return true
}

// Clear removes all shortcuts from TargetID and returns to [RecordIdle].
func (rec *Recorder) Clear() {
	cur := rec.state.Peek()
	if cur.Phase == RecordIdle {
		return
	}
	id := cur.TargetID
	rec.finish()
	if rec.r.byID[id] != nil {
		rec.r.SetShortcuts(id)
	}
}

// Cancel aborts recording without modifying TargetID's shortcuts.
func (rec *Recorder) Cancel() {
	if rec.state.Peek().Phase == RecordIdle {
		return
	}
	rec.finish()
}

func (rec *Recorder) finish() {
	rec.state.Set(RecordState{})
	if rec.r.activeRecorder.Peek() == rec {
		rec.r.activeRecorder.Set(nil)
	}
}

// handleKeyDown processes one key-down stroke and reports whether this key
// ended recording (so its subsequent KeyUp must be swallowed).
func (rec *Recorder) handleKeyDown(mods ui.Modifiers, key ui.Key, repeat bool) bool {
	cur := rec.state.Peek()
	if cur.Phase == RecordIdle || repeat || key == ui.KeyUnknown {
		return false
	}
	if key == ui.KeyEscape && mods == 0 {
		rec.Cancel()
		return true
	}
	if rec.opts.AllowUnbind && mods == 0 && (key == ui.KeyBackspace || key == ui.KeyDelete) {
		rec.Clear()
		return true
	}
	target := rec.r.byID[cur.TargetID]
	if target == nil {
		rec.Cancel()
		return true
	}
	stroke := ui.KeyShortcut{Mods: mods, Key: key}
	var draft Chord
	if len(cur.Draft) >= rec.opts.MaxSteps {
		draft = Chord{stroke}
	} else {
		draft = append(slices.Clone(cur.Draft), stroke)
	}
	found := slices.Collect(conflicts(rec.r.order, target, draft))
	if len(draft) < rec.opts.MaxSteps {
		// Longer chords sharing this prefix only conflict if committed early, not mid-sequence.
		found = slices.DeleteFunc(found, func(c Conflict) bool {
			if c.Kind != ConflictPrefixShadow {
				return false
			}
			other := rec.r.byID[c.ExistingID]
			if other == nil {
				return false
			}
			for _, old := range other.Shortcuts {
				if len(old) <= len(draft) && slices.Equal(old, draft[:len(old)]) {
					return false
				}
			}
			return true
		})
	}
	if len(found) > 0 {
		err := fmt.Errorf("%s conflicts with %s", draft, found[0].ExistingID)
		if rec.opts.AllowConflicts && rec.opts.AutoCommit && len(draft) == rec.opts.MaxSteps {
			rec.finish()
			rec.r.SetShortcuts(cur.TargetID, draft)
			return true
		}
		rec.state.Set(RecordState{
			Phase:     RecordConflict,
			TargetID:  cur.TargetID,
			Draft:     draft,
			Conflicts: found,
			Err:       err,
		})
		return false
	}
	if rec.opts.AutoCommit && len(draft) == rec.opts.MaxSteps {
		rec.finish()
		rec.r.SetShortcuts(cur.TargetID, draft)
		return true
	}
	rec.state.Set(RecordState{
		Phase:    RecordListening,
		TargetID: cur.TargetID,
		Draft:    draft,
	})
	return false
}

func cloneRecordState(s RecordState) RecordState {
	if s.Phase == RecordIdle {
		return RecordState{}
	}
	s.Draft = slices.Clone(s.Draft)
	if len(s.Conflicts) > 0 {
		out := make([]Conflict, len(s.Conflicts))
		for i, c := range s.Conflicts {
			c.Chord = slices.Clone(c.Chord)
			out[i] = c
		}
		s.Conflicts = out
	}
	return s
}

func recordStateEqual(a, b RecordState) bool {
	if a.Phase != b.Phase || a.TargetID != b.TargetID || !slices.Equal(a.Draft, b.Draft) {
		return false
	}
	if !errors.Is(a.Err, b.Err) && (a.Err == nil || b.Err == nil || a.Err.Error() != b.Err.Error()) {
		return false
	}
	return slices.EqualFunc(a.Conflicts, b.Conflicts, func(x, y Conflict) bool {
		return x.Scope == y.Scope && x.ExistingID == y.ExistingID && x.NewID == y.NewID &&
			x.Kind == y.Kind && slices.Equal(x.Chord, y.Chord)
	})
}
