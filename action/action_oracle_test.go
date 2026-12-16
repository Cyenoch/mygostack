// Action oracles verifying Registry scope precedence (max(scopeRank) ->
// max(Priority) -> earliest registration), out-of-order PushScope disposal,
// FocusTakesText / AllowInText dual-trie routing, multi-stroke ChordState
// Candidates & Conflicts(), Overrides() algebra & pending late registration,
// and HeldKeys, WindowActive blur reset, Recorder swallowKeyUp, RequireReset
// SurfaceCommand preservation, and UseOverlayInput IME guards.
//
//	pop1 := r.PushScope("s1"); pop2 := r.PushScope("s2"); pop1() // -> "s2" remains active above global
//	// Focus in TextInput + typing chord "g": skips higher-priority non-AllowInText, runs AllowInText
//	r.ApplyOverrides(r.Overrides()) // -> idempotent; omits defaults, keeps []Chord{} unbinds & pending IDs
//	rec.Start("actDown"); KeyPress(Mod+O); KeyRelease(Mod+O) // -> auto-commits & swallows TriggerKeyUp
package action_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/action"
	"github.com/Cyenoch/mygostack/internal/oracle"
	"github.com/egoist/mygo/ui"
)

func checkCleanActionTester(tt *ui.Tester) bool {
	return len(tt.Untracked()) == 0 && len(tt.OwnedWrites()) == 0 && len(tt.StaticEffects()) == 0
}

// =============================================================================
// L-ACT-1: Scope Precedence, Out-of-Order Scope Disposal, Dual Trie & Conflicts
// =============================================================================

const a1TimeoutMs = 100

var (
	a1Chords = [...]action.Chord{
		action.MustChord("Mod+S"),       // 0: 1-stroke non-typing
		action.MustChord("g"),           // 1: 1-stroke typing
		action.MustChord("g i"),         // 2: 2-stroke typing
		action.MustChord("g d"),         // 3: 2-stroke typing
		action.MustChord("Mod+K Mod+P"), // 4: 2-stroke non-typing
		action.MustChord("Mod+K Mod+O"), // 5: 2-stroke non-typing
		action.MustChord("Mod+K"),       // 6: 1-stroke prefix of 4 & 5
	}
	a1Strokes = [...]ui.KeyShortcut{
		{Mods: ui.Cmd, Key: ui.KeyS}, // 0
		{Mods: 0, Key: ui.KeyG},      // 1
		{Mods: 0, Key: ui.KeyI},      // 2
		{Mods: 0, Key: ui.KeyD},      // 3
		{Mods: ui.Cmd, Key: ui.KeyK}, // 4
		{Mods: ui.Cmd, Key: ui.KeyP}, // 5
		{Mods: ui.Cmd, Key: ui.KeyO}, // 6
		{Mods: 0, Key: ui.KeyEscape}, // 7: cancels pending chord
		{Mods: 0, Key: ui.KeyZ},      // 8: unrelated key cancels pending chord
	}
	a1Scopes = [...]action.Scope{action.ScopeGlobal, "editor", "modal"}
	a1IDs    = [...]action.ID{"act0", "act1", "act2", "act3", "act4"}
)

type a1OpKind uint8

const (
	a1Register a1OpKind = iota
	a1Unregister
	a1PushScope
	a1PopScope
	a1SetEnabled
	a1SetFocusText
	a1SendStroke
	a1AdvanceTimeout
)

var a1KindNames = [...]string{
	"a1Register", "a1Unregister", "a1PushScope", "a1PopScope",
	"a1SetEnabled", "a1SetFocusText", "a1SendStroke", "a1AdvanceTimeout",
}

type a1Op struct {
	Kind        a1OpKind
	IDIdx       uint8
	ScopeIdx    uint8
	ChordIdx    uint8
	Chord2Idx   uint8
	HasSecond   bool
	Priority    int
	AllowInText bool
	Enabled     bool
	StrokeIdx   uint8
	Choice      uint8
}

type a1Obs struct {
	ChordPhase      action.ChordPhase
	Candidates      int
	Invoked         []action.ID
	ConflictSummary []string
	TesterClean     bool
}

func eqA1Obs(a, b a1Obs) bool {
	return a.ChordPhase == b.ChordPhase &&
		a.Candidates == b.Candidates &&
		slices.Equal(a.Invoked, b.Invoked) &&
		slices.Equal(a.ConflictSummary, b.ConflictSummary) &&
		a.TesterClean == b.TesterClean
}

func formatA1Op(op a1Op) string {
	kind := "a1OpKind(0)"
	if int(op.Kind) < len(a1KindNames) {
		kind = a1KindNames[op.Kind]
	}
	return fmt.Sprintf("a1Op{Kind: %s, IDIdx: %d, ScopeIdx: %d, ChordIdx: %d, Chord2Idx: %d, HasSecond: %v, Priority: %d, AllowInText: %v, Enabled: %v, StrokeIdx: %d, Choice: %d}",
		kind, op.IDIdx, op.ScopeIdx, op.ChordIdx, op.Chord2Idx, op.HasSecond, op.Priority, op.AllowInText, op.Enabled, op.StrokeIdx, op.Choice)
}

func formatA1Obs(o a1Obs) string {
	return fmt.Sprintf("phase=%d cand=%d inv=%v conf=%v clean=%v",
		o.ChordPhase, o.Candidates, o.Invoked, o.ConflictSummary, o.TesterClean)
}

func decodeA1Ops(b *oracle.ByteStream) []a1Op {
	n := b.Len(6, 22)
	ops := make([]a1Op, n)
	for i := range n {
		ops[i] = a1Op{
			Kind:        a1OpKind(b.Byte() % byte(len(a1KindNames))),
			IDIdx:       b.Byte() % byte(len(a1IDs)),
			ScopeIdx:    b.Byte() % byte(len(a1Scopes)),
			ChordIdx:    b.Byte() % byte(len(a1Chords)),
			Chord2Idx:   b.Byte() % byte(len(a1Chords)),
			HasSecond:   b.Byte()%4 == 0,
			Priority:    b.IntRange(-1, 3),
			AllowInText: b.Bool(),
			Enabled:     b.Byte()%4 != 0,
			StrokeIdx:   b.Byte() % byte(len(a1Strokes)),
			Choice:      b.Byte() % 8,
		}
	}
	return ops
}

func shrinkA1Op(op a1Op) []a1Op {
	var out []a1Op
	if op.HasSecond {
		c := op
		c.HasSecond = false
		out = append(out, c)
	}
	if op.Priority != 0 {
		c := op
		c.Priority = 0
		out = append(out, c)
	}
	if op.Choice > 0 {
		c := op
		c.Choice = 0
		out = append(out, c)
	}
	return out
}

func isTypingStroke(k ui.KeyShortcut) bool {
	mods := ui.Shift
	if ui.Cmd == ui.Super {
		mods |= ui.Alt
	}
	return k.Mods&^mods == 0 && (k.Key == ui.KeySpace || k.Key >= ui.Key0 && k.Key <= ui.KeyZ || k.Key >= ui.KeyMinus && k.Key <= ui.KeyBackquote)
}

func summarizeConflicts(cs []action.Conflict) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = fmt.Sprintf("%s:%s->%s:%d:%s", c.Scope, c.ExistingID, c.NewID, c.Kind, c.Chord.String())
	}
	return out
}

func dedupeChordPair(c1, c2 action.Chord, hasSecond bool) []action.Chord {
	out := []action.Chord{slices.Clone(c1)}
	if hasSecond && !slices.Equal(c1, c2) {
		out = append(out, slices.Clone(c2))
	}
	return out
}

// Naive flat-slice reference model for Registry scope resolution, dual-trie dispatch, and Conflicts().
type refA1Spec struct {
	id          action.ID
	scope       action.Scope
	chords      []action.Chord
	priority    int
	allowInText bool
}

type refScopeToken struct {
	token int
	scope action.Scope
}

type refA1Model struct {
	specs     []*refA1Spec
	enabled   map[action.ID]bool
	stack     []refScopeToken
	nextToken int
	inText    bool
	prefix    []ui.KeyShortcut
	textMode  bool // true once a stroke in the current chord switched into the AllowInText projection
	invoked   []action.ID
}

func newRefA1Model() *refA1Model {
	en := make(map[action.ID]bool, len(a1IDs))
	for _, id := range a1IDs {
		en[id] = true
	}
	return &refA1Model{enabled: en}
}

func (m *refA1Model) rank(s *refA1Spec) int {
	for i := len(m.stack) - 1; i >= 0; i-- {
		if m.stack[i].scope == s.scope {
			return i + 1
		}
	}
	if s.scope == action.ScopeGlobal {
		return 0
	}
	return -1
}

