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

func TestUseOverlayInputCompositionAndToggles(t *testing.T) {
	r := NewRegistry()
	open := ui.NewSignal(false)
	query := ui.NewSignal("")
	var submits, saves int
	var navKeys []ui.Key
	var toggleSources []InvokeSource

	r.RegisterAll(
		Spec{
			ID: "palette",
			Shortcuts: []Chord{
				MustChord("Mod+K"),
				MustChord("Ctrl+Shift+P"),
				Single(0, ui.KeySlash),
			},
			Run: func(c ExecContext) {
				toggleSources = append(toggleSources, c.Via)
				open.Set(!open.Peek())
			},
		},
		Spec{
			ID:        "save",
			Shortcuts: []Chord{MustChord("Mod+S")},
			Run:       func(ExecContext) { saves++ },
		},
	)

	w := tester(t, func() {
		Mount(r)
		ui.Dialog(open, func(panel ui.Element) {
			bar := ui.Row()
			bar.Children(func() {
				in := ui.TextInput(query).OnSubmit(func() { submits++ })
				in.Label("Palette Search")
				UseOverlayInput(r, in, OverlayInputOptions{Toggle: "palette"})
				in.Focus()
			})
			bar.OnKey(func(k ui.KeyEvent) bool {
				switch k.Key {
				case ui.KeyUp, ui.KeyDown, ui.KeyPageUp, ui.KeyPageDown, ui.KeyHome, ui.KeyEnd:
					navKeys = append(navKeys, k.Key)
					return true
				}
				return false
			})
		})
	})

	// Open via primary chord while mounted on root.
	w.Key(ui.Cmd, ui.KeyK)
	if !open.Peek() || len(toggleSources) != 1 || toggleSources[0] != SourceShortcut {
		t.Fatalf("expected palette to open via Mod+K, open=%v sources=%v", open.Peek(), toggleSources)
	}

	// Start IME composition: Enter, Escape, nav keys, and toggle chords must be blocked.
	w.Compose("に", 1)
	w.Key(0, ui.KeyEnter)
	w.Key(0, ui.KeyEscape)
	for _, k := range []ui.Key{ui.KeyDown, ui.KeyUp, ui.KeyPageDown, ui.KeyPageUp, ui.KeyHome, ui.KeyEnd, ui.KeyTab} {
		w.Key(0, k)
	}
	w.Key(ui.Cmd, ui.KeyK)
	w.Key(ui.Ctrl|ui.Shift, ui.KeyP)
	w.Key(ui.Cmd, ui.KeyS)
	if !open.Peek() || submits != 0 || len(navKeys) != 0 || len(toggleSources) != 1 || saves != 0 {
		t.Fatalf("IME leaked key: open=%v submits=%d nav=%v toggles=%v saves=%d",
			open.Peek(), submits, navKeys, toggleSources, saves)
	}

	// End composition: navigation, Enter, and Escape deliver cleanly.
	w.Compose("", 0)
	w.Key(0, ui.KeyDown)
	w.Key(0, ui.KeyUp)
	w.Key(0, ui.KeyPageDown)
	w.Key(0, ui.KeyPageUp)
	if !slices.Equal(navKeys, []ui.Key{ui.KeyDown, ui.KeyUp, ui.KeyPageDown, ui.KeyPageUp}) {
		t.Fatalf("expected navigation keys after composition, got %v", navKeys)
	}
	w.Key(0, ui.KeyEnter)
	if submits != 1 {
		t.Fatalf("expected OnSubmit after composition, got %d", submits)
	}
	// Bare typing alternate chord '/' stays text inside the search field.
	w.Key(0, ui.KeySlash)
	w.Type("/")
	if !open.Peek() || query.Peek() != "/" || len(toggleSources) != 1 {
		t.Fatalf("typing key leaked toggle: open=%v query=%q toggles=%v", open.Peek(), query.Peek(), toggleSources)
	}

	// Escape closes the dialog when not composing.
	w.Key(0, ui.KeyEscape)
	if open.Peek() {
		t.Fatal("Escape did not close dialog when not composing")
	}

	// Re-open, then close with primary toggle chord (repeat ignored).
	w.Key(ui.Cmd, ui.KeyK)
	if !open.Peek() {
		t.Fatal("failed to re-open with primary chord")
	}
	w.KeyRepeat(ui.Cmd, ui.KeyK)
	if !open.Peek() || len(toggleSources) != 2 {
		t.Fatalf("key repeat toggled overlay: open=%v toggles=%v", open.Peek(), toggleSources)
	}
	w.Key(ui.Cmd, ui.KeyK)
	if open.Peek() || len(toggleSources) != 3 {
		t.Fatalf("primary chord did not close overlay: open=%v toggles=%v", open.Peek(), toggleSources)
	}

	// Re-open, inactive window ignores toggle chord, then alternate chord closes when active.
	w.Key(ui.Ctrl|ui.Shift, ui.KeyP)
	if !open.Peek() {
		t.Fatal("failed to re-open with alternate chord")
	}
	w.SetWindowActive(false)
	w.Key(ui.Cmd, ui.KeyK)
	w.Key(ui.Ctrl|ui.Shift, ui.KeyP)
	if !open.Peek() || len(toggleSources) != 4 {
		t.Fatalf("inactive window processed toggle shortcut: open=%v toggles=%v", open.Peek(), toggleSources)
	}
	w.SetWindowActive(true)
	w.Key(ui.Ctrl|ui.Shift, ui.KeyP)
	if open.Peek() || len(toggleSources) != 5 {
		t.Fatalf("alternate chord did not close active overlay: open=%v toggles=%v", open.Peek(), toggleSources)
	}

	// Unmounting while composing must clean up UseComposition with zero leaks.
	w.Key(ui.Cmd, ui.KeyK)
	w.Compose("に", 1)
	open.Set(false)
	w.Frame()
	w.Key(ui.Cmd, ui.KeyS)
	if saves != 1 {
		t.Fatalf("composition count leaked on overlay unmount, saves=%d", saves)
	}
}

