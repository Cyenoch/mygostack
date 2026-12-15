package form

import (
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type binding struct {
	*ui.Context
	window  *mygo.Window
	root    ui.Element
	ctrl    ui.Element
	pending map[leaf]*Form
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
	ui.OnCleanup(func() {
		i := slices.Index(f.views, b)
		f.views = slices.Delete(f.views, i, i+1)
		// Virtualized leaves may have borrowed this view for submission.
		for field, owner := range b.pending {
			field.stopPending()
			if owner.phase.Peek() == FormValidating {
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
