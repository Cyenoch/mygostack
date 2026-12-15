package action

import (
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
