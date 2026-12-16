package action

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestRecorderSingleAutoCommitAndReleaseSwallow(t *testing.T) {
	r := NewRegistry()
	var events []string
	r.RegisterAll(
		Spec{ID: "save", Shortcuts: []Chord{MustChord("Mod+S")}, Run: func(ExecContext) { events = append(events, "save") }},
		Spec{ID: "open", Shortcuts: []Chord{MustChord("Mod+O")}, Run: func(ExecContext) { events = append(events, "open") }},
		Spec{ID: "upO", Trigger: TriggerKeyUp, Shortcuts: []Chord{MustChord("Mod+O")}, Run: func(ExecContext) { events = append(events, "upO") }},
		Spec{ID: "upEsc", Trigger: TriggerKeyUp, Shortcuts: []Chord{Single(0, ui.KeyEscape)}, Run: func(ExecContext) { events = append(events, "upEsc") }},
		Spec{ID: "upBack", Trigger: TriggerKeyUp, Shortcuts: []Chord{Single(0, ui.KeyBackspace)}, Run: func(ExecContext) { events = append(events, "upBack") }},
	)

	var rec *Recorder
	w := tester(t, func() {
		Mount(r)
		rec = UseRecorder(r, RecorderOptions{AutoCommit: true, AllowUnbind: true})
		ui.Button("FocusTarget")
	})
	if err := w.Focus("FocusTarget"); err != nil {
		t.Fatal(err)
	}

	// External PauseShortcuts must remain paused after recording ends.
	r.PauseShortcuts(true)
	rec.Start("save")
	// Standalone modifier presses must be ignored.
	w.CodeDown(ui.Cmd, ui.CodeSuperLeft)
	w.CodeUp(0, ui.CodeSuperLeft)
	if st := rec.State().Peek(); st.Phase != RecordListening || len(st.Draft) != 0 {
		t.Fatalf("standalone modifier changed state: %+v", st)
	}

	// Escape cancels and swallows its KeyUp without firing upEsc or leaking HeldKeys.
	w.KeyPress(0, ui.KeyEscape)
	if rec.State().Peek().Phase != RecordIdle {
		t.Fatalf("Escape did not cancel: %+v", rec.State().Peek())
	}
	w.KeyRelease(0, ui.KeyEscape)
	if len(events) != 0 || r.HeldKeys().Peek() != nil {
		t.Fatalf("Escape leaked KeyUp or HeldKeys: events=%v keys=%v", events, r.HeldKeys().Peek())
	}
	w.Key(ui.Cmd, ui.KeyS) // Still externally paused!
	if len(events) != 0 {
		t.Fatalf("external PauseShortcuts was clobbered by Cancel: %v", events)
	}
	r.PauseShortcuts(false)

	// Conflict detection enters RecordConflict and stays paused; does not auto-commit.
	rec.Start("save")
	w.KeyPress(ui.Cmd, ui.KeyO)
	w.KeyRelease(ui.Cmd, ui.KeyO)
	if st := rec.State().Peek(); st.Phase != RecordConflict || len(st.Conflicts) != 1 || st.Conflicts[0].ExistingID != "open" || st.Err == nil {
		t.Fatalf("expected conflict with open, got %+v", st)
	}
	if rec.Commit() {
		t.Fatal("Commit succeeded despite RecordConflict and AllowConflicts=false")
	}

	// Rebind open away, then record Mod+O for save with KeyPress -> KeyRelease:
	// KeyDown ends recording, KeyRelease MUST be swallowed (no upO!) and HeldKeys must be clean.
	r.SetShortcuts("open")
	rec.Start("save")
	w.KeyPress(ui.Cmd, ui.KeyO)
	if rec.State().Peek().Phase != RecordIdle {
		t.Fatalf("AutoCommit did not finish on non-conflicting key: %+v", rec.State().Peek())
	}
	w.KeyRelease(ui.Cmd, ui.KeyO)
	if len(events) != 0 || r.HeldKeys().Peek() != nil {
		t.Fatalf("release-swallow failed: events=%v keys=%v", events, r.HeldKeys().Peek())
	}

	// Subsequent normal press/release fires save and upO normally.
	w.Key(ui.Cmd, ui.KeyO)
	if !slices.Equal(events, []string{"save", "upO"}) {
		t.Fatalf("expected [save upO] after recording, got %v", events)
	}

	// Backspace clears/unbinds when AllowUnbind=true and swallows KeyUp.
	events = nil
	rec.Start("save")
	w.KeyPress(0, ui.KeyBackspace)
	w.KeyRelease(0, ui.KeyBackspace)
	if rec.State().Peek().Phase != RecordIdle || len(r.byID["save"].Shortcuts) != 0 {
		t.Fatalf("Backspace did not unbind: state=%+v shortcuts=%v", rec.State().Peek(), r.byID["save"].Shortcuts)
	}
	if len(events) != 0 || r.HeldKeys().Peek() != nil {
		t.Fatalf("Backspace leaked upBack or HeldKeys: events=%v keys=%v", events, r.HeldKeys().Peek())
	}
	w.Key(ui.Cmd, ui.KeyO)
	if !slices.Equal(events, []string{"upO"}) {
		t.Fatalf("unbound save still fired: %v", events)
	}
}

