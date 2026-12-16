package action

import (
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
