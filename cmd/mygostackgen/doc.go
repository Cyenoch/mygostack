// Command mygostackgen generates typed forms and routes from Go structs.
// Place one generate directive in a package, then run go generate.
//
//	//go:generate go run github.com/Cyenoch/mygostack/cmd/mygostackgen
//
// Modules that register the command with go get -tool can use
// `//go:generate go tool mygostackgen`. The command scans active non-test
// sources in -dir (default .). It writes one file per package, named after
// the first annotated source in lexical order, e.g. app_mygostack_gen.go.
// Subsequent runs reuse that file. Use -out bindings.go to choose the
// .go filename relative to -dir on the first run. Remove the previous output
// before changing its name. Running the command after removing the last
// directive deletes the file identified by the mygostackgen header.
//
// # Forms
//
//	//mygostack:form
//	type Signup struct {
//	    Email    string `form:"mail" validate:"required,email"`
//	    Website  string `validate:"url"`
//	    Password string `validate:"minlen=8,maxlen=64"`
//	    Confirm  string `validate:"match=Password"`
//	    Score    float64 `validate:"range=-1.5..3"`
//	    Tags     []string
//	    Internal any `form:"-"`
//	}
//
// Fields accept built-in strings, booleans, integers, floats, slices of
// those types and same-package aliases. Names default to Go field names.
// A skipped field has its zero value in Values and Submit. The validate tag
// lists distinct rules in order, separated by commas without spaces. The
// rule text is the validation message. Required, email, url and Unicode
// length checks apply to strings. Range is inclusive. Match refers to a
// different scalar field of identical type by Go name and listens for edits.
//
// NewSignupState(initial, opts...) returns a *SignupState with Form and
// typed fields. Construction, Values, Rebase and ResetTo clone slices. Rebase(v)
// updates the reset baseline while preserving edits. ResetTo(v) also resets
// form state. Submit(func(context.Context, Signup) error) bool captures the
// payload after validation and follows Form.SubmitWith execution semantics.
// Submit(nil) runs validation alone.
//
// # Routes and search
//
//	//mygostack:route /orgs/:org
//	type OrgParams struct { Slug string `path:"org"` }
//
//	//mygostack:route /orgs/:org/notes/:id search=Filters
//	type NoteParams struct {
//	    OrgParams
//	    ID int64
//	}
//
//	//mygostack:search
//	type Filters struct {
//	    Page int `default:"1"`
//	    Text string `query:"q"`
//	    Tags []string `query:"tag"`
//	}
//
// Path and query keys default to lowercase Go field names. A :name binds
// string, int or int64. A final *rest binds string. Embed one annotated
// parent by value and repeat its complete pattern as a prefix. This produces
// OrgParamsLayout, an index for the parent URL, and a child NoteParamsRoute
// whose NoteParamsPath describes the suffix. The route ID is the type name.
//
// FiltersCodec supports string, int, int64, bool and repeated []string keys.
// Scalars default to their zero value or the default tag. Encoding omits
// defaults. Attach the codec with search=Filters on a route, then navigate
// with NoteParamsRoute.To(params, router.WithSearch(filters)).
//
// BindRoutes(h Handlers) (*router.Tree, error) checks every handler before
// building the tree. Each field is named after the parameter type and takes
// the corresponding typed context, e.g. func(*router.Context[NoteParams,
// Filters]). Routes without search use router.NoSearch.
package main