func TestUseOverlayInputNilRegistryAndNonModalOverlay(t *testing.T) {
	// Nil registry still protects Enter/Escape while composing.
	open := ui.NewSignal(true)
	var submits int
	w1 := tester(t, func() {
		ui.Dialog(open, func(ui.Element) {
			in := ui.TextInput(ui.NewSignal("")).OnSubmit(func() { submits++ })
			in.Label("Bare")
			UseOverlayInput(nil, in)
			UseOverlayInput(nil, nil)
			in.Focus()
		})
	})
	w1.Compose("あ", 1)
	w1.Key(0, ui.KeyEnter)
	w1.Key(0, ui.KeyEscape)
	if !open.Peek() || submits != 0 {
		t.Fatalf("nil registry leaked composing keys: open=%v submits=%d", open.Peek(), submits)
	}
	w1.Compose("", 0)
	w1.Key(0, ui.KeyEnter)
	if submits != 1 {
		t.Fatalf("expected submit after composition, got %d", submits)
	}

	// Non-modal ui.Overlay with Mount(r) must invoke toggle once (not double-fire with Mount).
	r := NewRegistry()
	show := ui.NewSignal(true)
	var toggles int
	r.Register(Spec{
		ID:        "toggle",
		Shortcuts: []Chord{MustChord("Mod+K")},
		Run: func(ExecContext) {
			toggles++
			show.Set(!show.Peek())
		},
	})
	w2 := tester(t, func() {
		Mount(r)
		ui.Show(show, func() {
			ui.Overlay(func() {
				in := ui.TextInput(ui.NewSignal(""))
				in.Label("Floating")
				UseOverlayInput(r, in, OverlayInputOptions{Toggle: "toggle"})
				in.Focus()
			})
		})
	})
	w2.Key(ui.Cmd, ui.KeyK)
	if show.Peek() || toggles != 1 {
		t.Fatalf("expected single toggle close in non-modal overlay, show=%v toggles=%d", show.Peek(), toggles)
	}

	// Dynamic SetShortcuts updates toggle chord immediately.
	show.Set(true)
	w2.Frame()
	r.SetShortcuts("toggle", MustChord("Mod+P"))
	w2.Key(ui.Cmd, ui.KeyK)
	if !show.Peek() {
		t.Fatal("old shortcut should not toggle after SetShortcuts")
	}
	w2.Key(ui.Cmd, ui.KeyP)
	if show.Peek() || toggles != 2 {
		t.Fatalf("rebound shortcut did not toggle overlay, show=%v toggles=%d", show.Peek(), toggles)
	}
}

