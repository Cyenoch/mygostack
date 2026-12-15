package form

import (
	"context"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

// FieldOption configures a typed *Field[T].
type FieldOption[T any] func(*Field[T])

// WithName assigns the field's local name (prefixed by any enclosing Scope or ArrayField).
func WithName[T any](name string) FieldOption[T] {
	return func(f *Field[T]) { f.name = name }
}

// WithValidate appends synchronous validators evaluated in order (short-circuiting on first error).
func WithValidate[T any](fns ...func(T) string) FieldOption[T] {
	return func(f *Field[T]) {
		for _, fn := range fns {
			if fn != nil {
				f.syncValidators = append(f.syncValidators, fn)
			}
		}
	}
}

// WithAsyncValidate configures an asynchronous validator with main-thread debounce delay.
func WithAsyncValidate[T any](fn func(ctx context.Context, val T) (string, error), debounce time.Duration) FieldOption[T] {
	return func(f *Field[T]) {
		f.asyncValidator = fn
		f.debounce = debounce
	}
}

// WithListenTo revalidates this field when any of deps changes value (provided this field
// is already touched, blurred, dirty, or the form has been submitted at least once).
func WithListenTo[T any](deps ...FieldHandle) FieldOption[T] {
	return func(f *Field[T]) {
		for _, dep := range deps {
			if dep != nil {
				f.deps = append(f.deps, dep.fieldNodeRef())
			}
		}
	}
}

// WithInitialMode overrides the form's InitialMode for this field.
func WithInitialMode[T any](m ValidateMode) FieldOption[T] {
	return func(f *Field[T]) {
		f.initialMode = &m
	}
}

// WithRevalidateMode overrides the form's RevalidateMode for this field.
func WithRevalidateMode[T any](m ValidateMode) FieldOption[T] {
	return func(f *Field[T]) {
		f.revalidateMode = &m
	}
}

// Field is a pure, windowless strongly-typed form field handle holding *ui.Signal[T]
// and an atomic *ui.Signal[FieldStatus]. It never calls ui.Current() or ui.Watch at
// construction time.
type Field[T any] struct {
	reg   Registrar
	form  *Form
	name  string
	equal func(a, b T) bool

	value    *ui.Signal[T]
	baseline *ui.Signal[T]
	status   *ui.Signal[FieldStatus]
	touched  *ui.Signal[bool]
	blurred  *ui.Signal[bool]

	syncValidators []func(T) string
	asyncValidator asyncValidator[T]
	debounce       time.Duration
	deps           []fieldNode
	initialMode    *ValidateMode
	revalidateMode *ValidateMode

	dependents []func()

	// View-bound state (nil in pure headless Go tests).
	viewToken   uint64
	win         viewHost
	ctrl        elementRef
	lastHandled T
	hasHandled  bool

	// Async/timer race protection.
	revalidating bool
	gen          uint64
	cancelTimer  func()
	cancelCtx    context.CancelFunc
	disposed     bool
}

// NewField constructs a typed field for comparable type T.
// Safe outside any window and inside pure Go tests.
func NewField[T comparable](reg Registrar, init T, opts ...FieldOption[T]) *Field[T] {
	return NewFieldFunc(reg, init, func(a, b T) bool { return a == b }, opts...)
}

// NewFieldFunc constructs a typed field for non-comparable types (such as []string)
// using an explicit equality predicate, aligning with ui.NewSignalFunc.
func NewFieldFunc[T any](reg Registrar, init T, equal func(a, b T) bool, opts ...FieldOption[T]) *Field[T] {
	if equal == nil {
		equal = func(_, _ T) bool { return false }
	}
	f := &Field[T]{
		reg:        reg,
		form:       reg.rootForm(),
		equal:      equal,
		value:      ui.NewSignalFunc(init, equal),
		baseline:   ui.NewSignalFunc(init, equal),
		status:     ui.NewSignal(FieldStatus{Phase: FieldIdle}),
		touched:    ui.NewSignal(false),
		blurred:    ui.NewSignal(false),
		lastHandled: init,
		hasHandled:  true,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(f)
		}
	}
	reg.registerNode(f)
	for _, dep := range f.deps {
		dep.addDependent(f.onDependencyChanged)
	}

	if f.effectiveInitialMode() == ValidateOnMount {
		f.validateInternal(false)
	}
	return f
}

