package form

import (
	"context"
	"errors"
	"fmt"

	"github.com/egoist/mygo/ui"
)

// ErrInvalid reports that local validation prevented submission.
var ErrInvalid = errors.New("form: validation failed")

// FormOptions configures form-wide validation and submission behavior.
type FormOptions struct {
	InitialMode    ValidateMode
	RevalidateMode ValidateMode
	// CancelOnEdit cancels an in-flight FormSubmitting request when the user edits a field.
	// Defaults to false to protect non-idempotent POST requests.
	CancelOnEdit bool
	// AutoRebase automatically promotes submitted values to the clean baseline on nil Submit return.
	AutoRebase bool
	// Clock optionally supplies a virtual timer clock for headless debounce tests.
	Clock TimerClock
	// OnInvalid is invoked before FocusFirstError when validation fails on Submit.
	OnInvalid func(first FieldInfo)
	// OnSubmitted runs after successful submission (including validation only)
	// and any automatic rebase, on the UI thread or inline when headless.
	OnSubmitted func()
	// OnSubmitError runs on the same thread with ErrInvalid or the original
	// submission error. Reentry and canceled attempts invoke neither hook.
	OnSubmitError func(error)
}

// ErrorSink receives cross-field validation errors keyed by typed FieldHandle.
type ErrorSink struct {
	errs map[leaf]string
}

// Set records the first cross-field error for an active field of this form.
func (s *ErrorSink) Set(fh FieldHandle, msg string) {
	if fh == nil || msg == "" {
		return
	}
	n := fh.fieldNodeRef()
	if s.errs[n] == "" {
		s.errs[n] = msg
	}
}

// Form coordinates validation, submission lifecycle, dirty tracking, and scoped sub-forms
// without requiring any window or reactive Owner at construction time.
type Form struct {
	opts        FormOptions
	phase       *ui.Signal[FormPhase]
	submitCount *ui.Signal[int]
	formError   *ui.Signal[string]

	nodes      []fieldNode
	validators []func(*ErrorSink)

	current      *submission
	dynamicPaths bool
	settling     bool
	submitBanner bool
}

// The attempt identity guards every asynchronous completion, including host teardown.
type submission struct {
	host    *binding
	waiter  *waiter
	fn      func(context.Context) error
	prepare func() func(context.Context) error
	snaps   []any
	names   map[leaf]string
	cancel  context.CancelFunc
	off     func()
}

// New creates a windowless form with zero or one options value.
func New(opts ...FormOptions) *Form {
	if len(opts) > 1 {
		panic("form.New: expected at most one options value")
	}
	var cfg FormOptions
	if len(opts) > 0 {
		cfg = opts[0]
	}
	if cfg.InitialMode == validateModeUnset {
		cfg.InitialMode = ValidateOnBlur
	}
	if cfg.RevalidateMode == validateModeUnset {
		cfg.RevalidateMode = ValidateOnChange
	}
	return &Form{
		opts:        cfg,
		phase:       ui.NewSignal(FormIdle),
		submitCount: ui.NewSignal(0),
		formError:   ui.NewSignal(""),
	}
}

func (f *Form) rootForm() *Form             { return f }
func (f *Form) namePrefix() string          { return "" }
func (f *Form) isScopeActive() bool         { return true }
func (f *Form) isScopeActiveReactive() bool { return true }
func (f *Form) registerNode(n fieldNode) {
	f.freezeNames()
	f.nodes = append(f.nodes, n)
}

func (f *Form) visitLeaves(fn func(leaf) bool) bool {
	for _, n := range f.nodes {
		if !n.visitLeaves(fn) {
			return false
		}
	}
	return true
}

func (f *Form) visitActiveLeaves(fn func(leaf) bool) bool {
	return f.visitLeaves(func(n leaf) bool { return !n.isActive() || fn(n) })
}

// Phase returns the current FormPhase reactively.
func (f *Form) Phase() FormPhase { return f.phase.Get() }