func BenchmarkUseOverlayInputToggle(b *testing.B) {
	r := NewRegistry()
	open := ui.NewSignal(true)
	var toggles int
	r.Register(Spec{
		ID:        "palette",
		Shortcuts: []Chord{MustChord("Mod+K"), MustChord("Ctrl+Shift+P")},
		Run:       func(ExecContext) { toggles++ },
	})
	w := ui.NewTester(func() {
		ui.Dialog(open, func(ui.Element) {
			in := ui.TextInput(ui.NewSignal(""))
			UseOverlayInput(r, in, OverlayInputOptions{Toggle: "palette"})
			in.Focus()
		})
	}, 720, 540)
	defer w.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		w.Key(ui.Cmd, ui.KeyK)
	}
	if toggles != b.N {
		b.Fatalf("toggles=%d want=%d", toggles, b.N)
	}
}

func TestHeldKeysModifiersAndWindowBlurReset(t *testing.T) {
	r := NewRegistry()
	var spaceWakeups, aWakeups int
	w := tester(t, func() {
		Mount(r)
		ui.Button("FocusTarget")
		ui.Watch(r.IsKeyHeld(ui.KeySpace).Get, func(on, _ bool) {
			spaceWakeups++
		})
		ui.Watch(r.IsKeyHeld(ui.KeyA).Get, func(on, _ bool) {
			aWakeups++
		})
	})

	// Initial watch run: 1 wakeup each, false.
	if spaceWakeups != 1 || aWakeups != 1 {
		t.Fatalf("initial wakeups space=%d a=%d", spaceWakeups, aWakeups)
	}

	// Hold Space (unfocused window): only Space watcher wakes, A does not.
	w.KeyPress(0, ui.KeySpace)
	if !r.IsKeyHeld(ui.KeySpace).Peek() || r.IsKeyHeld(ui.KeyA).Peek() {
		t.Fatalf("unexpected held state space=%v a=%v", r.IsKeyHeld(ui.KeySpace).Peek(), r.IsKeyHeld(ui.KeyA).Peek())
	}
	if spaceWakeups != 2 || aWakeups != 1 {
		t.Fatalf("holding Space woke A: space=%d a=%d", spaceWakeups, aWakeups)
	}

	// HeldKeys() returns a safe snapshot; mutating it must not mutate internal state.
	snap := r.HeldKeys().Peek()
	if !slices.Equal(snap, []ui.Key{ui.KeySpace}) {
		t.Fatalf("HeldKeys = %v", snap)
	}
	snap[0] = ui.KeyZ
	if !slices.Equal(r.HeldKeys().Peek(), []ui.Key{ui.KeySpace}) {
		t.Fatal("mutating HeldKeys() snapshot mutated internal state")
	}

	// Focus an element and press Shift+A; both Space and A are held, HeldModifiers tracks Shift.
	if err := w.Focus("FocusTarget"); err != nil {
		t.Fatal(err)
	}
	w.HoldModifiers(ui.Shift)
	if r.HeldModifiers().Peek() != ui.Shift {
		t.Fatalf("HeldModifiers = %v, want Shift", r.HeldModifiers().Peek())
	}
	w.KeyPress(ui.Shift, ui.KeyA)
	if !r.IsKeyHeld(ui.KeyA).Peek() || aWakeups != 2 {
		t.Fatalf("A not held or wrong wakeups=%d", aWakeups)
	}
	if !slices.Equal(r.HeldKeys().Peek(), []ui.Key{ui.KeySpace, ui.KeyA}) {
		t.Fatalf("HeldKeys = %v", r.HeldKeys().Peek())
	}

	// WindowActive becomes false (Alt+Tab / Cmd+Tab): clears ALL held keys & modifiers immediately.
	w.SetWindowActive(false)
	if r.HeldKeys().Peek() != nil || r.HeldModifiers().Peek() != 0 ||
		r.IsKeyHeld(ui.KeySpace).Peek() || r.IsKeyHeld(ui.KeyA).Peek() {
		t.Fatalf("stuck keys after SetWindowActive(false): keys=%v mods=%v", r.HeldKeys().Peek(), r.HeldModifiers().Peek())
	}

	// Reactivate and release previously held keys: stays clean (zero stuck keys).
	w.SetWindowActive(true)
	w.KeyRelease(0, ui.KeySpace)
	w.KeyRelease(0, ui.KeyA)
	w.HoldModifiers(0)
	if r.HeldKeys().Peek() != nil || r.HeldModifiers().Peek() != 0 {
		t.Fatalf("keys stuck after reactivation: keys=%v mods=%v", r.HeldKeys().Peek(), r.HeldModifiers().Peek())
	}
}

