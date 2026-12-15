package action

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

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
