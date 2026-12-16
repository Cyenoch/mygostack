package action

import (
	"maps"
	"slices"

	"github.com/egoist/mygo/ui"
)

// ChordPhase indicates whether dispatch is waiting for a continuation.
type ChordPhase uint8

const (
	ChordIdle ChordPhase = iota
	ChordPending
)

// ChordState describes the prefix currently shown in a shortcut hint.
type ChordState struct {
	Phase      ChordPhase
	PrefixText string
	Candidates int
}

type chordReader struct{ prefix *ui.Signal[*node] }

func (c chordReader) Get() ChordState  { return c.prefix.Get().hint() }
func (c chordReader) Peek() ChordState { return c.prefix.Peek().hint() }

func (n *node) hint() ChordState {
	if n == nil {
		return ChordState{}
	}
	return n.state
}

// ChordState returns a reactive view of the current prefix.
func (r *Registry) ChordState() ui.Reader[ChordState] { return chordReader{r.prefix} }

// CancelChord restores first-stroke dispatch.
func (r *Registry) CancelChord() { r.prefix.Set(nil) }

// PauseShortcuts can be passed directly to ShortcutRecorder.OnRecording.
func (r *Registry) PauseShortcuts(paused bool) { r.paused.Set(paused) }

// A node is either a winning action or a branch with a precomputed hint.
type node struct {
	next   map[ui.KeyShortcut]*node
	text   *node
	action *Spec
	rank   int
	state  ChordState
}

func (n *node) insert(c Chord, s *Spec, rank int) {
	for i, k := range c {
		if n.next == nil {
			n.next = make(map[ui.KeyShortcut]*node)
		}
		if n.next[k] == nil {
			n.next[k] = &node{state: ChordState{Phase: ChordPending, PrefixText: c[:i+1].String()}}
		}
		n = n.next[k]
		if rank > n.rank {
			n.rank = rank
			n.action = nil
		}
	}
	if rank == n.rank && (n.action == nil || s.Priority > n.action.Priority) {
		n.action = s
	}
}

// Bind each prefix to its text-safe alternative. Count distinct reachable
// actions, since multiple alternative chords can share a prefix.
func (n *node) finish(text *node) map[*Spec]struct{} {
	n.text = text
	if n.action != nil {
		return map[*Spec]struct{}{n.action: {}}
	}
	seen := make(map[*Spec]struct{})
	for k, child := range n.next {
		var allowed *node
		if text != nil {
			allowed = text.next[k]
		}
		maps.Copy(seen, child.finish(allowed))
	}
	n.state.Candidates = len(seen)
	return seen
}

func (r *Registry) trie() *node {
	r.revision.Get()
	root, text := new(node), new(node)
	for _, s := range r.order {
		rank := r.rank(s)
		if rank < 0 || len(s.Shortcuts) == 0 || !s.visible() || !s.enabled() {
			continue
		}
		for _, c := range s.Shortcuts {
			root.insert(c, s, rank)
			if s.AllowInText {
				text.insert(c, s, rank)
			}
		}
	}
	text.finish(text)
	root.finish(text)
	return root
}

func typingKey(k ui.KeyShortcut) bool {
	mods := ui.Shift
	if ui.Cmd == ui.Super {
		mods |= ui.Alt
	}
	return k.Mods&^mods == 0 && (k.Key == ui.KeySpace || k.Key >= ui.Key0 && k.Key <= ui.KeyZ || k.Key >= ui.KeyMinus && k.Key <= ui.KeyBackquote)
}

func (r *Registry) dispatch(n *node, k ui.KeyShortcut, inText bool) {
	child := n.next[k]
	if inText && child.text != nil {
		child = child.text
	}
	if child.action == nil {
		r.prefix.Set(child)
		return
	}
	if n.state.Phase == ChordPending {
		r.CancelChord()
	}
	r.Invoke(child.action.ID, SourceShortcut)
}

// Mount installs a registry once at the window root for this component's
// lifetime. The most recently pushed scope wins, then higher priority, then
// earlier registration. A complete chord shadows longer ones in the same scope.
func Mount(r *Registry) {
	if r.mounted {
		panic("action: registry already mounted")
	}
	r.mounted = true
	c := ui.Current()
	root := c.Root()
	active := c.WindowActive()
	if !r.opts.WithoutRootObserver {
		root.ObserveInput(r.HandleInputEvent)
	}
	// Editors can lose focus without sending an empty InputCompose. A move
	// between siblings keeps FocusWithin true, so recheck before dispatch too.
	ui.Watch(func() bool {
		if !r.eventComposing.Get() {
			return false
		}
		root.FocusWithin()
		c.KeysDown()
		return !active.Get() || !c.FocusTakesText()
	}, func(stale, _ bool) {
		if stale {
			r.eventComposing.Set(false)
		}
	})
	ui.OnCleanup(func() {
		r.mounted = false
		r.eventComposing.Set(false)
		r.CancelChord()
	})
	ui.Watch(func() *node {
		if r.paused.Get() || r.composingFields.Get() > 0 || r.eventComposing.Get() || !active.Get() {
			return nil
		}
		return r.trie()
	}, func(tree, _ *node) {
		r.CancelChord()
		if tree == nil {
			return
		}
		ui.Watch(r.prefix.Get, func(n, _ *node) {
			if n == nil {
				n = tree
			} else {
				r.watchChordTimeout(c)
				r.watchInvalidKey(c, n)
			}
			// A Watch rerun has a window context but no current parent.
			root.Children(func() {
				for k, child := range n.next {
					if n != tree && k == (ui.KeyShortcut{Key: ui.KeyEscape}) {
						continue
					}
					ui.Shortcut(k.Mods, k.Key, func() { r.dispatch(n, k, false) })
					// Native shortcuts always yield typing keys. OverlayShortcut
					// lets an explicit opt-in take them after the editor declines.
					if child.text != nil && typingKey(k) {
						root.OverlayShortcut(k.Mods, k.Key, func() { r.dispatch(n, k, c.FocusTakesText()) })
					}
				}
				if n != tree {
					ui.Shortcut(0, ui.KeyEscape, r.CancelChord)
				}
			})
		})
	})
}