func TestHeldKeysClearedOnMountCleanup(t *testing.T) {
	r := NewRegistry()
	mounted := ui.NewSignal(true)
	w := tester(t, func() {
		ui.Show(mounted, func() { Mount(r) })
	})
	w.HoldModifiers(ui.Cmd)
	w.KeyPress(ui.Cmd, ui.KeyK)
	if !r.IsKeyHeld(ui.KeyK).Peek() || r.HeldModifiers().Peek() != ui.Cmd {
		t.Fatal("expected K and Cmd held before unmount")
	}
	mounted.Set(false)
	w.Frame()
	if r.HeldKeys().Peek() != nil || r.HeldModifiers().Peek() != 0 || r.IsKeyHeld(ui.KeyK).Peek() {
		t.Fatalf("Mount cleanup leaked held state: keys=%v mods=%v", r.HeldKeys().Peek(), r.HeldModifiers().Peek())
	}
}

func TestTriggerKeyUpAndRequireReset(t *testing.T) {
	r := NewRegistry()
	var events []string
	enabled := ui.NewSignal(true)
	r.RegisterAll(
		Spec{
			ID:           "panStart",
			Trigger:      TriggerKeyDown,
			RequireReset: true,
			Shortcuts:    []Chord{Single(0, ui.KeySpace)},
			Run:          func(ExecContext) { events = append(events, "panStart") },
		},
		Spec{
			ID:        "panEnd",
			Trigger:   TriggerKeyUp,
			Shortcuts: []Chord{Single(0, ui.KeySpace)},
			Enabled:   enabled.Get,
			Run:       func(ExecContext) { events = append(events, "panEnd") },
		},
		Spec{
			ID:        "multiUpIgnored",
			Trigger:   TriggerKeyUp,
			Shortcuts: []Chord{MustChord("g i")},
			Run:       func(ExecContext) { events = append(events, "multiUp") },
		},
		Spec{
			ID:           "repeatSave",
			RequireReset: true,
			Shortcuts:    []Chord{MustChord("Mod+S")},
			Run:          func(ExecContext) { events = append(events, "save") },
		},
	)
	if got := r.Conflicts(); len(got) != 0 {
		t.Fatalf("KeyDown and KeyUp on same key should not conflict: %+v", got)
	}

	w := tester(t, func() {
		Mount(r)
		ui.TextInput(ui.NewSignal("")).Label("Editor")
	})

	// Hold Space: panStart fires once even with key repeats and duplicate keydown.
	w.KeyPress(0, ui.KeySpace)
	w.KeyRepeat(0, ui.KeySpace)
	w.KeyPress(0, ui.KeySpace)
	if !slices.Equal(events, []string{"panStart"}) {
		t.Fatalf("RequireReset failed on Space hold: %v", events)
	}

	// Release Space: panEnd fires on KeyUp, and Space can now fire panStart again.
	w.KeyRelease(0, ui.KeySpace)
	if !slices.Equal(events, []string{"panStart", "panEnd"}) {
		t.Fatalf("TriggerKeyUp did not fire: %v", events)
	}
	w.KeyPress(0, ui.KeySpace)
	if !slices.Equal(events, []string{"panStart", "panEnd", "panStart"}) {
		t.Fatalf("RequireReset did not unlock after release: %v", events)
	}

	// Window blur unlocks RequireReset and suppresses TriggerKeyUp while inactive.
	w.SetWindowActive(false)
	w.KeyRelease(0, ui.KeySpace)
	w.SetWindowActive(true)
	if !slices.Equal(events, []string{"panStart", "panEnd", "panStart"}) {
		t.Fatalf("KeyUp fired while window inactive: %v", events)
	}

	// RepeatSave RequireReset unlocked by SetWindowActive(false) -> SetWindowActive(true).
	w.KeyPress(ui.Cmd, ui.KeyS)
	w.KeyRepeat(ui.Cmd, ui.KeyS)
	w.SetWindowActive(false)
	w.SetWindowActive(true)
	w.KeyPress(ui.Cmd, ui.KeyS)
	w.KeyRelease(ui.Cmd, ui.KeyS)
	if !slices.Equal(events, []string{"panStart", "panEnd", "panStart", "save", "save"}) {
		t.Fatalf("RequireReset blur recovery mismatch: %v", events)
	}

	// Multi-step TriggerKeyUp does not fire on KeyUp.
	w.Key(0, ui.KeyG)
	w.Key(0, ui.KeyI)
	if slices.Contains(events, "multiUp") {
		t.Fatalf("multi-step chord fired TriggerKeyUp: %v", events)
	}

	// TriggerKeyUp respects Enabled, PauseShortcuts, and FocusTakesText.
	events = nil
	enabled.Set(false)
	w.Key(0, ui.KeySpace)
	enabled.Set(true)
	r.PauseShortcuts(true)
	w.Key(0, ui.KeySpace)
	r.PauseShortcuts(false)
	if err := w.Focus("Editor"); err != nil {
		t.Fatal(err)
	}
	w.Key(0, ui.KeySpace)
	if !slices.Equal(events, []string{"panStart"}) {
		t.Fatalf("gated KeyUp fired unexpectedly: %v", events)
	}
}

