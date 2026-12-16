package db_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Cyenoch/mygostack/db"
	"github.com/Cyenoch/mygostack/db/persist"
	"github.com/egoist/mygo/ui"
)

func seedPreference(t *testing.T, b db.Backend, n int) {
	t.Helper()
	seed := db.NewStore(b)
	var value *ui.Signal[int]
	w := ui.NewTester(func() { value = db.Persist(seed, "k", 0) }, 100, 100)
	value.Set(n)
	w.Close()
	checkUI(t, w)
	if err := seed.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestUseStatusInitialLoad(t *testing.T) {
	for _, tc := range []struct {
		name           string
		fallback, want int
		revision       uint64
	}{
		{"missing", 7, 7, 0},
		{"equal", 7, 7, 1},
		{"different", 0, 7, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			b := persist.NewMemory()
			if tc.revision > 0 {
				seedPreference(t, b, tc.want)
			}
			gate := make(chan struct{})
			s := db.NewStore(&gatedLoad{b, gate})
			var seen []db.Status
			var got int
			w := ui.NewTester(func() {
				value := db.Persist(s, "k", tc.fallback)
				status := db.UseStatus(s, "k")
				ui.Effect(func() {
					seen = append(seen, status.Get())
					got = value.Peek()
				})
			}, 100, 100)
			defer w.Close()
			close(gate)
			if err := s.Flush(ctx); err != nil {
				t.Fatal(err)
			}
			if len(seen) != 1 || seen[0].State != db.Loading || got != tc.fallback {
				t.Fatal(seen, got)
			}
			w.Frame()
			if len(seen) != 2 || seen[1].State != db.Ready || seen[1].Revision != tc.revision || seen[1].Err != nil || got != tc.want {
				t.Fatal(seen, got)
			}
			checkUI(t, w)
		})
	}
}

func TestUseStatusLoadSettledBeforeSubscription(t *testing.T) {
	b := persist.NewMemory()
	seedPreference(t, b, 42)
	gate := make(chan struct{})
	s := db.NewStore(&gatedLoad{b, gate})
	var readyValue int
	w := ui.NewTester(func() {
		value := db.Persist(s, "k", 0)
		close(gate)
		if err := s.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		status := db.UseStatus(s, "k")
		ui.Effect(func() {
			if status.Get().State == db.Ready {
				readyValue = value.Peek()
			}
		})
	}, 100, 100)
	defer w.Close()
	if readyValue != 42 {
		t.Fatal("Ready exposed the fallback", readyValue)
	}
	checkUI(t, w)
}

type readFailure []byte

func (e readFailure) Error() string { return string(e) }

type failedLoad struct {
	db.Backend
	err error
}

func (b *failedLoad) Load(ctx context.Context, key string) ([]byte, error) {
	if b.err != nil {
		return nil, b.err
	}
	return b.Backend.Load(ctx, key)
}

func TestUseStatusReadFailureAndRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &failedLoad{persist.NewMemory(), readFailure("offline")}
		s := db.NewStore(b)
		var got db.Status
		w := ui.NewTester(func() {
			status := db.UseStatus(s, "k")
			ui.Effect(func() { got = status.Get() })
			db.Persist(s, "k", 0)
		}, 100, 100)
		defer w.Close()
		synctest.Wait()
		w.Frame()
		checkFailure := func(msg string) {
			t.Helper()
			var failure readFailure
			if got.State != db.Failed || !errors.As(got.Err, &failure) || string(failure) != msg {
				t.Fatal(got)
			}
		}
		checkFailure("offline")
		b.err = readFailure("denied")
		if err := s.Flush(t.Context()); err == nil {
			t.Fatal("failed load reported success")
		}
		w.Frame()
		checkFailure("denied")
		b.err = nil
		if err := s.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		w.Frame()
		if got.State != db.Ready || got.Err != nil {
			t.Fatal(got)
		}
		checkUI(t, w)
	})
}

