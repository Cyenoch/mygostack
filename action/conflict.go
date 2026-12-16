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

func validateAndCloneChords(id ID, chords []Chord) ([]Chord, error) {
	out := make([]Chord, 0, len(chords))
	for _, chord := range chords {
		if len(chord) == 0 || slices.ContainsFunc(chord, ui.KeyShortcut.IsZero) {
			return nil, fmt.Errorf("action: invalid chord for %q", id)
		}
		if !slices.ContainsFunc(out, func(old Chord) bool { return slices.Equal(old, chord) }) {
			out = append(out, slices.Clone(chord))
		}
	}
	return out, nil
}

func cloneChords(id ID, chords []Chord) []Chord {
	out, err := validateAndCloneChords(id, chords)
	if err != nil {
		panic(err.Error())
	}
	return out
}

// Conflicts reports each colliding binding pair between distinct actions once
// per shared scope, in registration order. It tracks registry changes reactively.
// The caller owns the result and its chords. A nil registry returns nil.
func (r *Registry) Conflicts() []Conflict {
	if r == nil {
		return nil
	}
	r.revision.Get()
	var result []Conflict
	for i, s := range r.order {
		for _, chord := range s.Shortcuts {
			result = slices.AppendSeq(result, conflicts(r.order[:i], s, chord))
		}
	}
	return result
}

func conflicts(actions []*Spec, s *Spec, chord Chord) iter.Seq[Conflict] {
	return func(yield func(Conflict) bool) {
		for _, other := range actions {
			if other == s || other.Trigger != s.Trigger {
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
				for i, scope := range s.Scopes {
					if slices.Contains(s.Scopes[:i], scope) || !slices.Contains(other.Scopes, scope) {
						continue
					}
					if !yield(Conflict{scope, slices.Clone(chord[:n]), other.ID, s.ID, kind}) {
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
		for conflict := range conflicts(r.order, s, chord) {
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
			for c := range conflicts(r.order, s, Chord{k}) {
				return fmt.Errorf("%s conflicts with %s", k, c.ExistingID)
			}
		}
		return nil
	}
}
