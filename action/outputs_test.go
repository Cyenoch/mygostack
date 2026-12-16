package action

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

func TestRegistryReadsOutsideComponent(t *testing.T) {
	r := NewRegistry()
	button := r.Binding("save")
	items := r.CommandItems()
	remove := r.Register(Spec{ID: "save", Label: "Save", Run: func(ExecContext) {}})
	if !button.Peek().Visible || len(items.Peek()) != 1 {
		t.Fatal("readers missed registration")
	}
	// Polling state must not create ownerless subscriptions on every read.
	allocs := testing.AllocsPerRun(1000, func() {
		r.ChordState().Peek()
		r.Prompt().Peek()
		r.Binding("save").Peek()
		r.CommandItems().Peek()
		r.HintVisible("save").Peek()
		r.HeldModifiers().Peek()
		r.HeldKeys().Peek()
		r.IsKeyHeld(ui.KeySpace).Peek()
	})
	if allocs != 0 {
		t.Fatalf("polling allocated %v objects per iteration", allocs)
	}
	remove()
	if button.Peek().Visible || len(items.Peek()) != 0 {
		t.Fatal("readers missed removal")
	}
}

func TestPaletteMenuAndBinding(t *testing.T) {
	r := NewRegistry()
	visible, enabled, checked := ui.NewSignal(true), ui.NewSignal(false), ui.NewSignal(false)
	var got []ExecContext
	run := func(c ExecContext) { got = append(got, c) }
	r.RegisterAll(
		Spec{ID: "inbox", Label: "Inbox", Detail: "Open", Shortcuts: []Chord{MustChord("g i")}, Category: "Go", Run: run},
		Spec{ID: "save", Label: "Save", Shortcuts: []Chord{MustChord("Mod+S")}, Checked: checked.Get, Visible: visible.Get, Enabled: enabled.Get, Run: run},
		Spec{ID: "edit", Label: "Edit", Scopes: []Scope{"editor"}, Shortcuts: []Chord{MustChord("e")}, Category: "Go", Run: run},
	)
	var items *ui.Memo[[]command.Item]
	var button ui.Reader[ButtonState]
	state := command.NewState()
	w := tester(t, func() {
		Mount(r)
		items = r.CommandItems()
		button = r.Binding("save")
		ui.MenuButton("Actions", func(m *ui.Menu) {
			r.FillMenuGroups(m, []ID{"edit"}, []ID{"", "inbox", ""}, nil, []ID{"edit"}, []ID{"save"}, nil)
		})
		command.Palette(state, items, r.PaletteChoose())
	})
	if v := items.Peek(); len(v) != 2 || !v[1].Disabled || v[1].Shortcut.Key != ui.KeyS || !strings.Contains(v[0].Detail, "G I") {
		t.Fatal(v)
	}
	if v := button.Peek(); !v.Visible || v.Enabled || !v.HasChecked || v.Checked {
		t.Fatal(v)
	}
	if full, active := r.CheatSheet(false), r.CheatSheet(true); len(full) != 2 || len(full[0].Entries) != 2 || len(active[0].Entries) != 1 {
		t.Fatal(full, active)
	}
	checked.Set(true)
	enabled.Set(true)
	r.SetShortcuts("save", MustChord("Mod+P"))
	if v := button.Peek(); !v.Checked || !v.Enabled || !strings.Contains(v.Tooltip, "P") || items.Peek()[1].Shortcut.Key != ui.KeyP {
		t.Fatal(v)
	}
	w.SetSystemMenus(true)
	if err := w.Click("Actions"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(w.Menu(), []string{"Inbox", "-", "Save"}) || !w.SystemMenu().Items[2].Checked {
		t.Fatal(w.Menu())
	}
	if err := w.ChooseMenuItem("Save"); err != nil {
		t.Fatal(err)
	}
	visible.Set(false)
	if button.Peek().Visible || len(items.Peek()) != 1 {
		t.Fatal("hidden action remained visible")
	}
	if err := w.Click("Actions"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(w.Menu(), []string{"Inbox"}) {
		t.Fatal(w.Menu())
	}
	w.CloseMenu()
	state.Open.Set(true)
	w.Frame()
	w.Key(0, ui.KeyEnter)
	if !slices.Equal(got, []ExecContext{{ID: "save", Via: SourceMenu}, {ID: "inbox", Via: SourcePalette}}) {
		t.Fatal(got)
	}
}

func TestRecorderRejectsConflictAndRebinds(t *testing.T) {
	r := NewRegistry()
	var got []ID
	run := func(c ExecContext) { got = append(got, c.ID) }
	r.RegisterAll(Spec{ID: "save", Shortcuts: []Chord{MustChord("Mod+S")}, Run: run}, Spec{ID: "open", Run: run})
	value := ui.NewSignal(ui.KeyShortcut{})
	w := tester(t, func() {
		Mount(r)
		ui.ShortcutRecorder(value).Label("Record").Validate(r.ValidateShortcut("open")).OnRecording(r.PauseShortcuts)
		ui.Watch(value.Get, func(k, _ ui.KeyShortcut) {
			if !k.IsZero() {
				r.SetShortcuts("open", Chord{k})
			}
		})
	})
	if err := w.Click("Record"); err != nil {
		t.Fatal(err)
	}
	w.Key(ui.Cmd, ui.KeyS)
	if !value.Peek().IsZero() || !w.CapturingKeys() {
		t.Fatal("accepted duplicate shortcut")
	}
	w.Key(ui.Cmd, ui.KeyO)
	if value.Peek().Key != ui.KeyO || w.CapturingKeys() {
		t.Fatal(value.Peek())
	}
	w.Key(ui.Cmd, ui.KeyO)
	if !slices.Equal(got, []ID{"open"}) {
		t.Fatal(got)
	}
}

func TestPaletteStartsParameterStep(t *testing.T) {
	r := NewRegistry()
	state := command.NewState()
	var got ExecContext
	r.Register(Spec{ID: "rename", Label: "Rename", Params: &ParamSpec{Placeholder: "Name"}, Run: func(c ExecContext) { got = c }})
	w := tester(t, func() {
		command.Palette(state, r.CommandItems(), r.PaletteChoose())
		ui.Show(func() bool { return r.Prompt().Get().Phase == PromptActive }, func() {
			ui.Button("Confirm").OnClick(func() { r.SubmitPrompt("draft") })
		})
	})
	state.Open.Set(true)
	w.Frame()
	w.Key(0, ui.KeyEnter)
	if state.Open.Peek() || got.ID != "" {
		t.Fatal("ran before confirmation")
	}
	if err := w.Click("Confirm"); err != nil {
		t.Fatal(err)
	}
	if got != (ExecContext{ID: "rename", Param: "draft", Via: SourcePalette}) || r.Prompt().Peek().Phase != PromptIdle {
		t.Fatal(got)
	}
}

func TestCategory(t *testing.T) {
	var nilReg *Registry
	if got := nilReg.Category("save"); got != "" {
		t.Fatalf("nil registry returned %q", got)
	}

	r := NewRegistry()
	if got := r.Category(""); got != "" {
		t.Fatalf("empty ID returned %q", got)
	}
	if got := r.Category("missing"); got != "" {
		t.Fatalf("unknown ID returned %q", got)
	}

	run := func(ExecContext) {}
	visible := ui.NewSignal(true)
	var cat *ui.Memo[string]
	w := tester(t, func() {
		Mount(r)
		cat = ui.NewMemo(func() string { return r.Category("save") })
		ui.Text(func() string { return "cat:" + cat.Get() })
		ui.Text(func() string { return "edit:" + r.Category("edit") })
	})

	check := func(wantSave, wantEdit string) {
		t.Helper()
		w.Frame()
		if got := cat.Peek(); got != wantSave {
			t.Fatalf("memo Category(save) = %q, want %q", got, wantSave)
		}
		if !w.HasExactText("cat:"+wantSave) || !w.HasExactText("edit:"+wantEdit) {
			t.Fatalf("texts %v, want cat:%s and edit:%s", w.Texts(), wantSave, wantEdit)
		}
	}

	// Unregistered actions must return "".
	check("", "")

	// Registering visible and scoped actions updates reactively.
	removeSave := r.Register(Spec{ID: "save", Label: "Save", Category: "File", Visible: visible.Get, Run: run})
	r.Register(Spec{ID: "edit", Label: "Edit", Scopes: []Scope{"editor"}, Category: "Editor", Run: run})
	check("File", "")

	// Scope activation reveals scoped action category; deactivation hides it again.
	popScope := r.PushScope("editor")
	check("File", "Editor")
	popScope()
	check("File", "")

	// Toggling Visible false -> true hides and restores category reactively.
	visible.Set(false)
	check("", "")
	visible.Set(true)
	check("File", "")

	// Unregistering clears category, and re-registering with a new category updates it.
	removeSave()
	check("", "")
	r.Register(Spec{ID: "save", Label: "Save", Category: "Document", Run: run})
	check("Document", "")
}

func BenchmarkCategory(b *testing.B) {
	r := NewRegistry()
	visible := true
	r.RegisterAll(
		Spec{ID: "save", Label: "Save", Category: "File", Visible: func() bool { return visible }, Run: func(ExecContext) {}},
		Spec{ID: "hidden", Label: "Hidden", Category: "Secret", Visible: func() bool { return false }, Run: func(ExecContext) {}},
	)
	b.Run("Visible", func(b *testing.B) {
		b.ReportAllocs()
		var got string
		for b.Loop() {
			got = r.Category("save")
		}
		if got != "File" {
			b.Fatalf("got %q", got)
		}
	})
	b.Run("Hidden", func(b *testing.B) {
		b.ReportAllocs()
		var got string
		for b.Loop() {
			got = r.Category("hidden")
		}
		if got != "" {
			b.Fatalf("got %q", got)
		}
	})
	b.Run("Unknown", func(b *testing.B) {
		b.ReportAllocs()
		var got string
		for b.Loop() {
			got = r.Category("missing")
		}
		if got != "" {
			b.Fatalf("got %q", got)
		}
	})
}

func TestHoldToRevealHintsAndModes(t *testing.T) {
	r := NewRegistry() // default HintMatching, HintDelay 250ms
	if r.HintMode().Peek() != HintMatching {
		t.Fatalf("default HintMode = %v, want HintMatching", r.HintMode().Peek())
	}
	enabled := ui.NewSignal(true)
	run := func(ExecContext) {}
	r.RegisterAll(
		Spec{ID: "save", Label: "Save", Shortcuts: []Chord{MustChord("Mod+Shift+S")}, Enabled: enabled.Get, Run: run},
		Spec{ID: "find", Label: "Find", Shortcuts: []Chord{MustChord("Mod+F")}, Run: run},
		Spec{ID: "altOnly", Label: "Alt", Shortcuts: []Chord{Single(ui.Alt, ui.KeyA)}, Run: run},
		Spec{ID: "inbox", Label: "Inbox", Shortcuts: []Chord{MustChord("g i")}, Run: run},
		Spec{ID: "edit", Label: "Edit", Scopes: []Scope{"editor"}, Shortcuts: []Chord{MustChord("Mod+E")}, Run: run},
		Spec{ID: "noKey", Label: "NoKey", Run: run},
	)

	var saveBtn ui.Reader[ButtonState]
	w := tester(t, func() {
		Mount(r)
		saveBtn = r.Binding("save")
	})

	// Initially no hints visible when no modifiers are held.
	if r.HintVisible("save").Peek() || saveBtn.Peek().ShowHint || r.HintVisible("inbox").Peek() || r.HintVisible("noKey").Peek() {
		t.Fatal("hints should start hidden in HintMatching")
	}

	// Hold Mod (subset of Mod+Shift+S and Mod+F), check delay before and at 250ms.
	w.HoldModifiers(ui.Cmd)
	w.Advance(200 * time.Millisecond)
	if r.HintVisible("save").Peek() || r.HintVisible("find").Peek() {
		t.Fatal("hint revealed before 250ms HintDelay")
	}
	w.Advance(50 * time.Millisecond)
	if !r.HintVisible("save").Peek() || !saveBtn.Peek().ShowHint || !r.HintVisible("find").Peek() {
		t.Fatal("expected Mod+Shift+S and Mod+F hints after 250ms")
	}
	if r.HintVisible("altOnly").Peek() || r.HintVisible("inbox").Peek() || r.HintVisible("edit").Peek() || r.HintVisible("noKey").Peek() {
		t.Fatal("unexpected hint for non-matching, out-of-scope, or keyless action")
	}

	// Adding an unrelated modifier hides save/find; disabled hides save.
	w.HoldModifiers(ui.Cmd | ui.Alt)
	if r.HintVisible("save").Peek() || r.HintVisible("find").Peek() {
		t.Fatal("unrelated modifier should hide hints")
	}
	w.HoldModifiers(ui.Cmd | ui.Shift)
	if !r.HintVisible("save").Peek() || r.HintVisible("find").Peek() {
		t.Fatal("expected only save (Mod+Shift+S) for Mod+Shift")
	}
	enabled.Set(false)
	if r.HintVisible("save").Peek() || saveBtn.Peek().ShowHint {
		t.Fatal("disabled action should not show hint in HintMatching")
	}
	enabled.Set(true)

	// Releasing modifiers before delay cancels timer cleanly (zero stuck hints).
	w.HoldModifiers(0)
	w.HoldModifiers(ui.Cmd)
	w.Advance(100 * time.Millisecond)
	w.HoldModifiers(0)
	w.Advance(300 * time.Millisecond)
	if r.HintVisible("save").Peek() || r.HintVisible("find").Peek() {
		t.Fatal("cancelled modifier timer leaked hint visibility")
	}

	// Multi-step chord prefix reveals matching actions immediately without modifier delay.
	w.Key(0, ui.KeyG)
	if !r.HintVisible("inbox").Peek() || r.HintVisible("save").Peek() {
		t.Fatalf("chord prefix hint mismatch: inbox=%v save=%v", r.HintVisible("inbox").Peek(), r.HintVisible("save").Peek())
	}
	w.Key(0, ui.KeyEscape)
	if r.HintVisible("inbox").Peek() {
		t.Fatal("cancelled chord did not hide hint")
	}

	// HintActive vs HintAll vs HintOff.
	r.SetHintMode(HintActive)
	if !r.HintVisible("find").Peek() || r.HintVisible("edit").Peek() || r.HintVisible("noKey").Peek() {
		t.Fatal("HintActive mismatch")
	}
	enabled.Set(false)
	if r.HintVisible("save").Peek() {
		t.Fatal("disabled action showed hint in HintActive")
	}
	r.SetHintMode(HintAll)
	if !r.HintVisible("save").Peek() || !r.HintVisible("edit").Peek() || r.HintVisible("noKey").Peek() {
		t.Fatal("HintAll mismatch")
	}
	r.SetHintMode(HintOff)
	if r.HintVisible("save").Peek() || r.HintVisible("find").Peek() || r.HintVisible("edit").Peek() {
		t.Fatal("HintOff should hide all hints")
	}

	// Negative HintDelay shows immediately without waiting.
	r2 := NewRegistry(RegistryOptions{HintDelay: -1})
	r2.Register(Spec{ID: "save", Shortcuts: []Chord{MustChord("Mod+S")}, Run: run})
	w2 := tester(t, func() { Mount(r2) })
	w2.HoldModifiers(ui.Cmd)
	if !r2.HintVisible("save").Peek() {
		t.Fatal("negative HintDelay should reveal immediately")
	}
	w2.SetWindowActive(false)
	if r2.HintVisible("save").Peek() {
		t.Fatal("window blur should clear hint")
	}
}