func TestUseStatusWriteFailureAndRetry(t *testing.T) {
	b := &brokenBackend{persist.NewMemory(), errors.New("quota")}
	s := db.NewStore(b)
	var value *ui.Signal[int]
	var got db.Status
	w := ui.NewTester(func() {
		value = db.Persist(s, "k", 0, db.Debounce(time.Hour))
		status := db.UseStatus(s, "k")
		ui.Effect(func() { got = status.Get() })
	}, 100, 100)
	defer w.Close()
	if err := s.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	value.Set(9)
	w.Frame()
	if got.State != db.Dirty {
		t.Fatal(got)
	}
	if err := s.Flush(t.Context()); !errors.Is(err, b.failure) {
		t.Fatal(err)
	}
	w.Frame()
	if got.State != db.Failed || !errors.Is(got.Err, b.failure) || value.Peek() != 9 {
		t.Fatal(got, value.Peek())
	}
	b.failure = nil
	if err := s.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if got.State != db.Ready || got.Err != nil || got.Revision != 1 {
		t.Fatal(got)
	}
	checkUI(t, w)
}

type failedWatch struct {
	db.Backend
	err error
}

func (b failedWatch) Watch(string, func()) (func(), error) { return nil, b.err }

func TestUseStatusBeforeBind(t *testing.T) {
	denied := errors.New("watch denied")
	s := db.NewStore(failedWatch{persist.NewMemory(), denied})
	var seen []db.Status
	w := ui.NewTester(func() {
		status := db.UseStatus(s, "k")
		ui.Effect(func() { seen = append(seen, status.Get()) })
		if db.UseStatus(nil, "k").Peek().State != db.Loading {
			t.Fatal("nil store should report Loading")
		}
		db.Persist(s, "k", 0, db.Migrate(2, nil))
	}, 100, 100)
	defer w.Close()
	if len(seen) != 2 || seen[0].State != db.Loading || seen[1].State != db.Blocked || !errors.Is(seen[1].Err, denied) {
		t.Fatal(seen)
	}
	checkUI(t, w)
}

func TestUseStatusBlockedAndReset(t *testing.T) {
	for _, cause := range []string{"corrupt", "conflict"} {
		t.Run(cause, func(t *testing.T) {
			ctx := t.Context()
			b := persist.NewMemory()
			s := db.NewStore(b)
			var value *ui.Signal[int]
			var got db.Status
			w := ui.NewTester(func() {
				value = db.Persist(s, "k", 0, db.Debounce(time.Hour))
				status := db.UseStatus(s, "k")
				ui.Effect(func() { got = status.Get() })
			}, 100, 100)
			defer w.Close()
			if err := s.Flush(ctx); err != nil {
				t.Fatal(err)
			}
			w.Frame()
			if cause == "conflict" {
				value.Set(5)
				w.Frame()
				seedPreference(t, b, 42)
			} else if err := b.Save(ctx, "k", []byte("{")); err != nil {
				t.Fatal(err)
			}
			if err := s.Flush(ctx); err == nil {
				t.Fatal("expected blocked key")
			}
			w.Frame()
			if got.State != db.Blocked || got.Err == nil || errors.Is(got.Err, db.ErrConflict) != (cause == "conflict") {
				t.Fatal(got)
			}
			reset := make(chan error, 1)
			go func() { reset <- s.Reset(ctx, "k") }()
			if err := <-reset; err != nil {
				t.Fatal(err)
			}
			w.Frame()
			if got.State != db.Ready || got.Revision != 0 || got.Err != nil || value.Peek() != 0 {
				t.Fatal(got, value.Peek())
			}
			checkUI(t, w)
		})
	}
}

