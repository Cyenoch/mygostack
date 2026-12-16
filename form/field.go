package form

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

// Field is a pure, windowless strongly-typed form field handle holding *ui.Signal[T]
// and an atomic *ui.Signal[FieldStatus]. It never calls ui.Current() or ui.Watch at
// construction time.
type Field[T any] struct {
	reg   Registrar
	form  *Form
	name  string
	equal func(a, b T) bool

	value         *ui.Signal[T]
	baseline      *ui.Signal[T]
	status        *ui.Signal[FieldStatus]
	initialStatus FieldStatus
	touched       *ui.Signal[bool]
	blurred       *ui.Signal[bool]

	syncValidators []func(T) string
	asyncValidator asyncValidator[T]
	debounce       time.Duration
	links          links
	initialMode    ValidateMode
	revalidateMode ValidateMode
	views          []*binding
	valueVersion   uint64
	handledVersion uint64

	// Async/timer race protection.
	revalidating   bool
	gen            uint64
	cancelTimer    func()
	cancelCtx      context.CancelFunc
	validationHost *binding
}

// NewField constructs a typed field for comparable type T.
// Safe outside any window and inside pure Go tests.
func NewField[T comparable](reg Registrar, init T) *Field[T] {
	return NewFieldFunc(reg, init, func(a, b T) bool { return a == b })
}

// NewSliceField compares slices by their elements. Replace slices on edit.
func NewSliceField[E comparable](reg Registrar, init []E) *Field[[]E] {
	return NewFieldFunc(reg, init, slices.Equal)
}

// NewFieldFunc requires a non-nil equality predicate, such as slices.Equal for []string.
func NewFieldFunc[T any](reg Registrar, init T, equal func(a, b T) bool) *Field[T] {
	if equal == nil {
		panic("form.NewFieldFunc: missing equality function (use slices.Equal for slices)")
	}
	f := &Field[T]{
		reg:      reg,
		form:     reg.rootForm(),
		equal:    equal,
		baseline: ui.NewSignalFunc(init, equal),
		touched:  ui.NewSignal(false),
		blurred:  ui.NewSignal(false),
	}
	// Signal.Set checks equality before waking any watches. Count accepted writes
	// even when no view is mounted or a value (such as NaN) is unequal to itself.
	f.value = ui.NewSignalFunc(init, func(a, b T) bool {
		if equal(a, b) {
			return true
		}
		f.valueVersion++
		return false
	})
	reg.registerNode(f)
	if f.isActive() && f.effectiveInitialMode() == ValidateOnMount {
		f.initialStatus = FieldStatus{Phase: FieldValid}
	}
	return f
}

func (f *Field[T]) dependencies() *links { return &f.links }
func (f *Field[T]) fieldNodeRef() leaf   { return f }

// Signal returns the underlying *ui.Signal[T] for direct binding to MyGo input widgets.
func (f *Field[T]) Signal() *ui.Signal[T] { return f.value }

// Get reads the field's value reactively.
func (f *Field[T]) Get() T { return f.value.Get() }

// Peek reads the field's value without creating a reactive dependency.
func (f *Field[T]) Peek() T { return f.value.Peek() }

// Set updates the field's value and drives validation/dirty/linked-field updates synchronously.
func (f *Field[T]) Set(v T) {
	f.value.Set(v)
	f.handleValueChanged()
}

// Status creates the signal on first subscription, after fluent configuration.
func (f *Field[T]) Status() FieldStatus {
	if f.status == nil {
		f.status = ui.NewSignal(f.initialStatus)
	}
	return f.status.Get()
}

func (f *Field[T]) setStatus(st FieldStatus) {
	if f.status == nil {
		f.initialStatus = st
		return
	}
	f.status.Set(st)
}

// PeekStatus returns the atomic FieldStatus without subscribing.
func (f *Field[T]) PeekStatus() FieldStatus {
	if f.status == nil {
		return f.initialStatus
	}
	return f.status.Peek()
}

// Phase returns the current FieldPhase reactively.
func (f *Field[T]) Phase() FieldPhase { return f.Status().Phase }

// Error returns the current error message (or "") reactively for ui.FieldElement.Error.
func (f *Field[T]) Error() string { return f.Status().Msg }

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
	if !f.isActive() {
		return
	}
	f.touched.Set(true)
	f.blurred.Set(true)
	if f.isPendingStatus() && f.handledVersion == f.valueVersion {
		return
	}
	mode := f.currentMode()
	if mode == ValidateOnBlur || mode == ValidateOnChange {
		f.validateInternal(automatic, nil)
	}
}