// PeekPhase returns the current FormPhase without subscribing.
func (f *Form) PeekPhase() FormPhase { return f.phase.Peek() }

// IsSubmitting reports whether the form is currently validating or submitting.
func (f *Form) IsSubmitting() bool {
	p := f.Phase()
	return p == FormValidating || p == FormSubmitting
}

// SubmitCount returns how many times Submit has been attempted reactively.
func (f *Form) SubmitCount() int { return f.submitCount.Get() }

// FormError returns the form-level banner error reactively.
func (f *Form) FormError() string { return f.formError.Get() }

// SetFormError sets a form-level error message.
func (f *Form) SetFormError(msg string) { f.submitBanner = false; f.formError.Set(msg) }

func (f *Form) failSubmit(msg string) {
	f.submitBanner = true
	f.formError.Set(msg)
	f.phase.Set(FormSubmitFailed)
}

// Dirty computes whether any active field or array differs from its baseline reactively.
func (f *Form) Dirty() bool {
	dirty := false
	for _, n := range f.nodes {
		if n.isActiveReactive() && n.dirtyReactive() {
			dirty = true
		}
	}
	return dirty
}

// PeekDirty reports whether any active field or array differs from its baseline without subscribing.
func (f *Form) PeekDirty() bool {
	for _, n := range f.nodes {
		if n.isActive() && n.peekDirty() {
			return true
		}
	}
	return false
}

// AddValidator registers a form-wide cross-field validation function.
func (f *Form) AddValidator(fn func(errs *ErrorSink)) {
	if fn != nil {
		f.validators = append(f.validators, fn)
	}
}

// Scope creates a named sub-form namespace (e.g. "shipping").
func (f *Form) Scope(name string) *Scope {
	return newScope(f, name)
}

// Reset resets all registered fields to their baselines and returns the form to FormIdle.
func (f *Form) Reset() {
	f.CancelSubmit()
	for _, n := range f.nodes {
		n.resetToBaseline()
	}
	f.submitCount.Set(0)
	f.SetFormError("")
	f.phase.Set(FormIdle)
}

// Rebase promotes current values of all registered fields to clean baselines.
func (f *Form) Rebase() {
	f.syncSignalEdits()
	for _, n := range f.nodes {
		n.rebaseBaseline()
	}
	f.SetFormError("")
	f.onFieldSettled()
}

// ApplyFieldErrors maps server validation errors (by full field name) onto active fields.
func (f *Form) ApplyFieldErrors(errs map[string]string) {
	if f.applyFieldErrors(errs, nil) {
		f.onFieldSettled()
	}
}

func (f *Form) applyFieldErrors(errs map[string]string, submitted map[leaf]string) bool {
	hit := false
	f.visitActiveLeaves(func(n leaf) bool {
		var name string
		if submitted == nil {
			name = n.FullName()
		} else {
			name = submitted[n]
		}
		if msg := errs[name]; name != "" && msg != "" {
			n.applyError(ErrorServer, msg)
			hit = true
		}
		return true
	})
	return hit
}

// FocusFirstError invokes OnInvalid (if set) and scrolls+focuses the first invalid active leaf field.
func (f *Form) FocusFirstError() bool {
	focused := false
	f.visitActiveLeaves(func(leaf leaf) bool {
		st := leaf.PeekStatus()
		if st.Phase == FieldInvalid {
			if f.opts.OnInvalid != nil {
				f.opts.OnInvalid(FieldInfo{Name: leaf.FullName(), Status: st})
			}
			focused = leaf.focusIfBound()
			return false
		}
		return true
	})
	return focused
}

// CancelSubmit cancels any in-progress validation wait or submission context and returns to FormIdle.
func (f *Form) CancelSubmit() {
	if a := f.current; a != nil {
		stopChecks := a.waiter != nil && f.PeekPhase() == FormValidating
		f.release()
		f.phase.Set(FormIdle)
		if stopChecks && f.current == nil {
			f.visitLeaves(func(n leaf) bool {
				n.stopPending()
				return f.current == nil
			})
		}
		a.notify(context.Canceled)
	}
}

