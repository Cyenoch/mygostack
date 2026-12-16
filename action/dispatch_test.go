package action

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func tester(t *testing.T, view func()) *ui.Tester {
	t.Helper()
	w := ui.NewTester(view, 720, 540)
	t.Cleanup(func() {
		w.Close()
		if len(w.Untracked())+len(w.OwnedWrites())+len(w.StaticEffects()) != 0 {
			t.Errorf("untracked=%v owned writes=%v static effects=%v", w.Untracked(), w.OwnedWrites(), w.StaticEffects())
		}
	})
	return w
}

type chordClock struct {
	delay time.Duration
	fire  func()
	stops int
}

var _ Clock = (*chordClock)(nil)

func (*chordClock) Now() time.Time { return time.Time{} }

func (c *chordClock) AfterFunc(d time.Duration, fn func()) func() bool {
	c.delay, c.fire = d, fn
	return func() bool {
		c.stops++
		return false // The timer has already handed off its callback.
	}
}

func TestClockChordTimeoutAndReentry(t *testing.T) {
	clock := new(chordClock)
	const timeout = 125 * time.Millisecond
	r := NewRegistry(RegistryOptions{Clock: clock, ChordTimeout: timeout})
	var runs int
	r.Register(Spec{ID: "go", Shortcuts: []Chord{MustChord("g i")}, Run: func(ExecContext) { runs++ }})
	w := tester(t, func() { Mount(r) })
	w.Key(0, ui.KeyG)
	w.Advance(timeout)
	if clock.delay != timeout || r.ChordState().Peek().Phase != ChordPending {
		t.Fatalf("expected injected timeout %v, got %v and %+v", timeout, clock.delay, r.ChordState().Peek())
	}
	clock.fire()
	if r.ChordState().Peek().Phase != ChordPending {
		t.Fatal("timeout ran before the UI processed the post")
	}
	w.Frame()
	if r.ChordState().Peek().Phase != ChordIdle || clock.stops != 1 {
		t.Fatal("timeout did not clear the prefix and stop the timer")
	}
	w.Key(0, ui.KeyG)
	clock.fire()
	r.CancelChord()
	// Key dispatches the new G before its frame drains the previous timeout.
	w.Key(0, ui.KeyG)
	w.Key(0, ui.KeyI)
	if runs != 1 {
		t.Fatal("posted timeout cancelled the re-entered prefix")
	}
}

func TestClockFireRacingWithCleanup(t *testing.T) {
	for _, mode := range []string{"cancel", "unmount"} {
		t.Run(mode, func(t *testing.T) {
			clock := new(chordClock)
			r := NewRegistry(RegistryOptions{Clock: clock})
			r.Register(Spec{ID: "go", Shortcuts: []Chord{MustChord("g i")}, Run: func(ExecContext) {}})
			mounted := ui.NewSignal(true)
			w := tester(t, func() { ui.Show(mounted, func() { Mount(r) }) })
			w.Key(0, ui.KeyG)
			var firing sync.WaitGroup
			firing.Go(clock.fire)
			if mode == "cancel" {
				r.CancelChord()
			} else {
				mounted.Set(false)
			}
			firing.Wait()
			if clock.stops != 1 || r.ChordState().Peek().Phase != ChordIdle {
				t.Fatal("cleanup left a timer or prefix active")
			}
			mounted.Set(true)
			w.Key(0, ui.KeyG)
			if r.ChordState().Peek().Phase != ChordPending {
				t.Fatal("stale timer cancelled a new chord")
			}
		})
	}
}