func (m *refA1Model) available(s *refA1Spec, onlyText bool) bool {
	if onlyText && !s.allowInText {
		return false
	}
	return m.rank(s) >= 0 && m.enabled[s.id]
}

// evalPrefix resolves prefix P by scanning active specs directly (no trie):
// returns winning leaf action (if complete chord wins at P), else count of distinct reachable leaf specs.
func (m *refA1Model) evalPrefix(prefix []ui.KeyShortcut, onlyText bool) (hasNode bool, winner *refA1Spec, candidates int) {
	if len(prefix) == 0 {
		return true, nil, 0
	}
	// Check whether every prefix depth 1..len(prefix) exists and was not shadowed at an earlier depth < len(prefix).
	for d := 1; d <= len(prefix); d++ {
		sub := prefix[:d]
		maxRank := -1
		for _, s := range m.specs {
			if !m.available(s, onlyText) {
				continue
			}
			r := m.rank(s)
			for _, c := range s.chords {
				if len(c) >= d && slices.Equal(c[:d], sub) {
					if r > maxRank {
						maxRank = r
					}
				}
			}
		}
		if maxRank < 0 {
			return false, nil, 0
		}
		// Find highest-priority exact chord of length d at maxRank (earliest registration wins ties).
		var leaf *refA1Spec
		for _, s := range m.specs {
			if !m.available(s, onlyText) || m.rank(s) != maxRank {
				continue
			}
			for _, c := range s.chords {
				if len(c) == d && slices.Equal(c, sub) {
					if leaf == nil || s.priority > leaf.priority {
						leaf = s
					}
				}
			}
		}
		if d < len(prefix) && leaf != nil {
			// Shadowed at an earlier depth, so sub has no continuation edges!
			return false, nil, 0
		}
		if d == len(prefix) && leaf != nil {
			return true, leaf, 1
		}
	}

	// Prefix is a non-leaf pending branch: count distinct specs that actually win at some extension of prefix.
	winners := make(map[action.ID]bool)
	for _, s := range m.specs {
		if !m.available(s, onlyText) {
			continue
		}
		for _, c := range s.chords {
			if len(c) > len(prefix) && slices.Equal(c[:len(prefix)], prefix) {
				ok, w, _ := m.evalPrefix(c, onlyText)
				if ok && w != nil {
					winners[w.id] = true
				}
			}
		}
	}
	return true, nil, len(winners)
}

func (m *refA1Model) conflicts() []string {
	var out []string
	for j, s := range m.specs {
		for _, chord := range s.chords {
			for _, other := range m.specs[:j] {
				for _, old := range other.chords {
					n := min(len(old), len(chord))
					if !slices.Equal(old[:n], chord[:n]) {
						continue
					}
					kind := action.ConflictDuplicate
					if len(old) != len(chord) {
						kind = action.ConflictPrefixShadow
					}
					if s.scope == other.scope {
						out = append(out, fmt.Sprintf("%s:%s->%s:%d:%s", s.scope, other.id, s.id, kind, chord[:n].String()))
					}
				}
			}
		}
	}
	return out
}

func modelActionDispatch(ops []a1Op) []a1Obs {
	m := newRefA1Model()
	out := make([]a1Obs, len(ops))

	for i, op := range ops {
		switch op.Kind {
		case a1Register:
			id := a1IDs[int(op.IDIdx)%len(a1IDs)]
			already := slices.ContainsFunc(m.specs, func(s *refA1Spec) bool { return s.id == id })
			if !already {
				c1 := a1Chords[int(op.ChordIdx)%len(a1Chords)]
				c2 := a1Chords[int(op.Chord2Idx)%len(a1Chords)]
				m.specs = append(m.specs, &refA1Spec{
					id:          id,
					scope:       a1Scopes[int(op.ScopeIdx)%len(a1Scopes)],
					chords:      dedupeChordPair(c1, c2, op.HasSecond),
					priority:    op.Priority,
					allowInText: op.AllowInText,
				})
				m.prefix = nil
				m.textMode = false
			}

		case a1Unregister:
			if len(m.specs) > 0 {
				idx := int(op.Choice) % len(m.specs)
				m.specs = slices.Delete(m.specs, idx, idx+1)
				m.prefix = nil
				m.textMode = false
			}

		case a1PushScope:
			sc := a1Scopes[int(op.ScopeIdx)%len(a1Scopes)]
			if sc != action.ScopeGlobal {
				m.nextToken++
				m.stack = append(m.stack, refScopeToken{token: m.nextToken, scope: sc})
				m.prefix = nil
				m.textMode = false
			}

		case a1PopScope:
			if len(m.stack) > 0 {
				idx := int(op.Choice) % len(m.stack)
				m.stack = slices.Delete(m.stack, idx, idx+1)
				m.prefix = nil
				m.textMode = false
			}

		case a1SetEnabled:
			id := a1IDs[int(op.IDIdx)%len(a1IDs)]
			if m.enabled[id] != op.Enabled {
				m.enabled[id] = op.Enabled
				m.prefix = nil
				m.textMode = false
			}

		case a1SetFocusText:
			m.inText = op.Enabled

		case a1SendStroke:
			k := a1Strokes[int(op.StrokeIdx)%len(a1Strokes)]
			if k.Key == ui.KeyEscape && k.Mods == 0 {
				if len(m.prefix) > 0 {
					m.prefix = nil
					m.textMode = false
				}
				break
			}
			candPrefix := append(slices.Clone(m.prefix), k)
			nextTextMode := m.textMode
			if m.inText && isTypingStroke(k) {
				// Typing stroke while focused in editor only dispatches if the AllowInText sub-trie has candPrefix!
				hasTextNode, _, _ := m.evalPrefix(candPrefix, true)
				if !hasTextNode {
					// Editor consumes typing key; any pending chord is cancelled.
					m.prefix = nil
					m.textMode = false
					break
				}
				nextTextMode = true
			}
			hasNode, winner, _ := m.evalPrefix(candPrefix, nextTextMode)
			if !hasNode {
				m.prefix = nil
				m.textMode = false
				break
			}
			if winner != nil {
				m.invoked = append(m.invoked, winner.id)
				m.prefix = nil
				m.textMode = false
			} else {
				m.prefix = candPrefix
				m.textMode = nextTextMode
			}

		case a1AdvanceTimeout:
			m.prefix = nil
			m.textMode = false
		}

		phase := action.ChordIdle
		cands := 0
		if len(m.prefix) > 0 {
			phase = action.ChordPending
			_, _, cands = m.evalPrefix(m.prefix, m.textMode)
		}

		out[i] = a1Obs{
			ChordPhase:      phase,
			Candidates:      cands,
			Invoked:         slices.Clone(m.invoked),
			ConflictSummary: m.conflicts(),
			TesterClean:     true,
		}
	}
	return out
}

