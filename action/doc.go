// Package action shares commands, scoped shortcuts and parameter prompts among
// MyGo palettes, menus and application-defined controls.
//
// # Input observation in MyGo v1.0.0-beta.13
//
// Mount uses the root element's single ObserveInput slot for IME composition
// and pointer cancellation. When the host owns the slot, enable
// RegistryOptions.WithoutRootObserver and forward input from that observer:
//
//	r := action.NewRegistry(action.RegistryOptions{WithoutRootObserver: true})
//	ui.Current().Root().ObserveInput(func(ev ui.InputEvent) {
//		r.HandleInputEvent(ev)
//		handleAppInput(ev)
//	})
//	action.Mount(r)
//
// Overlay input stays within the overlay tree. Forward its input in the same
// way or bind the editor's composition lifetime directly. The latter also
// covers focus moving between two editable fields without a composition-end
// event, since FocusTakesText alone cannot distinguish those fields:
//
//	ui.Overlay(func() {
//		field := ui.TextInput(value)
//		action.UseComposition(r, field.Composing)
//	})
package action
