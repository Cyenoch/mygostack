package main

import (
	"fmt"
	"go/token"
	"slices"
	"strings"

	"github.com/Cyenoch/mygostack/action"
)

type shortcut struct {
	field field
	chord action.Chord
}

type actionBindings struct {
	ids  map[string]token.Position
	keys [2][]shortcut
}

// Resolve a whole sequence on each platform. Mixing mappings between strokes
// would report conflicts that cannot occur on either platform.
func chordFor(text, mod string) (action.Chord, error) {
	strokes := strings.Fields(text)
	for i, stroke := range strokes {
		parts := strings.Split(stroke, "+")
		for j, part := range parts[:len(parts)-1] {
			switch strings.ToLower(part) {
			case "mod", "cmdorctrl", "commandorcontrol":
				parts[j] = mod
			}
		}
		strokes[i] = strings.Join(parts, "+")
	}
	return action.ParseChord(strings.Join(strokes, " "))
}

func (b *actionBindings) add(f field, text string) error {
	for i, mod := range []string{"Cmd", "Ctrl"} {
		chord, err := chordFor(text, mod)
		if err != nil {
			return fmt.Errorf("shortcut %q: %w", text, err)
		}
		if err := checkShortcut(b.keys[i], f, text, chord); err != nil {
			return err
		}
		b.keys[i] = append(b.keys[i], shortcut{f, chord})
	}
	return nil
}

func checkShortcut(keys []shortcut, f field, text string, chord action.Chord) error {
	scope := action.Scope(f.tags["scope"])
	for _, old := range keys {
		other := action.Scope(old.field.tags["scope"])
		if scope != other && scope != action.ScopeGlobal && other != action.ScopeGlobal {
			continue
		}
		n := min(len(chord), len(old.chord))
		if slices.Equal(chord[:n], old.chord[:n]) {
			kind := "Duplicate"
			if len(chord) != len(old.chord) {
				kind = "PrefixShadow"
			}
			return fmt.Errorf("%s shortcut %q conflicts with %s at %s", kind, text, old.field.name, old.field.pos)
		}
	}
	return nil
}

func (o *output) actions(p *sourcePackage, m *model, bindings *actionBindings) error {
	if err := o.declare(m, m.name+"Handlers", "Bind"+m.name, "nil", "error"); err != nil {
		return err
	}
	act, errs := o.use("github.com/Cyenoch/mygostack/action"), o.use("errors")
	var handlers, checks, specs strings.Builder
	err := p.structFields(m, func(f field, _ int) error {
		id := f.tags["action"]
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("missing action ID")
		}
		if prev := bindings.ids[id]; prev.IsValid() {
			return fmt.Errorf("duplicate action ID %q at %s", id, prev)
		}
		bindings.ids[id] = f.pos
		constant := m.name + f.name + "ID"
		if err := o.declare(m, constant); err != nil {
			return err
		}
		o.printf("const %s %s.ID = %q\n", constant, act, id)
		fmt.Fprintf(&handlers, "%s func(%s.ExecContext)\n", f.name, act)
		fmt.Fprintf(&checks, "if h.%s == nil {return nil, %s.New(%q)}\n", f.name, errs, "missing handler for "+id)
		label := f.tags["label"]
		if label == "" {
			label = f.name
		}
		fmt.Fprintf(&specs, "%s.Spec{ID:%s,Label:%q,Run:h.%s,", act, constant, label, f.name)
		if scope := f.tags["scope"]; scope != "" {
			fmt.Fprintf(&specs, "Scopes:[]%s.Scope{%q},", act, scope)
		}
		if keys, ok := f.tags["shortcut"]; ok {
			fmt.Fprintf(&specs, "Shortcuts:[]%s.Chord{", act)
			for text := range strings.SplitSeq(keys, ";") {
				if err := bindings.add(f, text); err != nil {
					return err
				}
				fmt.Fprintf(&specs, "%s.MustChord(%q),", act, text)
			}
			specs.WriteString("},")
		}
		specs.WriteString("},\n")
		return nil
	})
	if err != nil {
		return err
	}
	o.printf("\ntype %sHandlers struct{\n%s}\n\n", m.name, handlers.String())
	o.printf("func Bind%[1]s(reg *%[2]s.Registry,h %[1]sHandlers)(func(),error){\n", m.name, act)
	o.printf("if reg == nil {return nil, %s.New(\"missing action registry\")}\n", errs)
	o.printf("%sreturn reg.RegisterAll(\n%s),nil\n}\n\n", checks.String(), specs.String())
	return nil
}
