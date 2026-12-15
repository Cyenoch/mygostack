package generated

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Cyenoch/mygostack/examples/notes/notesapi"
	"github.com/Cyenoch/mygostack/form"
	"github.com/Cyenoch/mygostack/query"
	"github.com/Cyenoch/mygostack/router"
	"github.com/egoist/mygo/ui"
)

var (
	noteTag     = query.NewTag[notesapi.NoteKey]("note")
	orgNotesTag = query.NewTag[string]("org-notes")
)

type noteHydration struct {
	ready bool
	note  notesapi.Note
}

// NoteEditorHandles exposes mounted page handles for deterministic testing.
type NoteEditorHandles struct {
	State   *NoteInputState
	Blocker *router.Blocker
	Query   *query.Result[notesapi.Note]
}

// App wires together the Notes store, query client, generated routes, and generated form state.
type App struct {
	Store  *notesapi.Store
	Client *query.Client
	Tree   *router.Tree
	Nav    *router.Navigator

	NotesListDef  *query.QueryDef[string, []notesapi.Note]
	NoteDetailDef *query.QueryDef[notesapi.NoteKey, notesapi.Note]

	ActiveNote *NoteEditorHandles
}

// NewApp constructs a generated Notes CRUD app rooted at initialLoc.
func NewApp(store *notesapi.Store, initialLoc string, navOpts ...router.NavigatorOption) (*App, error) {
	if store == nil {
		store = notesapi.NewStore()
	}
	client := query.NewClient(query.ClientOptions{
		DefaultStaleTime: time.Minute,
	})

	notesListDef := query.Define(query.Spec[string, []notesapi.Note]{
		Name: "notes-list",
		Tags: func(org string) []query.Tag { return []query.Tag{orgNotesTag.Of(org)} },
		Fetch: func(ctx context.Context, org string) ([]notesapi.Note, error) {
			return store.ListNotes(ctx, org)
		},
	}).WithPlaceholder(func() []notesapi.Note { return nil })

	noteDetailDef := query.Define(query.Spec[notesapi.NoteKey, notesapi.Note]{
		Name: "note-detail",
		Tags: func(k notesapi.NoteKey) []query.Tag {
			return []query.Tag{noteTag.Of(k), orgNotesTag.Of(k.Org)}
		},
		Fetch: func(ctx context.Context, k notesapi.NoteKey) (notesapi.Note, error) {
			return store.GetNote(ctx, k)
		},
	}).WithPlaceholder(func() notesapi.Note {
		return notesapi.Note{Title: "Loading note...", Body: "Loading body..."}
	})

	app := &App{
		Store:         store,
		Client:        client,
		NotesListDef:  notesListDef,
		NoteDetailDef: noteDetailDef,
	}

	tree, err := BindRoutes(Handlers{
		OrgParams:  app.renderOrgIndex,
		NoteParams: app.renderNotePage,
	})
	if err != nil {
		client.Close()
		return nil, err
	}

	opts := append([]router.NavigatorOption{
		router.WithInitialLocation(initialLoc),
		router.WithTransition(ui.PageNone),
	}, navOpts...)
	app.Tree = tree
	app.Nav = router.NewNavigator(tree, opts...)
	return app, nil
}

// View mounts the application's navigator view inside the current MyGo window.
func (a *App) View() {
	a.Nav.View()
}

// Close releases the underlying query client.
func (a *App) Close() {
	a.Client.Close()
}

func (a *App) renderOrgIndex(rc *router.Context[OrgParams, router.NoSearch]) {
	page := a.Client.WithActive(rc.Active())
	listRes := query.UseKey(page, a.NotesListDef, rc.Params.Org)

	createMut := query.UseMutation(page, func(ctx context.Context, req notesapi.CreateNoteRequest) (notesapi.Note, error) {
		return a.Store.CreateNote(ctx, req)
	}).OnSuccess(func(_ notesapi.Note, req notesapi.CreateNoteRequest) {
		a.Client.InvalidateTag(orgNotesTag.Of(req.Org))
	})

	deleteMut := query.UseMutation(page, func(ctx context.Context, key notesapi.NoteKey) (struct{}, error) {
		return struct{}{}, a.Store.DeleteNote(ctx, key)
	}).OnSuccess(func(_ struct{}, key notesapi.NoteKey) {
		a.Client.InvalidateTag(orgNotesTag.Of(key.Org))
	})

	ui.Column().Children(func() {
		ui.Text("Org: " + rc.Params.Org)
		ui.Text("Notes List")
		ui.Button("Create Note").OnClick(func() {
			createMut.Mutate(notesapi.CreateNoteRequest{
				Org:   rc.Params.Org,
				Title: "New Generated Note",
				Body:  "Created from generated org index.",
			})
		})
		listRes.View(query.Render[[]notesapi.Note]{
			Loading: func() { ui.Text("Loading notes...") },
			Error: func(err error, retry func()) {
				ui.Column().Children(func() {
					ui.Text("List error: " + err.Error())
					ui.Button("Retry List").OnClick(retry)
				})
			},
			Content: func(data ui.Reader[[]notesapi.Note]) ui.Element {
				return ui.Column().Children(func() {
					ui.For(data.Get, func(n notesapi.Note) int { return n.ID }, func(n notesapi.Note) {
						ui.Row().Children(func() {
							target := NoteParamsRoute.To(
								NoteParams{OrgParams: rc.Params, ID: n.ID},
								router.WithSearch(NoteSearch{Tab: "edit"}),
							)
							router.Link(rc.Nav, fmt.Sprintf("Edit #%d: %s", n.ID, n.Title), target, router.PreloadIntent())
							ui.Button(fmt.Sprintf("Delete #%d", n.ID)).OnClick(func() {
								deleteMut.Mutate(notesapi.NoteKey{Org: rc.Params.Org, ID: n.ID})
							})
						})
					})
				})
			},
		})
	})
}

