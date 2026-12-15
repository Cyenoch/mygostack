//go:build !js

package router

func syncBeforeUnload(_ bool, _ func() bool) func() {
	return nil
}
