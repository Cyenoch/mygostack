//go:build js

package router

import "syscall/js"

func syncBeforeUnload(active bool) func() {
	if !active {
		return nil
	}
	fn := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) > 0 {
			args[0].Call("preventDefault")
			args[0].Set("returnValue", "")
		}
		return ""
	})
	js.Global().Call("addEventListener", "beforeunload", fn)
	return func() {
		js.Global().Call("removeEventListener", "beforeunload", fn)
		fn.Release()
	}
}
