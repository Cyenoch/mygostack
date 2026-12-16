package action

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func equalConflict(a, b Conflict) bool {
	return a.Scope == b.Scope && a.ExistingID == b.ExistingID && a.NewID == b.NewID &&
		a.Kind == b.Kind && slices.Equal(a.Chord, b.Chord)
}

func TestConflictsWithinBatch(t *testing.T) {
	if (*Registry)(nil).Conflicts() != nil {
		t.Fatal("expected nil conflicts for nil registry")
	}
	r := NewRegistry()
	run := func(ExecContext) {}
	r.RegisterAll(
		Spec{ID: "global", Shortcuts: []Chord{MustChord("g")}, Run: run},
		Spec{ID: "first", Scopes: []Scope{"edit", "view"}, Shortcuts: []Chord{MustChord("g"), MustChord("g i")}, Run: run},
		Spec{ID: "second", Scopes: []Scope{"edit", "view", "edit"}, Shortcuts: []Chord{MustChord("g i")}, Run: run},
	)
	want := []Conflict{
		{"edit", MustChord("g"), "first", "second", ConflictPrefixShadow},
		{"view", MustChord("g"), "first", "second", ConflictPrefixShadow},
		{"edit", MustChord("g i"), "first", "second", ConflictDuplicate},
		{"view", MustChord("g i"), "first", "second", ConflictDuplicate},
	}
	got := r.Conflicts()
	if !slices.EqualFunc(got, want, equalConflict) {
		t.Fatalf("batch conflicts = %+v, want %+v", got, want)
	}
	got[0].Chord[0].Key = ui.KeyX
	if got[1].Chord[0].Key != ui.KeyG || !slices.EqualFunc(r.Conflicts(), want, equalConflict) {
		t.Fatal("mutating a conflict changed another result or the registered bindings")
	}
}

func TestConflictsCountDistinctBindings(t *testing.T) {
	var pushed []Conflict
	r := NewRegistry(RegistryOptions{OnConflict: func(c Conflict) { pushed = append(pushed, c) }})
	run := func(ExecContext) {}
	aliases := []Chord{MustChord("Mod+K"), MustChord("CmdOrCtrl+K")}
	r.RegisterAll(
		Spec{ID: "first", Shortcuts: aliases, Run: run},
		Spec{ID: "second", Shortcuts: aliases, Run: run},
	)
	check := func(want ...Conflict) {
		t.Helper()
		got := r.Conflicts()
		if !slices.EqualFunc(got, want, equalConflict) || !slices.EqualFunc(pushed, want, equalConflict) {
			t.Errorf("conflicts = %+v, pushed = %+v, want %+v", got, pushed, want)
		}
		pushed = nil
	}
	check(Conflict{ScopeGlobal, aliases[0], "first", "second", ConflictDuplicate})
	r.SetShortcuts("second", MustChord("Mod+K i"), MustChord("Mod+K j"), MustChord("CmdOrCtrl+K i"))
	// Two distinct continuations share the same reported prefix.
	prefix := Conflict{ScopeGlobal, aliases[0], "first", "second", ConflictPrefixShadow}
	check(prefix, prefix)
}

func TestConflictsReactToRebindingAndRemoval(t *testing.T) {
	r := NewRegistry()
	run := func(ExecContext) {}
	r.Register(Spec{ID: "first", Shortcuts: []Chord{MustChord("g")}, Run: run})
	var counts []int
	tester(t, func() {
		ui.Watch(func() int { return len(r.Conflicts()) }, func(n, _ int) {
			counts = append(counts, n)
		})
	})
	remove := r.Register(Spec{ID: "second", Shortcuts: []Chord{MustChord("g")}, Run: run})
	r.SetShortcuts("first", MustChord("x"))
	r.SetShortcuts("first", MustChord("g i"))
	if got := r.Conflicts(); len(got) != 1 || got[0].Kind != ConflictPrefixShadow || got[0].ExistingID != "first" {
		t.Fatalf("conflicts after rebinding = %+v", got)
	}
	remove()
	if !slices.Equal(counts, []int{0, 1, 0, 1, 0}) {
		t.Fatalf("observed conflict counts %v", counts)
	}
}