func (f *Field[T]) fieldNodeRef() fieldNode { return f }

// Signal returns the underlying *ui.Signal[T] for direct binding to MyGo input widgets.
func (f *Field[T]) Signal() *ui.Signal[T] { return f.value }

// Get reads the field's value reactively.
func (f *Field[T]) Get() T { return f.value.Get() }

// Peek reads the field's value without creating a reactive dependency.
func (f *Field[T]) Peek() T { return f.value.Peek() }

// Set updates the field's value and drives validation/dirty/linked-field updates synchronously.
func (f *Field[T]) Set(v T) {
	f.value.Set(v)
	f.handleValueChanged(v)
}

// Status returns the atomic FieldStatus reactively.
func (f *Field[T]) Status() FieldStatus { return f.status.Get() }

// PeekStatus returns the atomic FieldStatus without subscribing.
func (f *Field[T]) PeekStatus() FieldStatus { return f.status.Peek() }

// Phase returns the current FieldPhase reactively.
func (f *Field[T]) Phase() FieldPhase { return f.status.Get().Phase }

// Error returns the current error message (or "") reactively for ui.FieldElement.Error.
func (f *Field[T]) Error() string { return f.status.Get().Msg }

// Touched reports whether the field has been edited or blurred reactively.
func (f *Field[T]) Touched() bool { return f.touched.Get() }

// Blurred reports whether the field has lost focus reactively.
func (f *Field[T]) Blurred() bool { return f.blurred.Get() }

// Dirty computes value != baseline reactively on demand (never stored as a cached bool).
func (f *Field[T]) Dirty() bool {
	return !f.equal(f.value.Get(), f.baseline.Get())
}

// PeekDirty computes value != baseline without reactive tracking.
func (f *Field[T]) PeekDirty() bool {
	return !f.equal(f.value.Peek(), f.baseline.Peek())
}

// Blur marks the field touched & blurred and runs validation if configured for OnBlur.
func (f *Field[T]) Blur() {
	f.touched.Set(true)
	f.blurred.Set(true)
	mode := f.currentMode()
	if mode == ValidateOnBlur || mode == ValidateOnChange {
		f.validateInternal(false)
	}
}

// Validate runs synchronization validation immediately and flushes async validation if any.
func (f *Field[T]) Validate() FieldStatus {
	f.validateInternal(true)
	return f.status.Peek()
}

// Reset restores value to baseline and clears status, touched, blurred, and pending async work.
func (f *Field[T]) Reset() {
	f.cancelPending()
	base := f.baseline.Peek()
	f.lastHandled = base
	f.hasHandled = true
	f.revalidating = false
	f.value.Set(base)
	f.touched.Set(false)
	f.blurred.Set(false)
	f.status.Set(FieldStatus{Phase: FieldIdle})
}

// ResetTo sets a new baseline val, resets value to val, and clears status & dirty state.
func (f *Field[T]) ResetTo(val T) {
	f.cancelPending()
	f.lastHandled = val
	f.hasHandled = true
	f.revalidating = false
	f.baseline.Set(val)
	f.value.Set(val)
	f.touched.Set(false)
	f.blurred.Set(false)
	f.status.Set(FieldStatus{Phase: FieldIdle})
}

// Rebase promotes the current value to the clean baseline so Dirty() becomes false.
func (f *Field[T]) Rebase() {
	f.cancelPending()
	cur := f.value.Peek()
	f.lastHandled = cur
	f.hasHandled = true
	f.revalidating = false
	f.baseline.Set(cur)
	f.touched.Set(false)
	f.blurred.Set(false)
	f.status.Set(FieldStatus{Phase: FieldIdle})
}

func (f *Field[T]) Name() string { return f.name }

// WithName sets the field's local name (prefixed by any enclosing Scope or ArrayField).
func (f *Field[T]) WithName(name string) *Field[T] {
	f.name = name
	return f
}

// WithValidate appends synchronous validators evaluated in order.
func (f *Field[T]) WithValidate(fns ...func(T) string) *Field[T] {
	for _, fn := range fns {
		if fn != nil {
			f.syncValidators = append(f.syncValidators, fn)
		}
	}
	return f
}

// WithAsyncValidate configures an asynchronous validator with main-thread debounce delay.
func (f *Field[T]) WithAsyncValidate(fn func(ctx context.Context, val T) (string, error), debounce time.Duration) *Field[T] {
	f.asyncValidator = fn
	f.debounce = debounce
	return f
}