func driveActionDispatch(_ *oracle.Env, ops []a1Op, observe func(int, string, a1Obs), ignoreScopeRankMutant bool) {
	r := action.NewRegistry(action.RegistryOptions{
		ChordTimeout: a1TimeoutMs * time.Millisecond,
	})

	enabledSigs := make(map[action.ID]*ui.Signal[bool], len(a1IDs))
	for _, id := range a1IDs {
		enabledSigs[id] = ui.NewSignal(true)
	}

	var invoked []action.ID
	textVal := ui.NewSignal("")

	tt := ui.NewTester(func() {
		action.Mount(r)
		ui.Button("RootBtn")
		ui.TextInput(textVal).Label("EditorField")
	}, 640, 360)
	defer tt.Close()
	_ = tt.Focus("RootBtn")

	type regHandle struct {
		id      action.ID
		dispose func()
	}
	var regHandles []regHandle
	var scopePops []func()

	for step, op := range ops {
		switch op.Kind {
		case a1Register:
			id := a1IDs[int(op.IDIdx)%len(a1IDs)]
			if !slices.ContainsFunc(regHandles, func(h regHandle) bool { return h.id == id }) {
				c1 := a1Chords[int(op.ChordIdx)%len(a1Chords)]
				c2 := a1Chords[int(op.Chord2Idx)%len(a1Chords)]
				sc := a1Scopes[int(op.ScopeIdx)%len(a1Scopes)]
				if ignoreScopeRankMutant && sc != action.ScopeGlobal {
					// Calibration mutant: register scoped action as ScopeGlobal so out-of-order scope pop fails to demote/promote properly.
					sc = action.ScopeGlobal
				}
				enSig := enabledSigs[id]
				disp := r.Register(action.Spec{
					ID:          id,
					Label:       string(id),
					Scopes:      []action.Scope{sc},
					Shortcuts:   dedupeChordPair(c1, c2, op.HasSecond),
					Priority:    op.Priority,
					AllowInText: op.AllowInText,
					Enabled:     enSig.Get,
					Run: func(c action.ExecContext) {
						invoked = append(invoked, c.ID)
					},
				})
				regHandles = append(regHandles, regHandle{id: id, dispose: disp})
				tt.Frame()
			}

		case a1Unregister:
			if len(regHandles) > 0 {
				idx := int(op.Choice) % len(regHandles)
				h := regHandles[idx]
				regHandles = slices.Delete(regHandles, idx, idx+1)
				h.dispose()
				h.dispose() // verify idempotent disposal
				tt.Frame()
			}

		case a1PushScope:
			sc := a1Scopes[int(op.ScopeIdx)%len(a1Scopes)]
			if sc != action.ScopeGlobal {
				pop := r.PushScope(sc)
				scopePops = append(scopePops, pop)
				tt.Frame()
			}

		case a1PopScope:
			if len(scopePops) > 0 {
				idx := int(op.Choice) % len(scopePops)
				pop := scopePops[idx]
				scopePops = slices.Delete(scopePops, idx, idx+1)
				pop()
				pop() // verify idempotent pop
				tt.Frame()
			}

		case a1SetEnabled:
			id := a1IDs[int(op.IDIdx)%len(a1IDs)]
			enabledSigs[id].Set(op.Enabled)
			tt.Frame()

		case a1SetFocusText:
			if op.Enabled {
				_ = tt.Focus("EditorField")
			} else {
				_ = tt.Focus("RootBtn")
			}
			tt.Frame()

		case a1SendStroke:
			k := a1Strokes[int(op.StrokeIdx)%len(a1Strokes)]
			tt.Key(k.Mods, k.Key)
			tt.Frame()

		case a1AdvanceTimeout:
			tt.Advance(a1TimeoutMs * time.Millisecond)
		}

		cs := r.ChordState().Peek()
		observe(step, "step", a1Obs{
			ChordPhase:      cs.Phase,
			Candidates:      cs.Candidates,
			Invoked:         slices.Clone(invoked),
			ConflictSummary: summarizeConflicts(r.Conflicts()),
			TesterClean:     checkCleanActionTester(tt),
		})
	}
}

