package action

import (
	"slices"
	"strings"
	"testing"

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