// WithListenTo revalidates this field whenever any dependency field changes value
// (provided this field is touched, blurred, dirty, or the form was submitted).
func (f *Field[T]) WithListenTo(deps ...FieldHandle) *Field[T] {
	for _, dep := range deps {
		if dep == nil {
			continue
		}
		node := dep.fieldNodeRef()
		f.deps = append(f.deps, node)
		node.addDependent(f.onDependencyChanged)
	}
	return f
}

// WithInitialMode overrides the form's InitialMode for this field.
func (f *Field[T]) WithInitialMode(m ValidateMode) *Field[T] {
	f.initialMode = &m
	if m == ValidateOnMount && f.status.Peek().Phase == FieldIdle {
		f.validateInternal(false)
	}
	return f
}

// WithRevalidateMode overrides the form's RevalidateMode for this field.
func (f *Field[T]) WithRevalidateMode(m ValidateMode) *Field[T] {
	f.revalidateMode = &m
	return f
}

func (f *Field[T]) fullName() string {
	p := f.reg.namePrefix()
	if p == "" {
		return f.name
	}
	if f.name == "" {
		return p
	}
	return p + "." + f.name
}

func (f *Field[T]) isActive() bool { return f.reg.isScopeActive() }

func (f *Field[T]) peekDirty() bool { return f.PeekDirty() }

func (f *Field[T]) dirtyReactive() bool { return f.Dirty() }

func (f *Field[T]) statusValue() FieldStatus { return f.status.Peek() }

func (f *Field[T]) effectiveInitialMode() ValidateMode {
	if f.initialMode != nil {
		return *f.initialMode
	}
	if f.form != nil {
		return f.form.opts.InitialMode
	}
	return ValidateOnBlur
}

func (f *Field[T]) effectiveRevalidateMode() ValidateMode {
	if f.revalidateMode != nil {
		return *f.revalidateMode
	}
	if f.form != nil {
		return f.form.opts.RevalidateMode
	}
	return ValidateOnChange
}

func (f *Field[T]) currentMode() ValidateMode {
	st := f.status.Peek()
	if f.revalidating || st.Phase == FieldInvalid || (f.form != nil && f.form.SubmitCount() > 0) {
		return f.effectiveRevalidateMode()
	}
	return f.effectiveInitialMode()
}

func (f *Field[T]) handleValueChanged(v T) {
	if f.hasHandled && f.equal(v, f.lastHandled) {
		return
	}
	f.lastHandled = v
	f.hasHandled = true
	f.touched.Set(true)

	if f.form != nil {
		f.form.onFieldEdited()
	}

	// Editing a field clears any prior server-returned error immediately.
	if st := f.status.Peek(); st.Source == ErrorServer {
		f.status.Set(FieldStatus{Phase: FieldIdle})
	}

	if f.currentMode() == ValidateOnChange {
		f.validateInternal(false)
	}

	for _, depFn := range f.dependents {
		depFn()
	}
}

func (f *Field[T]) onDependencyChanged() {
	if f.touched.Peek() || f.blurred.Peek() || f.PeekDirty() || (f.form != nil && f.form.SubmitCount() > 0) {
		f.validateInternal(false)
	}
}

func (f *Field[T]) addDependent(fn func()) {
	f.dependents = append(f.dependents, fn)
}

func (f *Field[T]) validateSyncAndFlush(immediate bool) FieldPhase {
	f.validateInternal(immediate)
	return f.status.Peek().Phase
}

func (f *Field[T]) validateInternal(immediate bool) {
	val := f.value.Peek()
	for _, fn := range f.syncValidators {
		if msg := fn(val); msg != "" {
			f.cancelPending()
			f.gen++
			f.revalidating = true
			f.status.Set(FieldStatus{
				Phase:  FieldInvalid,
				Source: ErrorSync,
				Msg:    msg,
			})
			return
		}
	}

	if f.asyncValidator == nil {
		f.cancelPending()
		f.gen++
		f.status.Set(FieldStatus{Phase: FieldValid})
		return
	}

	f.scheduleAsync(val, immediate)
}

