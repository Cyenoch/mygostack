//go:build js && wasm

package persist

import (
	"context"
	"errors"
	"fmt"
	"syscall/js"

	"github.com/Cyenoch/mygostack/db"
)

type web struct {
	storage js.Value
	prefix  string
	settings
}

func openApp(appName string, s settings) (*db.Store, error) {
	name := appName + ".prefs.v1"
	if s.storeName != "preferences" {
		name = appName + "/" + s.storeName
	}
	return openWebStorage(name, s)
}

// OpenWebStorage opens a namespace in this origin's localStorage.
func OpenWebStorage(namespace string, opts ...Option) (store *db.Store, err error) {
	return openWebStorage(namespace, configure(opts))
}

func openWebStorage(namespace string, s settings) (store *db.Store, err error) {
	defer storageError(&err)
	g := js.Global()
	storage := g.Get("Reflect").Call("get", g, "localStorage")
	if storage.IsUndefined() || storage.IsNull() {
		return nil, errors.New("persist: localStorage unavailable")
	}
	return db.NewStore(&web{storage, fmt.Sprintf("%d:%s:", len(namespace), namespace), s}), nil
}
func storageError(err *error) {
	if value := recover(); value != nil {
		e, ok := value.(js.Error)
		if !ok {
			panic(value)
		}
		*err = fmt.Errorf("persist: localStorage: %w", e)
	}
}
func (w *web) Load(ctx context.Context, key string) (data []byte, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	defer storageError(&err)
	v := w.storage.Call("getItem", w.prefix+key)
	if v.IsNull() {
		return nil, nil
	}
	return []byte(v.String()), nil
}
func (w *web) Save(ctx context.Context, key string, data []byte) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	defer storageError(&err)
	w.storage.Call("setItem", w.prefix+key, string(data))
	return nil
}
func (w *web) Delete(ctx context.Context, key string) (err error) {
	if err = ctx.Err(); err != nil {
		return err
	}
	defer storageError(&err)
	w.storage.Call("removeItem", w.prefix+key)
	return nil
}
func (w *web) Watch(key string, changed func()) (stop func(), err error) {
	if w.withoutWatch {
		return func() {}, nil
	}
	g := js.Global()
	if g.Get("addEventListener").Type() != js.TypeFunction {
		return nil, errors.New("persist: storage events unavailable")
	}
	fn := js.FuncOf(func(_ js.Value, args []js.Value) any {
		event := args[0]
		k := event.Get("key")
		if event.Get("storageArea").Equal(w.storage) && (k.IsNull() || k.String() == w.prefix+key) {
			changed()
		}
		return nil
	})
	defer func() {
		if stop == nil {
			fn.Release()
		}
	}()
	defer storageError(&err)
	g.Call("addEventListener", "storage", fn)
	return func() { defer fn.Release(); g.Call("removeEventListener", "storage", fn) }, nil
}