func TestUseStatusWaitsForRevalidationBeforeMigration(t *testing.T) {
	for _, scenario := range []string{"completed reload", "consecutive reloads", "rebind", "subscribe before rebind"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				b := &gatedLoad{persist.NewMemory(), make(chan struct{})}
				s := db.NewStore(b)
				var value *ui.Signal[int]
				var status ui.Reader[db.Status]
				var migrated bool
				mount := func() {
					if scenario == "subscribe before rebind" {
						status = db.UseStatus(s, "k")
					}
					value = db.Persist(s, "k", 0)
					if status == nil {
						status = db.UseStatus(s, "k")
					}
					ui.Watch(status.Get, func(st, _ db.Status) {
						if st.State == db.Ready && st.Revision == 0 {
							migrated = true
							value.Set(99)
						}
					})
				}
				rebind := scenario == "rebind" || scenario == "subscribe before rebind"
				initial := mount
				if rebind {
					initial = func() { db.Persist(s, "k", 0) }
				}
				w := ui.NewTester(initial, 100, 100)
				close(b.gate)
				if err := s.Flush(ctx); err != nil {
					t.Fatal(err)
				}
				if rebind {
					w.Close()
					checkUI(t, w)
				}
				b.gate = make(chan struct{})
				seedPreference(t, b.Backend, 42)
				if scenario == "consecutive reloads" {
					// Leave Ready(0) queued and invalidate again during the first reload.
					synctest.Wait()
					raw, err := b.Backend.Load(ctx, "k")
					if err != nil {
						t.Fatal(err)
					}
					if err := b.Save(ctx, "k", raw); err != nil {
						t.Fatal(err)
					}
					first := b.gate
					b.gate = make(chan struct{})
					close(first)
					synctest.Wait()
				} else if rebind {
					w = ui.NewTester(mount, 100, 100)
				}
				if scenario != "completed reload" {
					w.Frame()
				}
				pending := status.Peek()
				close(b.gate)
				err := s.Flush(ctx)
				w.Frame()
				w.Close()
				checkUI(t, w)
				final := status.Peek()
				if pending.State != db.Loading || migrated || err != nil || value.Peek() != 42 || final.State != db.Ready || final.Revision != 1 {
					t.Errorf("pending=%+v migrated=%t value=%d final=%+v err=%v", pending, migrated, value.Peek(), status.Peek(), err)
				}
				fresh := db.NewStore(b.Backend)
				w = ui.NewTester(func() { value = db.Persist(fresh, "k", 0) }, 100, 100)
				defer w.Close()
				if err := fresh.Flush(ctx); err != nil {
					t.Fatal(err)
				}
				w.Frame()
				if value.Peek() != 42 || fresh.Status("k").Revision != 1 {
					t.Fatal(value.Peek(), fresh.Status("k"))
				}
				checkUI(t, w)
			})
		})
	}
}

func TestUseStatusRetainedAcrossWatchGap(t *testing.T) {
	for _, scenario := range []string{"next frame", "same frame", "still missing"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			b := &gatedLoad{persist.NewMemory(), make(chan struct{})}
			s := db.NewStore(b)
			open := ui.NewSignal(true)
			var status ui.Reader[db.Status]
			var value *ui.Signal[int]
			var seen db.State
			w := ui.NewTester(func() {
				status = db.UseStatus(s, "k")
				ui.Effect(func() { seen = status.Get().State })
				ui.Watch(open.Get, func(show, _ bool) {
					if !show {
						return
					}
					rebound := value != nil
					value = db.Persist(s, "k", 0)
					if rebound {
						ui.Watch(status.Get, func(st, _ db.Status) {
							if st.State == db.Ready && st.Revision == 0 {
								value.Set(99)
							}
						})
					}
				})
			}, 100, 100)
			defer w.Close()
			close(b.gate)
			if err := s.Flush(ctx); err != nil {
				t.Fatal(err)
			}
			w.Frame()
			if seen != db.Ready {
				t.Fatal(seen)
			}
			open.Set(false)
			if got := status.Peek(); got.State != db.Loading {
				t.Errorf("after unbind: %+v", got)
			}
			if scenario == "next frame" {
				w.Frame()
				if seen != db.Loading {
					t.Errorf("retained effect saw %v", seen)
				}
			}
			want := 99
			if scenario != "still missing" {
				seedPreference(t, b.Backend, 42)
				want = 42
			}
			b.gate = make(chan struct{})
			open.Set(true)
			if value.Peek() != 0 {
				t.Error("migration ran before revalidation")
			}
			close(b.gate)
			if err := s.Flush(ctx); err != nil {
				t.Fatal(err)
			}
			w.Frame()
			if err := s.Flush(ctx); err != nil {
				t.Fatal(err)
			}
			w.Frame()
			if seen != db.Ready || status.Peek().Revision != 1 || value.Peek() != want {
				t.Fatal(seen, status.Peek(), value.Peek())
			}
			checkUI(t, w)
		})
	}
}

