package query_test

import (
	"context"
	"fmt"
	"time"

	"github.com/Cyenoch/mygostack/query"
	"github.com/egoist/mygo/ui"
)

func ExampleUse() {
	c := query.NewClient(query.ClientOptions{DefaultStaleTime: time.Minute})
	defer c.Close()
	type note struct{ AuthorID int }
	notes := query.Define(query.Spec[int, note]{
		Fetch: func(context.Context, int) (note, error) { return note{AuthorID: 7}, nil },
	})
	authors := query.Define(query.Spec[int, string]{
		Fetch: func(context.Context, int) (string, error) { return "Ada", nil },
	})

	// Pass this callback to the route's WithPreload hook.
	preload := func(ctx context.Context, id int, _ struct{}) { c.Prefetch(ctx, notes, id) }
	ctx := context.Background()
	preload(ctx, 42, struct{}{})
	// A background loader can join the prefetch before the page mounts.
	loaded := make(chan error, 1)
	go func() {
		n, err := c.Ensure(ctx, notes, 42)
		if err == nil {
			_, err = c.Ensure(ctx, authors, n.AuthorID)
		}
		loaded <- err
	}()
	if err := <-loaded; err != nil {
		panic(err)
	}

	id := ui.NewSignal(42)
	active := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		page := c.WithActive(active)
		n := query.Use(page, notes, id.Get)
		loading := query.WithPlaceholder(func() string { return "Loading" })
		author := loading.UseConditional(page, authors, func() (int, bool) {
			v, ok := n.DataOk()
			return v.AuthorID, ok
		})
		author.View(query.Render[string]{
			Content: func(data ui.Reader[string]) ui.Element { return ui.Text(data.Get) },
		})
	}, 300, 200)
	fmt.Println(tt.Texts())
	// Output: [Ada]
}