// Validate runs synchronous validation immediately and flushes async validation if any.
func (f *Field[T]) Validate() FieldStatus {
	f.validateInternal(flush, nil)
	return f.PeekStatus()
}

// Reset restores value to baseline and clears status, touched, blurred, and pending async work.
func (f *Field[T]) Reset() { f.reset(f.baseline.Peek(), true) }

// ResetTo replaces the baseline and resets the field to it.
func (f *Field[T]) ResetTo(v T) {
	f.baseline.Set(v)
	f.reset(v, true)
}

func (f *Field[T]) reset(v T, notify bool) {
	changed := !f.equal(f.value.Peek(), v)
	pending := f.isPendingStatus()
	if notify {
		f.syncSignalEdit()
	}
	f.cancelPending()
	// The reset itself owns this write, including synchronous widget watches.
	f.handledVersion = f.valueVersion
	if changed {
		f.handledVersion++
	}
	f.revalidating = false
	f.value.Set(v)
	f.touched.Set(false)
	f.blurred.Set(false)
	f.setStatus(FieldStatus{})
	if !notify || f.form == nil {
		return
	}
	if pending && f.form.phase.Peek() == FormValidating {
		f.form.CancelSubmit()
	}
	if changed {
		f.form.onValueEdited()
		f.links.notify()
	}
	f.form.onFieldSettled()
}

// Rebase promotes the current value to the clean baseline so Dirty() becomes false.
func (f *Field[T]) Rebase() {
	edited := f.syncSignalEdit()
	f.rebaseToSnapshot(f.value.Peek())
	if edited {
		f.form.onFieldSettled()
	}
}

func (f *Field[T]) captureSnapshot() any {
	return f.value.Peek()
}

func (f *Field[T]) rebaseToSnapshot(raw any) {
	snap, ok := raw.(T)
	if !ok {
		return
	}
	f.baseline.Set(snap)
	if f.equal(f.value.Peek(), snap) && !f.isPendingStatus() {
		f.reset(snap, false)
	}
}

// Name returns the local name without scope or array prefixes.
func (f *Field[T]) Name() string { return f.name }

// WithName sets the field's local name (prefixed by any enclosing Scope or ArrayField).
func (f *Field[T]) WithName(name string) *Field[T] {
	if f.form != nil {
		f.form.freezeNames()
	}
	f.name = name
	return f
}

// WithValidate appends synchronous validators evaluated in order.
func (f *Field[T]) WithValidate(fns ...SyncValidator[T]) *Field[T] {
	before := len(f.syncValidators)
	for _, fn := range fns {
		if fn != nil {
			f.syncValidators = append(f.syncValidators, fn)
		}
	}
	if before != len(f.syncValidators) {
		f.rulesChanged()
	}
	return f
}

// WithAsyncValidate replaces the async rule. Mount checks wait for a view.
// With a window, fn runs in a goroutine and must only use its inputs and plain data.
func (f *Field[T]) WithAsyncValidate(fn func(ctx context.Context, val T) (string, error), debounce time.Duration) *Field[T] {
	f.asyncValidator = fn
	f.debounce = debounce
	f.rulesChanged()
	return f
}

// WithListenTo revalidates this field whenever any dependency field changes value
// (provided this field is touched, blurred, dirty, or the form was submitted).
func (f *Field[T]) WithListenTo(deps ...FieldHandle) *Field[T] {
	for _, dep := range deps {
		if dep == nil {
			continue
		}
		f.links.field = f
		dep.fieldNodeRef().dependencies().connect(&f.links)
	}
	return f
}

// WithMatch appends a synchronous equality check against other using this field's
// equality predicate and listens for changes on other. Nil or self targets are ignored.
func (f *Field[T]) WithMatch(other *Field[T], msg string) *Field[T] {
	if other == nil || other == f {
		return f
	}
	return f.WithListenTo(other).WithValidate(func(v T) string {
		if !f.equal(v, other.Peek()) {
			return msg
		}
		return ""
	})
}

// WithInitialMode overrides the initial mode. Zero inherits the form mode.
func (f *Field[T]) WithInitialMode(m ValidateMode) *Field[T] {
	old := f.effectiveInitialMode()
	f.initialMode = m
	if f.effectiveInitialMode() != old && (old == ValidateOnMount || f.effectiveInitialMode() == ValidateOnMount) {
		f.rulesChanged()
	}
	return f
}

// WithRevalidateMode overrides the revalidation mode. Zero inherits the form mode.
func (f *Field[T]) WithRevalidateMode(m ValidateMode) *Field[T] {
	f.revalidateMode = m
	return f
}