type heldSnapshot struct {
	db.Backend
	read, release chan struct{}
}

func (b heldSnapshot) Load(ctx context.Context, key string) ([]byte, error) {
	data, err := b.Backend.Load(ctx, key)
	close(b.read)
	<-b.release
	return data, err
}

func TestUseStatusReadFinishingAfterUnbind(t *testing.T) {
	b := heldSnapshot{persist.NewMemory(), make(chan struct{}), make(chan struct{})}
	s := db.NewStore(b)
	old := ui.NewTester(func() { db.Persist(s, "k", 0) }, 100, 100)
	<-b.read
	old.Close()
	checkUI(t, old)
	seedPreference(t, b.Backend, 42)
	var seen []db.State
	w := ui.NewTester(func() {
		status := db.UseStatus(s, "k")
		ui.Effect(func() { seen = append(seen, status.Get().State) })
	}, 100, 100)
	defer w.Close()
	close(b.release)
	if err := s.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	for _, state := range seen {
		if state != db.Loading {
			t.Fatal("unwatched read exposed stale status", seen)
		}
	}
	checkUI(t, w)
}

func TestUseStatusOwnerDisposal(t *testing.T) {
	ctx := t.Context()
	gate := make(chan struct{})
	s := db.NewStore(&gatedLoad{persist.NewMemory(), gate})
	visible := ui.NewSignal(true)
	var old, live ui.Reader[db.Status]
	var value *ui.Signal[int]
	w := ui.NewTester(func() {
		value = db.Persist(s, "k", 0)
		live = db.UseStatus(s, "k")
		ui.Watch(visible.Get, func(show, _ bool) {
			if show {
				old = db.UseStatus(s, "k")
			}
		})
	}, 100, 100)
	defer w.Close()
	close(gate)
	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	visible.Set(false)
	w.Frame()
	if old.Peek().State != db.Loading || live.Peek().State != db.Ready {
		t.Fatal(old.Peek(), live.Peek())
	}
	value.Set(8)
	w.Frame()
	if err := s.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if old.Peek().State != db.Loading || live.Peek().Revision != 1 {
		t.Fatal(old.Peek(), live.Peek())
	}
	checkUI(t, w)
}

type gatedSave struct {
	db.Backend
	entered, release chan struct{}
}

func (b gatedSave) Save(ctx context.Context, key string, data []byte) error {
	close(b.entered)
	<-b.release
	return b.Backend.Save(ctx, key, data)
}

func TestUseStatusUnmountDuringBackgroundSave(t *testing.T) {
	b := gatedSave{persist.NewMemory(), make(chan struct{}), make(chan struct{})}
	s := db.NewStore(b)
	var value *ui.Signal[int]
	var status ui.Reader[db.Status]
	w := ui.NewTester(func() {
		value = db.Persist(s, "k", 0)
		status = db.UseStatus(s, "k")
	}, 100, 100)
	value.Set(1)
	w.Frame()
	<-b.entered
	w.Frame()
	if got := status.Peek(); got.State != db.Saving {
		t.Error(got)
	}
	close(b.release)
	w.Close()
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := s.Status("k"); got.State != db.Ready || got.Revision != 1 || status.Peek().State != db.Saving {
		t.Fatal(got, status.Peek())
	}
	checkUI(t, w)
}
