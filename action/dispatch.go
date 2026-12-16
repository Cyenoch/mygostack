package action

import (
	"maps"
	"slices"
	"time"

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

func (r *Registry) shortcutsPaused() bool {
	return r.paused.Peek() || r.activeRecorder.Peek() != nil
}

func (r *Registry) markSwallow(key ui.Key) {
	if key == ui.KeyUnknown {
		return
	}
	if r.swallowKeyUp == nil {
		r.swallowKeyUp = make(map[ui.Key]bool)
	}
	r.swallowKeyUp[key] = true
}

// A node is either a winning action or a branch with a precomputed hint.
type node struct {
	next   map[ui.KeyShortcut]*node
	text   *node
	specs  map[*Spec]struct{}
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
	n.specs = seen
	return seen
}

func (r *Registry) trie() *node {
	r.revision.Get()
	root, text := new(node), new(node)
	for _, s := range r.order {
		rank := r.rank(s)
		if rank < 0 || s.Trigger == TriggerKeyUp || len(s.Shortcuts) == 0 || !s.visible() || !s.enabled() {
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
	if r.swallowKeyUp[k.Key] {
		return
	}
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
	if child.action.RequireReset {
		if r.resetLocked[k.Key] {
			return
		}
		if slices.Contains(r.heldKeys.Peek(), k.Key) {
			if r.resetLocked == nil {
				r.resetLocked = make(map[ui.Key]bool)
			}
			r.resetLocked[k.Key] = true
			if !r.Invoke(child.action.ID, SourceShortcut) {
				delete(r.resetLocked, k.Key)
			}
			return
		}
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
	r.windowActive = active.Peek()
	r.inText = c.FocusTakesText
	r.rootFocusWithin = root.FocusWithin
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
	ui.Watch(active.Get, func(on, _ bool) {
		r.windowActive = on
		if !on {
			r.resetTransientState()
		}
	})
	ui.Watch(c.Modifiers, func(mods, prev ui.Modifiers) {
		if !r.windowActive {
			return
		}
		r.heldMods.Set(mods)
		if len(r.pendingRecKeys) > 0 && mods&^prev != 0 {
			r.flushPendingRec(mods)
		}
		if len(r.pendingKeyUps) > 0 && mods == 0 && prev != 0 {
			r.pendingKeyUps = slices.DeleteFunc(r.pendingKeyUps, func(p pendingKeyUp) bool {
				return p.mods != 0
			})
			if len(r.pendingKeyUps) == 0 && r.cancelKeyUp != nil {
				r.cancelKeyUp()
				r.cancelKeyUp = nil
			}
		}
	})
	ui.WatchFunc(c.KeysDown, func(keys, prev []ui.Key) {
		if !r.windowActive {
			return
		}
		for _, k := range keys {
			if !slices.Contains(prev, k) {
				r.dropPendingStaleClean(k)
				r.addHeldKey(k)
				if r.activeRecorder.Peek() != nil && !r.inputTracked[k] {
					if len(r.pendingRecKeys) > 0 {
						r.flushPendingRec(r.heldMods.Peek())
					}
					r.queuePendingRecKey(c, k)
				}
			}
		}
		bulkClear := len(prev)-len(keys) > 1
		if bulkClear {
			r.clearPendingRec()
		}
		for _, k := range prev {
			if !slices.Contains(keys, k) {
				if !bulkClear && slices.Contains(r.pendingRecKeys, k) {
					r.flushPendingRec(r.heldMods.Peek())
				}
				tracked := r.inputTracked[k]
				delete(r.inputTracked, k)
				wasHeld := r.removeHeldKey(k)
				if wasHeld && !bulkClear {
					if !tracked || (r.rootFocusWithin != nil && !ui.Untrack(r.rootFocusWithin)) {
						r.queuePendingKeyUp(c, r.heldMods.Peek(), k)
					} else {
						r.queueStaleKeyCleanup(c, k)
					}
				} else if !wasHeld || bulkClear {
					delete(r.resetLocked, k)
					delete(r.swallowKeyUp, k)
				}
			}
		}
	}, slices.Equal)
	ui.Watch(func() bool {
		return active.Get() && r.hintMode.Get() == HintMatching && r.heldMods.Get() != 0
	}, func(holding, _ bool) {
		if !holding {
			r.hintModsReady.Set(false)
			return
		}
		if r.opts.HintDelay < 0 {
			r.hintModsReady.Set(true)
			return
		}
		r.after(c, r.opts.HintDelay, func() {
			r.hintModsReady.Set(true)
		})
	})
	ui.OnCleanup(func() {
		r.mounted = false
		r.windowActive = false
		r.inText = nil
		r.rootFocusWithin = nil
		r.eventComposing.Set(false)
		r.resetTransientState()
	})
	ui.Watch(func() *node {
		if r.paused.Get() || r.activeRecorder.Get() != nil || r.composingFields.Get() > 0 || r.eventComposing.Get() || !active.Get() {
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
	r.after(c, r.opts.ChordTimeout, r.CancelChord)
}

func (r *Registry) after(c *ui.Context, d time.Duration, fn func()) {
	clock := r.opts.Clock
	if clock == nil {
		ui.OnCleanup(c.After(d, fn))
		return
	}
	// The same prefix can be re-entered before a queued timeout reaches the UI.
	active := true
	stop := clock.AfterFunc(d, func() {
		c.Post(func() {
			if active {
				fn()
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
		if r.windowActive {
			if ev.Key != ui.KeyUnknown {
				if r.inputTracked == nil {
					r.inputTracked = make(map[ui.Key]bool)
				}
				r.inputTracked[ev.Key] = true
				r.dropPendingRecKey(ev.Key)
				r.dropPendingStaleClean(ev.Key)
			}
			r.addHeldKey(ev.Key)
			r.heldMods.Set(ev.Mods)
			if rec := r.activeRecorder.Peek(); rec != nil {
				if rec.handleKeyDown(ev.Mods, ev.Key, ev.Repeat) {
					r.markSwallow(ev.Key)
				}
				return
			}
		}
		if n := r.prefix.Peek(); n != nil && ev.Key != ui.KeyUnknown && ev.Key != ui.KeyEscape {
			if n.next[ui.KeyShortcut{Mods: ev.Mods, Key: ev.Key}] == nil {
				r.CancelChord()
			}
		}
	case ui.InputKeyUp:
		delete(r.inputTracked, ev.Key)
		r.dropPendingKeyUp(ev.Key)
		r.dropPendingStaleClean(ev.Key)
		r.removeHeldKey(ev.Key)
		if r.windowActive {
			r.heldMods.Set(ev.Mods)
		}
		r.handleKeyUp(ev.Mods, ev.Key)
	}
}

func (r *Registry) handleKeyUp(mods ui.Modifiers, key ui.Key) {
	if key == ui.KeyUnknown {
		return
	}
	delete(r.resetLocked, key)
	if r.swallowKeyUp[key] {
		delete(r.swallowKeyUp, key)
		return
	}
	if !r.windowActive || r.shortcutsPaused() || r.composingFields.Peek() > 0 || r.eventComposing.Peek() {
		return
	}
	inText := r.inText != nil && r.inText()
	var best *Spec
	bestRank := -1
	for _, s := range r.order {
		if s.Trigger != TriggerKeyUp {
			continue
		}
		rank := r.rank(s)
		if rank < 0 || !s.visible() || !s.enabled() {
			continue
		}
		matched := false
		for _, c := range s.Shortcuts {
			k, ok := c.SingleShortcut()
			if ok && k.Key == key && k.Mods == mods && (!inText || !typingKey(k) || s.AllowInText) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		if best == nil || rank > bestRank || (rank == bestRank && s.Priority > best.Priority) {
			best = s
			bestRank = rank
		}
	}
	if best != nil {
		r.Invoke(best.ID, SourceShortcut)
	}
}

type heldModsReader struct{ r *Registry }

func (h heldModsReader) Get() ui.Modifiers {
	if h.r == nil {
		return 0
	}
	return h.r.heldMods.Get()
}

func (h heldModsReader) Peek() ui.Modifiers {
	if h.r == nil {
		return 0
	}
	return h.r.heldMods.Peek()
}

// HeldModifiers returns a reactive view of the currently held modifier keys.
func (r *Registry) HeldModifiers() ui.Reader[ui.Modifiers] { return heldModsReader{r} }

type heldKeysReader struct{ r *Registry }

func (h heldKeysReader) Get() []ui.Key {
	if h.r == nil {
		return nil
	}
	return slices.Clone(h.r.heldKeys.Get())
}

func (h heldKeysReader) Peek() []ui.Key {
	if h.r == nil {
		return nil
	}
	return slices.Clone(h.r.heldKeys.Peek())
}

// HeldKeys returns a reactive snapshot of currently held keys.
// Callers own the returned slice and cannot mutate registry state through it.
func (r *Registry) HeldKeys() ui.Reader[[]ui.Key] { return heldKeysReader{r} }

type keyHeldReader struct {
	r   *Registry
	key ui.Key
}

func (h keyHeldReader) Get() bool {
	if h.r == nil || h.key == ui.KeyUnknown {
		return false
	}
	return h.r.keySignal(h.key).Get()
}

func (h keyHeldReader) Peek() bool {
	if h.r == nil || h.key == ui.KeyUnknown {
		return false
	}
	if sig := h.r.keySignals[h.key]; sig != nil {
		return sig.Peek()
	}
	return slices.Contains(h.r.heldKeys.Peek(), h.key)
}

// IsKeyHeld returns a fine-grained reactive reader reporting whether key is
// currently held down. Holding unrelated keys does not wake its watchers.
func (r *Registry) IsKeyHeld(key ui.Key) ui.Reader[bool] { return keyHeldReader{r, key} }

func (r *Registry) keySignal(key ui.Key) *ui.Signal[bool] {
	if r.keySignals == nil {
		r.keySignals = make(map[ui.Key]*ui.Signal[bool])
	}
	sig := r.keySignals[key]
	if sig == nil {
		sig = ui.NewSignal(slices.Contains(r.heldKeys.Peek(), key)).OwnedWrite()
		r.keySignals[key] = sig
	}
	return sig
}

func (r *Registry) addHeldKey(key ui.Key) {
	if key == ui.KeyUnknown {
		return
	}
	cur := r.heldKeys.Peek()
	if slices.Contains(cur, key) {
		return
	}
	r.heldKeys.Set(append(slices.Clone(cur), key))
	if sig := r.keySignals[key]; sig != nil {
		sig.Set(true)
	}
}

func (r *Registry) removeHeldKey(key ui.Key) bool {
	if key == ui.KeyUnknown {
		return false
	}
	cur := r.heldKeys.Peek()
	i := slices.Index(cur, key)
	if i < 0 {
		return false
	}
	var next []ui.Key
	if len(cur) > 1 {
		next = make([]ui.Key, 0, len(cur)-1)
		next = append(next, cur[:i]...)
		next = append(next, cur[i+1:]...)
	}
	r.heldKeys.Set(next)
	if sig := r.keySignals[key]; sig != nil {
		sig.Set(false)
	}
	return true
}

type pendingKeyUp struct {
	mods ui.Modifiers
	key  ui.Key
}

func (r *Registry) queuePendingRecKey(c *ui.Context, key ui.Key) {
	if key == ui.KeyUnknown {
		return
	}
	r.pendingRecKeys = append(r.pendingRecKeys, key)
	if r.cancelRecFlush == nil {
		r.cancelRecFlush = c.After(0, func() {
			r.cancelRecFlush = nil
			r.flushPendingRec(r.heldMods.Peek())
		})
	}
}

func (r *Registry) dropPendingRecKey(key ui.Key) {
	if i := slices.Index(r.pendingRecKeys, key); i >= 0 {
		r.pendingRecKeys = slices.Delete(r.pendingRecKeys, i, i+1)
		if len(r.pendingRecKeys) == 0 && r.cancelRecFlush != nil {
			r.cancelRecFlush()
			r.cancelRecFlush = nil
		}
	}
}

func (r *Registry) clearPendingRec() {
	r.pendingRecKeys = nil
	if r.cancelRecFlush != nil {
		r.cancelRecFlush()
		r.cancelRecFlush = nil
	}
}

func (r *Registry) flushPendingRec(mods ui.Modifiers) {
	if r.cancelRecFlush != nil {
		r.cancelRecFlush()
		r.cancelRecFlush = nil
	}
	if len(r.pendingRecKeys) == 0 {
		return
	}
	keys := r.pendingRecKeys
	r.pendingRecKeys = nil
	rec := r.activeRecorder.Peek()
	if rec == nil || !r.windowActive {
		return
	}
	for _, key := range keys {
		if rec.handleKeyDown(mods, key, false) {
			r.markSwallow(key)
		}
	}
}

func (r *Registry) queuePendingKeyUp(c *ui.Context, mods ui.Modifiers, key ui.Key) {
	if key == ui.KeyUnknown {
		return
	}
	r.pendingKeyUps = append(r.pendingKeyUps, pendingKeyUp{mods: mods, key: key})
	if r.cancelKeyUp == nil {
		r.cancelKeyUp = c.After(0, func() {
			r.cancelKeyUp = nil
			ups := r.pendingKeyUps
			r.pendingKeyUps = nil
			for _, u := range ups {
				r.handleKeyUp(u.mods, u.key)
			}
		})
	}
}

func (r *Registry) dropPendingKeyUp(key ui.Key) {
	if len(r.pendingKeyUps) == 0 {
		return
	}
	r.pendingKeyUps = slices.DeleteFunc(r.pendingKeyUps, func(p pendingKeyUp) bool {
		return p.key == key
	})
	if len(r.pendingKeyUps) == 0 && r.cancelKeyUp != nil {
		r.cancelKeyUp()
		r.cancelKeyUp = nil
	}
}

func (r *Registry) clearPendingKeyUps() {
	r.pendingKeyUps = nil
	if r.cancelKeyUp != nil {
		r.cancelKeyUp()
		r.cancelKeyUp = nil
	}
}

func (r *Registry) queueStaleKeyCleanup(c *ui.Context, key ui.Key) {
	if key == ui.KeyUnknown {
		return
	}
	if !slices.Contains(r.pendingStaleClean, key) {
		r.pendingStaleClean = append(r.pendingStaleClean, key)
	}
	if r.cancelStaleClean == nil {
		r.cancelStaleClean = c.After(0, func() {
			r.cancelStaleClean = nil
			keys := r.pendingStaleClean
			r.pendingStaleClean = nil
			for _, k := range keys {
				if !r.inputTracked[k] && !slices.Contains(r.heldKeys.Peek(), k) {
					delete(r.resetLocked, k)
					delete(r.swallowKeyUp, k)
				}
			}
		})
	}
}

func (r *Registry) dropPendingStaleClean(key ui.Key) {
	if i := slices.Index(r.pendingStaleClean, key); i >= 0 {
		r.pendingStaleClean = slices.Delete(r.pendingStaleClean, i, i+1)
		if len(r.pendingStaleClean) == 0 && r.cancelStaleClean != nil {
			r.cancelStaleClean()
			r.cancelStaleClean = nil
		}
	}
}

func (r *Registry) clearStaleKeyCleanups() {
	r.pendingStaleClean = nil
	if r.cancelStaleClean != nil {
		r.cancelStaleClean()
		r.cancelStaleClean = nil
	}
}

func (r *Registry) resetTransientState() {
	r.CancelChord()
	r.hintModsReady.Set(false)
	r.clearPendingRec()
	r.clearPendingKeyUps()
	r.clearStaleKeyCleanups()
	if rec := r.activeRecorder.Peek(); rec != nil {
		rec.Cancel()
	}
	clear(r.resetLocked)
	clear(r.swallowKeyUp)
	clear(r.inputTracked)
	r.heldKeys.Set(nil)
	for _, sig := range r.keySignals {
		sig.Set(false)
	}
	r.heldMods.Set(0)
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
	if r == nil || toggle == "" || r.shortcutsPaused() || r.swallowKeyUp[key.Key] {
		return false
	}
	s := r.byID[toggle]
	if s == nil || s.Trigger == TriggerKeyUp || !r.available(s) {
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
