package action

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestChord(t *testing.T) {
	k := ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyK}
	s := ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyS}
	if c := MustChord("Mod+K Mod+S"); !slices.Equal(c, Chord{k, s}) || c.String() != k.String()+" "+s.String() {
		t.Fatalf("wrong platform chord %v", c)
	}
	if p, ok := MustChord("CmdOrCtrl+Shift+P").SingleShortcut(); !ok || p != (ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyP}) {
		t.Fatalf("wrong palette shortcut %v", p)
	}
	if c := MustChord("g i"); c.String() != "G I" {
		t.Fatalf("wrong chord text %q", c)
	}
	for _, bad := range []string{" ", "g Invalid+K", "Mod+"} {
		if _, err := ParseChord(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestChordParts(t *testing.T) {
	if got := Chord(nil).Parts(); got != nil {
		t.Fatalf("empty chord Parts() = %v, want nil", got)
	}
	if got := (Chord{{}}).PartsFor(PlatformMac); got != nil {
		t.Fatalf("zero-stroke chord PartsFor() = %v, want nil", got)
	}

	save := Chord{
		{Mods: ui.Super | ui.Ctrl | ui.Alt | ui.Shift, Key: ui.KeyS},
	}
	if got, want := save.PartsFor(PlatformMac), [][]string{{"⌃", "⌥", "⇧", "⌘", "S"}}; !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("Mac parts = %v, want %v", got, want)
	}
	if got, want := save.PartsFor(PlatformWindows), [][]string{{"Win", "Ctrl", "Alt", "Shift", "S"}}; !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("Windows parts = %v, want %v", got, want)
	}
	if got, want := save.PartsFor(PlatformLinux), [][]string{{"Super", "Ctrl", "Alt", "Shift", "S"}}; !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("Linux parts = %v, want %v", got, want)
	}

	seq := MustChord("g i")
	if got, want := seq.Parts(), [][]string{{"G"}, {"I"}}; !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("sequence parts = %v, want %v", got, want)
	}

	special := []struct {
		key ui.Key
		mac string
		win string
		lin string
	}{
		{ui.KeyEnter, "↩", "Enter", "Enter"},
		{ui.KeyEscape, "⎋", "Esc", "Esc"},
		{ui.KeyBackspace, "⌫", "Backspace", "Backspace"},
		{ui.KeyDelete, "⌦", "Delete", "Delete"},
		{ui.KeyTab, "⇥", "Tab", "Tab"},
		{ui.KeySpace, "Space", "Space", "Space"},
		{ui.KeyUp, "↑", "↑", "↑"},
		{ui.KeyDown, "↓", "↓", "↓"},
		{ui.KeyLeft, "←", "←", "←"},
		{ui.KeyRight, "→", "→", "→"},
	}
	for _, tc := range special {
		c := Single(0, tc.key)
		if got := c.PartsFor(PlatformMac)[0][0]; got != tc.mac {
			t.Errorf("Mac key %v = %q, want %q", tc.key, got, tc.mac)
		}
		if got := c.PartsFor(PlatformWindows)[0][0]; got != tc.win {
			t.Errorf("Windows key %v = %q, want %q", tc.key, got, tc.win)
		}
		if got := c.PartsFor(PlatformLinux)[0][0]; got != tc.lin {
			t.Errorf("Linux key %v = %q, want %q", tc.key, got, tc.lin)
		}
	}
}

func TestChordJSONTextMarshaling(t *testing.T) {
	in := map[ID][]Chord{
		"save":   {MustChord("Mod+Shift+S")},
		"go":     {MustChord("g i")},
		"unbind": {},
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var out map[ID][]Chord
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if len(out) != len(in) {
		t.Fatalf("decoded len = %d, want %d (%s)", len(out), len(in), data)
	}
	for id, want := range in {
		got := out[id]
		if got == nil || !slices.EqualFunc(got, want, func(a, b Chord) bool { return slices.Equal(a, b) }) {
			t.Errorf("id %q: got %#v, want %#v (json=%s)", id, got, want, data)
		}
	}
	var bad Chord
	if err := json.Unmarshal([]byte(`"Invalid+Key"`), &bad); err == nil {
		t.Fatal("expected error for invalid chord text")
	}
	if _, err := Chord(nil).MarshalText(); err == nil {
		t.Fatal("expected error marshaling empty Chord")
	}
}

func TestChordPartsMacBrowserSwap(t *testing.T) {
	c := Chord{{Mods: ui.Ctrl | ui.Shift, Key: ui.KeyS}, {Mods: ui.Super, Key: ui.KeyK}}
	got := c.partsFor(PlatformMac, true)
	want := [][]string{{"⇧", "⌘", "S"}, {"⌃", "K"}}
	if !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("MacBrowser parts = %v, want %v", got, want)
	}
}
