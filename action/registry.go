package action

import (
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

// ID uniquely identifies an action in a registry.
type ID string

// Scope names a context in which an action is available.
type Scope string

// ScopeGlobal is always active at the bottom of the scope stack.
const ScopeGlobal Scope = ""

// HintMode controls when shortcut hints (such as [ButtonState.ShowHint] and
// [Registry.HintVisible]) are revealed. The zero value is [HintMatching].
type HintMode uint8

const (
	// HintMatching reveals hints for available actions after HintDelay when
	// holding a non-empty subset of their primary shortcut's modifiers (with no
	// unrelated modifiers), or immediately while a matching multi-step chord
	// prefix is pending.
	HintMatching HintMode = iota
	// HintOff never shows shortcut hints.
	HintOff
	// HintActive always shows hints for currently available actions with a shortcut.
	HintActive
	// HintAll always shows hints for all registered actions with a shortcut.
	HintAll
)

// InvokeSource identifies the control that initiated an action.
type InvokeSource uint8

const (
	SourceAPI InvokeSource = iota
	SourceShortcut
	SourcePalette
	SourceMenu
	SourceButton
)

// ExecContext is passed to Run after any required parameter is collected.
type ExecContext struct {
	ID    ID
	Param string
	Via   InvokeSource
}

// Trigger selects which key transition activates an action's shortcuts.
// The zero value is [TriggerKeyDown].
type Trigger uint8

const (
	// TriggerKeyDown activates when the shortcut's key is pressed (default).
	TriggerKeyDown Trigger = iota
	// TriggerKeyUp activates when a single-step shortcut's key is released.
	TriggerKeyUp
)

// Spec describes an action. Empty Scopes means global. Enabled and Visible
// default to true. Checked, when present, makes the action a toggle.
type Spec struct {
	ID                                ID
	Label, Detail, Keywords, Category string
	Icon                              ui.MenuIcon
	Danger                            bool
	AllowInText                       bool
	Trigger                           Trigger
	RequireReset                      bool
	Scopes                            []Scope
	Priority                          int
	Shortcuts                         []Chord
	Enabled, Visible, Checked         func() bool
	Params                            *ParamSpec
	Run                               func(ExecContext)
}

// Clock schedules chord timeouts. AfterFunc may run fn on any goroutine.
// The returned stop function reports whether it prevented fn from running.
type Clock interface {
	AfterFunc(d time.Duration, fn func()) (stop func() bool)
}

// RegistryOptions configures dispatch. ChordTimeout defaults to one second.
type RegistryOptions struct {
	ChordTimeout time.Duration
	// HintMode controls hold-to-reveal shortcut hints. Defaults to [HintMatching].
	HintMode HintMode
	// HintDelay is how long matching modifiers must be held before [HintMatching]
	// reveals hints. Zero defaults to 250ms; negative reveals immediately.
	HintDelay time.Duration
	// Clock defaults to the window clock, driven by ui.Tester.Advance in tests.
	Clock Clock
	// OnConflict reports collisions during registration and rebinding.
	// Use [Registry.Conflicts] to inspect all current bindings on demand.
	OnConflict func(Conflict)
	OnInvoke   func(ExecContext)
	// WithoutRootObserver leaves the window's ObserveInput slot to the host.
	// Forward events to HandleInputEvent or bind fields with UseComposition.
	WithoutRootObserver bool
}

// Registry is a window's action collection. Use it on the UI thread.
type Registry struct {
	opts              RegistryOptions
	byID              map[ID]*Spec
	defaults          map[ID][]Chord
	overrides         map[ID][]Chord
	order             []*Spec
	stack             []*Scope
	revision          *ui.Signal[uint64]
	prompt            *ui.Signal[PromptState]
	prefix            *ui.Signal[*node]
	paused            *ui.Signal[bool]
	activeRecorder    *ui.Signal[*Recorder]
	eventComposing    *ui.Signal[bool]
	composingFields   *ui.Signal[int]
	heldKeys          *ui.Signal[[]ui.Key]
	heldMods          *ui.Signal[ui.Modifiers]
	keySignals        map[ui.Key]*ui.Signal[bool]
	hintMode          *ui.Signal[HintMode]
	hintModsReady     *ui.Signal[bool]
	resetLocked       map[ui.Key]bool
	swallowKeyUp      map[ui.Key]bool
	inputTracked      map[ui.Key]bool
	pendingRecKeys    []ui.Key
	cancelRecFlush    func()
	pendingKeyUps     []pendingKeyUp
	cancelKeyUp       func()
	pendingStaleClean []ui.Key
	cancelStaleClean  func()
	inText            func() bool
	rootFocusWithin   func() bool
	items             *ui.Memo[[]command.Item]
	mounted           bool
	windowActive      bool
}

// NewRegistry creates an empty registry with optional dispatch settings.
func NewRegistry(opts ...RegistryOptions) *Registry {
	var o RegistryOptions
	if len(opts) > 1 {
		panic("action: expected at most one RegistryOptions")
	}
	if len(opts) != 0 {
		o = opts[0]
	}
	if o.ChordTimeout <= 0 {
		o.ChordTimeout = time.Second
	}
	if o.HintDelay == 0 {
		o.HintDelay = 250 * time.Millisecond
	}
	r := &Registry{
		opts:      o,
		byID:      make(map[ID]*Spec),
		defaults:  make(map[ID][]Chord),
		overrides: make(map[ID][]Chord),
		// Registrations and scopes can belong to a component's lifetime.
		revision:        ui.NewSignal(uint64(0)).OwnedWrite(),
		prompt:          ui.NewSignalFunc(PromptState{}, nil),
		prefix:          ui.NewSignal[*node](nil).OwnedWrite(),
		paused:          ui.NewSignal(false),
		activeRecorder:  ui.NewSignal[*Recorder](nil).OwnedWrite(),
		eventComposing:  ui.NewSignal(false).OwnedWrite(),
		composingFields: ui.NewSignal(0).OwnedWrite(),
		heldKeys:        ui.NewSignalFunc[[]ui.Key](nil, slices.Equal).OwnedWrite(),
		heldMods:        ui.NewSignal(ui.Modifiers(0)).OwnedWrite(),
		hintMode:        ui.NewSignal(o.HintMode),
		hintModsReady:   ui.NewSignal(false).OwnedWrite(),
	}
	r.items = ui.NewMemoFunc(r.commandItems, slices.Equal)
	return r
}

// Register adds spec and returns an idempotent removal function.
func (r *Registry) Register(spec Spec) func() { return r.RegisterAll(spec) }

// RegisterAll registers a batch in order. Empty or duplicate IDs, missing
// handlers and invalid chords are programming errors and panic before insertion.
func (r *Registry) RegisterAll(specs ...Spec) func() {
	batch := make(map[ID]*Spec, len(specs))
	defs := make(map[ID][]Chord, len(specs))
	for _, s := range specs {
		if s.ID == "" || s.Run == nil || r.byID[s.ID] != nil || batch[s.ID] != nil {
			panic(fmt.Sprintf("action: missing ID, missing Run or duplicate ID %q", s.ID))
		}
		s.Scopes = slices.Clone(s.Scopes)
		if len(s.Scopes) == 0 {
			s.Scopes = []Scope{ScopeGlobal}
		}
		def := cloneChords(s.ID, s.Shortcuts)
		defs[s.ID] = def
		if ov, ok := r.overrides[s.ID]; ok && !chordsEqual(ov, def) {
			s.Shortcuts = cloneChordList(ov)
		} else {
			s.Shortcuts = cloneChordList(def)
		}
		batch[s.ID] = &s
	}
	for _, spec := range specs {
		s := batch[spec.ID]
		if ov, ok := r.overrides[s.ID]; ok && chordsEqual(ov, defs[s.ID]) {
			delete(r.overrides, s.ID)
		}
		r.defaults[s.ID] = defs[s.ID]
		r.reportConflicts(s)
		r.byID[s.ID] = s
		r.order = append(r.order, s)
	}
	r.changed()
	return func() {
		if batch == nil {
			return
		}
		r.order = slices.DeleteFunc(r.order, func(s *Spec) bool { return batch[s.ID] == s })
		for id := range batch {
			if rec := r.activeRecorder.Peek(); rec != nil && rec.state.Peek().TargetID == id {
				rec.Cancel()
			}
			delete(r.byID, id)
			delete(r.defaults, id)
		}
		batch = nil
		r.changed()
	}
}

// SetShortcuts replaces all bindings for id. Passing no chords clears them.
func (r *Registry) SetShortcuts(id ID, chords ...Chord) {
	s := r.byID[id]
	if s == nil {
		panic(fmt.Sprintf("action: unknown ID %q", id))
	}
	next := cloneChords(id, chords)
	s.Shortcuts = next
	if chordsEqual(next, r.defaults[id]) {
		delete(r.overrides, id)
	} else {
		r.overrides[id] = cloneChordList(next)
	}
	r.reportConflicts(s)
	r.changed()
}

// ResetShortcuts restores id to its registered default shortcuts and removes its override.
func (r *Registry) ResetShortcuts(id ID) {
	if r == nil || id == "" {
		return
	}
	_, hadOv := r.overrides[id]
	delete(r.overrides, id)
	s := r.byID[id]
	if s == nil {
		if hadOv {
			r.changed()
		}
		return
	}
	def := r.defaults[id]
	if !chordsEqual(s.Shortcuts, def) {
		s.Shortcuts = cloneChordList(def)
		r.reportConflicts(s)
		r.changed()
		return
	}
	if hadOv {
		r.changed()
	}
}

// ResetAllShortcuts restores every registered action to its default shortcuts
// and clears all overrides (including pending overrides).
func (r *Registry) ResetAllShortcuts() {
	if r == nil {
		return
	}
	hadOv := len(r.overrides) > 0
	clear(r.overrides)
	var updated []*Spec
	for _, s := range r.order {
		def := r.defaults[s.ID]
		if !chordsEqual(s.Shortcuts, def) {
			s.Shortcuts = cloneChordList(def)
			updated = append(updated, s)
		}
	}
	for _, s := range updated {
		r.reportConflicts(s)
	}
	if len(updated) > 0 || hadOv {
		r.changed()
	}
}

// Shortcuts returns a cloned slice of id's current shortcuts, or nil if r is nil
// or id is not registered. It tracks registry changes reactively.
func (r *Registry) Shortcuts(id ID) []Chord {
	if r == nil || id == "" {
		return nil
	}
	r.revision.Get()
	s := r.byID[id]
	if s == nil || len(s.Shortcuts) == 0 {
		return nil
	}
	return cloneChordList(s.Shortcuts)
}

// Overrides returns a cloned minimal map of actions whose bindings differ from
// their registered defaults, plus any pending overrides for actions not yet
// registered. Explicit unbinds are represented as non-nil empty slices.
func (r *Registry) Overrides() map[ID][]Chord {
	if r == nil {
		return nil
	}
	r.revision.Get()
	out := make(map[ID][]Chord, len(r.overrides))
	for id, chords := range r.overrides {
		out[id] = cloneChordList(chords)
	}
	return out
}

// ApplyOverrides replaces active and pending shortcut overrides with overrides.
// Overrides matching an action's registered defaults are omitted from [Registry.Overrides].
// Pending overrides for unregistered IDs are retained and applied upon registration.
func (r *Registry) ApplyOverrides(overrides map[ID][]Chord) error {
	if r == nil {
		return nil
	}
	next := make(map[ID][]Chord, len(overrides))
	for id, chords := range overrides {
		if id == "" {
			return fmt.Errorf("action: empty ID in overrides")
		}
		cloned, err := validateAndCloneChords(id, chords)
		if err != nil {
			return err
		}
		if r.byID[id] != nil && chordsEqual(cloned, r.defaults[id]) {
			continue
		}
		next[id] = cloned
	}
	ovChanged := !overridesEqual(r.overrides, next)
	r.overrides = next
	var updated []*Spec
	for _, s := range r.order {
		target := r.defaults[s.ID]
		if ov, ok := r.overrides[s.ID]; ok {
			target = ov
		}
		if !chordsEqual(s.Shortcuts, target) {
			s.Shortcuts = cloneChordList(target)
			updated = append(updated, s)
		}
	}
	for _, s := range updated {
		r.reportConflicts(s)
	}
	if len(updated) > 0 || ovChanged {
		r.changed()
	}
	return nil
}

func cloneChordList(chords []Chord) []Chord {
	out := make([]Chord, len(chords))
	for i, c := range chords {
		out[i] = slices.Clone(c)
	}
	return out
}

func chordsEqual(a, b []Chord) bool {
	return slices.EqualFunc(a, b, func(x, y Chord) bool { return slices.Equal(x, y) })
}

func overridesEqual(a, b map[ID][]Chord) bool {
	if len(a) != len(b) {
		return false
	}
	for id, ca := range a {
		cb, ok := b[id]
		if !ok || !chordsEqual(ca, cb) {
			return false
		}
	}
	return true
}

func (r *Registry) changed() {
	if p := r.prompt.Peek(); p.Phase == PromptActive && r.rank(r.byID[p.ActionID]) < 0 {
		r.CancelPrompt()
	}
	r.revision.Set(r.revision.Peek() + 1)
}

// PushScope raises scope above earlier pushes. The returned function removes
// only this push, even when nested components are disposed out of order.
func (r *Registry) PushScope(scope Scope) func() {
	if scope == ScopeGlobal {
		return func() {}
	}
	r.stack = append(r.stack, &scope)
	r.changed()
	return func() {
		if i := slices.Index(r.stack, &scope); i >= 0 {
			r.stack = slices.Delete(r.stack, i, i+1)
			r.changed()
		}
	}
}

// UseScope pushes scope for the lifetime of the current component.
func UseScope(r *Registry, scope Scope) { ui.OnCleanup(r.PushScope(scope)) }

// UseScopeWhen keeps scope pushed while active is true in this component.
func UseScopeWhen(r *Registry, scope Scope, active ui.Reader[bool]) {
	ui.Watch(active.Get, func(on, _ bool) {
		if on {
			UseScope(r, scope)
		}
	})
}

func (r *Registry) rank(s *Spec) int {
	if s != nil {
		for i, scope := range slices.Backward(r.stack) {
			if slices.Contains(s.Scopes, *scope) {
				return i + 1
			}
		}
		if slices.Contains(s.Scopes, ScopeGlobal) {
			return 0
		}
	}
	return -1
}

func (s *Spec) visible() bool { return s.Visible == nil || s.Visible() }
func (s *Spec) enabled() bool { return s.Enabled == nil || s.Enabled() }

func (r *Registry) available(s *Spec) bool {
	return r.rank(s) >= 0 && s.visible() && s.enabled()
}