func (f *Field[T]) rulesChanged() {
	pending := f.isPendingStatus()
	f.cancelPending()
	f.setStatus(FieldStatus{})
	if f.effectiveInitialMode() == ValidateOnMount {
		f.validateInternal(mount, nil)
	}
	if pending && !f.isPendingStatus() && f.form != nil {
		f.form.onFieldSettled()
	}
}

// FullName returns the current path. Submit maps row errors using the submitted path.
func (f *Field[T]) FullName() string { return joinName(f.reg.namePrefix(), f.name) }

func (f *Field[T]) isActive() bool                      { return f.form != nil && f.reg.isScopeActive() }
func (f *Field[T]) isActiveReactive() bool              { return f.reg.isScopeActiveReactive() }
func (f *Field[T]) visitLeaves(fn func(leaf) bool) bool { return fn(f) }

func (f *Field[T]) setRootForm(fm *Form) {
	if f.form == fm {
		return
	}
	f.form = fm
	if fm == nil {
		f.invalidate()
		f.links.detach()
		return
	}
	f.links.restore()
	if f.effectiveInitialMode() == ValidateOnMount {
		f.validateInternal(mount, nil)
	}
}
func (f *Field[T]) refreshPrefix() {}

func (f *Field[T]) peekDirty() bool     { return f.PeekDirty() }
func (f *Field[T]) dirtyReactive() bool { return f.Dirty() }

func (f *Field[T]) isPendingStatus() bool {
	ph := f.PeekStatus().Phase
	return ph == FieldDebouncing || ph == FieldValidating
}

func (f *Field[T]) effectiveInitialMode() ValidateMode {
	if f.initialMode != 0 {
		return f.initialMode
	}
	if f.form != nil {
		return f.form.opts.InitialMode
	}
	return ValidateOnBlur
}

func (f *Field[T]) effectiveRevalidateMode() ValidateMode {
	if f.revalidateMode != 0 {
		return f.revalidateMode
	}
	if f.form != nil {
		return f.form.opts.RevalidateMode
	}
	return ValidateOnChange
}

func (f *Field[T]) currentMode() ValidateMode {
	st := f.PeekStatus()
	if f.revalidating || st.Phase == FieldInvalid || (f.form != nil && f.form.submitCount.Peek() > 0) {
		return f.effectiveRevalidateMode()
	}
	return f.effectiveInitialMode()
}

func (f *Field[T]) consumeEdit() bool {
	if f.form == nil || f.handledVersion == f.valueVersion {
		return false
	}
	f.handledVersion = f.valueVersion
	f.touched.Set(true)
	f.invalidate()
	f.form.onValueEdited()
	return true
}

// Reconcile widget writes before validating, without starting nested checks.
func (f *Field[T]) syncSignalEdit() bool {
	if !f.consumeEdit() {
		return false
	}
	f.links.invalidateListeners()
	return true
}

func (f *Field[T]) handleValueChanged() {
	wasPending := f.isPendingStatus()
	if !f.consumeEdit() {
		return
	}

	if f.isActive() && f.currentMode() == ValidateOnChange {
		f.validateInternal(automatic, nil)
	}
	f.links.notify()
	if f.form != nil && f.form.phase.Peek() == FormValidating && !f.isPendingStatus() {
		if wasPending && f.PeekStatus().Phase == FieldIdle {
			// Editing while awaiting async validation under OnBlur aborted this field's pending validation.
			f.form.CancelSubmit()
		} else {
			f.form.onFieldSettled()
		}
	}
}

func (f *Field[T]) onDependencyChanged() {
	if !f.isActive() {
		f.invalidate()
		return
	}
	if f.touched.Peek() || f.PeekDirty() || f.form.submitCount.Peek() > 0 {
		f.cancelPending()
		f.validateInternal(automatic, nil)
	}
}

type validationTrigger uint8

const (
	automatic validationTrigger = iota
	mount
	flush
)