func TestWindowChordsWithoutFocus(t *testing.T) {
	r := NewRegistry(RegistryOptions{ChordTimeout: 100 * time.Millisecond})
	var got []ExecContext
	run := func(c ExecContext) { got = append(got, c) }
	w := tester(t, func() {
		r.RegisterAll(
			Spec{ID: "inbox", Shortcuts: []Chord{MustChord("g i")}, Run: run},
			Spec{ID: "deep", Shortcuts: []Chord{MustChord("g a b")}, Run: run},
			Spec{ID: "save", Shortcuts: []Chord{Single(ui.Cmd, ui.KeyS)}, Run: run},
		)
		Mount(r)
	})
	w.Key(ui.Cmd, ui.KeyS)
	w.Key(0, ui.KeyG)
	if p := r.ChordState().Peek(); p.Phase != ChordPending || p.Candidates != 2 || p.PrefixText != "G" {
		t.Fatalf("unexpected prefix %+v", p)
	}
	w.Key(0, ui.KeyI)
	if r.ChordState().Peek().Phase != ChordIdle {
		t.Fatal("prefix survived completion")
	}
	for _, k := range []ui.Key{ui.KeyEscape, ui.KeyZ} {
		w.Key(0, ui.KeyG)
		w.Key(0, k)
		if r.ChordState().Peek().Phase != ChordIdle {
			t.Fatalf("key %v did not cancel chord", k)
		}
		w.Key(0, ui.KeyI)
	}
	w.Key(0, ui.KeyG)
	w.Advance(100 * time.Millisecond)
	if r.ChordState().Peek().Phase != ChordIdle {
		t.Fatal("timeout did not reset chord")
	}
	w.Key(0, ui.KeyI)
	w.Key(0, ui.KeyG)
	w.Advance(40 * time.Millisecond)
	w.Key(0, ui.KeyA)
	w.Advance(40 * time.Millisecond)
	w.Key(0, ui.KeyB)
	want := []ExecContext{{ID: "save", Via: SourceShortcut}, {ID: "inbox", Via: SourceShortcut}, {ID: "deep", Via: SourceShortcut}}
	if !slices.Equal(got, want) {
		t.Fatalf("ran %v", got)
	}
}

func TestInvalidPressCancelsBeforeRelease(t *testing.T) {
	r := NewRegistry()
	var runs int
	r.Register(Spec{ID: "go", Shortcuts: []Chord{MustChord("g i"), MustChord("g Mod+P")}, Run: func(ExecContext) { runs++ }})
	w := tester(t, func() {
		Mount(r)
		ui.Button("Other")
	})
	for _, focused := range []bool{false, true} {
		if focused {
			if err := w.Focus("Other"); err != nil {
				t.Fatal(err)
			}
		}
		for _, key := range []ui.Key{ui.KeyZ, ui.KeyP} {
			w.Key(0, ui.KeyG)
			w.KeyPress(0, key)
			if r.ChordState().Peek().Phase != ChordIdle {
				t.Fatalf("still pending with %v held", key)
			}
			w.Key(0, ui.KeyI)
			w.KeyRelease(0, key)
		}
		w.Key(0, ui.KeyG)
		w.Key(0, ui.KeyP)
		w.Key(0, ui.KeyI)
	}
	if runs != 0 {
		t.Fatal("ran after invalid stroke")
	}
	w.Key(0, ui.KeyG)
	w.Key(ui.Cmd, ui.KeyP)
	if runs != 1 {
		t.Fatal("modified continuation failed")
	}
}

func TestOptionInText(t *testing.T) {
	if ui.Cmd != ui.Super {
		t.Skip("Option types on Mac keyboards")
	}
	r := NewRegistry()
	var got []ID
	run := func(c ExecContext) { got = append(got, c.ID) }
	keys := []Chord{Single(ui.Alt, ui.KeyJ), Single(ui.Alt|ui.Shift, ui.KeyJ)}
	r.RegisterAll(Spec{ID: "normal", Priority: 1, Shortcuts: keys, Run: run}, Spec{ID: "field", AllowInText: true, Shortcuts: keys, Run: run})
	w := tester(t, func() { Mount(r); ui.TextInput(ui.NewSignal("")).Label("Field") })
	w.Key(ui.Alt, ui.KeyJ)
	if err := w.Focus("Field"); err != nil {
		t.Fatal(err)
	}
	w.Key(ui.Alt, ui.KeyJ)
	w.Key(ui.Alt|ui.Shift, ui.KeyJ)
	if !slices.Equal(got, []ID{"normal", "field", "field"}) {
		t.Fatal(got)
	}
}

func TestScopePrecedenceAndRuntimeChanges(t *testing.T) {
	r := NewRegistry()
	show, active, enabled := ui.NewSignal(true), ui.NewSignal(false), ui.NewSignal(true)
	var got []ID
	run := func(c ExecContext) { got = append(got, c.ID) }
	k := []Chord{MustChord("g")}
	r.RegisterAll(
		Spec{ID: "base", Shortcuts: k, Run: run},
		Spec{ID: "page", Scopes: []Scope{"page"}, Shortcuts: k, Run: run},
		Spec{ID: "edit", Scopes: []Scope{"edit"}, Shortcuts: k, Run: run},
		Spec{ID: "priority", Scopes: []Scope{"edit"}, Shortcuts: k, Enabled: enabled.Get, Priority: 1, Run: run},
	)
	w := tester(t, func() {
		Mount(r)
		ui.Show(show, func() {
			UseScope(r, "page")
			UseScopeWhen(r, "edit", active)
		})
	})
	press := func() { w.Key(0, ui.KeyG) }
	press()
	active.Set(true)
	press()
	enabled.Set(false)
	press()
	pop := r.PushScope("page")
	press()
	pop()
	pop()
	press()
	active.Set(false)
	press()
	show.Set(false)
	press()
	r.SetShortcuts("base", MustChord("x"))
	press()
	w.Key(0, ui.KeyX)
	if !slices.Equal(got, []ID{"page", "priority", "edit", "page", "edit", "page", "base", "base"}) {
		t.Fatal(got)
	}
}

