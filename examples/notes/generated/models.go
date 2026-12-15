// Package generated implements a multi-page Notes CRUD application using
// mygostackgen for typed routes, search codecs, and form state.
package generated

//go:generate go tool mygostackgen

//mygostack:route /orgs/:org
type OrgParams struct {
	Org string
}

//mygostack:route /orgs/:org/notes/:id search=NoteSearch
type NoteParams struct {
	OrgParams
	ID int
}

//mygostack:search
type NoteSearch struct {
	Tab string `default:"view"`
}

//mygostack:form
type NoteInput struct {
	Title string `form:"title" validate:"required,minlen=3"`
	Body  string `form:"body" validate:"required"`
}
