//go:build js && wasm

package persist_test

import (
	"strings"
	"syscall/js"
	"testing"

	"github.com/Cyenoch/mygostack/db"
	"github.com/Cyenoch/mygostack/db/persist"
	"github.com/egoist/mygo/ui"
)

func TestStorageExceptions(t *testing.T) {
	g := js.Global()
	orig := g.Get("Object").Call("getOwnPropertyDescriptor", g, "localStorage")
	if !orig.IsUndefined() && !orig.Get("configurable").Bool() {
		t.Skip("requires configurable storage")
	}
	defer func() {
		if orig.IsUndefined() {
			g.Delete("localStorage")
		} else {
			g.Get("Object").Call("defineProperty", g, "localStorage", orig)
		}
	}()
	g.Call("eval", `Object.defineProperty(globalThis, "localStorage", {configurable:true, get(){throw new Error("SecurityError")}})`)
	if _, err := persist.OpenWebStorage("prefs"); err == nil || !strings.Contains(err.Error(), "SecurityError") {
		t.Fatal(err)
	}
	g.Call("eval", `Object.defineProperty(globalThis,"localStorage",{configurable:true,value:{getItem(){return null},setItem(){throw new Error("QuotaExceededError")}}})`)
	store, err := persist.OpenWebStorage("prefs", persist.WithoutWatch())
	if err != nil {
		t.Fatal(err)
	}
	var sig *ui.Signal[int]
	w := ui.NewTester(func() { sig = db.Persist(store, "a", 0) }, 100, 100)
	sig.Set(1)
	w.Close()
	if err := store.Close(t.Context()); err == nil || !strings.Contains(err.Error(), "QuotaExceededError") {
		t.Fatal(err)
	}
	if len(w.Untracked())+len(w.OwnedWrites())+len(w.StaticEffects()) > 0 {
		t.Fatal(w.Untracked(), w.OwnedWrites(), w.StaticEffects())
	}
}

func TestStorageEventsAndCleanup(t *testing.T) {
	g := js.Global()
	if !g.Get("addEventListener").IsUndefined() {
		t.Skip("requires Node globals")
	}
	g.Call("eval", `globalThis.restoreTestStorage = (() => {
   const original = Object.getOwnPropertyDescriptor(globalThis, 'localStorage');
   const data = new Map();
   const listeners = new Set();
   Object.defineProperty(globalThis,'localStorage',{configurable:true,value:{
     getItem(key){return data.get(key) ?? null},
     setItem(key,value){data.set(key,value)},
     removeItem(key){data.delete(key)}
   }});
   globalThis.addEventListener = (name, fn) => listeners.add(fn);
   globalThis.removeEventListener = (name, fn) => listeners.delete(fn);
   globalThis.clearTestStorage = () => {
     data.clear();
     for(const fn of listeners) fn({storageArea:localStorage,key:null});
     return listeners.size;
   };
   return () => {
     if(original) Object.defineProperty(globalThis,'localStorage', original);
     else delete globalThis.localStorage;
     delete globalThis.addEventListener;
     delete globalThis.removeEventListener;
     delete globalThis.clearTestStorage;
     delete globalThis.restoreTestStorage;
   };
 })()`)
	defer g.Call("restoreTestStorage")
	store, err := persist.OpenWebStorage("prefs")
	if err != nil {
		t.Fatal(err)
	}
	var sig *ui.Signal[int]
	w := ui.NewTester(func() { sig = db.Persist(store, "key", 0) }, 100, 100)
	sig.Set(2)
	w.Frame()
	if err := store.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := g.Call("clearTestStorage").Int(); n != 1 {
		t.Fatal(n)
	}
	if err := store.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if sig.Peek() != 0 {
		t.Fatal(sig.Peek())
	}
	w.Close()
	if n := g.Call("clearTestStorage").Int(); n != 0 {
		t.Fatal(n)
	}
	if err := store.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(w.Untracked())+len(w.OwnedWrites())+len(w.StaticEffects()) > 0 {
		t.Fatal(w.Untracked(), w.OwnedWrites(), w.StaticEffects())
	}
}
