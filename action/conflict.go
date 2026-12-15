package action

import (
	"fmt"
	"iter"
	"slices"

	"github.com/egoist/mygo/ui"
)

// ConflictKind distinguishes identical bindings from a shorter binding
// intercepting the prefix of a longer one.
type ConflictKind uint8

const (
	ConflictDuplicate ConflictKind = iota
	ConflictPrefixShadow
)

// Conflict describes a collision in one shared scope. Chord is the common prefix.
type Conflict struct {
	Scope             Scope
	Chord             Chord
	ExistingID, NewID ID
	Kind              ConflictKind
}

func cloneChords(id ID, chords []Chord) []Chord {
	out := make([]Chord, len(chords))
	for i, chord := range chords {
		if len(chord) == 0 || slices.ContainsFunc(chord, ui.KeyShortcut.IsZero) {
			panic(fmt.Sprintf("action: invalid chord for %q", id))
		}
		out[i] = slices.Clone(chord)
	}
	return out
}

func (r *Registry) conflicts(s *Spec, chord Chord) iter.Seq[Conflict] {
	return func(yield func(Conflict) bool) {
		for _, other := range r.order {
			if other == s {
				continue
			}
			for _, old := range other.Shortcuts {
				n := min(len(old), len(chord))
				if !slices.Equal(old[:n], chord[:n]) {
					continue
				}
				kind := ConflictDuplicate
				if len(old) != len(chord) {
					kind = ConflictPrefixShadow
				}
				for _, scope := range s.Scopes {
					if slices.Contains(other.Scopes, scope) && !yield(Conflict{scope, slices.Clone(chord[:n]), other.ID, s.ID, kind}) {
						return
					}
				}
			}
		}
	}
}

func (r *Registry) reportConflicts(s *Spec) {
	if r.opts.OnConflict == nil {
		return
	}
	for _, chord := range s.Shortcuts {
		for conflict := range r.conflicts(s, chord) {
			r.opts.OnConflict(conflict)
		}
	}
}

// ValidateShortcut returns a ui.ShortcutRecorder validator for replacing the
// bindings of forID. A zero shortcut clears the binding.
func (r *Registry) ValidateShortcut(forID ID) func(ui.KeyShortcut) error {
	return func(k ui.KeyShortcut) error {
		s := r.byID[forID]
		if s == nil {
			return fmt.Errorf("action: unknown ID %q", forID)
		}
		if !k.IsZero() {
			for c := range r.conflicts(s, Chord{k}) {
				return fmt.Errorf("%s conflicts with %s", k, c.ExistingID)
			}
		}
		return nil
	}
}