func (a *App) renderNotePage(rc *router.Context[NoteParams, NoteSearch]) {
	key := notesapi.NoteKey{Org: rc.Params.Org, ID: rc.Params.ID}
	page := a.Client.WithActive(rc.Active())
	noteRes := query.UseKey(page, a.NoteDetailDef, key, query.KeepPreviousData())
	tab := rc.Select(func(s NoteSearch) string { return s.Tab })

	state := NewNoteInputState(NoteInput{}, form.FormOptions{AutoRebase: true})
	state.Form.AddValidator(func(errs *form.ErrorSink) {
		if strings.EqualFold(strings.TrimSpace(state.Title.Peek()), strings.TrimSpace(state.Body.Peek())) {
			errs.Set(state.Body, "body must differ from title")
		}
	})

	blocker := router.UseLeaveGuard(rc, state.Form.Dirty)

	a.ActiveNote = &NoteEditorHandles{
		State:   state,
		Blocker: blocker,
		Query:   noteRes,
	}

	// Hydrate clean form fields from server data without clobbering active user edits.
	ui.Watch(func() noteHydration {
		n, ok := noteRes.DataOk()
		return noteHydration{ready: ok && !noteRes.IsPlaceholder(), note: n}
	}, func(cur, _ noteHydration) {
		if !cur.ready || state.Form.PeekDirty() {
			return
		}
		state.ResetTo(NoteInput{Title: cur.note.Title, Body: cur.note.Body})
	})

	saveMut := query.UseMutation(page, func(ctx context.Context, req notesapi.UpdateNoteRequest) (notesapi.Note, error) {
		return a.Store.UpdateNote(ctx, req)
	}).
		OnMutate(func(req notesapi.UpdateNoteRequest) (func(), error) {
			cur, _ := a.Client.GetData(a.NoteDetailDef, key)
			optimistic := cur
			optimistic.Org = req.Org
			optimistic.ID = req.ID
			optimistic.Title = req.Title
			optimistic.Body = req.Body
			return a.Client.SetDataRollback(a.NoteDetailDef, key, optimistic), nil
		}).
		OnSuccess(func(_ notesapi.Note, req notesapi.UpdateNoteRequest) {
			a.Client.InvalidateTag(noteTag.Of(key))
			a.Client.InvalidateTag(orgNotesTag.Of(req.Org))
		})

	submitSave := func() {
		state.Submit(func(ctx context.Context, in NoteInput) error {
			_, err := saveMut.MutateAsync(ctx, notesapi.UpdateNoteRequest{
				Org:   rc.Params.Org,
				ID:    rc.Params.ID,
				Title: in.Title,
				Body:  in.Body,
			})
			return err
		})
	}

	ui.Column().Children(func() {
		ui.Text("Org: " + rc.Params.Org)
		ui.Text(func() string {
			return fmt.Sprintf("Note #%d (%s)", rc.Params.ID, tab.Get())
		})
		ui.Row().Children(func() {
			router.Link(rc.Nav, "Back to Org", OrgParamsRoute.To(rc.Params.OrgParams))
			ui.Button("Tab: View").OnClick(func() {
				rc.UpdateSearch(func(s *NoteSearch) { s.Tab = "view" }, router.Replace())
			})
			ui.Button("Tab: Edit").OnClick(func() {
				rc.UpdateSearch(func(s *NoteSearch) { s.Tab = "edit" }, router.Replace())
			})
			ui.Button("Refresh Note").OnClick(func() {
				noteRes.Refetch()
			})
		})

		ui.Show(blocker.IsBlocked, func() {
			ui.Row().Children(func() {
				ui.Text("Unsaved changes")
				ui.Button("Leave anyway").OnClick(blocker.Proceed)
				ui.Button("Stay").OnClick(blocker.Reset)
			})
		})

		noteRes.View(query.Render[notesapi.Note]{
			Loading: func() { ui.Text("Loading note...") },
			Error: func(err error, retry func()) {
				ui.Column().Children(func() {
					ui.Text("Load error: " + err.Error())
					ui.Button("Retry").OnClick(retry)
				})
			},
			Content: func(data ui.Reader[notesapi.Note]) ui.Element {
				return ui.Column().Children(func() {
					ui.Text(func() string {
						n := data.Get()
						if noteRes.IsPlaceholder() {
							return "Cached[placeholder]: " + n.Title
						}
						return fmt.Sprintf("Cached[v%d]: %s", n.Version, n.Title)
					})
					ui.Text(func() string { return "CachedBody: " + data.Get().Body })
				})
			},
		})

		ui.Show(func() bool { return tab.Get() == "edit" }, func() {
			ui.Form(func() {
				form.FormField(state.Title, "Title", func(sig *ui.Signal[string]) {
					ui.TextInput(sig)
				})
				form.FormField(state.Body, "Body", func(sig *ui.Signal[string]) {
					ui.TextInput(sig)
				})
				ui.Text(func() string { return "Dirty: " + fmt.Sprint(state.Form.Dirty()) })
				ui.Text(func() string { return "FormPhase: " + state.Form.Phase().String() })
				ui.Show(func() bool { return state.Form.FormError() != "" }, func() {
					ui.Text(func() string { return "FormError: " + state.Form.FormError() })
				})
				ui.Button("Save Note").OnClick(submitSave)
			})
		})
	})
}