func TestConflictsFollowRebindingAndSharedScopes(t *testing.T) {
	var got []Conflict
	r := NewRegistry(RegistryOptions{OnConflict: func(c Conflict) { got = append(got, c) }})
	key := ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyK}
	run := func(ExecContext) {}
	remove := r.RegisterAll(
		Spec{ID: "long", Shortcuts: []Chord{MustChord("Mod+K Mod+S")}, Run: run},
		Spec{ID: "editor", Scopes: []Scope{"edit"}, Shortcuts: []Chord{{key}}, Run: run},
		Spec{ID: "short", Shortcuts: []Chord{{key}}, Run: run},
	)
	if len(got) != 1 || got[0].Kind != ConflictPrefixShadow || got[0].ExistingID != "long" || got[0].NewID != "short" {
		t.Fatalf("prefix conflicts %v", got)
	}
	validate := r.ValidateShortcut("short")
	if validate(key) == nil {
		t.Fatal("recorder accepted a shadowed prefix")
	}
	r.SetShortcuts("long", Chord{key})
	if len(got) != 2 || got[1].Kind != ConflictDuplicate || validate(key) == nil {
		t.Fatal(got)
	}
	r.SetShortcuts("long")
	if err := validate(key); err != nil {
		t.Fatal(err)
	}
	remove()
	remove()
	if r.Invoke("short", SourceAPI) {
		t.Fatal("batch removal failed")
	}
}

func TestPromptRechecksAvailabilityAndPreservesSource(t *testing.T) {
	var ran, observed []ExecContext
	r := NewRegistry(RegistryOptions{OnInvoke: func(c ExecContext) { observed = append(observed, c) }})
	enabled := ui.NewSignal(true)
	remove := r.Register(Spec{ID: "branch", Label: "Switch branch", Enabled: enabled.Get,
		Params: &ParamSpec{Placeholder: "Pick", Choices: func() []PromptChoice {
			return []PromptChoice{{Value: "dev", Disabled: !enabled.Get()}, {Value: "main", Disabled: true}}
		}}, Run: func(c ExecContext) { ran = append(ran, c) }})
	if !r.Invoke("branch", SourcePalette) || len(ran) != 0 {
		t.Fatal("expected an intermediate step")
	}
	if p := r.Prompt().Peek(); p.Phase != PromptActive || len(p.Choices) != 2 || p.Placeholder != "Pick" {
		t.Fatalf("prompt: %+v", p)
	}
	if r.SubmitPrompt("main") || r.SubmitPrompt("other") || r.Prompt().Peek().Error == "" {
		t.Fatal("accepted an unavailable branch")
	}
	enabled.Set(false)
	if r.SubmitPrompt("dev") || len(ran) != 0 {
		t.Fatal("ran a disabled action")
	}
	enabled.Set(true)
	want := []ExecContext{{ID: "branch", Param: "dev", Via: SourcePalette}}
	if !r.SubmitPrompt("dev") || r.SubmitPrompt("dev") || !slices.Equal(ran, want) || !slices.Equal(observed, want) {
		t.Fatalf("ran %v, observed %v", ran, observed)
	}
	r.Invoke("branch", SourceButton)
	remove()
	remove()
	if r.Prompt().Peek().Phase != PromptIdle || r.Invoke("branch", SourceAPI) {
		t.Fatal("removed action still live")
	}
}

func TestFreeTextValidation(t *testing.T) {
	r := NewRegistry()
	var got ExecContext
	r.Register(Spec{ID: "rename", Params: &ParamSpec{Validate: func(v string) string {
		if v == "" {
			return "Enter a name"
		}
		return ""
	}}, Run: func(c ExecContext) { got = c }})
	r.Invoke("rename", SourceButton)
	if r.SubmitPrompt("") || r.Prompt().Peek().Error != "Enter a name" || r.InvokeWithParam("rename", "", SourceAPI) {
		t.Fatal("missing validation")
	}
	r.CancelPrompt()
	if r.SubmitPrompt("later") || !r.InvokeWithParam("rename", "new", SourceAPI) || got.Param != "new" {
		t.Fatalf("unexpected execution %+v", got)
	}
}

