// Package action shares commands, scoped shortcuts and parameter prompts among
// MyGo palettes, menus and application-defined controls.
//
// # Shortcut conflicts
//
// Inspect all current conflicts after registration or rebinding with
// [Registry.Conflicts].
//
//	for _, c := range r.Conflicts() {
//		report(c)
//	}
//
// At runtime, the registry compares distinct actions that share a scope,
// using the current platform's shortcuts. The cmd/mygostackgen checker also
// treats global as overlapping every scope and checks both Mod mappings
// (Cmd on macOS and Ctrl elsewhere).
//
// # Typed prompt parameters
//
// Store stable IDs in [PromptChoice.Value]. Use a pure application function
// parseID(string) (ID, error) in both Validate and Run. Parse each invocation
// independently and resolve mutable data from its ID at execution time.
//
//	r.Register(action.Spec{
//		ID: "open",
//		Params: &action.ParamSpec{
//			Choices: documentChoices,
//			Validate: func(input string) string {
//				if _, err := parseID(input); err != nil {
//					return err.Error()
//				}
//				return ""
//			},
//		},
//		Run: func(ctx action.ExecContext) {
//			id, err := parseID(ctx.Param)
//			if err != nil {
//				showError(err)
//				return
//			}
//			openDocumentByID(id)
//		},
//	})
//
// [Registry.SubmitPrompt] keeps validation errors visible in the prompt.
// [Registry.InvokeWithParam] applies the same checks and returns false on rejection.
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