func (f *Field[T]) validateInternal(trigger validationTrigger, fallback *binding) {
	if !f.isActive() {
		return
	}
	wasPending := f.isPendingStatus()
	edited := f.syncSignalEdit()
	val := f.value.Peek()
	for _, fn := range f.syncValidators {
		if msg := fn(val); msg != "" {
			f.cancelPending()
			f.revalidating = true
			f.setStatus(FieldStatus{
				Phase:  FieldInvalid,
				Source: ErrorSync,
				Msg:    msg,
			})
			if (wasPending || edited) && f.form != nil {
				f.form.onFieldSettled()
			}
			return
		}
	}

	if f.asyncValidator == nil {
		f.cancelPending()
		f.setStatus(FieldStatus{Phase: FieldValid})
		if (wasPending || edited) && f.form != nil {
			f.form.onFieldSettled()
		}
		return
	}

	if f.PeekStatus().Phase == FieldValidating && f.cancelCtx != nil {
		return
	}
	win := f.boundWindow()
	if win == nil {
		win = fallback
	}
	if win == nil && trigger == mount {
		f.setStatus(FieldStatus{})
		return
	}
	if win == nil && f.form.phase.Peek() == FormValidating {
		win = f.form.current.host
	}
	if win == nil {
		win = f.form.findBoundWindow()
	}
	f.scheduleAsync(val, trigger == flush, win)
}

func (f *Field[T]) scheduleAsync(val T, immediate bool, win *binding) {
	f.cancelPending()
	myGen := f.gen
	if win != nil {
		if win.pending == nil {
			win.pending = make(map[leaf]*Form)
		}
		win.pending[f] = f.form
		f.validationHost = win
		win.changed.Notify()
	}

	runFetch := func() {
		if f.gen != myGen {
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		f.cancelCtx = cancel
		f.setStatus(FieldStatus{Phase: FieldValidating})

		asyncFn := f.asyncValidator

		if win == nil {
			var msg string
			var err error
			var panicked any
			func() {
				defer func() {
					cancel()
					if r := recover(); r != nil {
						panicked = r
					}
				}()
				msg, err = asyncFn(ctx, val)
			}()
			if panicked != nil {
				if f.gen == myGen {
					f.cancelCtx = nil
					f.applyAsyncOutcome("", fmt.Errorf("form: async validation panic: %v", panicked))
				}
				panic(panicked)
			}
			if f.gen != myGen {
				return
			}
			f.cancelCtx = nil
			f.applyAsyncOutcome(msg, err)
			return
		}

		go func() {
			var msg string
			var err error
			func() {
				defer func() {
					if r := recover(); r != nil {
						err = fmt.Errorf("form: async validation panic: %v", r)
					}
				}()
				msg, err = asyncFn(ctx, val)
			}()
			win.Post(func() {
				if f.gen != myGen {
					return
				}
				f.cancelPending()
				f.applyAsyncOutcome(msg, err)
			})
		}()
	}

	if immediate || f.debounce <= 0 {
		runFetch()
		return
	}

	if win != nil {
		f.setStatus(FieldStatus{Phase: FieldDebouncing})
		f.cancelTimer = win.After(f.debounce, func() {
			f.cancelTimer = nil
			runFetch()
		})
		return
	}

	if f.form != nil && f.form.opts.Clock != nil {
		f.setStatus(FieldStatus{Phase: FieldDebouncing})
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
	case !f.isActive():
		f.setStatus(FieldStatus{})
	case err != nil:
		f.revalidating = true
		f.setStatus(FieldStatus{Phase: FieldInvalid, Source: ErrorTransport, Msg: err.Error()})
	case msg != "":
		f.revalidating = true
		f.setStatus(FieldStatus{Phase: FieldInvalid, Source: ErrorAsync, Msg: msg})
	default:
		f.setStatus(FieldStatus{Phase: FieldValid})
	}
	if f.form != nil {
		f.form.onFieldSettled()
	}
}

func (f *Field[T]) cancelPending() {
	f.gen++
	if f.validationHost != nil {
		host := f.validationHost
		f.validationHost = nil
		delete(host.pending, f)
		host.changed.Notify()
	}
	if f.cancelTimer != nil {
		f.cancelTimer()
		f.cancelTimer = nil
	}
	if f.cancelCtx != nil {
		f.cancelCtx()
		f.cancelCtx = nil
	}
}

func (f *Field[T]) stopPending() {
	if f.isPendingStatus() {
		f.invalidate()
	}
}

func (f *Field[T]) invalidate() {
	f.cancelPending()
	f.setStatus(FieldStatus{})
}

func (f *Field[T]) applyError(source ErrorSource, msg string) {
	f.cancelPending()
	f.revalidating = true
	f.setStatus(FieldStatus{Phase: FieldInvalid, Source: source, Msg: msg})
}

func (f *Field[T]) resetToBaseline() { f.reset(f.baseline.Peek(), false) }
func (f *Field[T]) rebaseBaseline()  { f.Rebase() }

// SetBaseline updates the field baseline without changing its value.
func (f *Field[T]) SetBaseline(v T) { f.baseline.Set(v) }
