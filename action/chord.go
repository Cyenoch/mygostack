package action

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// Chord is a nonempty sequence of keystrokes.
type Chord []ui.KeyShortcut

// Single makes a one-stroke chord.
func Single(mods ui.Modifiers, key ui.Key) Chord {
	return Chord{{Mods: mods, Key: key}}
}

// ParseChord reads space-separated MyGo accelerators. Mod aliases CmdOrCtrl.
func ParseChord(s string) (Chord, error) {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return nil, fmt.Errorf("action: empty chord")
	}
	c := make(Chord, len(fields))
	for i, field := range fields {
		parts := strings.Split(field, "+")
		for j, p := range parts[:len(parts)-1] {
			if strings.EqualFold(p, "Mod") {
				parts[j] = "CmdOrCtrl"
			}
		}
		key, err := ui.ParseKeyShortcut(strings.Join(parts, "+"))
		if err != nil {
			return nil, fmt.Errorf("action: chord %q, stroke %d: %w", s, i+1, err)
		}
		c[i] = key
	}
	return c, nil
}

// MustChord parses a constant chord and panics on invalid input.
func MustChord(s string) Chord {
	c, err := ParseChord(s)
	if err != nil {
		panic(err)
	}
	return c
}

// String returns the platform's menu text for the sequence.
func (c Chord) String() string {
	var b strings.Builder
	for i, k := range c {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(ui.ShortcutText(k.Mods, k.Key))
	}
	return b.String()
}

// SingleShortcut reports whether c fits a native single-key shortcut.
func (c Chord) SingleShortcut() (ui.KeyShortcut, bool) {
	if len(c) == 1 && !c[0].IsZero() {
		return c[0], true
	}
	return ui.KeyShortcut{}, false
}