func propActionDispatch() oracle.Property[a1Op, a1Obs, a1Obs] {
	const lawID = "L-ACT-1"
	return oracle.Property[a1Op, a1Obs, a1Obs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Across Register/unregister, out-of-order PushScope/dispose, Priority ties, FocusTakesText toggles, " +
				"and multi-stroke chords (ChordTimeout, Escape, invalid continuation key): shortcut dispatch selects the exact " +
				"winner predicted by max(scopeRank) -> max(Priority) -> earliest registration (restricting typing keys when inText " +
				"to AllowInText == true via the dual text trie), ChordState().Candidates equals distinct reachable winning actions, " +
				"and Conflicts() matches pairwise shared-scope bindings.",
			Authority: "action/dispatch.go + action/registry.go + action/conflict.go GoDoc & RFC Section 4.2.9 (L-ACT-1)",
			Limits:    "Overrides() persistence algebra is owned by L-ACT-2; HeldKeys, Recorder, RequireReset, and IME are owned by L-ACT-3.",
		},
		Owns:       []string{"NewRegistry", "Mount", "Registry.Register", "Registry.PushScope", "Registry.ChordState", "Registry.Conflicts"},
		Decode:     decodeA1Ops,
		ShrinkOp:   shrinkA1Op,
		FormatOp:   formatA1Op,
		DigestObs:  formatA1Obs,
		FixedSeeds: []uint64{0xac71_1001, 0xac71_1002, 0xac71_1003, 0xac71_1004, 0xac71_1005},
		States: []string{
			"out-of-order-scope-pop",
			"text-focus-falls-through-to-allowintext-chord",
			"multi-stroke-chord-candidates-and-timeout",
		},
		Constructed: []oracle.Constructed[a1Op]{
			{
				Name:   "out-of-order-scope-pop-and-dual-trie-fallthrough",
				Enters: []string{"out-of-order-scope-pop", "text-focus-falls-through-to-allowintext-chord"},
				Build: func(base []a1Op) []a1Op {
					prefix := []a1Op{
						// Global act0 on Mod+S, "editor" act1 on Mod+S, "modal" act2 on Mod+S
						{Kind: a1Register, IDIdx: 0, ScopeIdx: 0, ChordIdx: 0, Priority: 0},
						{Kind: a1Register, IDIdx: 1, ScopeIdx: 1, ChordIdx: 0, Priority: 0},
						{Kind: a1Register, IDIdx: 2, ScopeIdx: 2, ChordIdx: 0, Priority: 0},
						{Kind: a1PushScope, ScopeIdx: 1},   // stack=[editor]
						{Kind: a1PushScope, ScopeIdx: 2},   // stack=[editor, modal]
						{Kind: a1PopScope, Choice: 0},      // out-of-order pop of lower "editor"! stack=[modal]
						{Kind: a1SendStroke, StrokeIdx: 0}, // Mod+S -> runs act2 ("modal" still active!)
						// Dual trie on typing key "g": act3 (Priority=3, AllowInText=false) vs act4 (Priority=1, AllowInText=true)
						{Kind: a1Register, IDIdx: 3, ScopeIdx: 0, ChordIdx: 1, Priority: 3, AllowInText: false},
						{Kind: a1Register, IDIdx: 4, ScopeIdx: 0, ChordIdx: 1, Priority: 1, AllowInText: true},
						{Kind: a1SetFocusText, Enabled: false},
						{Kind: a1SendStroke, StrokeIdx: 1}, // in button focus: act3 wins (higher priority)
						{Kind: a1SetFocusText, Enabled: true},
						{Kind: a1SendStroke, StrokeIdx: 1}, // in text focus: falls through to act4 (AllowInText)!
					}
					return slices.Concat(prefix, base[:min(len(base), 5)])
				},
			},
			{
				Name:   "multi-stroke-candidates-and-chord-timeout",
				Enters: []string{"multi-stroke-chord-candidates-and-timeout"},
				Build: func(base []a1Op) []a1Op {
					prefix := []a1Op{
						// Equal Scope + Equal Priority tie on Mod+S: earliest registration (IDIdx=2) MUST win over IDIdx=3!
						{Kind: a1Register, IDIdx: 2, ScopeIdx: 0, ChordIdx: 0, Priority: 2},
						{Kind: a1Register, IDIdx: 3, ScopeIdx: 0, ChordIdx: 0, Priority: 2},
						{Kind: a1SendStroke, StrokeIdx: 0},                     // Mod+S -> runs act2 (not act3!)
						{Kind: a1Register, IDIdx: 0, ScopeIdx: 0, ChordIdx: 2}, // "g i"
						{Kind: a1Register, IDIdx: 1, ScopeIdx: 0, ChordIdx: 3}, // "g d"
						{Kind: a1SendStroke, StrokeIdx: 1},                     // "g" -> ChordPending, Candidates=2
						{Kind: a1AdvanceTimeout},                               // timeout -> ChordIdle
						{Kind: a1SendStroke, StrokeIdx: 1},                     // "g" -> ChordPending
						{Kind: a1SendStroke, StrokeIdx: 2},                     // "i" -> runs act0!
					}
					return slices.Concat(prefix, base[:min(len(base), 5)])
				},
			},
		},
		Model: modelActionDispatch,
		Reached: func(ops []a1Op, trace []oracle.Record[a1Obs], _ []a1Obs) []string {
			var out []string
			sawOutOfOrderPop, sawTextFallthrough, sawCandidatesTimeout := false, false, false
			activeScopeCount := 0
			inText := false
			sawPendingMulti := false

			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				switch op.Kind {
				case a1PushScope:
					if a1Scopes[int(op.ScopeIdx)%len(a1Scopes)] != action.ScopeGlobal {
						activeScopeCount++
					}
				case a1PopScope:
					if activeScopeCount >= 2 && int(op.Choice)%activeScopeCount < activeScopeCount-1 && !sawOutOfOrderPop {
						sawOutOfOrderPop = true
						out = append(out, "out-of-order-scope-pop")
					}
					if activeScopeCount > 0 {
						activeScopeCount--
					}
				case a1SetFocusText:
					inText = op.Enabled
				case a1SendStroke:
					k := a1Strokes[int(op.StrokeIdx)%len(a1Strokes)]
					if inText && isTypingStroke(k) && i > 0 && len(v.Invoked) > len(trace[i-1].Value.Invoked) && !sawTextFallthrough {
						sawTextFallthrough = true
						out = append(out, "text-focus-falls-through-to-allowintext-chord")
					}
				case a1AdvanceTimeout:
					if sawPendingMulti && v.ChordPhase == action.ChordIdle && !sawCandidatesTimeout {
						sawCandidatesTimeout = true
						out = append(out, "multi-stroke-chord-candidates-and-timeout")
					}
				}
				if v.ChordPhase == action.ChordPending && v.Candidates >= 2 {
					sawPendingMulti = true
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []a1Op, observe func(int, string, a1Obs)) {
			driveActionDispatch(env, ops, observe, false)
		},
		Check: func(_ []a1Op, trace []oracle.Record[a1Obs], expected []a1Obs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.TesterClean {
					return oracle.Violate(rec.Step, "reactive-hygiene", lawID,
						"ui.Tester reported Untracked, OwnedWrites, or StaticEffects")
				}
				if v := oracle.DiffersSlice(rec.Step, "invoked-actions", lawID, got.Invoked, want.Invoked, func(xs []action.ID) string {
					return fmt.Sprintf("%v", xs)
				}); !v.Pass {
					return v
				}
				if v := oracle.DiffersSlice(rec.Step, "conflicts", lawID, got.ConflictSummary, want.ConflictSummary, func(xs []string) string {
					return "[" + strings.Join(xs, ", ") + "]"
				}); !v.Pass {
					return v
				}
				if v := oracle.DiffersFunc(rec.Step, "dispatch-state", lawID, got, want, eqA1Obs, formatA1Obs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[a1Op, a1Obs]{
			{
				Name:            "collapse-scoped-actions-into-global-ignoring-scope-stack",
				LawID:           lawID,
				ConstructedName: "out-of-order-scope-pop-and-dual-trie-fallthrough",
				MutantDriver: func(env *oracle.Env, ops []a1Op, observe func(int, string, a1Obs)) {
					driveActionDispatch(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleActionDispatch(t *testing.T) {
	prop := propActionDispatch()
	prop.RunTest(t)
}

func FuzzOracleActionDispatch(f *testing.F) {
	prop := propActionDispatch()
	prop.RunFuzz(f)
}

// =============================================================================
// L-ACT-2: Overrides() Algebra, Explicit Unbinds & Pending Late Registration
// =============================================================================

var a2IDs = [...]action.ID{"cmd1", "cmd2", "cmd3", "cmd4"}

type a2BindingSpec uint8

const (
	a2BindEmptyUnbind a2BindingSpec = iota // explicit []Chord{} unbind
	a2BindC0                               // [Mod+S]
	a2BindC1                               // [g i]
	a2BindC2Dup                            // [Mod+K, Mod+K] -> deduplicates to [Mod+K]
	a2BindC0C1                             // [Mod+S, g i]
)

func expandA2Binding(spec a2BindingSpec) []action.Chord {
	switch spec % 5 {
	case a2BindEmptyUnbind:
		return []action.Chord{}
	case a2BindC0:
		return []action.Chord{slices.Clone(a1Chords[0])}
	case a2BindC1:
		return []action.Chord{slices.Clone(a1Chords[2])}
	case a2BindC2Dup:
		return []action.Chord{slices.Clone(a1Chords[6]), slices.Clone(a1Chords[6])}
	default:
		return []action.Chord{slices.Clone(a1Chords[0]), slices.Clone(a1Chords[2])}
	}
}

func canonicalA2Binding(spec a2BindingSpec) []action.Chord {
	raw := expandA2Binding(spec)
	var out []action.Chord
	for _, c := range raw {
		if !slices.ContainsFunc(out, func(old action.Chord) bool { return slices.Equal(old, c) }) {
			out = append(out, c)
		}
	}
	if out == nil {
		return []action.Chord{}
	}
	return out
}

type a2OpKind uint8

const (
	a2Register a2OpKind = iota
	a2Unregister
	a2SetShortcuts
	a2ResetShortcuts
	a2ResetAll
	a2ApplyOverrides
	a2ApplyInvalidOverrides
)

var a2KindNames = [...]string{
	"a2Register", "a2Unregister", "a2SetShortcuts",
	"a2ResetShortcuts", "a2ResetAll", "a2ApplyOverrides", "a2ApplyInvalidOverrides",
}

type a2Op struct {
	Kind       a2OpKind
	IDIdx      uint8
	BindSpec   a2BindingSpec
	MapMask    uint8 // bitmask of which of the 4 IDs appear in ApplyOverrides
	MapSpecs   [4]a2BindingSpec
	BadEmptyID bool
}

type a2Obs struct {
	ApplyErr          bool
	IdempotentOK      bool
	ActiveShortcuts   [4]string
	OverridesSnapshot string
}

func formatA2Op(op a2Op) string {
	kind := "a2OpKind(0)"
	if int(op.Kind) < len(a2KindNames) {
		kind = a2KindNames[op.Kind]
	}
	return fmt.Sprintf("a2Op{Kind: %s, IDIdx: %d, BindSpec: %d, MapMask: 0x%x, MapSpecs: [4]a2BindingSpec{%d, %d, %d, %d}, BadEmptyID: %v}",
		kind, op.IDIdx, op.BindSpec, op.MapMask, op.MapSpecs[0], op.MapSpecs[1], op.MapSpecs[2], op.MapSpecs[3], op.BadEmptyID)
}

func formatA2Obs(o a2Obs) string {
	return fmt.Sprintf("err=%v idem=%v active=%v ov=%s",
		o.ApplyErr, o.IdempotentOK, o.ActiveShortcuts, o.OverridesSnapshot)
}

func decodeA2Ops(b *oracle.ByteStream) []a2Op {
	n := b.Len(6, 26)
	ops := make([]a2Op, n)
	for i := range n {
		var ms [4]a2BindingSpec
		for k := range 4 {
			ms[k] = a2BindingSpec(b.Byte() % 5)
		}
		ops[i] = a2Op{
			Kind:       a2OpKind(b.Byte() % byte(len(a2KindNames))),
			IDIdx:      b.Byte() % 4,
			BindSpec:   a2BindingSpec(b.Byte() % 5),
			MapMask:    b.Byte() & 0x0f,
			MapSpecs:   ms,
			BadEmptyID: b.Bool(),
		}
	}
	return ops
}

func shrinkA2Op(op a2Op) []a2Op {
	var out []a2Op
	if op.MapMask != 0 {
		c := op
		c.MapMask &= c.MapMask - 1
		out = append(out, c)
	}
	return out
}

func formatChordList(cs []action.Chord) string {
	if cs == nil {
		return "<nil>"
	}
	if len(cs) == 0 {
		return "[]"
	}
	parts := make([]string, len(cs))
	for i, c := range cs {
		parts[i] = c.String()
	}
	return "[" + strings.Join(parts, ";") + "]"
}

func formatOverridesMap(m map[action.ID][]action.Chord) string {
	keys := slices.Collect(maps.Keys(m))
	slices.Sort(keys)
	var sb strings.Builder
	sb.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			sb.WriteString(", ")
		}
		// Explicitly distinguish non-nil empty unbind [] from nil!
		val := m[k]
		if val == nil {
			sb.WriteString(fmt.Sprintf("%s:<nil>", k))
		} else {
			sb.WriteString(fmt.Sprintf("%s:%s", k, formatChordList(val)))
		}
	}
	sb.WriteByte('}')
	return sb.String()
}

func eqChordLists(a, b []action.Chord) bool {
	return slices.EqualFunc(a, b, func(x, y action.Chord) bool { return slices.Equal(x, y) })
}

func eqOverridesMapExact(a, b map[action.ID][]action.Chord) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || (va == nil) != (vb == nil) || !eqChordLists(va, vb) {
			return false
		}
	}
	return true
}

type refA2Model struct {
	defaults  map[action.ID][]action.Chord // present iff registered
	overrides map[action.ID][]action.Chord // minimal diff + pending unregistered IDs
}

func initRefA2() refA2Model {
	return refA2Model{
		defaults:  make(map[action.ID][]action.Chord),
		overrides: make(map[action.ID][]action.Chord),
	}
}

func (m refA2Model) clone() refA2Model {
	d := make(map[action.ID][]action.Chord, len(m.defaults))
	for k, v := range m.defaults {
		d[k] = slices.Clone(v)
	}
	o := make(map[action.ID][]action.Chord, len(m.overrides))
	for k, v := range m.overrides {
		if v == nil {
			o[k] = []action.Chord{}
		} else {
			o[k] = slices.Clone(v)
		}
	}
	return refA2Model{defaults: d, overrides: o}
}

func stepRefA2(st refA2Model, op a2Op) (refA2Model, a2Obs) {
	m := st.clone()
	id := a2IDs[int(op.IDIdx)%4]
	applyErr := false

	switch op.Kind {
	case a2Register:
		if _, exists := m.defaults[id]; !exists {
			def := canonicalA2Binding(op.BindSpec)
			m.defaults[id] = def
			if ov, hasOv := m.overrides[id]; hasOv && eqChordLists(ov, def) {
				delete(m.overrides, id)
			}
		}

	case a2Unregister:
		delete(m.defaults, id)

	case a2SetShortcuts:
		if def, exists := m.defaults[id]; exists {
			next := canonicalA2Binding(op.BindSpec)
			if eqChordLists(next, def) {
				delete(m.overrides, id)
			} else {
				m.overrides[id] = next
			}
		}

	case a2ResetShortcuts:
		delete(m.overrides, id)

	case a2ResetAll:
		clear(m.overrides)

	case a2ApplyOverrides:
		next := make(map[action.ID][]action.Chord)
		for k := range 4 {
			if (op.MapMask & (1 << uint(k))) == 0 {
				continue
			}
			cid := a2IDs[k]
			bnd := canonicalA2Binding(op.MapSpecs[k])
			if def, reg := m.defaults[cid]; reg && eqChordLists(bnd, def) {
				continue
			}
			next[cid] = bnd
		}
		m.overrides = next

	case a2ApplyInvalidOverrides:
		applyErr = true
	}

	var active [4]string
	for k, cid := range a2IDs {
		def, reg := m.defaults[cid]
		if !reg {
			active[k] = "<nil>"
			continue
		}
		cur := def
		if ov, hasOv := m.overrides[cid]; hasOv {
			cur = ov
		}
		if len(cur) == 0 {
			active[k] = "<nil>"
		} else {
			active[k] = formatChordList(cur)
		}
	}

	return m, a2Obs{
		ApplyErr:          applyErr,
		IdempotentOK:      true,
		ActiveShortcuts:   active,
		OverridesSnapshot: formatOverridesMap(m.overrides),
	}
}

func driveActionOverrides(_ *oracle.Env, ops []a2Op, observe func(int, string, a2Obs), dropPendingOverridesMutant bool) {
	r := action.NewRegistry()
	disposers := make(map[action.ID]func())

	for step, op := range ops {
		id := a2IDs[int(op.IDIdx)%4]
		applyErr := false

		switch op.Kind {
		case a2Register:
			if disposers[id] == nil {
				disp := r.Register(action.Spec{
					ID:        id,
					Label:     string(id),
					Shortcuts: expandA2Binding(op.BindSpec),
					Run:       func(action.ExecContext) {},
				})
				disposers[id] = disp
			}

		case a2Unregister:
			if disp := disposers[id]; disp != nil {
				delete(disposers, id)
				disp()
			}

		case a2SetShortcuts:
			if disposers[id] != nil {
				r.SetShortcuts(id, expandA2Binding(op.BindSpec)...)
			}

		case a2ResetShortcuts:
			r.ResetShortcuts(id)

		case a2ResetAll:
			r.ResetAllShortcuts()

		case a2ApplyOverrides:
			in := make(map[action.ID][]action.Chord)
			for k := range 4 {
				if (op.MapMask & (1 << uint(k))) == 0 {
					continue
				}
				cid := a2IDs[k]
				if dropPendingOverridesMutant && disposers[cid] == nil {
					// Calibration mutant: drop overrides for unregistered pending action IDs!
					continue
				}
				in[cid] = expandA2Binding(op.MapSpecs[k])
			}
			applyErr = r.ApplyOverrides(in) != nil

		case a2ApplyInvalidOverrides:
			bad := make(map[action.ID][]action.Chord)
			if op.BadEmptyID {
				bad[""] = expandA2Binding(a2BindC0)
			} else {
				bad[id] = []action.Chord{{}} // zero KeyShortcut inside chord
			}
			applyErr = r.ApplyOverrides(bad) != nil
		}

		ov1 := r.Overrides()
		var active [4]string
		for k, cid := range a2IDs {
			active[k] = formatChordList(r.Shortcuts(cid))
		}

		// Verify idempotence law: ApplyOverrides(Overrides()) preserves Overrides() and all active Shortcuts!
		idemOK := true
		if !dropPendingOverridesMutant {
			if err := r.ApplyOverrides(ov1); err != nil {
				idemOK = false
			}
			ov2 := r.Overrides()
			if !eqOverridesMapExact(ov1, ov2) {
				idemOK = false
			}
			for k, cid := range a2IDs {
				if formatChordList(r.Shortcuts(cid)) != active[k] {
					idemOK = false
				}
			}
		}

		observe(step, "step", a2Obs{
			ApplyErr:          applyErr,
			IdempotentOK:      idemOK,
			ActiveShortcuts:   active,
			OverridesSnapshot: formatOverridesMap(ov1),
		})
	}
}

func propActionOverrides() oracle.Property[a2Op, a2Obs, a2Obs] {
	const lawID = "L-ACT-2"
	return oracle.Property[a2Op, a2Obs, a2Obs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Across Register/unregister, SetShortcuts, ResetShortcuts, ResetAllShortcuts, and ApplyOverrides: " +
				"Overrides() omits every registered action whose active chords equal its registered defaults, preserves explicit " +
				"unbinds ([]Chord{}) and unregistered pending IDs, applies pending overrides automatically upon later Register, " +
				"rejects invalid overrides atomically without partial mutation, and satisfies ApplyOverrides(Overrides()) idempotence.",
			Authority: "action/registry.go (SetShortcuts, Overrides, ApplyOverrides) GoDoc & RFC Section 4.2.9 (L-ACT-2)",
			Limits:    "UI keystroke dispatch is owned by L-ACT-1; transient HeldKeys, Recorder, and IME are owned by L-ACT-3.",
		},
		Owns:       []string{"Registry.SetShortcuts", "Registry.ResetShortcuts", "Registry.ResetAllShortcuts", "Registry.Shortcuts", "Registry.Overrides", "Registry.ApplyOverrides"},
		Decode:     decodeA2Ops,
		ShrinkOp:   shrinkA2Op,
		FormatOp:   formatA2Op,
		DigestObs:  formatA2Obs,
		FixedSeeds: []uint64{0xac72_2001, 0xac72_2002, 0xac72_2003, 0xac72_2004, 0xac72_2005},
		States: []string{
			"pending-override-applied-on-late-register",
			"explicit-empty-unbind-preserved-in-overrides",
			"default-matching-override-pruned",
		},
		Constructed: []oracle.Constructed[a2Op]{
			{
				Name: "pending-late-register-explicit-unbind-and-default-prune",
				Enters: []string{
					"pending-override-applied-on-late-register",
					"explicit-empty-unbind-preserved-in-overrides",
					"default-matching-override-pruned",
				},
				Build: func(base []a2Op) []a2Op {
					prefix := []a2Op{
						// Apply pending overrides to unregistered cmd1 ([g i]) and cmd2 ([] empty unbind)
						{
							Kind:     a2ApplyOverrides,
							MapMask:  0x03,
							MapSpecs: [4]a2BindingSpec{a2BindC1, a2BindEmptyUnbind, a2BindC0, a2BindC0},
						},
						// Late register cmd1 with default [Mod+S] -> pending [g i] applies!
						{Kind: a2Register, IDIdx: 0, BindSpec: a2BindC0},
						// Late register cmd2 with default [Mod+S] -> pending [] explicit unbind applies!
						{Kind: a2Register, IDIdx: 1, BindSpec: a2BindC0},
						// SetShortcuts cmd1 back to its default [Mod+S] -> pruned from Overrides()!
						{Kind: a2SetShortcuts, IDIdx: 0, BindSpec: a2BindC0},
					}
					return slices.Concat(prefix, base[:min(len(base), 8)])
				},
			},
		},
		Model: oracle.FoldModel(initRefA2, stepRefA2),
		Reached: func(ops []a2Op, trace []oracle.Record[a2Obs], _ []a2Obs) []string {
			var out []string
			sawPendingLate, sawEmptyUnbind, sawDefaultPrune := false, false, false
			reg := [4]bool{}
			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				idIdx := int(op.IDIdx) % 4
				cid := string(a2IDs[idIdx])

				if op.Kind == a2Register && !reg[idIdx] {
					if i > 0 && strings.Contains(trace[i-1].Value.OverridesSnapshot, cid+":") &&
						strings.Contains(v.OverridesSnapshot, cid+":") && !sawPendingLate {
						sawPendingLate = true
						out = append(out, "pending-override-applied-on-late-register")
					}
					reg[idIdx] = true
				}
				if op.Kind == a2Unregister {
					reg[idIdx] = false
				}
				if strings.Contains(v.OverridesSnapshot, ":[]") && !sawEmptyUnbind {
					sawEmptyUnbind = true
					out = append(out, "explicit-empty-unbind-preserved-in-overrides")
				}
				if i > 0 && op.Kind == a2SetShortcuts &&
					strings.Contains(trace[i-1].Value.OverridesSnapshot, cid+":") &&
					!strings.Contains(v.OverridesSnapshot, cid+":") && !sawDefaultPrune {
					sawDefaultPrune = true
					out = append(out, "default-matching-override-pruned")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []a2Op, observe func(int, string, a2Obs)) {
			driveActionOverrides(env, ops, observe, false)
		},
		Check: func(_ []a2Op, trace []oracle.Record[a2Obs], expected []a2Obs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.IdempotentOK {
					return oracle.Violate(rec.Step, "overrides-idempotence", lawID,
						"ApplyOverrides(Overrides()) altered Overrides() or active Shortcuts: "+formatA2Obs(got))
				}
				if v := oracle.Differs(rec.Step, "overrides-algebra", lawID, got, want, formatA2Obs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[a2Op, a2Obs]{
			{
				Name:            "drop-pending-unregistered-ids-in-applyoverrides",
				LawID:           lawID,
				ConstructedName: "pending-late-register-explicit-unbind-and-default-prune",
				MutantDriver: func(env *oracle.Env, ops []a2Op, observe func(int, string, a2Obs)) {
					driveActionOverrides(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleActionOverrides(t *testing.T) {
	prop := propActionOverrides()
	prop.RunTest(t)
}

func FuzzOracleActionOverrides(f *testing.F) {
	prop := propActionOverrides()
	prop.RunFuzz(f)
}

// =============================================================================
// L-ACT-3: HeldKeys, Window Blur, Recorder swallowKeyUp, RequireReset & IME
// =============================================================================

type a3OpKind uint8

const (
	a3PressCopyHold a3OpKind = iota
	a3RepeatCopyHold
	a3ReleaseCopyHold
	a3SurfaceCommandCopy
	a3RecorderStart
	a3RecorderPressModO
	a3RecorderReleaseModO
	a3RecorderPressEscape
	a3RecorderReleaseEscape
	a3TapModO
	a3WindowBlur
	a3WindowActivate
	a3TapOverlayToggle
	a3OverlayComposeOn
	a3OverlayComposeOff
	a3OverlayTapEnter
	a3OverlayTapDown
	a3RecorderTapShiftEscape
)

var a3KindNames = [...]string{
	"a3PressCopyHold", "a3RepeatCopyHold", "a3ReleaseCopyHold", "a3SurfaceCommandCopy",
	"a3RecorderStart", "a3RecorderPressModO", "a3RecorderReleaseModO",
	"a3RecorderPressEscape", "a3RecorderReleaseEscape", "a3TapModO",
	"a3WindowBlur", "a3WindowActivate",
	"a3TapOverlayToggle", "a3OverlayComposeOn", "a3OverlayComposeOff",
	"a3OverlayTapEnter", "a3OverlayTapDown", "a3RecorderTapShiftEscape",
}

type a3Op struct {
	Kind a3OpKind
}

type a3Obs struct {
	WindowActive bool
	OverlayOpen  bool
	Composing    bool
	RecPhase     action.RecordPhase
	HeldKeyCount int
	ActDownBound bool
	Events       []string
	TesterClean  bool
}

func eqA3Obs(a, b a3Obs) bool {
	return a.WindowActive == b.WindowActive &&
		a.OverlayOpen == b.OverlayOpen &&
		a.Composing == b.Composing &&
		a.RecPhase == b.RecPhase &&
		a.HeldKeyCount == b.HeldKeyCount &&
		a.ActDownBound == b.ActDownBound &&
		slices.Equal(a.Events, b.Events) &&
		a.TesterClean == b.TesterClean
}

func formatA3Op(op a3Op) string {
	kind := "a3OpKind(0)"
	if int(op.Kind) < len(a3KindNames) {
		kind = a3KindNames[op.Kind]
	}
	return fmt.Sprintf("a3Op{Kind: %s}", kind)
}

func formatA3Obs(o a3Obs) string {
	return fmt.Sprintf("win=%v ovl=%v ime=%v rec=%d held=%d bound=%v ev=%v clean=%v",
		o.WindowActive, o.OverlayOpen, o.Composing, o.RecPhase, o.HeldKeyCount, o.ActDownBound, o.Events, o.TesterClean)
}

func decodeA3Ops(b *oracle.ByteStream) []a3Op {
	n := b.Len(6, 26)
	ops := make([]a3Op, n)
	for i := range n {
		ops[i] = a3Op{Kind: a3OpKind(b.Byte() % byte(len(a3KindNames)))}
	}
	return ops
}

type refA3Model struct {
	winActive    bool
	overlayOpen  bool
	composing    bool
	recListening bool
	actDownChord string

	heldKeys     []ui.Key
	resetLockedC bool
	swallowO     bool
	swallowEsc   bool

	events []string
}

func initRefA3() refA3Model {
	return refA3Model{winActive: true}
}

func (m refA3Model) clone() refA3Model {
	m.heldKeys = slices.Clone(m.heldKeys)
	m.events = slices.Clone(m.events)
	return m
}

func (m *refA3Model) addHeld(k ui.Key) {
	if !slices.Contains(m.heldKeys, k) {
		m.heldKeys = append(m.heldKeys, k)
	}
}

func (m *refA3Model) removeHeld(k ui.Key) bool {
	if i := slices.Index(m.heldKeys, k); i >= 0 {
		m.heldKeys = slices.Delete(m.heldKeys, i, i+1)
		return true
	}
	return false
}

func (m *refA3Model) releaseAllPhysicalKeysBeforeTap() {
	// Driver cleanly releases any physically held keys before issuing a synthetic tap/dialog transition.
	for _, k := range slices.Clone(m.heldKeys) {
		m.handleKeyRelease(k)
	}
}

func (m *refA3Model) handleKeyRelease(k ui.Key) {
	if !m.removeHeld(k) {
		return
	}
	if k == ui.KeyC {
		m.resetLockedC = false
	}
	if k == ui.KeyO {
		if m.swallowO {
			m.swallowO = false
			return
		}
		if m.winActive && !m.recListening && !m.composing {
			m.events = append(m.events, "upO")
		}
	}
	if k == ui.KeyEscape {
		if m.swallowEsc {
			m.swallowEsc = false
			return
		}
		if m.winActive && !m.recListening && !m.composing {
			m.events = append(m.events, "upEsc")
		}
	}
}

func stepRefA3(st refA3Model, op a3Op) (refA3Model, a3Obs) {
	m := st.clone()

	switch op.Kind {
	case a3PressCopyHold:
		if !m.winActive || m.overlayOpen || m.recListening {
			break
		}
		m.addHeld(ui.KeyC)
		if !m.composing && !m.resetLockedC {
			m.resetLockedC = true
			m.events = append(m.events, "copy")
		}

	case a3RepeatCopyHold:
		// KeyRepeat while KeyC is already held: RequireReset blocks duplicate firing!

	case a3ReleaseCopyHold:
		m.handleKeyRelease(ui.KeyC)

	case a3SurfaceCommandCopy:
		if ui.Cmd == ui.Super && m.winActive && !m.overlayOpen && !m.recListening && !m.composing {
			if !m.resetLockedC {
				if slices.Contains(m.heldKeys, ui.KeyC) {
					m.resetLockedC = true
				}
				m.events = append(m.events, "copy")
			}
		}

	case a3RecorderStart:
		if !m.overlayOpen && m.winActive {
			m.releaseAllPhysicalKeysBeforeTap()
			m.recListening = true
		}

	case a3RecorderPressModO:
		if !m.winActive || m.overlayOpen || slices.Contains(m.heldKeys, ui.KeyO) {
			break
		}
		m.addHeld(ui.KeyO)
		if m.recListening {
			m.recListening = false
			m.actDownChord = "Mod+O"
			m.swallowO = true
		} else if !m.composing && m.actDownChord == "Mod+O" {
			m.events = append(m.events, "actDown")
		}

	case a3RecorderReleaseModO:
		m.handleKeyRelease(ui.KeyO)

	case a3RecorderPressEscape:
		if !m.winActive || m.overlayOpen || slices.Contains(m.heldKeys, ui.KeyEscape) {
			break
		}
		m.addHeld(ui.KeyEscape)
		if m.recListening {
			m.recListening = false
			m.swallowEsc = true
		}

	case a3RecorderReleaseEscape:
		m.handleKeyRelease(ui.KeyEscape)

	case a3TapModO:
		if !m.winActive || m.overlayOpen {
			break
		}
		m.releaseAllPhysicalKeysBeforeTap()
		if m.recListening {
			m.recListening = false
			m.actDownChord = "Mod+O"
		} else if !m.composing {
			if m.actDownChord == "Mod+O" {
				m.events = append(m.events, "actDown")
			}
			m.events = append(m.events, "upO")
		}

	case a3WindowBlur:
		if m.winActive {
			m.winActive = false
			m.recListening = false
			m.heldKeys = nil
			m.resetLockedC = false
			m.swallowO = false
			m.swallowEsc = false
		}

	case a3WindowActivate:
		m.winActive = true

	case a3TapOverlayToggle:
		if !m.winActive || m.recListening {
			break
		}
		m.releaseAllPhysicalKeysBeforeTap()
		if m.overlayOpen {
			if !m.composing {
				m.overlayOpen = false
				m.composing = false
				m.events = append(m.events, "palette")
			}
		} else {
			m.overlayOpen = true
			m.events = append(m.events, "palette")
		}

	case a3OverlayComposeOn:
		if m.winActive && m.overlayOpen {
			m.composing = true
		}

	case a3OverlayComposeOff:
		if m.winActive && m.overlayOpen && m.composing {
			m.composing = false
		}

	case a3OverlayTapEnter:
		if m.winActive && m.overlayOpen && !m.recListening && !m.composing {
			m.events = append(m.events, "submit")
		}

	case a3OverlayTapDown:
		if m.winActive && m.overlayOpen && !m.recListening && !m.composing {
			m.events = append(m.events, "navDown")
		}

	case a3RecorderTapShiftEscape:
		if !m.winActive || m.overlayOpen {
			break
		}
		m.releaseAllPhysicalKeysBeforeTap()
		if m.recListening {
			// Shift+Escape (mods != 0) must commit as a valid chord, NOT cancel like bare Escape!
			m.recListening = false
			m.actDownChord = "Shift+Escape"
		} else if !m.composing {
			if m.actDownChord == "Shift+Escape" {
				m.events = append(m.events, "actDown")
			}
		}
	}

	recPhase := action.RecordIdle
	if m.recListening {
		recPhase = action.RecordListening
	}
	return m, a3Obs{
		WindowActive: m.winActive,
		OverlayOpen:  m.overlayOpen,
		Composing:    m.composing,
		RecPhase:     recPhase,
		HeldKeyCount: len(m.heldKeys),
		ActDownBound: m.actDownChord != "",
		Events:       slices.Clone(m.events),
		TesterClean:  true,
	}
}

func driveActionTransientAndIME(_ *oracle.Env, ops []a3Op, observe func(int, string, a3Obs), leakTriggerKeyUpAfterRecMutant bool) {
	r := action.NewRegistry()
	overlayOpen := ui.NewSignal(false)
	overlayQuery := ui.NewSignal("")
	var events []string

	r.RegisterAll(
		action.Spec{
			ID:           "copy",
			RequireReset: true,
			Shortcuts:    []action.Chord{action.MustChord("Mod+C")},
			Run:          func(action.ExecContext) { events = append(events, "copy") },
		},
		action.Spec{
			ID:        "actDown",
			Shortcuts: nil, // starts unbound; Recorder binds Mod+O!
			Run:       func(action.ExecContext) { events = append(events, "actDown") },
		},
		action.Spec{
			ID:        "upO",
			Trigger:   action.TriggerKeyUp,
			Shortcuts: []action.Chord{action.MustChord("Mod+O")},
			Run:       func(action.ExecContext) { events = append(events, "upO") },
		},
		action.Spec{
			ID:        "upEsc",
			Trigger:   action.TriggerKeyUp,
			Shortcuts: []action.Chord{action.Single(0, ui.KeyEscape)},
			Run:       func(action.ExecContext) { events = append(events, "upEsc") },
		},
		action.Spec{
			ID:        "palette",
			Shortcuts: []action.Chord{action.MustChord("Mod+K")},
			Run: func(action.ExecContext) {
				events = append(events, "palette")
				overlayOpen.Set(!overlayOpen.Peek())
			},
		},
	)

	var rec *action.Recorder
	tt := ui.NewTester(func() {
		action.Mount(r)
		rec = action.UseRecorder(r, action.RecorderOptions{AutoCommit: true, AllowUnbind: true})
		ui.Button("RootBtn")
		ui.Dialog(overlayOpen, func(ui.Element) {
			bar := ui.Row()
			bar.Children(func() {
				in := ui.TextInput(overlayQuery).OnSubmit(func() {
					events = append(events, "submit")
				})
				in.Label("PaletteInput")
				action.UseOverlayInput(r, in, action.OverlayInputOptions{Toggle: "palette"})
				in.Focus()
			})
			bar.OnKey(func(k ui.KeyEvent) bool {
				if k.Key == ui.KeyDown {
					events = append(events, "navDown")
					return true
				}
				return false
			})
		})
	}, 640, 360)
	defer tt.Close()
	_ = tt.Focus("RootBtn")

	winActive := true
	composing := false
	physHeld := make(map[ui.Key]ui.Modifiers)
	var heldOrder []ui.Key
	recFinishedOnO := false

	pressPhys := func(mods ui.Modifiers, k ui.Key) {
		if _, ok := physHeld[k]; !ok {
			physHeld[k] = mods
			heldOrder = append(heldOrder, k)
		}
		tt.KeyPress(mods, k)
	}
	releasePhys := func(k ui.Key) {
		mods, ok := physHeld[k]
		if !ok {
			return
		}
		delete(physHeld, k)
		if idx := slices.Index(heldOrder, k); idx >= 0 {
			heldOrder = slices.Delete(heldOrder, idx, idx+1)
		}
		tt.KeyRelease(mods, k)
		if k == ui.KeyO && recFinishedOnO {
			recFinishedOnO = false
			if leakTriggerKeyUpAfterRecMutant {
				// Calibration mutant: fail to swallow TriggerKeyUp on the release of the stroke that finished Recorder!
				events = append(events, "upO")
			}
		}
	}
	releaseAllPhys := func() {
		for _, k := range slices.Clone(heldOrder) {
			releasePhys(k)
		}
	}

	for step, op := range ops {
		switch op.Kind {
		case a3PressCopyHold:
			if !winActive || overlayOpen.Peek() || rec.State().Peek().Phase != action.RecordIdle {
				break
			}
			pressPhys(ui.Cmd, ui.KeyC)

		case a3RepeatCopyHold:
			if winActive && !overlayOpen.Peek() && rec.State().Peek().Phase == action.RecordIdle {
				if mods, ok := physHeld[ui.KeyC]; ok {
					tt.KeyRepeat(mods, ui.KeyC)
				}
			}

		case a3ReleaseCopyHold:
			releasePhys(ui.KeyC)

		case a3SurfaceCommandCopy:
			if ui.Cmd == ui.Super && winActive && !overlayOpen.Peek() && rec.State().Peek().Phase == action.RecordIdle && !composing {
				tt.Command("copy")
			}

		case a3RecorderStart:
			if winActive && !overlayOpen.Peek() {
				releaseAllPhys()
				rec.Start("actDown")
			}

		case a3RecorderPressModO:
			if !winActive || overlayOpen.Peek() {
				break
			}
			if _, already := physHeld[ui.KeyO]; !already {
				wasRec := rec.State().Peek().Phase != action.RecordIdle
				pressPhys(ui.Cmd, ui.KeyO)
				if wasRec && rec.State().Peek().Phase == action.RecordIdle {
					recFinishedOnO = true
				}
			}

		case a3RecorderReleaseModO:
			releasePhys(ui.KeyO)

		case a3RecorderPressEscape:
			if !winActive || overlayOpen.Peek() {
				break
			}
			if _, already := physHeld[ui.KeyEscape]; !already {
				pressPhys(0, ui.KeyEscape)
			}

		case a3RecorderReleaseEscape:
			releasePhys(ui.KeyEscape)

		case a3TapModO:
			if !winActive || overlayOpen.Peek() {
				break
			}
			releaseAllPhys()
			tt.Key(ui.Cmd, ui.KeyO)

		case a3WindowBlur:
			if winActive {
				winActive = false
				clear(physHeld)
				heldOrder = nil
				recFinishedOnO = false
				tt.SetWindowActive(false)
			}

		case a3WindowActivate:
			if !winActive {
				winActive = true
				tt.SetWindowActive(true)
			}

		case a3TapOverlayToggle:
			if !winActive || rec.State().Peek().Phase != action.RecordIdle {
				break
			}
			releaseAllPhys()
			wasOpen := overlayOpen.Peek()
			tt.Key(ui.Cmd, ui.KeyK)
			if wasOpen && !overlayOpen.Peek() {
				composing = false
				_ = tt.Focus("RootBtn")
			}

		case a3OverlayComposeOn:
			if winActive && overlayOpen.Peek() {
				composing = true
				tt.Compose("に", 1)
			}

		case a3OverlayComposeOff:
			if winActive && overlayOpen.Peek() && composing {
				composing = false
				tt.Compose("", 0)
			}

		case a3OverlayTapEnter:
			if winActive && overlayOpen.Peek() && rec.State().Peek().Phase == action.RecordIdle {
				tt.Key(0, ui.KeyEnter)
			}

		case a3OverlayTapDown:
			if winActive && overlayOpen.Peek() && rec.State().Peek().Phase == action.RecordIdle {
				tt.Key(0, ui.KeyDown)
			}

		case a3RecorderTapShiftEscape:
			if !winActive || overlayOpen.Peek() {
				break
			}
			releaseAllPhys()
			tt.Key(ui.Shift, ui.KeyEscape)
		}
		tt.Frame()

		observe(step, "step", a3Obs{
			WindowActive: winActive,
			OverlayOpen:  overlayOpen.Peek(),
			Composing:    composing,
			RecPhase:     rec.State().Peek().Phase,
			HeldKeyCount: len(r.HeldKeys().Peek()),
			ActDownBound: len(r.Shortcuts("actDown")) > 0,
			Events:       slices.Clone(events),
			TesterClean:  checkCleanActionTester(tt),
		})
	}
}

func propActionTransientAndIME() oracle.Property[a3Op, a3Obs, a3Obs] {
	const lawID = "L-ACT-3"
	return oracle.Property[a3Op, a3Obs, a3Obs]{
		Law: oracle.Law{
			ID: lawID,
			Statement: "Across InputKeyDown/InputKeyUp, WindowActive blur, Recorder capture/cancel, RequireReset, TriggerKeyUp, " +
				"SurfaceCommand, and UseOverlayInput IME composition: window deactivation clears HeldKeys, HeldModifiers, " +
				"resetLocked, swallowKeyUp, and active recording; a key press finishing Recorder sets swallowKeyUp so releasing " +
				"that key never fires a TriggerKeyUp shortcut; RequireReset blocks key repeats without locking out SurfaceCommand; " +
				"and active IME composition blocks Enter, navigation, and Toggle shortcuts in UseOverlayInput.",
			Authority: "action/dispatch.go + action/recorder.go GoDoc & RFC Section 4.2.9 (L-ACT-3)",
			Limits:    "Scope precedence and dual-trie multi-stroke chords are owned by L-ACT-1; Overrides() algebra is owned by L-ACT-2.",
		},
		Owns:       []string{"Registry.HeldKeys", "Registry.HeldModifiers", "Registry.IsKeyHeld", "UseRecorder", "Recorder.Start", "Recorder.Cancel", "UseOverlayInput", "TriggerKeyUp", "Spec.RequireReset"},
		Decode:     decodeA3Ops,
		FormatOp:   formatA3Op,
		DigestObs:  formatA3Obs,
		FixedSeeds: []uint64{0xac73_3001, 0xac73_3002, 0xac73_3003, 0xac73_3004, 0xac73_3005},
		States: []string{
			"recorder-commit-swallows-triggerkeyup",
			"window-blur-clears-heldkeys-and-requirereset",
			"ime-composing-blocks-overlay-and-toggle",
		},
		Constructed: []oracle.Constructed[a3Op]{
			{
				Name: "recorder-swallow-blur-reset-and-overlay-ime-guard",
				Enters: []string{
					"recorder-commit-swallows-triggerkeyup",
					"window-blur-clears-heldkeys-and-requirereset",
					"ime-composing-blocks-overlay-and-toggle",
				},
				Build: func(base []a3Op) []a3Op {
					prefix := []a3Op{
						// 0. Bare Escape cancels Recorder, whereas Shift+Escape (mods != 0) binds Shift+Escape!
						{Kind: a3RecorderStart},
						{Kind: a3RecorderPressEscape},
						{Kind: a3RecorderReleaseEscape},
						{Kind: a3RecorderStart},
						{Kind: a3RecorderTapShiftEscape},
						{Kind: a3RecorderTapShiftEscape}, // fires actDown on Shift+Escape!
						// 1. Recorder auto-commit on KeyPress(Mod+O) swallows KeyRelease(Mod+O) TriggerKeyUp!
						{Kind: a3RecorderStart},
						{Kind: a3RecorderPressModO},
						{Kind: a3RecorderReleaseModO},
						{Kind: a3TapModO}, // subsequent tap fires BOTH actDown and upO!
						// 2. RequireReset + SurfaceCommand + WindowBlur unlock
						{Kind: a3SurfaceCommandCopy},
						{Kind: a3SurfaceCommandCopy},
						{Kind: a3PressCopyHold},
						{Kind: a3RepeatCopyHold}, // suppressed by RequireReset
						{Kind: a3WindowBlur},     // clears HeldKeys & resetLocked!
						{Kind: a3WindowActivate},
						{Kind: a3PressCopyHold}, // fires again after blur reset!
						{Kind: a3ReleaseCopyHold},
						// 3. UseOverlayInput IME guard
						{Kind: a3TapOverlayToggle},  // opens dialog
						{Kind: a3OverlayComposeOn},  // start IME composition
						{Kind: a3OverlayTapEnter},   // blocked!
						{Kind: a3OverlayTapDown},    // blocked!
						{Kind: a3TapOverlayToggle},  // blocked!
						{Kind: a3OverlayComposeOff}, // end IME composition
						{Kind: a3OverlayTapDown},    // navDown allowed!
						{Kind: a3OverlayTapEnter},   // submit allowed!
						{Kind: a3TapOverlayToggle},  // closes dialog!
					}
					return slices.Concat(prefix, base[:min(len(base), 6)])
				},
			},
		},
		Model: oracle.FoldModel(initRefA3, stepRefA3),
		Reached: func(ops []a3Op, trace []oracle.Record[a3Obs], _ []a3Obs) []string {
			var out []string
			sawSwallow, sawBlurReset, sawIMEGuard := false, false, false
			recCommittedOnPress := false

			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				if i > 0 && trace[i-1].Value.RecPhase == action.RecordListening &&
					op.Kind == a3RecorderPressModO && v.RecPhase == action.RecordIdle && v.ActDownBound {
					recCommittedOnPress = true
				}
				if recCommittedOnPress && op.Kind == a3RecorderReleaseModO && i > 0 &&
					len(v.Events) == len(trace[i-1].Value.Events) && !sawSwallow {
					sawSwallow = true
					out = append(out, "recorder-commit-swallows-triggerkeyup")
				}
				if i > 0 && trace[i-1].Value.HeldKeyCount > 0 && op.Kind == a3WindowBlur && v.HeldKeyCount == 0 && !sawBlurReset {
					sawBlurReset = true
					out = append(out, "window-blur-clears-heldkeys-and-requirereset")
				}
				if v.OverlayOpen && v.Composing &&
					(op.Kind == a3OverlayTapEnter || op.Kind == a3OverlayTapDown || op.Kind == a3TapOverlayToggle) &&
					i > 0 && len(v.Events) == len(trace[i-1].Value.Events) && !sawIMEGuard {
					sawIMEGuard = true
					out = append(out, "ime-composing-blocks-overlay-and-toggle")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []a3Op, observe func(int, string, a3Obs)) {
			driveActionTransientAndIME(env, ops, observe, false)
		},
		Check: func(_ []a3Op, trace []oracle.Record[a3Obs], expected []a3Obs) oracle.Verdict {
			for _, rec := range trace {
				want, got := expected[rec.Step], rec.Value
				if !got.TesterClean {
					return oracle.Violate(rec.Step, "reactive-hygiene", lawID,
						"ui.Tester reported Untracked, OwnedWrites, or StaticEffects")
				}
				if v := oracle.DiffersSlice(rec.Step, "transient-events", lawID, got.Events, want.Events, func(xs []string) string {
					return "[" + strings.Join(xs, ", ") + "]"
				}); !v.Pass {
					return v
				}
				if v := oracle.DiffersFunc(rec.Step, "transient-ime-state", lawID, got, want, eqA3Obs, formatA3Obs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[a3Op, a3Obs]{
			{
				Name:            "fire-triggerkeyup-on-keyrelease-that-committed-recorder",
				LawID:           lawID,
				ConstructedName: "recorder-swallow-blur-reset-and-overlay-ime-guard",
				MutantDriver: func(env *oracle.Env, ops []a3Op, observe func(int, string, a3Obs)) {
					driveActionTransientAndIME(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleActionTransientAndIME(t *testing.T) {
	prop := propActionTransientAndIME()
	prop.RunTest(t)
}

func FuzzOracleActionTransientAndIME(f *testing.F) {
	prop := propActionTransientAndIME()
	prop.RunFuzz(f)
}