func TestRecorderMultiStepManualCommitAndAllowConflicts(t *testing.T) {
	r := NewRegistry()
	var got []ID
	run := func(c ExecContext) { got = append(got, c.ID) }
	r.RegisterAll(
		Spec{ID: "go", Shortcuts: []Chord{MustChord("g i")}, Run: run},
		Spec{ID: "other", Shortcuts: []Chord{MustChord("g d")}, Run: run},
	)

	show := ui.NewSignal(true)
	var rec *Recorder
	w := tester(t, func() {
		Mount(r)
		ui.Show(show, func() {
			rec = UseRecorder(r, RecorderOptions{MaxSteps: 2})
		})
	})

	// Unfocused window still works with Mount(r); early single-step Commit("G")
	// catches PrefixShadow against "other" ("G D") and moves to RecordConflict.
	rec.Start("go")
	w.Key(0, ui.KeyG)
	if st := rec.State().Peek(); st.Phase != RecordListening || len(st.Draft) != 1 {
		t.Fatalf("step 1 state = %+v", st)
	}
	if rec.Commit() {
		t.Fatal("early Commit(G) should fail against G D")
	}
	if st := rec.State().Peek(); st.Phase != RecordConflict || len(st.Conflicts) != 1 || st.Conflicts[0].Kind != ConflictPrefixShadow {
		t.Fatalf("expected PrefixShadow conflict on early Commit, got %+v", st)
	}
	// Mutating State() snapshot must not affect internal recorder state.
	stSnap := rec.State().Peek()
	stSnap.Draft[0].Key = ui.KeyZ
	if rec.State().Peek().Draft[0].Key != ui.KeyG {
		t.Fatal("mutating RecordState snapshot mutated internal draft")
	}
	// Restart clean and record 2-step chord G X with manual Commit().
	rec.Start("go")
	w.Key(0, ui.KeyG)
	w.Key(0, ui.KeyX)
	if st := rec.State().Peek(); st.Phase != RecordListening || !slices.Equal(st.Draft, MustChord("g x")) {
		t.Fatalf("step 2 state = %+v", st)
	}
	if !rec.Commit() || rec.State().Peek().Phase != RecordIdle {
		t.Fatal("manual Commit failed")
	}
	w.Key(0, ui.KeyG)
	w.Key(0, ui.KeyX)
	if !slices.Equal(got, []ID{"go"}) {
		t.Fatalf("committed multi-step chord did not dispatch: %v", got)
	}

	// Unmounting UseRecorder cancels recording and restores shortcut dispatch.
	rec.Start("go")
	w.Key(0, ui.KeyG)
	show.Set(false)
	w.Frame()
	if rec.State().Peek().Phase != RecordIdle {
		t.Fatalf("unmount did not cancel UseRecorder: %+v", rec.State().Peek())
	}
	w.Key(0, ui.KeyG)
	w.Key(0, ui.KeyX)
	if !slices.Equal(got, []ID{"go", "go"}) {
		t.Fatalf("shortcuts remained paused after UseRecorder unmount: %v", got)
	}

	// WindowActive=false cancels active recording cleanly.
	rec2 := NewRecorder(r, RecorderOptions{MaxSteps: 2, AllowConflicts: true})
	rec2.Start("go")
	w.Key(0, ui.KeyG)
	w.SetWindowActive(false)
	if rec2.State().Peek().Phase != RecordIdle {
		t.Fatalf("WindowActive(false) did not cancel recorder: %+v", rec2.State().Peek())
	}
	w.SetWindowActive(true)

	// AllowConflicts permits committing a conflicting chord.
	rec2.Start("go")
	w.Key(0, ui.KeyG)
	w.Key(0, ui.KeyD)
	if st := rec2.State().Peek(); st.Phase != RecordConflict || len(st.Conflicts) != 1 {
		t.Fatalf("expected RecordConflict with Conflicts, got %+v", st)
	}
	if !rec2.Commit() || !slices.Equal(r.byID["go"].Shortcuts[0], MustChord("g d")) {
		t.Fatal("AllowConflicts should allow Commit")
	}

	// Explicit Clear() unbinds and returns to RecordIdle.
	rec2.Start("go")
	rec2.Clear()
	if rec2.State().Peek().Phase != RecordIdle || len(r.byID["go"].Shortcuts) != 0 {
		t.Fatalf("Clear did not unbind: state=%+v shortcuts=%v", rec2.State().Peek(), r.byID["go"].Shortcuts)
	}
}