func TestTriggerKeyUpDoesNotFireOnSurfaceBlur(t *testing.T) {
	r := NewRegistry()
	var events []string
	r.RegisterAll(
		Spec{ID: "panStart", Trigger: TriggerKeyDown, Shortcuts: []Chord{Single(0, ui.KeySpace)}, Run: func(ExecContext) { events = append(events, "panStart") }},
		Spec{ID: "panEnd", Trigger: TriggerKeyUp, Shortcuts: []Chord{Single(0, ui.KeySpace)}, Run: func(ExecContext) { events = append(events, "panEnd") }},
		Spec{ID: "cmdUp", Trigger: TriggerKeyUp, Shortcuts: []Chord{Single(ui.Cmd, ui.KeyK)}, Run: func(ExecContext) { events = append(events, "cmdUp") }},
	)
	focused := ui.NewSignal(true)
	w := tester(t, func() {
		Mount(r)
		ui.Show(focused, func() {
			ui.Button("Canvas").AutoFocus()
		})
	})

	// Single key held in focused element: SetFocused(false) (SurfaceBlur) must NOT fire TriggerKeyUp.
	w.KeyPress(0, ui.KeySpace)
	w.SetFocused(false)
	if !slices.Equal(events, []string{"panStart"}) {
		t.Fatalf("SurfaceBlur with focused element fired KeyUp: %v", events)
	}
	w.SetFocused(true)
	w.KeyRelease(0, ui.KeySpace)

	// Unfocused window with bulk keys held: SetFocused(false) must NOT fire TriggerKeyUp.
	focused.Set(false)
	w.Frame()
	events = nil
	w.KeyPress(0, ui.KeySpace)
	w.KeyPress(0, ui.KeyA)
	w.SetFocused(false)
	if !slices.Equal(events, []string{"panStart"}) {
		t.Fatalf("SurfaceBlur bulk clear fired KeyUp: %v", events)
	}
	w.SetFocused(true)
	w.KeyRelease(0, ui.KeySpace)
	w.KeyRelease(0, ui.KeyA)

	// Unfocused window with modified key held: SetFocused(false) clears mods and must NOT fire TriggerKeyUp.
	events = nil
	w.KeyPress(ui.Cmd, ui.KeyK)
	w.SetFocused(false)
	if len(events) != 0 {
		t.Fatalf("SurfaceBlur with modified key fired KeyUp: %v", events)
	}
}