func (a *submission) notify(err error) {
	if a.waiter != nil {
		if cause := a.waiter.ctx.Err(); cause != nil {
			err = cause
		}
		a.waiter.done <- err
	}
}

func (f *Form) release() {
	a := f.current
	f.current = nil
	if a.off != nil {
		a.off()
	}
	if a.cancel != nil {
		a.cancel()
	}
}

func (f *Form) onValueEdited() {
	if f.phase.Peek() == FormValidating && f.current.fn != nil {
		f.CancelSubmit()
	}
	f.onFieldEdited()
}

func (f *Form) onFieldEdited() {
	p := f.PeekPhase()
	if f.submitBanner {
		f.SetFormError("")
	}
	if p == FormSubmitted || p == FormSubmitFailed {
		f.phase.Set(FormIdle)
	}
	if p == FormSubmitting && f.opts.CancelOnEdit {
		f.CancelSubmit()
	}
}

// Submit validates active fields, flushing debounce timers. A nil fn validates only.
// It returns false for reentry or immediate failure. While validation is pending
// or a window runs fn in the background, true means accepted. Check Phase for the result.
// A non-nil fn uses the snapshot taken at entry. Editing a field while validation
// waits cancels this attempt. Row changes still allow completion. Use SubmitWith
// to build a payload from the final set of validated rows.
// The background callback can start before Submit returns. Capture plain values,
// return errors, and never access UI signals from that goroutine.
// Without a window, fn runs inline and Submit reports its success. Headless async
// validators also run inline. Clock can delay automatic checks, otherwise debounce is skipped.
func (f *Form) Submit(fn func(context.Context) error) bool {
	return f.start(&submission{fn: fn})
}

// SubmitWith runs prepare on the UI thread once active fields pass validation.
// Read plain values there and return the callback that sends them. Keep prepare
// read-only. The return value and execution rules for the callback match Submit.
func (f *Form) SubmitWith(prepare func() func(context.Context) error) bool {
	return f.start(&submission{prepare: prepare})
}

func (f *Form) start(a *submission) bool {
	f.checkHost()
	if prev := f.current; prev != nil && prev.waiter != nil && prev.waiter.ctx.Err() != nil {
		f.CancelSubmit()
	}
	p := f.PeekPhase()
	if p == FormValidating || p == FormSubmitting {
		a.notify(ErrSubmitting)
		return false
	}
	f.syncSignalEdits()
	if a.host == nil {
		a.host = f.findBoundWindow()
	}
	if a.fn != nil {
		f.snapshot(a)
	}
	f.current = a
	if a.host != nil && a.host.window != nil {
		a.off = a.host.window.OnClosed(func() {
			if f.current == a {
				f.hostClosed()
			}
		})
	}
	f.phase.Set(FormValidating)
	f.submitCount.Set(f.submitCount.Peek() + 1)
	f.SetFormError("")
	return f.settle(true)
}

func (f *Form) syncSignalEdits() {
	f.visitLeaves(func(n leaf) bool {
		n.syncSignalEdit()
		return true
	})
}

func (f *Form) onFieldSettled() {
	if f.phase.Peek() == FormValidating && !f.settling {
		f.settle(false)
	}
}