func TestRecorderInDialogPreHeldModifierAndRollover(t *testing.T) {
	r := NewRegistry()
	run := func(ExecContext) {}
	r.RegisterAll(
		Spec{ID: "save", Shortcuts: []Chord{MustChord("Mod+S")}, Run: run},
		Spec{ID: "go", Shortcuts: []Chord{MustChord("g i")}, Run: run},
	)

	open := ui.NewSignal(true)
	var rec *Recorder
	w := tester(t, func() {
		Mount(r)
		ui.Dialog(open, func(ui.Element) {
			rec = UseRecorder(r, RecorderOptions{AutoCommit: true})
			ui.Button("DialogButton").AutoFocus()
		})
	})

	// Pre-held modifier released before key: must commit Mod+O, not bare O.
	rec.Start("save")
	w.HoldModifiers(ui.Cmd)
	w.KeyPress(ui.Cmd, ui.KeyO)
	if rec.State().Peek().Phase != RecordIdle {
		t.Fatalf("expected AutoCommit on KeyPress with pre-held modifier, got %+v", rec.State().Peek())
	}
	w.HoldModifiers(0)
	w.KeyRelease(0, ui.KeyO)
	if got := r.byID["save"].Shortcuts; len(got) != 1 || !slices.Equal(got[0], MustChord("Mod+O")) {
		t.Fatalf("pre-held modifier committed %v, want [Mod+O]", got)
	}

	// Unmodified Escape must cancel immediately on KeyPress (before KeyRelease).
	rec.Start("save")
	w.KeyPress(0, ui.KeyEscape)
	if rec.State().Peek().Phase != RecordIdle {
		t.Fatalf("Escape did not cancel on KeyPress inside Dialog: %+v", rec.State().Peek())
	}
	w.KeyRelease(0, ui.KeyEscape)

	// Multi-step key rollover (G pressed, X pressed before G released) must record G X.
	open.Set(false)
	w.Frame()
	rec2 := NewRecorder(r, RecorderOptions{MaxSteps: 2})
	rec2.Start("go")
	w.KeyPress(0, ui.KeyG)
	w.KeyPress(0, ui.KeyX)
	w.KeyRelease(0, ui.KeyG)
	w.KeyRelease(0, ui.KeyX)
	if st := rec2.State().Peek(); st.Phase != RecordListening || !slices.Equal(st.Draft, MustChord("g x")) {
		t.Fatalf("rollover draft = %+v, want G X", st)
	}
	if !rec2.Commit() {
		t.Fatal("Commit failed after rollover")
	}
}

func TestRecorderWithoutRootObserver(t *testing.T) {
	r := NewRegistry(RegistryOptions{WithoutRootObserver: true})
	r.Register(Spec{ID: "save", Shortcuts: []Chord{MustChord("Mod+S")}, Run: func(ExecContext) {}})
	var rec *Recorder
	w := tester(t, func() {
		Mount(r)
		rec = UseRecorder(r, RecorderOptions{AutoCommit: true})
		ui.Button("Focused").AutoFocus()
	})

	rec.Start("save")
	w.Key(ui.Cmd, ui.KeyO)
	if rec.State().Peek().Phase != RecordIdle {
		t.Fatalf("recorder missed key under WithoutRootObserver: %+v", rec.State().Peek())
	}
	if got := r.byID["save"].Shortcuts; len(got) != 1 || !slices.Equal(got[0], MustChord("Mod+O")) {
		t.Fatalf("shortcuts = %v, want [Mod+O]", got)
	}
}

func TestRecorderWithoutRootObserverMountBeforeObserveSwallowsKeyUp(t *testing.T) {
	r := NewRegistry(RegistryOptions{WithoutRootObserver: true})
	var events []string
	r.RegisterAll(
		Spec{ID: "save", Shortcuts: []Chord{MustChord("Mod+S")}, Run: func(ExecContext) { events = append(events, "save") }},
		Spec{ID: "upO", Trigger: TriggerKeyUp, Shortcuts: []Chord{MustChord("Mod+O")}, Run: func(ExecContext) { events = append(events, "upO") }},
	)
	var rec *Recorder
	w := tester(t, func() {
		Mount(r)
		// Host attaches ObserveInput AFTER Mount(r), so KeysDown runs before HandleInputEvent.
		ui.Current().Root().ObserveInput(r.HandleInputEvent)
		rec = UseRecorder(r, RecorderOptions{AutoCommit: true})
		ui.Button("Focused").AutoFocus()
	})

	rec.Start("save")
	w.KeyPress(ui.Cmd, ui.KeyO)
	w.KeyRelease(ui.Cmd, ui.KeyO)
	if len(events) != 0 {
		t.Fatalf("Mount-before-ObserveInput leaked TriggerKeyUp on recorded key: %v", events)
	}
	if got := r.Shortcuts("save"); len(got) != 1 || !slices.Equal(got[0], MustChord("Mod+O")) {
		t.Fatalf("recorded shortcuts = %v, want [Mod+O]", got)
	}
	// Subsequent normal release fires both save and upO once.
	w.Key(ui.Cmd, ui.KeyO)
	if !slices.Equal(events, []string{"save", "upO"}) {
		t.Fatalf("after recording got %v, want [save upO]", events)
	}
}
