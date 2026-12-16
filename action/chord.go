package action

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// Platform selects the keyboard notation used by [Chord.PartsFor].
// [PlatformAuto] resolves to the current runtime platform.
type Platform uint8

const (
	PlatformAuto Platform = iota
	PlatformMac
	PlatformWindows
	PlatformLinux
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

// MarshalText encodes c as space-separated accelerators suitable for JSON
// persistence with [ParseChord] and [Chord.UnmarshalText].
func (c Chord) MarshalText() ([]byte, error) {
	if len(c) == 0 {
		return nil, fmt.Errorf("action: empty chord")
	}
	var b strings.Builder
	for i, k := range c {
		acc := k.Accelerator()
		if acc == "" {
			return nil, fmt.Errorf("action: chord stroke %d cannot be serialized", i+1)
		}
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(acc)
	}
	return []byte(b.String()), nil
}

// UnmarshalText decodes space-separated accelerators using [ParseChord].
func (c *Chord) UnmarshalText(text []byte) error {
	parsed, err := ParseChord(string(text))
	if err != nil {
		return err
	}
	*c = parsed
	return nil
}

// Parts returns structured keycap labels for each stroke of c on the current platform.
func (c Chord) Parts() [][]string { return c.PartsFor(PlatformAuto) }

// PartsFor returns structured keycap labels for each stroke of c formatted for p.
// Empty or zero-stroke chords return nil.
func (c Chord) PartsFor(p Platform) [][]string {
	return c.partsFor(p, p == PlatformAuto && isMacBrowser())
}

func (c Chord) partsFor(p Platform, macBrowser bool) [][]string {
	if len(c) == 0 {
		return nil
	}
	p = resolvePlatform(p, macBrowser)
	out := make([][]string, 0, len(c))
	for _, k := range c {
		if k.IsZero() {
			continue
		}
		label := keyLabel(k.Key, p)
		if label == "" {
			continue
		}
		mods := k.Mods
		if macBrowser {
			ctrl, super := mods&ui.Ctrl != 0, mods&ui.Super != 0
			mods &^= ui.Ctrl | ui.Super
			if ctrl {
				mods |= ui.Super
			}
			if super {
				mods |= ui.Ctrl
			}
		}
		stroke := modifierParts(mods, p)
		stroke = append(stroke, label)
		out = append(out, stroke)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isMacBrowser() bool {
	return ui.Cmd != ui.Super && ui.ShortcutText(ui.Cmd, ui.KeyA) == "⌘A"
}

func resolvePlatform(p Platform, macBrowser bool) Platform {
	if p != PlatformAuto {
		return p
	}
	if ui.Cmd == ui.Super || macBrowser {
		return PlatformMac
	}
	if runtime.GOOS == "windows" {
		return PlatformWindows
	}
	return PlatformLinux
}

type modLabel struct {
	mod  ui.Modifiers
	name string
}

var (
	macModOrder     = []modLabel{{ui.Ctrl, "⌃"}, {ui.Alt, "⌥"}, {ui.Shift, "⇧"}, {ui.Super, "⌘"}}
	windowsModOrder = []modLabel{{ui.Super, "Win"}, {ui.Ctrl, "Ctrl"}, {ui.Alt, "Alt"}, {ui.Shift, "Shift"}}
	linuxModOrder   = []modLabel{{ui.Super, "Super"}, {ui.Ctrl, "Ctrl"}, {ui.Alt, "Alt"}, {ui.Shift, "Shift"}}
)

func modifierParts(mods ui.Modifiers, p Platform) []string {
	order := linuxModOrder
	switch p {
	case PlatformMac:
		order = macModOrder
	case PlatformWindows:
		order = windowsModOrder
	}
	var parts []string
	for _, m := range order {
		if mods&m.mod != 0 {
			parts = append(parts, m.name)
		}
	}
	return parts
}

var commonKeyLabels = map[ui.Key]string{
	ui.KeySpace:        "Space",
	ui.KeyInsert:       "Insert",
	ui.KeyHome:         "Home",
	ui.KeyEnd:          "End",
	ui.KeyPageUp:       "PageUp",
	ui.KeyPageDown:     "PageDown",
	ui.KeyUp:           "↑",
	ui.KeyDown:         "↓",
	ui.KeyLeft:         "←",
	ui.KeyRight:        "→",
	ui.KeyMinus:        "-",
	ui.KeyEqual:        "=",
	ui.KeyComma:        ",",
	ui.KeyPeriod:       ".",
	ui.KeySlash:        "/",
	ui.KeySemicolon:    ";",
	ui.KeyQuote:        "'",
	ui.KeyBracketLeft:  "[",
	ui.KeyBracketRight: "]",
	ui.KeyBackslash:    `\`,
	ui.KeyBackquote:    "`",
	ui.KeyContextMenu:  "Menu",
	ui.KeyBack:         "Back",
	ui.KeyForward:      "Forward",
}

var macSpecialKeyLabels = map[ui.Key]string{
	ui.KeyEnter:     "↩",
	ui.KeyEscape:    "⎋",
	ui.KeyBackspace: "⌫",
	ui.KeyDelete:    "⌦",
	ui.KeyTab:       "⇥",
}

var desktopSpecialKeyLabels = map[ui.Key]string{
	ui.KeyEnter:     "Enter",
	ui.KeyEscape:    "Esc",
	ui.KeyBackspace: "Backspace",
	ui.KeyDelete:    "Delete",
	ui.KeyTab:       "Tab",
}

func keyLabel(k ui.Key, p Platform) string {
	switch {
	case k >= ui.KeyA && k <= ui.KeyZ:
		return string(rune('A' + k - ui.KeyA))
	case k >= ui.Key0 && k <= ui.Key9:
		return string(rune('0' + k - ui.Key0))
	case k >= ui.KeyF1 && k <= ui.KeyF12:
		return "F" + strconv.Itoa(int(k-ui.KeyF1)+1)
	}
	if p == PlatformMac {
		if s, ok := macSpecialKeyLabels[k]; ok {
			return s
		}
	} else if s, ok := desktopSpecialKeyLabels[k]; ok {
		return s
	}
	return commonKeyLabels[k]
}

// SingleShortcut reports whether c fits a native single-key shortcut.
func (c Chord) SingleShortcut() (ui.KeyShortcut, bool) {
	if len(c) == 1 && !c[0].IsZero() {
		return c[0], true
	}
	return ui.KeyShortcut{}, false
}
