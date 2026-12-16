package db_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Cyenoch/mygostack/db"
	"github.com/Cyenoch/mygostack/db/persist"
	"github.com/egoist/mygo/ui"
)

func TestPersistDebounceAndCleanup(t *testing.T) {
	ctx := t.Context()
	b := persist.NewMemory()
	s := db.NewStore(b)
	var a, c *ui.Signal[string]
	w := ui.NewTester(func() {
		a = db.Persist(s, "theme", "light", db.Debounce(time.Second))
		c = db.Persist(s, "theme", "light")
	}, 100, 100)
	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if data, err := b.Load(ctx, "theme"); err != nil || data != nil {
		t.Fatal(data, err)
	}
	a.Set("dark")
	w.Frame()
	if st := s.Status("theme"); st.State != db.Dirty {
		t.Fatal(st)
	}
	w.Advance(time.Second)
	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if c.Peek() != "dark" {
		t.Fatal(c.Peek())
	}
	a.Set("final")
	w.Close()
	checkUI(t, w)
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
	s = db.NewStore(b)
	w = ui.NewTester(func() { a = db.Persist(s, "theme", "light") }, 100, 100)
	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if a.Peek() != "final" {
		t.Fatal(a.Peek())
	}
	checkUI(t, w)
	w.Close()
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestBlockedPreservesOriginalUntilReset(t *testing.T) {
	ctx := t.Context()
	b := persist.NewMemory()
	bad := []byte(`{"schema":1,"payload":"eA==","checksum":"broken"}`)
	if err := b.Save(ctx, "theme", bad); err != nil {
		t.Fatal(err)
	}
	s := db.NewStore(b)
	var a *ui.Signal[string]
	w := ui.NewTester(func() { a = db.Persist(s, "theme", "light") }, 100, 100)
	a.Set("edit")
	w.Frame()
	if err := s.Flush(ctx); err == nil || s.Status("theme").State != db.Blocked {
		t.Fatal(err, s.Status("theme"))
	}
	if got, err := b.Load(ctx, "theme"); err != nil || !bytes.Equal(got, bad) {
		t.Fatal(got, err)
	}
	if err := s.Reset(ctx, "theme"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if a.Peek() != "light" {
		t.Fatal(a.Peek())
	}
	a.Set("repaired")
	w.Frame()
	w.Close()
	if err := s.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

type brokenBackend struct {
	db.Backend
	failure error
}

func (b *brokenBackend) Save(ctx context.Context, key string, data []byte) error {
	if b.failure != nil {
		return b.failure
	}
	return b.Backend.Save(ctx, key, data)
}
func TestRetryFailedWrite(t *testing.T) {
	b := &brokenBackend{persist.NewMemory(), errors.New("quota")}
	s := db.NewStore(b)
	var a *ui.Signal[int]
	w := ui.NewTester(func() { a = db.Persist(s, "count", 0) }, 100, 100)
	a.Set(42)
	w.Close()
	if err := s.Flush(t.Context()); !errors.Is(err, b.failure) || s.Status("count").State != db.Failed {
		t.Fatal(err, s.Status("count"))
	}
	b.failure = nil
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if data, err := b.Load(t.Context(), "count"); err != nil || data == nil {
		t.Fatal(data, err)
	}
}

func TestMigrateThenDowngrade(t *testing.T) {
	b := persist.NewMemory()
	bind := func(opts ...db.Option) (*db.Store, *ui.Tester, *ui.Signal[int]) {
		s := db.NewStore(b)
		var n *ui.Signal[int]
		w := ui.NewTester(func() { n = db.Persist(s, "n", 0, opts...) }, 100, 100)
		return s, w, n
	}
	s, w, n := bind()
	n.Set(1)
	w.Close()
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	s, w, n = bind(db.Migrate(3, func(from int, p []byte) ([]byte, error) {
		p[0]++
		return p, nil
	}))
	if err := s.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if n.Peek() != 3 || s.Status("n").Revision != 2 {
		t.Fatal(n.Peek(), s.Status("n"))
	}
	checkUI(t, w)
	w.Close()
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	before, err := b.Load(t.Context(), "n")
	if err != nil {
		t.Fatal(err)
	}
	s, w, n = bind()
	n.Set(99)
	w.Close()
	if err := s.Close(t.Context()); err == nil || s.Status("n").State != db.Blocked {
		t.Fatal(err, s.Status("n"))
	}
	after, err := b.Load(t.Context(), "n")
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal(err, after)
	}
}

func TestStoreReceivesExternalChangesWithoutEcho(t *testing.T) {
	b := persist.NewMemory()
	a, c := db.NewStore(b), db.NewStore(b)
	var x, y *ui.Signal[[]int]
	w := ui.NewTester(func() {
		x = db.Persist(a, "list", []int{1})
		y = db.Persist(c, "list", []int{1})
	}, 100, 100)
	if err := c.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	x.Set([]int{2})
	w.Frame()
	for _, s := range []*db.Store{a, c, a, c} {
		if err := s.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		w.Frame()
	}
	if y.Peek()[0] != 2 || c.Status("list").Revision != 1 {
		t.Fatal(y.Peek(), c.Status("list"))
	}
	if err := b.Delete(t.Context(), "list"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*db.Store{a, c} {
		if err := s.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	w.Frame()
	if x.Peek()[0] != 1 || y.Peek()[0] != 1 {
		t.Fatal(x.Peek(), y.Peek())
	}
	checkUI(t, w)
	w.Close()
	for _, s := range []*db.Store{a, c} {
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

type gatedLoad struct {
	db.Backend
	gate chan struct{}
}

func (b *gatedLoad) Load(ctx context.Context, key string) ([]byte, error) {
	<-b.gate
	return b.Backend.Load(ctx, key)
}
func TestEditDuringLoadSurvivesTimeout(t *testing.T) {
	b := &gatedLoad{persist.NewMemory(), make(chan struct{})}
	s := db.NewStore(b)
	var n *ui.Signal[int]
	w := ui.NewTester(func() { n = db.Persist(s, "n", 0) }, 100, 100)
	n.Set(7)
	w.Frame()
	w.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Flush(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(b.gate)
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	s = db.NewStore(b)
	w = ui.NewTester(func() { n = db.Persist(s, "n", 0) }, 100, 100)
	if err := s.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	checkUI(t, w)
	if n.Peek() != 7 {
		t.Fatal(n.Peek())
	}
	w.Close()
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func requirePanic(t *testing.T, fn func(), parts ...string) {
	t.Helper()
	defer func() {
		p := recover()
		if p == nil {
			t.Fatalf("expected panic containing %q", parts)
		}
		for _, part := range parts {
			if !strings.Contains(fmt.Sprint(p), part) {
				t.Fatalf("panic %q missing %q", p, part)
			}
		}
	}()
	fn()
}

func TestPersistIncompleteCodec(t *testing.T) {
	requirePanic(t, func() { db.Codec(func(string) ([]byte, error) { return nil, nil }, nil) }, "codec")
	requirePanic(t, func() { db.Equal(strings.EqualFold).Codec(nil, func([]byte) (string, error) { return "", nil }) }, "codec")
}

func TestPersistPreferenceChains(t *testing.T) {
	encode := func(s string) ([]byte, error) { return []byte(s), nil }
	decode := func(p []byte) (string, error) { return string(p), nil }
	b := persist.NewMemory()
	for i, pref := range []db.Preference[string]{
		db.Codec(encode, decode).Equal(strings.EqualFold),
		db.Equal(strings.EqualFold).Codec(encode, decode),
	} {
		s := db.NewStore(b)
		var value *ui.Signal[string]
		w := ui.NewTester(func() {
			value = pref.Persist(s, "theme", "light", db.Debounce(time.Hour))
		}, 100, 100)
		if err := s.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		w.Frame()
		if i == 0 {
			value.Set("dark")
		}
		value.Set("DARK")
		if value.Peek() != "dark" {
			t.Fatal(value.Peek())
		}
		w.Close()
		checkUI(t, w)
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInvalidCodecOutputPreservesLastGoodValue(t *testing.T) {
	b := persist.NewMemory()
	s := db.NewStore(b)
	invalid := errors.New("unexpected payload")
	codec := db.Codec(func(s string) ([]byte, error) { return []byte(s), nil }, func(v []byte) (string, error) {
		if string(v) == "invalid" {
			return "", invalid
		}
		return string(v), nil
	})
	var sig *ui.Signal[string]
	w := ui.NewTester(func() { sig = codec.Persist(s, "key", "fallback") }, 100, 100)
	sig.Set("valid")
	w.Frame()
	if err := s.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	before, err := b.Load(t.Context(), "key")
	if err != nil {
		t.Fatal(err)
	}
	sig.Set("invalid")
	w.Close()
	if err := s.Close(t.Context()); !errors.Is(err, invalid) {
		t.Fatal(err)
	}
	after, err := b.Load(t.Context(), "key")
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal(err, after)
	}
}

func TestContinuousEditsHaveBoundedDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := persist.OpenMemory()
		var sig *ui.Signal[int]
		w := ui.NewTester(func() { sig = db.Persist(s, "n", 0, db.Debounce(time.Second)) }, 100, 100)
		synctest.Wait()
		for i := 1; i <= 10; i++ {
			sig.Set(i)
			w.Frame()
			w.Advance(500 * time.Millisecond)
		}
		synctest.Wait()
		if st := s.Status("n"); st.Revision == 0 {
			t.Fatal(st)
		}
		w.Close()
		checkUI(t, w)
		if err := s.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestResetProtectsExternalRepair(t *testing.T) {
	b := persist.NewMemory()
	ctx := t.Context()
	if err := b.Save(ctx, "k", []byte("bad")); err != nil {
		t.Fatal(err)
	}
	s := db.NewStore(b)
	w := ui.NewTester(func() { db.Persist(s, "k", 0) }, 100, 100)
	if err := s.Flush(ctx); err == nil {
		t.Fatal("corrupt record accepted")
	}
	if err := b.Save(ctx, "k", []byte("replacement")); err != nil {
		t.Fatal(err)
	}
	if err := s.Reset(ctx, "k"); !errors.Is(err, db.ErrConflict) {
		t.Fatal(err)
	}
	got, err := b.Load(ctx, "k")
	if err != nil || string(got) != "replacement" {
		t.Fatal(err, string(got))
	}
	checkUI(t, w)
	w.Close()
	if err := s.Close(ctx); err == nil {
		t.Fatal("corrupt record accepted")
	}
}

func TestResetPicksUpReplacementDuringDelete(t *testing.T) {
	ctx := t.Context()
	b := persist.NewMemory()
	s := db.NewStore(b)
	var value *ui.Signal[int]
	w := ui.NewTester(func() { value = db.Persist(s, "count", 0) }, 100, 100)
	defer w.Close()
	value.Set(42)
	w.Frame()
	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	valid, err := b.Load(ctx, "count")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Save(ctx, "count", []byte("corrupt")); err != nil {
		t.Fatal(err)
	}
	if err := s.Flush(ctx); err == nil || s.Status("count").State != db.Blocked {
		t.Fatal(err, s.Status("count"))
	}
	value.Set(7)
	w.Frame()
	stop, err := b.Watch("count", func() {
		if data, err := b.Load(ctx, "count"); err != nil {
			t.Error(err)
		} else if data == nil {
			if err := b.Save(ctx, "count", valid); err != nil {
				t.Error(err)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := s.Reset(ctx, "count"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if value.Peek() != 42 || s.Status("count").Revision != 1 {
		t.Fatal(value.Peek(), s.Status("count"))
	}
	checkUI(t, w)
}

type gatedDelete struct {
	db.Backend
	entered, release chan struct{}
}

func (b *gatedDelete) Delete(ctx context.Context, key string) error {
	close(b.entered)
	<-b.release
	return b.Backend.Delete(ctx, key)
}

func TestFlushAndCloseRespectDeadlineDuringReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &gatedDelete{persist.NewMemory(), make(chan struct{}), make(chan struct{})}
		ctx := t.Context()
		if err := b.Save(ctx, "key", []byte("corrupt")); err != nil {
			t.Fatal(err)
		}
		s := db.NewStore(b)
		w := ui.NewTester(func() { db.Persist(s, "key", 0) }, 100, 100)
		if err := s.Flush(ctx); err == nil {
			t.Fatal("corrupt record accepted")
		}
		checkUI(t, w)
		w.Close()
		reset := make(chan error, 1)
		go func() { reset <- s.Reset(ctx, "key") }()
		<-b.entered
		for _, wait := range []func(context.Context) error{s.Flush, s.Close} {
			deadline, cancel := context.WithTimeout(ctx, time.Second)
			result := make(chan error, 1)
			go func() { result <- wait(deadline) }()
			<-deadline.Done()
			synctest.Wait()
			select {
			case err := <-result:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Error(err)
				}
			default:
				t.Error("still waiting for reset after deadline")
			}
			cancel()
		}
		close(b.release)
		if err := <-reset; err != nil {
			t.Fatal(err)
		}
		if err := s.Close(ctx); err != nil {
			t.Fatal(err)
		}
	})
}