func TestOverridesResetAndJSONHydration(t *testing.T) {
	r := NewRegistry()
	var got []ID
	run := func(c ExecContext) { got = append(got, c.ID) }

	// Hydrate persisted overrides BEFORE lazy view registration.
	raw := []byte(`{"lazy":["Super+Shift+L"],"save":["Super+Shift+S"],"unbind":[]}`)
	if ui.Cmd != ui.Super {
		raw = []byte(`{"lazy":["Ctrl+Shift+L"],"save":["Ctrl+Shift+S"],"unbind":[]}`)
	}
	var loaded map[ID][]Chord
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if err := r.ApplyOverrides(loaded); err != nil {
		t.Fatalf("ApplyOverrides: %v", err)
	}

	// Pending overrides show up before registration.
	if ov := r.Overrides(); len(ov) != 3 || !slices.Equal(ov["lazy"][0], MustChord("Mod+Shift+L")) {
		t.Fatalf("pending overrides = %+v", ov)
	}

	r.RegisterAll(
		Spec{ID: "save", Shortcuts: []Chord{MustChord("Mod+S")}, Run: run},
		Spec{ID: "unbind", Shortcuts: []Chord{MustChord("Mod+U")}, Run: run},
		Spec{ID: "plain", Shortcuts: []Chord{MustChord("Mod+P")}, Run: run},
	)

	w := tester(t, func() { Mount(r) })
	// Old default Mod+S and unbound Mod+U must not fire; overridden Mod+Shift+S fires.
	w.Key(ui.Cmd, ui.KeyS)
	w.Key(ui.Cmd, ui.KeyU)
	w.Key(ui.Cmd|ui.Shift, ui.KeyS)
	if !slices.Equal(got, []ID{"save"}) {
		t.Fatalf("after ApplyOverrides got %v, want [save]", got)
	}

	// Register lazy action later: pending override applies immediately, and removal/remount preserves it.
	removeLazy := r.Register(Spec{ID: "lazy", Shortcuts: []Chord{MustChord("Mod+L")}, Run: run})
	w.Key(ui.Cmd, ui.KeyL)
	w.Key(ui.Cmd|ui.Shift, ui.KeyL)
	if !slices.Equal(got, []ID{"save", "lazy"}) {
		t.Fatalf("lazy override got %v, want [save lazy]", got)
	}
	removeLazy()
	r.Register(Spec{ID: "lazy", Shortcuts: []Chord{MustChord("Mod+L")}, Run: run})
	w.Key(ui.Cmd|ui.Shift, ui.KeyL)
	if !slices.Equal(got, []ID{"save", "lazy", "lazy"}) {
		t.Fatalf("remounted lazy override got %v", got)
	}

	// Overrides() returns only minimal diff and clones slices safely.
	ov := r.Overrides()
	if _, hasPlain := ov["plain"]; hasPlain || len(ov) != 3 {
		t.Fatalf("expected 3 overrides without plain, got %+v", ov)
	}
	if unbind, ok := ov["unbind"]; !ok || len(unbind) != 0 {
		t.Fatalf("expected explicit unbind entry, got %+v", ov["unbind"])
	}
	ov["save"][0][0].Key = ui.KeyZ
	if r.Overrides()["save"][0][0].Key != ui.KeyS {
		t.Fatal("mutating Overrides() result mutated internal state")
	}

	// Setting back to default removes from Overrides().
	r.SetShortcuts("save", MustChord("Mod+S"))
	if _, hasSave := r.Overrides()["save"]; hasSave {
		t.Fatalf("setting default did not clear override: %+v", r.Overrides())
	}

	// ResetShortcuts restores one action; ResetAllShortcuts clears everything.
	r.ResetShortcuts("unbind")
	if _, hasUnbind := r.Overrides()["unbind"]; hasUnbind {
		t.Fatalf("ResetShortcuts did not clear unbind: %+v", r.Overrides())
	}
	w.Key(ui.Cmd, ui.KeyU)
	if !slices.Equal(got, []ID{"save", "lazy", "lazy", "unbind"}) {
		t.Fatalf("after ResetShortcuts(unbind) got %v", got)
	}

	r.ResetAllShortcuts()
	if len(r.Overrides()) != 0 {
		t.Fatalf("ResetAllShortcuts left overrides: %+v", r.Overrides())
	}
	w.Key(ui.Cmd, ui.KeyL)
	if !slices.Equal(got, []ID{"save", "lazy", "lazy", "unbind", "lazy"}) {
		t.Fatalf("after ResetAllShortcuts got %v", got)
	}
}

