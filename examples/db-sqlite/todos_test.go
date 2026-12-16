package todos

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/db"
	"github.com/egoist/mygo/ui"
)

func openTest(t *testing.T, path string) *Repository {
	t.Helper()
	repo, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := repo.Close(); err != nil {
			t.Error(err)
		}
	})
	return repo
}

func TestLiveTodo(t *testing.T) {
	ctx := t.Context()
	repo := openTest(t, filepath.Join(t.TempDir(), "todos.sqlite"))
	if err := repo.Create(ctx, 1, "first"); err != nil {
		t.Fatal(err)
	}
	key := ui.NewSignal(int64(1))
	var live *db.Live[Todo]
	var reads atomic.Int64
	w := ui.NewTester(func() {
		live = db.UseLive(&repo.Hub, key.Get, Todos.Row, func(ctx context.Context, id int64) (Todo, error) {
			reads.Add(1)
			return repo.GetTodo(ctx, id)
		})
	}, 100, 100)
	defer w.Close()
	wait := func() {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			w.Frame()
			if live.Peek().State == db.Idle {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("read timed out", live.Peek())
			}
			runtime.Gosched()
		}
	}
	wait()
	if live.Peek().Value.Title != "first" {
		t.Fatal(live.Peek())
	}
	if err := repo.Create(ctx, 2, "other"); err != nil {
		t.Fatal(err)
	}
	wait()
	if reads.Load() != 1 {
		t.Fatal("unrelated row refreshed")
	}
	update := RenameTodoParams{ID: 1, Title: "updated", Revision: 1}
	if err := repo.Rename(ctx, update); err != nil {
		t.Fatal(err)
	}
	wait()
	if v := live.Peek().Value; v.Title != "updated" || v.Revision != 2 {
		t.Fatal(v)
	}
	finish, err := live.Optimistic(func(v Todo) Todo { v.Title = "draft"; return v })
	if err != nil {
		t.Fatal(err)
	}
	if live.Peek().Value.Title != "draft" {
		t.Fatal(live.Peek())
	}
	update.Title = "draft"
	err = repo.Rename(ctx, update)
	finish(err)
	if !errors.Is(err, db.ErrConflict) || live.Peek().Value.Title != "updated" {
		t.Fatal(err, live.Peek())
	}
	if err := repo.Delete(ctx, 1, 2); err != nil {
		t.Fatal(err)
	}
	wait()
	if !errors.Is(live.Peek().Err, sql.ErrNoRows) {
		t.Fatal(live.Peek())
	}
	if len(w.Untracked())+len(w.OwnedWrites())+len(w.StaticEffects()) != 0 {
		t.Fatal(w.Untracked(), w.OwnedWrites(), w.StaticEffects())
	}
}

func TestConcurrentRename(t *testing.T) {
	path := filepath.Join(t.TempDir(), "todos.sqlite")
	a, b := openTest(t, path), openTest(t, path)
	if err := a.Create(t.Context(), 1, "start"); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for _, repo := range []*Repository{a, b} {
		go func() { results <- repo.Rename(t.Context(), RenameTodoParams{ID: 1, Revision: 1, Title: "winner"}) }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, db.ErrConflict) {
		t.Fatal(first, second)
	}
	if v, err := a.GetTodo(t.Context(), 1); err != nil || v.Revision != 2 {
		t.Fatal(v, err)
	}
}

func TestMismatchedTableKeyRollsBackInsert(t *testing.T) {
	repo := openTest(t, filepath.Join(t.TempDir(), "todos.sqlite"))
	defer repo.Hub.Subscribe(db.NewTable[int]("todos").All(), func() { t.Fatal("uncommitted insert published") })()
	if err := repo.Create(t.Context(), 1, "conflicting key"); err == nil {
		t.Fatal("insert accepted with mismatched table key")
	}
	if _, err := repo.GetTodo(t.Context(), 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("expected rollback", err)
	}
}

func TestRecreatedTodoRejectsStaleWrites(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "todos.sqlite")
	repo := openTest(t, path)
	if err := repo.Create(ctx, 1, "original"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Rename(ctx, RenameTodoParams{ID: 1, Revision: 1, Title: "edited"}); err != nil {
		t.Fatal(err)
	}
	old, err := repo.GetTodo(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, old.ID, old.Revision); err != nil {
		t.Fatal(err)
	}
	reopened := openTest(t, path)
	if err := reopened.Create(ctx, old.ID, "replacement"); err != nil {
		t.Fatal(err)
	}
	for _, revision := range []int64{1, old.Revision} {
		err = repo.Rename(ctx, RenameTodoParams{ID: old.ID, Revision: revision, Title: "stale edit"})
		if !errors.Is(err, db.ErrConflict) {
			t.Fatalf("stale rename at revision %d: %v", revision, err)
		}
		if err := repo.Delete(ctx, old.ID, revision); !errors.Is(err, db.ErrConflict) {
			t.Fatalf("stale delete at revision %d: %v", revision, err)
		}
	}
	if v, err := reopened.GetTodo(ctx, old.ID); err != nil || v.Title != "replacement" || v.Revision <= old.Revision {
		t.Fatal(v, err)
	}
}