func TestCompositionAndTextFocus(t *testing.T) {
	r := NewRegistry()
	var got []ID
	run := func(c ExecContext) { got = append(got, c.ID) }
	r.RegisterAll(
		Spec{ID: "type", Shortcuts: []Chord{MustChord("g")}, Run: run},
		Spec{ID: "allowed", Shortcuts: []Chord{MustChord("j")}, AllowInText: true, Run: run},
		Spec{ID: "save", Shortcuts: []Chord{MustChord("Mod+S")}, Run: run},
		Spec{ID: "combo", Shortcuts: []Chord{MustChord("Mod+K Mod+P")}, Run: run},
	)
	text := ui.NewSignal("")
	w := tester(t, func() {
		Mount(r)
		ui.TextInput(text).Label("Field")
	})
	if err := w.Focus("Field"); err != nil {
		t.Fatal(err)
	}
	w.Key(0, ui.KeyG)
	w.Type("g")
	w.Key(0, ui.KeyJ)
	w.Key(ui.Cmd, ui.KeyK)
	if text.Peek() != "g" || !slices.Equal(got, []ID{"allowed"}) || r.ChordState().Peek().Phase != ChordPending {
		t.Fatalf("field %q, actions %v, prefix %+v", text.Peek(), got, r.ChordState().Peek())
	}
	w.Compose("に", 1)
	w.Key(ui.Cmd, ui.KeyP)
	w.Key(ui.Cmd, ui.KeyS)
	w.Key(ui.Cmd, ui.KeyK)
	if len(got) != 1 || r.ChordState().Peek().Phase != ChordIdle {
		t.Fatal("IME did not block dispatch", got)
	}
	w.Compose("", 0)
	w.Key(ui.Cmd, ui.KeyS)
	w.Compose("に", 1)
	w.Type("日")
	w.Key(ui.Cmd, ui.KeyK)
	w.Key(ui.Cmd, ui.KeyP)
	if !slices.Equal(got, []ID{"allowed", "save", "combo"}) {
		t.Fatalf("after composition %v", got)
	}
}

func TestBoundCompositionSurvivesDispatchRestart(t *testing.T) {
	for _, kind := range []string{"remount", "reactivate"} {
		t.Run(kind, func(t *testing.T) {
			r := NewRegistry()
			var runs int
			r.Register(Spec{ID: "save", Shortcuts: []Chord{MustChord("Mod+S")}, Run: func(ExecContext) { runs++ }})
			mounted := ui.NewSignal(true)
			w := tester(t, func() {
				ui.Show(mounted, func() { Mount(r) })
				field := ui.TextInput(ui.NewSignal(""))
				field.Label("Field")
				UseComposition(r, field.Composing)
			})
			if err := w.Focus("Field"); err != nil {
				t.Fatal(err)
			}
			w.Compose("n", 1)
			if kind == "remount" {
				mounted.Set(false)
				mounted.Set(true)
			} else {
				w.SetWindowActive(false)
				w.SetWindowActive(true)
			}
			w.Key(ui.Cmd, ui.KeyS)
			if runs != 0 {
				t.Fatal("shortcut fired during the surviving composition")
			}
			w.Compose("", 0)
			w.Key(ui.Cmd, ui.KeyS)
			if runs != 1 {
				t.Fatal("shortcut did not recover on composition end")
			}
		})
	}
}