func (r *Registry) watchChordTimeout(c *ui.Context) {
	clock := r.opts.Clock
	if clock == nil {
		ui.OnCleanup(c.After(r.opts.ChordTimeout, r.CancelChord))
		return
	}
	// The same prefix can be re-entered before a queued timeout reaches the UI.
	active := true
	stop := clock.AfterFunc(r.opts.ChordTimeout, func() {
		c.Post(func() {
			if active {
				r.CancelChord()
			}
		})
	})
	ui.OnCleanup(func() {
		active = false
		stop()
	})
}

// HandleInputEvent forwards input from a host-owned observer or an overlay.
func (r *Registry) HandleInputEvent(ev ui.InputEvent) {
	if !r.mounted {
		return
	}
	switch ev.Kind {
	case ui.InputCompose:
		r.eventComposing.Set(ev.Text != "" && r.composingFields.Peek() == 0)
	case ui.InputText:
		r.eventComposing.Set(false)
	case ui.InputPointerDown:
		r.CancelChord()
	case ui.InputKeyDown:
		if n := r.prefix.Peek(); n != nil && ev.Key != ui.KeyUnknown && ev.Key != ui.KeyEscape {
			if n.next[ui.KeyShortcut{Mods: ev.Mods, Key: ev.Key}] == nil {
				r.CancelChord()
			}
		}
	}
}

// UseComposition follows a field's reactive Composing method for its lifetime.
// Call it in the component that owns the field, including inside an overlay.
func UseComposition(r *Registry, composing func() bool) {
	ui.Watch(composing, func(on, _ bool) {
		if on {
			r.composingFields.Set(r.composingFields.Peek() + 1)
			// Capture precedes the editor's update. The binding now owns
			// the composition through blur, disposal or commit.
			r.eventComposing.Set(false)
			ui.OnCleanup(func() { r.composingFields.Set(r.composingFields.Peek() - 1) })
		}
	})
}

// OverlayInputOptions configures [UseOverlayInput].
type OverlayInputOptions struct {
	// Toggle identifies an action in the registry whose single-key shortcuts
	// remain active while the overlay input has focus (for example, allowing
	// the shortcut that opened a modal palette to close it).
	Toggle ID
}

// UseOverlayInput binds an overlay text input's IME composition lifetime to r
// and guards Enter, Escape, navigation keys, and Toggle shortcuts while an
// IME composition is active. When not composing in an active window, single-key
// shortcuts bound to Toggle invoke the action via [SourceShortcut].
//
// Call UseOverlayInput after any custom input.OnKey handlers on the same element
// because MyGo invokes the most recently attached OnKey handler first.
func UseOverlayInput(r *Registry, input *ui.TextInputElement, opts ...OverlayInputOptions) {
	if len(opts) > 1 {
		panic("action: expected at most one OverlayInputOptions")
	}
	if input == nil {
		return
	}
	var toggle ID
	if len(opts) > 0 {
		toggle = opts[0].Toggle
	}
	if r != nil {
		UseComposition(r, input.Composing)
	}
	active := ui.Current().WindowActive()
	input.OnKey(func(key ui.KeyEvent) bool {
		if input.Composing() {
			switch key.Key {
			case ui.KeyEnter, ui.KeyEscape,
				ui.KeyUp, ui.KeyDown, ui.KeyPageUp, ui.KeyPageDown, ui.KeyHome, ui.KeyEnd, ui.KeyTab:
				return true
			}
			return r.matchOverlayToggle(toggle, key)
		}
		if !active.Peek() || !r.matchOverlayToggle(toggle, key) {
			return false
		}
		return key.Repeat || r.Invoke(toggle, SourceShortcut)
	})
}

func (r *Registry) matchOverlayToggle(toggle ID, key ui.KeyEvent) bool {
	if r == nil || toggle == "" || r.paused.Peek() {
		return false
	}
	s := r.byID[toggle]
	if !r.available(s) {
		return false
	}
	for _, c := range s.Shortcuts {
		k, ok := c.SingleShortcut()
		if ok && k.Key == key.Key && k.Mods == key.Mods && (!typingKey(k) || s.AllowInText) {
			return true
		}
	}
	return false
}

// KeysDown runs before MyGo updates the modifiers for the press. Reject an
// unrelated key immediately. For matching keys, let native dispatch decide
// the modifiers and cancel only if this prefix survives the event.
func (r *Registry) watchInvalidKey(c *ui.Context, n *node) {
	first := true
	var stop func()
	ui.OnCleanup(func() {
		if stop != nil {
			stop()
		}
	})
	ui.WatchFunc(c.KeysDown, func(keys, prev []ui.Key) {
		if stop != nil {
			// Another press or release arrived before the next frame. The
			// preceding press left this prefix in place, so it did not match.
			r.CancelChord()
			return
		}
		if first || len(keys) <= len(prev) {
			first = false
			return
		}
		key := keys[len(keys)-1]
		if key == ui.KeyEscape {
			return
		}
		for k := range n.next {
			if k.Key == key {
				stop = c.After(0, r.CancelChord)
				return
			}
		}
		r.CancelChord()
	}, slices.Equal)
}
