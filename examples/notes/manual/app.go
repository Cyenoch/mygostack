// Package manual implements a multi-page Notes CRUD application using the
// handwritten v0.3 APIs of router, query, and form with zero code generation.
package manual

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

// NoteParams carries route parameters for /orgs/:org/notes/:id.
type NoteParams struct {
	Org string
	ID  int
}

// NoteSearch holds typed search parameters (?tab=view|edit) for the note page.
type NoteSearch struct {
	Tab string
}

// NoteSearchCodec encodes and decodes NoteSearch with default tab "view".
var NoteSearchCodec = router.Search[NoteSearch]().
	Enum("tab", func(s *NoteSearch) *string { return &s.Tab }, "view", "edit")

// OrgLayout defines the parent layout route /orgs/:org using the single-parameter StringPath shorthand.
var OrgLayout = router.Layout("org", router.StringPath("/orgs/:org"))

// OrgIndexRoute renders the organization's note list at /orgs/:org.
var OrgIndexRoute = OrgLayout.Child("org-index", router.Path[string]()).
	WithParent(func(p *string) *string { return p })

// NoteRoute renders and edits a note at /orgs/:org/notes/:id?tab=view|edit.
var NoteRoute = OrgLayout.Child("note",
	router.Path[NoteParams]().Lit("notes").Int("id", func(p *NoteParams) *int { return &p.ID }),
).
	WithParent(func(p *NoteParams) *string { return &p.Org }).
	WithSearch(NoteSearchCodec).
	WithKeepAliveKey(func(p NoteParams, _ NoteSearch) string {
		return fmt.Sprintf("%s:%d", p.Org, p.ID)
	})

var (
	noteTag     = query.NewTag[notesapi.NoteKey]("note")
	orgNotesTag = query.NewTag[string]("org-notes")
)

type noteHydration struct {
	ready bool
	note  notesapi.Note
}

// App wires together the Notes store, query client, router tree, and typed UI pages.
type App struct {
	Store  *notesapi.Store
	Client *query.Client
	Tree   *router.Tree
	Nav    *router.Navigator

	NotesListDef  *query.QueryDef[string, []notesapi.Note]
	NoteDetailDef *query.QueryDef[notesapi.NoteKey, notesapi.Note]

	// ActiveNote captures the latest mounted note editor handles for inspection in tests.
	ActiveNote *NoteEditorHandles
}

// NoteEditorHandles exposes mounted page handles for deterministic testing.
type NoteEditorHandles struct {
	Form    *form.Form
	Title   *form.Field[string]
	Body    *form.Field[string]
	Blocker *router.Blocker
	Query   *query.Result[notesapi.Note]
}

// NewApp constructs a manual Notes CRUD app rooted at initialLoc.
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

	tree, err := router.NewTree(
		router.LayoutNode(OrgLayout,
			func(rc *router.Context[string, router.NoSearch], outlet func() ui.Element) {
				ui.Column().Children(func() {
					ui.Text("Org: " + rc.Params)
					outlet()
				})
			},
			router.Index(OrgIndexRoute, func(rc *router.Context[string, router.NoSearch]) {
				app.renderOrgIndex(rc)
			}),
			router.Node(NoteRoute, func(rc *router.Context[NoteParams, NoteSearch]) {
				app.renderNotePage(rc)
			}).WithPreload(func(ctx context.Context, p NoteParams, _ NoteSearch) {
				client.Prefetch(ctx, noteDetailDef, notesapi.NoteKey{Org: p.Org, ID: p.ID})
			}),
		),
	)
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

func (a *App) renderOrgIndex(rc *router.Context[string, router.NoSearch]) {
	page := a.Client.WithActive(rc.Active())
	listRes := query.UseKey(page, a.NotesListDef, rc.Params)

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
		ui.Text("Notes List")
		ui.Button("Create Note").OnClick(func() {
			createMut.Mutate(notesapi.CreateNoteRequest{
				Org:   rc.Params,
				Title: "New Manual Note",
				Body:  "Created from org index.",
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
							target := NoteRoute.To(
								NoteParams{Org: rc.Params, ID: n.ID},
								router.WithSearch(NoteSearch{Tab: "edit"}),
							)
							router.Link(rc.Nav, fmt.Sprintf("Edit #%d: %s", n.ID, n.Title), target, router.PreloadIntent())
							ui.Button(fmt.Sprintf("Delete #%d", n.ID)).OnClick(func() {
								deleteMut.Mutate(notesapi.NoteKey{Org: rc.Params, ID: n.ID})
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

	f := form.New(form.FormOptions{AutoRebase: true})
	title := form.NewField(f, "").
		WithName("title").
		WithValidate(
			form.Required("title required"),
			form.MinLen(3, "title must be at least 3 chars"),
		)
	body := form.NewField(f, "").
		WithName("body").
		WithValidate(form.Required("body required"))

	f.AddValidator(func(errs *form.ErrorSink) {
		if strings.EqualFold(strings.TrimSpace(title.Peek()), strings.TrimSpace(body.Peek())) {
			errs.Set(body, "body must differ from title")
		}
	})

	blocker := router.UseLeaveGuard(rc, f.Dirty)

	a.ActiveNote = &NoteEditorHandles{
		Form:    f,
		Title:   title,
		Body:    body,
		Blocker: blocker,
		Query:   noteRes,
	}

	// Hydrate clean form fields from server data without clobbering active user edits.
	ui.Watch(func() noteHydration {
		n, ok := noteRes.DataOk()
		return noteHydration{ready: ok && !noteRes.IsPlaceholder(), note: n}
	}, func(cur, _ noteHydration) {
		if !cur.ready || f.PeekDirty() {
			return
		}
		title.ResetTo(cur.note.Title)
		body.ResetTo(cur.note.Body)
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
		f.SubmitWith(func() func(context.Context) error {
			req := notesapi.UpdateNoteRequest{
				Org:   rc.Params.Org,
				ID:    rc.Params.ID,
				Title: title.Peek(),
				Body:  body.Peek(),
			}
			return func(ctx context.Context) error {
				_, err := saveMut.MutateAsync(ctx, req)
				return err
			}
		})
	}

	ui.Column().Children(func() {
		ui.Text(func() string {
			return fmt.Sprintf("Note #%d (%s)", rc.Params.ID, tab.Get())
		})
		ui.Row().Children(func() {
			router.Link(rc.Nav, "Back to Org", OrgIndexRoute.To(rc.Params.Org))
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
				form.FormField(title, "Title", func(sig *ui.Signal[string]) {
					ui.TextInput(sig)
				})
				form.FormField(body, "Body", func(sig *ui.Signal[string]) {
					ui.TextInput(sig)
				})
				ui.Text(func() string { return "Dirty: " + fmt.Sprint(f.Dirty()) })
				ui.Text(func() string { return "FormPhase: " + f.Phase().String() })
				ui.Show(func() bool { return f.FormError() != "" }, func() {
					ui.Text(func() string { return "FormError: " + f.FormError() })
				})
				ui.Button("Save Note").OnClick(submitSave)
			})
		})
	})
}