func TestRegistryShortcutsReactive(t *testing.T) {
	var nilReg *Registry
	if nilReg.Shortcuts("save") != nil {
		t.Fatal("expected nil Shortcuts on nil registry")
	}
	r := NewRegistry()
	if r.Shortcuts("missing") != nil {
		t.Fatal("expected nil Shortcuts on unknown ID")
	}
	remove := r.Register(Spec{ID: "save", Shortcuts: []Chord{MustChord("Mod+S")}, Run: func(ExecContext) {}})
	var observed [][]Chord
	w := tester(t, func() {
		ui.WatchFunc(func() []Chord { return r.Shortcuts("save") }, func(v, _ []Chord) {
			observed = append(observed, v)
		}, chordsEqual)
	})
	// Snapshot returned by Shortcuts must not allow mutating internal bindings.
	got := r.Shortcuts("save")
	got[0][0].Key = ui.KeyZ
	if r.Shortcuts("save")[0][0].Key != ui.KeyS {
		t.Fatal("mutating Shortcuts() result mutated internal state")
	}
	r.SetShortcuts("save", MustChord("Mod+Shift+S"))
	r.ResetShortcuts("save")
	remove()
	w.Frame()
	if len(observed) != 4 || !chordsEqual(observed[0], []Chord{MustChord("Mod+S")}) ||
		!chordsEqual(observed[1], []Chord{MustChord("Mod+Shift+S")}) ||
		!chordsEqual(observed[2], []Chord{MustChord("Mod+S")}) ||
		len(observed[3]) != 0 {
		t.Fatalf("reactive Shortcuts observed = %+v", observed)
	}
}

func TestRegisterAllPanicAtomicityAndApplyOverridesValidation(t *testing.T) {
	r := NewRegistry()
	if err := r.ApplyOverrides(map[ID][]Chord{"a": {MustChord("Mod+A")}}); err != nil {
		t.Fatalf("ApplyOverrides: %v", err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected RegisterAll panic on invalid second spec")
			}
		}()
		r.RegisterAll(
			Spec{ID: "a", Shortcuts: []Chord{MustChord("Mod+A")}, Run: func(ExecContext) {}},
			Spec{ID: "", Run: nil},
		)
	}()
	if ov := r.Overrides(); len(ov) != 1 || !chordsEqual(ov["a"], []Chord{MustChord("Mod+A")}) {
		t.Fatalf("panicking RegisterAll mutated overrides: %+v", ov)
	}

	// JSON null chord entry must return an error cleanly instead of panicking.
	var malformed map[ID][]Chord
	if err := json.Unmarshal([]byte(`{"save":[null]}`), &malformed); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if err := r.ApplyOverrides(malformed); err == nil {
		t.Fatal("expected error for JSON null chord in ApplyOverrides")
	}
	if err := r.ApplyOverrides(map[ID][]Chord{"": {MustChord("Mod+S")}}); err == nil {
		t.Fatal("expected error for empty ID in ApplyOverrides")
	}
}
