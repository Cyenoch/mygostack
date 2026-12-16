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

// Spec describes an action. Empty Scopes means global. Enabled and Visible
// default to true. Checked, when present, makes the action a toggle.
type Spec struct {
	ID                                ID
	Label, Detail, Keywords, Category string
	Icon                              ui.MenuIcon
	Danger                            bool
	AllowInText                       bool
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
	opts            RegistryOptions
	byID            map[ID]*Spec
	order           []*Spec
	stack           []*Scope
	revision        *ui.Signal[uint64]
	prompt          *ui.Signal[PromptState]
	prefix          *ui.Signal[*node]
	paused          *ui.Signal[bool]
	eventComposing  *ui.Signal[bool]
	composingFields *ui.Signal[int]
	items           *ui.Memo[[]command.Item]
	mounted         bool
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
	r := &Registry{
		opts: o, byID: make(map[ID]*Spec),
		// Registrations and scopes can belong to a component's lifetime.
		revision:        ui.NewSignal(uint64(0)).OwnedWrite(),
		prompt:          ui.NewSignalFunc(PromptState{}, nil),
		prefix:          ui.NewSignal[*node](nil).OwnedWrite(),
		paused:          ui.NewSignal(false),
		eventComposing:  ui.NewSignal(false).OwnedWrite(),
		composingFields: ui.NewSignal(0).OwnedWrite(),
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
	for _, s := range specs {
		if s.ID == "" || s.Run == nil || r.byID[s.ID] != nil || batch[s.ID] != nil {
			panic(fmt.Sprintf("action: missing ID, missing Run or duplicate ID %q", s.ID))
		}
		s.Scopes = slices.Clone(s.Scopes)
		if len(s.Scopes) == 0 {
			s.Scopes = []Scope{ScopeGlobal}
		}
		s.Shortcuts = cloneChords(s.ID, s.Shortcuts)
		batch[s.ID] = &s
	}
	for _, spec := range specs {
		s := batch[spec.ID]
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
			delete(r.byID, id)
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
	s.Shortcuts = cloneChords(id, chords)
	r.reportConflicts(s)
	r.changed()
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
