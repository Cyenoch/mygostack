package form

import (
	"context"
	"errors"
	"fmt"

	"github.com/egoist/mygo/ui"
)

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
}

// ErrorSink receives cross-field validation errors keyed by typed FieldHandle.
type ErrorSink struct {
	errs []sinkEntry
}

type sinkEntry struct {
	node fieldNode
	msg  string
}

// Set records a validation error on field fh.
func (s *ErrorSink) Set(fh FieldHandle, msg string) {
	if fh == nil || msg == "" {
		return
	}
	s.errs = append(s.errs, sinkEntry{node: fh.fieldNodeRef(), msg: msg})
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

	submitGen    uint64
	validateGen  uint64
	settlingIdle bool
	submitCancel context.CancelFunc
	pendingFn    func(context.Context) error
	submitWin    viewHost
}

// New constructs a pure, windowless *Form.
func New(opts ...FormOptions) *Form {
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
func (f *Form) registerNode(n fieldNode)    { f.nodes = append(f.nodes, n) }

func (f *Form) visitActiveLeaves(fn func(fieldNode) bool) bool {
	for _, n := range f.nodes {
		if !n.visitActiveLeaves(fn) {
			return false
		}
	}
	return true
}

// Phase returns the current FormPhase reactively.
func (f *Form) Phase() FormPhase { return f.phase.Get() }

// PeekPhase returns the current FormPhase without subscribing.
func (f *Form) PeekPhase() FormPhase { return f.phase.Peek() }

// IsSubmitting reports whether the form is currently validating or submitting.
func (f *Form) IsSubmitting() bool {
	p := f.phase.Get()
	return p == FormValidating || p == FormSubmitting
}

// SubmitCount returns how many times Submit has been attempted reactively.
func (f *Form) SubmitCount() int { return f.submitCount.Get() }

// FormError returns the form-level banner error reactively.
func (f *Form) FormError() string { return f.formError.Get() }

// SetFormError sets a form-level error message.
func (f *Form) SetFormError(msg string) { f.formError.Set(msg) }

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
	return &Scope{
		parent:    f,
		name:      name,
		activeSig: ui.NewSignal(true),
	}
}

// Reset resets all registered fields to their baselines and returns the form to FormIdle.
func (f *Form) Reset() {
	f.CancelSubmit()
	for _, n := range f.nodes {
		n.resetToBaseline()
	}
	f.submitCount.Set(0)
	f.formError.Set("")
	f.phase.Set(FormIdle)
}

// Rebase promotes current values of all registered fields to clean baselines.
func (f *Form) Rebase() {
	for _, n := range f.nodes {
		n.rebaseBaseline()
	}
	f.formError.Set("")
}

// ApplyFieldErrors maps server validation errors (by full field name) onto active fields.
func (f *Form) ApplyFieldErrors(errs map[string]string) {
	if len(errs) == 0 {
		return
	}
	f.visitActiveLeaves(func(leaf fieldNode) bool {
		if msg, ok := errs[leaf.fullName()]; ok && msg != "" {
			leaf.applyServerError(msg)
		}
		return true
	})
}