func TestRequireResetAllowsMacOSEditCommands(t *testing.T) {
	if ui.Cmd != ui.Super {
		t.Skip("Edit menu forwarding uses macOS keys")
	}
	r := NewRegistry()
	var runs int
	r.Register(Spec{
		ID:           "copy",
		RequireReset: true,
		Shortcuts:    []Chord{MustChord("Mod+C")},
		Run:          func(ExecContext) { runs++ },
	})
	w := tester(t, func() { Mount(r) })
	w.Command("copy")
	w.Command("copy")
	if runs != 2 {
		t.Fatalf("SurfaceCommand locked out by RequireReset: runs=%d, want 2", runs)
	}
	// Keyboard press still enforces RequireReset until release.
	w.KeyPress(ui.Cmd, ui.KeyC)
	w.KeyRepeat(ui.Cmd, ui.KeyC)
	if runs != 3 {
		t.Fatalf("keyboard RequireReset failed: runs=%d, want 3", runs)
	}
	w.KeyRelease(ui.Cmd, ui.KeyC)
	w.Key(ui.Cmd, ui.KeyC)
	if runs != 4 {
		t.Fatalf("keyboard release did not reset: runs=%d, want 4", runs)
	}
}

func TestTriggerKeyUpFiresWhenFocusMovesOutOfRoot(t *testing.T) {
	r := NewRegistry()
	open := ui.NewSignal(false)
	var events []string
	r.RegisterAll(
		Spec{
			ID:        "panStart",
			Trigger:   TriggerKeyDown,
			Shortcuts: []Chord{Single(0, ui.KeySpace)},
			Run: func(ExecContext) {
				events = append(events, "panStart")
				open.Set(true)
			},
		},
		Spec{
			ID:        "panEnd",
			Trigger:   TriggerKeyUp,
			Shortcuts: []Chord{Single(0, ui.KeySpace)},
			Run:       func(ExecContext) { events = append(events, "panEnd") },
		},
	)
	w := tester(t, func() {
		Mount(r)
		ui.Button("RootBtn").AutoFocus()
		ui.Dialog(open, func(ui.Element) {
			ui.Button("DialogBtn").AutoFocus()
		})
	})

	w.KeyPress(0, ui.KeySpace)
	if !open.Peek() {
		t.Fatal("expected Dialog to open on KeyPress(Space)")
	}
	w.KeyRelease(0, ui.KeySpace)
	if !slices.Equal(events, []string{"panStart", "panEnd"}) {
		t.Fatalf("TriggerKeyUp dropped after focus left root: %v", events)
	}
}
