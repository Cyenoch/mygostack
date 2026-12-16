package db

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestUseStatusOutOfOrderDeliveryAndDetach(t *testing.T) {
	s := NewStore(nil)
	var reader ui.Reader[Status]
	w := ui.NewTester(func() { reader = UseStatus(s, "k") }, 100, 100)
	e := s.entries["k"]
	// Hold back the first dispatch after it releases the entry lock.
	posted := make(chan struct{})
	go func() {
		defer close(posted)
		e.mu.Lock()
		e.transition(Ready, nil)
		first := e.posts
		e.posts = nil
		e.mu.Unlock()
		e.mu.Lock()
		e.transition(Blocked, ErrConflict)
		e.unlockAndPost()
		for _, post := range first {
			post()
		}
	}()
	<-posted
	w.Frame()
	if got := reader.Peek(); got.State != Blocked || got.Err == nil {
		t.Fatal(got)
	}
	w.Close()
	if len(e.observers) != 0 || len(s.entries) != 0 {
		t.Fatal("disposed status reader retained by store")
	}
	if len(w.Untracked())+len(w.OwnedWrites())+len(w.StaticEffects()) != 0 {
		t.Fatal(w.Untracked(), w.OwnedWrites(), w.StaticEffects())
	}
}