// FocusFirstError invokes OnInvalid (if set) and scrolls+focuses the first invalid active leaf field.
func (f *Form) FocusFirstError() bool {
	focused := false
	f.visitActiveLeaves(func(leaf fieldNode) bool {
		st := leaf.statusValue()
		if st.Phase == FieldInvalid {
			if f.opts.OnInvalid != nil {
				f.opts.OnInvalid(FieldInfo{Name: leaf.fullName(), Status: st})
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
	f.validateGen++
	f.submitGen++
	if f.submitCancel != nil {
		f.submitCancel()
		f.submitCancel = nil
	}
	f.pendingFn = nil
	if p := f.phase.Peek(); p == FormValidating || p == FormSubmitting {
		f.phase.Set(FormIdle)
	}
}

func (f *Form) onFieldEdited() {
	p := f.phase.Peek()
	if p == FormSubmitted || p == FormSubmitFailed {
		f.phase.Set(FormIdle)
	}
	if p == FormSubmitting && f.opts.CancelOnEdit {
		f.CancelSubmit()
	}
}

// Submit validates all active fields (flushing any pending debounce immediately) and executes fn.
// Returns false if submission is already in progress or validation fails.
func (f *Form) Submit(fn func(ctx context.Context) error) bool {
	p := f.phase.Peek()
	if p == FormValidating || p == FormSubmitting {
		return false
	}

	f.submitCount.Set(f.submitCount.Peek() + 1)
	f.formError.Set("")

	f.visitActiveLeaves(func(leaf fieldNode) bool {
		leaf.validateSyncAndFlush(true)
		return true
	})
	f.runCrossValidators()

	anyInvalid, anyValidating, anyIdle := f.aggregateActivePhases()
	if anyValidating {
		f.validateGen++
		f.pendingFn = fn
		f.phase.Set(FormValidating)
		return true
	}
	if anyInvalid || anyIdle {
		f.phase.Set(FormIdle)
		if anyInvalid {
			f.FocusFirstError()
		}
		return false
	}
	return f.beginSubmit(fn)
}

func (f *Form) aggregateActivePhases() (anyInvalid, anyValidating, anyIdle bool) {
	f.visitActiveLeaves(func(leaf fieldNode) bool {
		switch leaf.statusValue().Phase {
		case FieldValid:
		case FieldInvalid:
			anyInvalid = true
		case FieldValidating, FieldDebouncing:
			anyValidating = true
		default:
			anyIdle = true
		}
		return true
	})
	return anyInvalid, anyValidating, anyIdle
}

func (f *Form) runCrossValidators() bool {
	if len(f.validators) == 0 {
		return true
	}
	sink := &ErrorSink{}
	for _, v := range f.validators {
		v(sink)
	}
	if len(sink.errs) == 0 {
		return true
	}
	for _, e := range sink.errs {
		if e.node != nil && e.node.isActive() {
			e.node.applyServerError(e.msg)
		}
	}
	return false
}

func (f *Form) onFieldSettled() {
	if f.phase.Peek() != FormValidating || f.settlingIdle {
		return
	}
	myValGen := f.validateGen
	anyInvalid, anyValidating, anyIdle := f.aggregateActivePhases()
	if anyValidating {
		return
	}
	if anyIdle && !anyInvalid {
		// Revalidate newly appended or unblurred idle leaves; suppress re-entrant settle
		// so a synchronous unbound async validator cannot consume pendingFn prematurely.
		completed := false
		func() {
			f.settlingIdle = true
			defer func() {
				f.settlingIdle = false
				if !completed && f.validateGen == myValGen && f.phase.Peek() == FormValidating {
					f.CancelSubmit()
				}
			}()
			f.visitActiveLeaves(func(leaf fieldNode) bool {
				if f.phase.Peek() != FormValidating || f.validateGen != myValGen {
					return false
				}
				if leaf.statusValue().Phase == FieldIdle {
					leaf.validateSyncAndFlush(true)
				}
				return true
			})
			completed = true
		}()
		if f.phase.Peek() != FormValidating || f.validateGen != myValGen {
			return
		}
		anyInvalid, anyValidating, anyIdle = f.aggregateActivePhases()
		if anyValidating {
			return
		}
	}
	if !f.runCrossValidators() {
		anyInvalid = true
	}
	if f.phase.Peek() != FormValidating || f.validateGen != myValGen {
		return
	}
	if anyInvalid || anyIdle {
		f.validateGen++
		f.pendingFn = nil
		f.phase.Set(FormIdle)
		if anyInvalid {
			f.FocusFirstError()
		}
		return
	}
	f.validateGen++
	fn := f.pendingFn
	f.pendingFn = nil
	f.beginSubmit(fn)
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
	f.formError.Set("")
}

func (f *Form) captureSubmitNameMap() map[string]fieldNode {
	var m map[string]fieldNode
	for _, n := range f.nodes {
		m = n.collectArrayNameMap(m)
	}
	return m
}

func (f *Form) beginSubmit(fn func(ctx context.Context) error) bool {
	var snaps []any
	if f.opts.AutoRebase {
		snaps = f.captureSnapshots()
	}
	if fn == nil {
		f.phase.Set(FormSubmitted)
		if f.opts.AutoRebase {
			f.rebaseToSnapshots(snaps)
		}
		return true
	}

	nameMap := f.captureSubmitNameMap()
	f.submitGen++
	myGen := f.submitGen
	ctx, cancel := context.WithCancel(context.Background())
	f.submitCancel = cancel
	f.phase.Set(FormSubmitting)

	win := f.findBoundWindow()
	if win == nil {
		settled := false
		defer func() {
			cancel()
			if f.submitGen == myGen && f.submitCancel != nil {
				f.submitCancel = nil
			}
			if !settled && f.submitGen == myGen && f.phase.Peek() == FormSubmitting {
				f.formError.Set("form: submit panicked")
				f.phase.Set(FormSubmitFailed)
			}
		}()
		err := fn(ctx)
		if f.submitGen != myGen || f.submitCancel == nil {
			settled = true
			return false
		}
		f.submitCancel = nil
		f.finishSubmit(err, snaps, nameMap)
		settled = true
		return err == nil
	}

	go func() {
		var err error
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("form: submit panic: %v", r)
				}
			}()
			err = fn(ctx)
		}()
		win.Post(func() {
			defer cancel()
			if f.submitGen != myGen || f.phase.Peek() != FormSubmitting || ctx.Err() != nil {
				return
			}
			f.submitCancel = nil
			f.finishSubmit(err, snaps, nameMap)
		})
	}()
	return true
}

func (f *Form) finishSubmit(err error, snaps []any, nameMap map[string]fieldNode) {
	if err == nil {
		f.phase.Set(FormSubmitted)
		if f.opts.AutoRebase {
			f.rebaseToSnapshots(snaps)
		}
		return
	}
	var fe FieldErrors
	if errors.As(err, &fe) {
		f.applySubmitFieldErrors(fe.FieldErrors(), nameMap)
		f.FocusFirstError()
	} else {
		f.formError.Set(err.Error())
	}
	f.phase.Set(FormSubmitFailed)
}

func (f *Form) applySubmitFieldErrors(errs map[string]string, nameMap map[string]fieldNode) {
	if len(errs) == 0 {
		return
	}
	if len(nameMap) == 0 {
		f.ApplyFieldErrors(errs)
		return
	}
	var remaining map[string]string
	for name, msg := range errs {
		if msg == "" {
			continue
		}
		if leaf, ok := nameMap[name]; ok {
			if !leaf.isDisposed() && leaf.isActive() {
				leaf.applyServerError(msg)
			}
			continue
		}
		if remaining == nil {
			remaining = make(map[string]string)
		}
		remaining[name] = msg
	}
	if len(remaining) > 0 {
		f.ApplyFieldErrors(remaining)
	}
}

func (f *Form) findBoundWindow() viewHost {
	if f.submitWin != nil {
		return f.submitWin
	}
	var win viewHost
	f.visitActiveLeaves(func(leaf fieldNode) bool {
		if fb, ok := leaf.(interface{ boundWindow() viewHost }); ok {
			if w := fb.boundWindow(); w != nil {
				win = w
				return false
			}
		}
		return true
	})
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
func (s *Scope) Scope(name string) *Scope {
	return &Scope{
		parent:    s,
		name:      name,
		activeSig: ui.NewSignal(true),
	}
}

// ActiveWhen dynamically controls whether fields in this Scope participate in validation,
// Dirty() checks, Submit, and FocusFirstError.
func (s *Scope) ActiveWhen(fn func() bool) {
	s.activeFn = fn
}

// SetActive imperatively enables or disables this Scope when no ActiveWhen predicate is set.
func (s *Scope) SetActive(on bool) {
	was := s.isScopeActive()
	s.activeSig.Set(on)
	if was && !on {
		if root := s.rootForm(); root != nil {
			root.onFieldSettled()
		}
	}
}

func (s *Scope) rootForm() *Form { return s.parent.rootForm() }

func (s *Scope) namePrefix() string {
	p := s.parent.namePrefix()
	if p == "" {
		return s.name
	}
	if s.name == "" {
		return p
	}
	return p + "." + s.name
}

func (s *Scope) isScopeActive() bool {
	if !s.parent.isScopeActive() {
		return false
	}
	if s.activeFn != nil {
		return s.activeFn()
	}
	return s.activeSig.Peek()
}

func (s *Scope) isScopeActiveReactive() bool {
	if !s.parent.isScopeActiveReactive() {
		return false
	}
	if s.activeFn != nil {
		return s.activeFn()
	}
	return s.activeSig.Get()
}

func (s *Scope) registerNode(n fieldNode) { s.parent.registerNode(n) }
