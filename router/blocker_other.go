//go:build !js

package router

func syncBeforeUnload(_ bool) func() {
	return nil
}