func (f *Form) settle(initial bool) bool {
	f.checkHost()
	a := f.current
	if a == nil {
		return false
	}
	if a.waiter != nil && a.waiter.ctx.Err() != nil {
		f.CancelSubmit()
		return false
	}
	f.settling = true
	defer func() {
		f.settling = false
		if r := recover(); r != nil {
			if a == f.current && f.phase.Peek() == FormValidating {
				f.CancelSubmit()
			}
			panic(r)
		}
	}()
	invalid, pending, idle := false, false, false
	inspect := func(n leaf) bool {
		switch n.PeekStatus().Phase {
		case FieldIdle:
			idle = true
		case FieldValidating, FieldDebouncing:
			pending = true
		case FieldInvalid:
			invalid = true
		}
		return true
	}
	if !initial {
		f.syncSignalEdits()
		if a != f.current {
			return false
		}
		f.visitActiveLeaves(inspect)
	}
	if initial || (idle && !pending && !invalid) {
		f.visitActiveLeaves(func(n leaf) bool {
			if initial || n.PeekStatus().Phase == FieldIdle {
				n.validateInternal(flush, a.host)
			}
			return a == f.current
		})
		if a != f.current {
			return false
		}
		idle = false
		f.visitActiveLeaves(inspect)
	}
	if a != f.current {
		return false
	}
	if !invalid && pending {
		return true
	}
	if !invalid && !idle && len(f.validators) > 0 {
		sink := &ErrorSink{errs: make(map[leaf]string)}
		for _, validate := range f.validators {
			validate(sink)
		}
		if a != f.current {
			return false
		}
		f.visitActiveLeaves(func(n leaf) bool {
			if msg := sink.errs[n]; msg != "" {
				n.applyError(ErrorCross, msg)
				invalid = true
			}
			return true
		})
	}
	if invalid {
		f.release()
		f.phase.Set(FormIdle)
		f.FocusFirstError()
		f.complete(a, ErrInvalid)
		return false
	}
	if idle {
		f.CancelSubmit()
		return false
	}
	if a.fn == nil {
		if a.prepare != nil {
			fn := a.prepare()
			if f.current != a {
				return false
			}
			a.fn = fn
		}
		f.snapshot(a)
	}
	return f.beginSubmit(a)
}

func (f *Form) captureSnapshots() []any {
	snaps := make([]any, len(f.nodes))
	for i, n := range f.nodes {
		if n.isActive() {
			snaps[i] = n.captureSnapshot()
		}
	}
	return snaps
}

func (f *Form) rebaseToSnapshots(snaps []any) {
	for i, n := range f.nodes {
		if i < len(snaps) && snaps[i] != nil {
			n.rebaseToSnapshot(snaps[i])
		}
	}
	f.SetFormError("")
}

func (f *Form) snapshot(a *submission) {
	if f.opts.AutoRebase {
		a.snaps = f.captureSnapshots()
	}
	if f.dynamicPaths && a.fn != nil {
		f.captureNames(a)
	}
}

// Static fields can use live paths until the first change to names or membership.
func (f *Form) freezeNames() {
	if a := f.current; a != nil && a.fn != nil && a.names == nil {
		f.captureNames(a)
	}
}

func (f *Form) captureNames(a *submission) {
	a.names = make(map[leaf]string, len(f.nodes))
	f.visitActiveLeaves(func(n leaf) bool {
		if name := n.FullName(); name != "" {
			a.names[n] = name
		}
		return true
	})
}

func (f *Form) beginSubmit(a *submission) bool {
	if a.fn == nil {
		f.finishSubmit(a, nil)
		return true
	}
	parent := context.Background()
	if a.waiter != nil {
		parent = a.waiter.ctx
	}
	ctx, cancel := context.WithCancel(parent)
	a.cancel = cancel
	f.phase.Set(FormSubmitting)
	if f.current != a {
		return false
	}
	if a.host == nil {
		defer func() {
			if f.current == a {
				f.finishSubmit(a, errors.New("form: submit panicked"))
			}
		}()
		err := a.fn(ctx)
		if f.current != a {
			return false
		}
		f.finishSubmit(a, err)
		return err == nil
	}
	go func() {
		var err error
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("form: submit panic: %v", r)
			}
			a.host.Post(func() {
				if f.current == a {
					f.finishSubmit(a, err)
				}
			})
		}()
		err = a.fn(ctx)
	}()
	return true
}

// HostClosed releases an embedded host after its surface closes. Native windows
// report this automatically. Call on the UI thread with the captured context.
func (f *Form) HostClosed(host *ui.Context) {
	if a := f.current; a != nil && a.host != nil && a.host.Context == host {
		f.hostClosed()
	}
}