func (f *Field[T]) scheduleAsync(val T, immediate bool) {
	f.cancelPending()
	f.gen++
	myGen := f.gen

	runFetch := func() {
		if f.disposed || f.gen != myGen {
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		f.cancelCtx = cancel
		f.status.Set(FieldStatus{Phase: FieldValidating})

		win := f.win
		asyncFn := f.asyncValidator

		if win == nil {
			// Headless synchronous execution when no UI window is attached.
			msg, err := asyncFn(ctx, val)
			cancel()
			if f.disposed || f.gen != myGen {
				return
			}
			f.cancelCtx = nil
			f.applyAsyncOutcome(msg, err)
			return
		}

		go func() {
			msg, err := asyncFn(ctx, val)
			win.Post(func() {
				defer cancel()
				if f.disposed || f.gen != myGen {
					return
				}
				f.cancelCtx = nil
				f.applyAsyncOutcome(msg, err)
			})
		}()
	}

	if immediate || f.debounce <= 0 {
		runFetch()
		return
	}

	if f.win != nil {
		f.status.Set(FieldStatus{Phase: FieldDebouncing})
		f.cancelTimer = f.win.After(f.debounce, func() {
			f.cancelTimer = nil
			runFetch()
		})
		return
	}

	if f.form != nil && f.form.opts.Clock != nil {
		f.status.Set(FieldStatus{Phase: FieldDebouncing})
		stop := f.form.opts.Clock.AfterFunc(f.debounce, func() {
			f.cancelTimer = nil
			runFetch()
		})
		f.cancelTimer = func() { stop() }
		return
	}

	runFetch()
}

func (f *Field[T]) applyAsyncOutcome(msg string, err error) {
	switch {
	case err != nil:
		f.revalidating = true
		f.status.Set(FieldStatus{Phase: FieldInvalid, Source: ErrorTransport, Msg: err.Error()})
	case msg != "":
		f.revalidating = true
		f.status.Set(FieldStatus{Phase: FieldInvalid, Source: ErrorAsync, Msg: msg})
	default:
		f.status.Set(FieldStatus{Phase: FieldValid})
	}
	if f.form != nil {
		f.form.onFieldSettled()
	}
}

func (f *Field[T]) cancelPending() {
	if f.cancelTimer != nil {
		f.cancelTimer()
		f.cancelTimer = nil
	}
	if f.cancelCtx != nil {
		f.cancelCtx()
		f.cancelCtx = nil
	}
}

func (f *Field[T]) applyServerError(msg string) {
	f.cancelPending()
	f.gen++
	f.revalidating = true
	f.status.Set(FieldStatus{
		Phase:  FieldInvalid,
		Source: ErrorServer,
		Msg:    msg,
	})
}

func (f *Field[T]) clearIfValidOrReset() {
	f.status.Set(FieldStatus{Phase: FieldIdle})
}

func (f *Field[T]) resetToBaseline() { f.Reset() }

func (f *Field[T]) rebaseBaseline() { f.Rebase() }

func (f *Field[T]) disposePending() {
	f.disposed = true
	f.cancelPending()
	f.gen++
}

func (f *Field[T]) focusIfBound() bool {
	if f.ctrl == nil || !f.ctrl.Valid() {
		return false
	}
	f.ctrl.ScrollIntoView()
	f.ctrl.Focus()
	return true
}

func (f *Field[T]) attachView(win viewHost, ctrl elementRef) uint64 {
	f.viewToken++
	f.disposed = false
	f.win = win
	if ctrl != nil {
		f.ctrl = ctrl
	}
	return f.viewToken
}

func (f *Field[T]) detachView(token uint64) {
	if f.viewToken != token {
		return
	}
	f.cancelPending()
	f.win = nil
	f.ctrl = nil
}

// BindWatch attaches a reactive watch for direct signal writes inside the caller's Owner.
func (f *Field[T]) bindWatchInOwner() {
	ui.WatchFunc(
		func() T { return f.value.Get() },
		func(v, _ T) { f.handleValueChanged(v) },
		f.equal,
	)
}

func (f *Field[T]) bindViewInOwner(win viewHost, ctrl elementRef) {
	tok := f.attachView(win, ctrl)
	f.bindWatchInOwner()
	ui.OnCleanup(func() {
		f.detachView(tok)
	})
}

// Reset clears the field back to baseline.
func (f *Field[T]) SetBaseline(v T) { f.baseline.Set(v) }

// Remove unused import warning helper check.
var _ = slices.Equal[[]string, string]
