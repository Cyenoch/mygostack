package form

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type uiElementAdapter struct {
	el ui.Element
}

func (a uiElementAdapter) Valid() bool { return a.el.Valid() }
func (a uiElementAdapter) Focus()      { a.el.Focus() }
func (a uiElementAdapter) ScrollIntoView() {
	a.el.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Center})
}

// BindField attaches reactive change watching, window context capture (for c.After
// debouncing and c.Post async completion), and element focus/scroll tracking within the
// current component or ui.For row reactive.Owner.
//
// When the component or row unmounts, ui.OnCleanup automatically destroys the Watch,
// cancels pending debounce timers and async contexts, and clears the element reference.
func BindField(fb FieldBinding, ctrl ...ui.Element) {
	win := ui.Current()
	var ref elementRef
	if len(ctrl) > 0 && ctrl[0].Valid() {
		ref = uiElementAdapter{el: ctrl[0]}
	}
	if binder, ok := fb.fieldNodeRef().(interface {
		bindViewInOwner(win viewHost, ctrl elementRef)
	}); ok {
		binder.bindViewInOwner(win, ref)
	}
}

// FormField wraps ui.Field(label, content) and wires Blur, Error, and BindField(field, fe.Control())
// inside the current reactive.Owner.
func FormField(fb FieldBinding, label string, content func()) *ui.FieldElement {
	fe := ui.Field(label, content)
	fe.OnFocusLeave(fb.Blur)
	fe.Error(fb.Error)
	BindField(fb, fe.Control())
	return fe
}
