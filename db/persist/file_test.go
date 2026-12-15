//go:build !js && !wasip1

package persist_test

import (
	"os"
	"testing"

	"github.com/Cyenoch/mygostack/db"
	"github.com/Cyenoch/mygostack/db/persist"
	"github.com/egoist/mygo/ui"
)

func TestFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 2; i++ {
		store, err := persist.OpenFile(dir, persist.WithoutWatch())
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