func (f *Form) checkHost() {
	if a := f.current; a != nil && a.host != nil && !a.host.root.Valid() {
		f.hostClosed()
	}
}

func (f *Form) hostClosed() {
	if f.phase.Peek() == FormValidating || f.current.waiter != nil {
		f.CancelSubmit()
		return
	}
	f.finishSubmit(f.current, errors.New("form: host window closed, submission outcome unknown"))
}

func (f *Form) finishSubmit(a *submission, err error) {
	if a.waiter != nil && a.waiter.ctx.Err() != nil {
		f.CancelSubmit()
		return
	}
	f.release()
	if err == nil {
		if f.opts.AutoRebase {
			f.rebaseToSnapshots(a.snaps)
		}
		f.phase.Set(FormSubmitted)
		f.complete(a, nil)
		return
	}
	var fe FieldErrors
	if errors.As(err, &fe) && f.applyFieldErrors(fe.FieldErrors(), a.names) {
		f.phase.Set(FormSubmitFailed)
		f.FocusFirstError()
	} else {
		f.failSubmit(err.Error())
	}
	f.complete(a, err)
}

func (f *Form) complete(a *submission, err error) {
	defer a.notify(err)
	if err != nil {
		if f.opts.OnSubmitError != nil {
			f.opts.OnSubmitError(err)
		}
	} else if f.opts.OnSubmitted != nil {
		f.opts.OnSubmitted()
	}
}

func (f *Form) findBoundWindow() *binding {
	var win *binding
	f.visitLeaves(func(n leaf) bool { win = n.boundWindow(); return win == nil })
	return win
}

// Scope provides a named namespace and optional dynamic activation gate for sub-forms.
type Scope struct {
	parent    Registrar
	name      string
	activeSig *ui.Signal[bool]
	activeFn  func() bool
}

// Scope creates a nested child Scope under this Scope.
func (s *Scope) Scope(name string) *Scope { return newScope(s, name) }

func newScope(parent Registrar, name string) *Scope {
	return &Scope{
		parent:    parent,
		name:      name,
		activeSig: ui.NewSignal(true).OwnedWrite(),
	}
}

// ActiveWhen dynamically controls whether fields in this Scope participate in validation,
// Dirty, Submit, and FocusFirstError. Read signals reactively in fn so a bound
// validation host cancels pending checks as soon as the scope becomes inactive.
// Plain Go values are sampled only when read. Use SetActive for imperative changes.
func (s *Scope) ActiveWhen(fn func() bool) {
	root := s.rootForm()
	root.freezeNames()
	if fn != nil {
		root.dynamicPaths = true
	}
	s.activeFn = fn
	s.activeSig.Notify()
}

// SetActive imperatively enables or disables this Scope when no ActiveWhen predicate is set.
func (s *Scope) SetActive(on bool) {
	s.rootForm().freezeNames()
	was := s.isScopeActive()
	s.activeSig.Set(on)
	if was && !on {
		if root := s.rootForm(); root != nil {
			root.visitLeaves(func(n leaf) bool {
				if !n.isActive() {
					n.invalidate()
				}
				return true
			})
			root.onFieldSettled()
		}
	}
}

func (s *Scope) rootForm() *Form { return s.parent.rootForm() }

func (s *Scope) namePrefix() string {
	return joinName(s.parent.namePrefix(), s.name)
}

func joinName(prefix, name string) string {
	if prefix == "" {
		return name
	}
	if name == "" {
		return prefix
	}
	return prefix + "." + name
}

func (s *Scope) isScopeActive() bool {
	if !s.parent.isScopeActive() {
		return false
	}
	if s.activeFn != nil {
		return ui.Untrack(s.activeFn)
	}
	return s.activeSig.Peek()
}

func (s *Scope) isScopeActiveReactive() bool {
	if !s.parent.isScopeActiveReactive() {
		return false
	}
	on := s.activeSig.Get()
	if s.activeFn != nil {
		return s.activeFn()
	}
	return on
}

func (s *Scope) registerNode(n fieldNode) { s.parent.registerNode(n) }
