//go:build !js && !wasip1

package persist_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"weak"

	"github.com/Cyenoch/mygostack/db"
	"github.com/Cyenoch/mygostack/db/persist"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/apptest"
	"github.com/egoist/mygo/ui"
)

var releasedBeforeRun bool
var closedDuringStart *db.Store
var atClose db.Status

type closeOnWatchError struct {
	slog.Handler
	window *ui.Tester
}

func (h closeOnWatchError) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "persist: starting deferred file watch" {
		h.window.Close()
		if err := closedDuringStart.Close(ctx); err != nil {
			panic(err)
		}
		atClose = closedDuringStart.Status("theme")
		return nil
	}
	return h.Handler.Handle(ctx, r)
}

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "watch-start")
	if err != nil {
		panic(err)
	}
	bind := func() (*db.Store, *ui.Tester) {
		s, err := persist.OpenFile(dir)
		if err != nil {
			panic(err)
		}
		w := ui.NewTester(func() { db.Persist(s, "theme", "light") }, 120, 80)
		if err := s.Flush(context.Background()); err != nil {
			panic(err)
		}
		return s, w
	}
	s, w := bind()
	w.Close()
	if err := s.Close(context.Background()); err != nil {
		panic(err)
	}
	ref := weak.Make(s)
	runtime.GC()
	runtime.GC()
	releasedBeforeRun = ref.Value() == nil
	closedDuringStart, w = bind()
	// Force watch registration to fail and dispose the binding during logging.
	if err := os.Remove(dir); err != nil {
		panic(err)
	}
	logger := slog.Default()
	slog.SetDefault(slog.New(closeOnWatchError{slog.NewTextHandler(os.Stderr, nil), w}))
	mygo.App.WhenReady(func() { slog.SetDefault(logger) })
	os.Exit(apptest.Run(m))
}

func TestFileCloseDuringWatchStartup(t *testing.T) {
	if atClose.State != db.Ready {
		t.Fatalf("expected a ready store at close, got %v", atClose)
	}
	if got := closedDuringStart.Status("theme"); got != atClose {
		t.Fatalf("watch reloaded a closed store: %v", got)
	}
}

func TestFileCloseBeforeAppRun(t *testing.T) {
	if !releasedBeforeRun {
		t.Fatal("pending app readiness retained a closed store")
	}
}

func isolatedConfig(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, home)
	}
	root, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if rel, err := filepath.Rel(home, root); err != nil || !filepath.IsLocal(rel) {
		t.Skip("no isolated config directory")
	}
	return root
}

func TestOpenAppRejectsRedirectedDirectory(t *testing.T) {
	root := isolatedConfig(t)
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "gallery")); err != nil {
		t.Skip(err)
	}
	if _, err := persist.OpenApp("gallery"); err == nil {
		t.Fatal("followed symlink outside config directory")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

func TestOpenAppUsesConfigDirectory(t *testing.T) {
	root := isolatedConfig(t)
	for _, name := range []string{"preferences", "gallery-prefs.json"} {
		opts := []persist.Option{persist.WithoutWatch()}
		if name != "preferences" {
			opts = append(opts, persist.WithStoreName(name))
		}
		store, err := persist.OpenApp("mygoui", opts...)
		if err != nil {
			t.Fatal(err)
		}
		var data *ui.Signal[int]
		w := ui.NewTester(func() { data = db.Persist(store, "theme", 0) }, 120, 80)
		data.Set(3)
		w.Close()
		if err := store.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		files, err := os.ReadDir(filepath.Join(root, "mygoui", name))
		if err != nil || len(files) != 1 {
			t.Fatal(files, err)
		}
	}
}

func TestFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 2; i++ {
		store, err := persist.OpenFile(dir)
		if err != nil {
			t.Fatal(err)
		}
		var data *ui.Signal[[]int]
		w := ui.NewTester(func() { data = db.Persist(store, "../../unsafe/K", []int{}) }, 120, 80)
		if i == 0 {
			data.Set([]int{3, 5})
		} else {
			if err := store.Flush(t.Context()); err != nil {
				t.Fatal(err)
			}
			w.Frame()
			if v := data.Peek(); len(v) != 2 || v[1] != 5 {
				t.Fatal(v)
			}
		}
		w.Close()
		if err := store.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(w.Untracked())+len(w.OwnedWrites())+len(w.StaticEffects()) != 0 {
			t.Fatal(w.Untracked(), w.OwnedWrites(), w.StaticEffects())
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(err, files)
	}
}