func TestCompositionEndsWithField(t *testing.T) {
	for _, kind := range []string{"focus", "click", "remove", "overlay", "forward", "secondField"} {
		t.Run(kind, func(t *testing.T) {
			r := NewRegistry(RegistryOptions{WithoutRootObserver: kind == "forward"})
			var runs, events int
			r.Register(Spec{ID: "save", Shortcuts: []Chord{MustChord("Mod+S"), MustChord("Mod+K Mod+P")}, Run: func(ExecContext) { runs++ }})
			show := ui.NewSignal(true)
			w := tester(t, func() {
				if kind == "forward" {
					ui.Current().Root().ObserveInput(func(ev ui.InputEvent) {
						events++
						r.HandleInputEvent(ev)
					})
				}
				Mount(r)
				ui.Button("Other")
				if kind == "secondField" {
					ui.TextInput(ui.NewSignal("")).Label("Second")
				}
				ui.Show(show, func() {
					build := func() {
						field := ui.TextInput(ui.NewSignal(""))
						field.Label("Field")
						if kind == "overlay" || kind == "secondField" {
							UseComposition(r, field.Composing)
						}
					}
					if kind == "overlay" {
						ui.Overlay(build)
					} else {
						build()
					}
				})
			})
			if err := w.Focus("Field"); err != nil {
				t.Fatal(err)
			}
			w.Key(ui.Cmd, ui.KeyK)
			w.Compose("n", 1)
			if r.ChordState().Peek().Phase != ChordIdle {
				t.Fatal("composition kept the prefix")
			}
			w.Key(ui.Cmd, ui.KeyP)
			w.Key(ui.Cmd, ui.KeyS)
			if runs != 0 {
				t.Fatal("shortcut fired while composing")
			}
			switch kind {
			case "secondField":
				if err := w.Focus("Second"); err != nil {
					t.Fatal(err)
				}
			case "focus":
				if err := w.Focus("Other"); err != nil {
					t.Fatal(err)
				}
			case "click":
				if err := w.Click("Other"); err != nil {
					t.Fatal(err)
				}
			case "forward":
				if events == 0 {
					t.Fatal("lost the host observer")
				}
				w.Compose("", 0)
			default:
				show.Set(false)
				w.Frame()
			}
			w.Key(ui.Cmd, ui.KeyS)
			if runs != 1 {
				t.Fatal("shortcut did not recover")
			}
		})
	}
}

func TestTextPrefixIncludesOnlyEligibleActions(t *testing.T) {
	r := NewRegistry()
	var got []ID
	run := func(c ExecContext) { got = append(got, c.ID) }
	r.RegisterAll(
		Spec{ID: "all", Shortcuts: []Chord{MustChord("g a")}, Run: run},
		Spec{ID: "field", AllowInText: true, Shortcuts: []Chord{MustChord("g i"), MustChord("g j")}, Run: run},
	)
	w := tester(t, func() {
		Mount(r)
		ui.TextInput(ui.NewSignal("")).Label("Field")
	})
	state := r.ChordState()
	w.Key(0, ui.KeyG)
	if state.Peek().Candidates != 2 {
		t.Fatalf("window prefix %+v", state.Peek())
	}
	if err := w.Click("Field"); err != nil {
		t.Fatal(err)
	}
	if state.Peek().Phase != ChordIdle {
		t.Fatal("pointer did not cancel")
	}
	w.Key(0, ui.KeyG)
	if state.Peek().Candidates != 1 {
		t.Fatalf("field prefix %+v", state.Peek())
	}
	w.Key(0, ui.KeyA)
	w.Key(0, ui.KeyG)
	w.Key(0, ui.KeyJ)
	if !slices.Equal(got, []ID{"field"}) {
		t.Fatal(got)
	}
}

func BenchmarkTrieDispatch(b *testing.B) {
	r := NewRegistry()
	k := ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyS}
	var ran int
	r.RegisterAll(
		Spec{ID: "global", Shortcuts: []Chord{{k}}, Run: func(ExecContext) { b.Fatal("wrong scope") }},
		Spec{ID: "save", Scopes: []Scope{"editor"}, Shortcuts: []Chord{{k}}, Run: func(ExecContext) { ran++ }},
	)
	r.PushScope("editor")
	root := r.trie()
	b.ReportAllocs()
	for b.Loop() {
		r.dispatch(root, k, false)
	}
	if ran != b.N {
		b.Fatal(ran)
	}
}

func TestEditCommandAndPause(t *testing.T) {
	if ui.Cmd != ui.Super {
		t.Skip("Edit menu forwarding uses macOS keys")
	}
	r := NewRegistry()
	var runs int
	r.Register(Spec{ID: "copy", Shortcuts: []Chord{MustChord("Mod+C")}, Run: func(ExecContext) { runs++ }})
	w := tester(t, func() {
		Mount(r)
		ui.TextInput(ui.NewSignal("abc")).Label("Field")
	})
	w.Command("copy")
	r.PauseShortcuts(true)
	w.Command("copy")
	r.PauseShortcuts(false)
	w.Command("copy")
	if runs != 2 {
		t.Fatal(runs)
	}
	if err := w.Focus("Field"); err != nil {
		t.Fatal(err)
	}
	w.Command("selectAll")
	w.Command("copy")
	if runs != 2 || w.Clipboard() != "abc" {
		t.Fatal("copy did not stay in the field")
	}
}
