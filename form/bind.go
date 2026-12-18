package form

import (
	"context"
	"errors"
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ErrSubmitting reports that another attempt is validating or submitting.
var ErrSubmitting = errors.New("form: submission already in progress")

type waiter struct {
	ctx  context.Context
	done chan error
}

// UseSubmit binds SubmitWith to the current component. Call it during render
// and pass the returned function to a background action. Never wait on the UI
// thread. Preparation and completion hooks run on the UI thread.
// The action returns the original error, ErrInvalid, ErrSubmitting, or a
// context error on cancellation. Unmounting cancels even a queued attempt.
func (f *Form) UseSubmit(prepare func() func(context.Context) error) func(context.Context) error {
	c := ui.Current()
	host := &binding{Context: c, root: c.Root()}
	host.watchPending()
	disposed := make(chan struct{})
	ui.OnCleanup(func() {
		close(disposed)
		if a := f.current; a != nil && a.host == host {
			f.CancelSubmit()
		}
		for field := range host.pending {
			field.stopPending()
		}
	})
	return func(ctx context.Context) error {
		select {
		case <-disposed:
			return context.Canceled
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		w := &waiter{ctx: ctx, done: make(chan error, 1)}
		a := &submission{host: host, prepare: prepare, waiter: w}
		c.Post(func() {
			select {
			case <-disposed:
			case <-ctx.Done():
			default:
				f.start(a)
			}
		})
		select {
		case err := <-w.done:
			return err
		case <-disposed:
			return context.Canceled
		case <-ctx.Done():
			c.Post(func() {
				if f.current == a {
					f.CancelSubmit()
				}
			})
			return ctx.Err()
		}
	}
}

type binding struct {
	*ui.Context
	window  *mygo.Window
	root    ui.Element
	ctrl    ui.Element
	pending map[leaf]*Form
	changed *ui.Signal[struct{}]
}

// Track exactly the scopes with work on this host, including unmounted rows
// that borrowed it. The watch lives as long as the binding, never the request.
func (b *binding) watchPending() {
	b.changed = ui.NewSignal(struct{}{}).OwnedWrite()
	ui.WatchFunc(func() bool {
		b.changed.Get()
		for field := range b.pending {
			if !field.isActiveReactive() {
				return true
			}
		}
		return false
	}, func(inactive, _ bool) {
		if !inactive {
			return
		}
		owners := make(map[*Form]struct{})
		for field, owner := range b.pending {
			if !field.isActive() {
				field.invalidate()
				owners[owner] = struct{}{}
			}
		}
		for owner := range owners {
			owner.onFieldSettled()
		}
	}, nil) // Consecutive true results can refer to different scopes in one flush.
}

// BindField watches f in the current component or row, with zero or one focus control.
func BindField(f FieldBinding, ctrl ...ui.Element) {
	if len(ctrl) > 1 {
		panic("form.BindField: expected at most one control")
	}
	c := ui.Current()
	b := &binding{Context: c, window: mygo.CurrentWindow(), root: c.Root()}
	if len(ctrl) == 1 {
		b.ctrl = ctrl[0]
	}
	f.bindViewInOwner(b)
}

func (f *Field[T]) boundWindow() *binding {
	if len(f.views) == 0 {
		return nil
	}
	return f.views[0]
}

func (f *Field[T]) focusIfBound() bool {
	for _, b := range f.views {
		if b.ctrl.Valid() {
			b.ctrl.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Center})
			b.ctrl.Focus()
			return true
		}
	}
	return false
}

func (f *Field[T]) bindViewInOwner(b *binding) {
	owner := f.form
	f.views = append(f.views, b)
	b.watchPending()
	ui.OnCleanup(func() {
		i := slices.Index(f.views, b)
		f.views = slices.Delete(f.views, i, i+1)
		// Virtualized leaves may have borrowed this view for submission.
		for field, owner := range b.pending {
			field.stopPending()
			if !field.isActive() {
				owner.onFieldSettled()
			} else if owner.phase.Peek() == FormValidating {
				owner.CancelSubmit()
			}
		}
		// The root is still valid during cleanup. Check it on a surviving surface.
		if owner != nil && b.window == nil {
			if a := owner.current; a != nil && a.host != nil && a.host.Context == b.Context {
				if next := owner.findBoundWindow(); next != nil && next.Context != b.Context {
					next.Post(owner.checkHost)
				}
			}
		}
	})
	first := true
	ui.WatchFunc(f.value.Get, func(_, _ T) {
		if first && f.form != nil {
			f.form.checkHost()
		}
		f.handleValueChanged()
		if first && f.effectiveInitialMode() == ValidateOnMount && f.PeekStatus().Phase == FieldIdle {
			f.validateInternal(mount, b)
		}
		first = false
	}, f.equal)
}

// FormField binds a field and passes its signal directly to the control builder.
func FormField[T any](f *Field[T], label string, content func(*ui.Signal[T])) *ui.FieldElement {
	fe := ui.Field(label, func() { content(f.Signal()) })
	fe.OnFocusLeave(f.Blur)
	fe.Error(f.Error)
	BindField(f, fe.Control())
	return fe
}

// PreventPop binds f.Dirty to r.PreventPop and invokes onAttempt (when non-nil)
// when the user attempts to pop the route while the form has unsaved edits.
func (f *Form) PreventPop(r *ui.Route, onAttempt func()) {
	if f == nil || r == nil {
		return
	}
	r.PreventPop(f.Dirty)
	if onAttempt != nil {
		r.OnPopAttempt(onAttempt)
	}
}
