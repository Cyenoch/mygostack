// Command mygostackgen generates typed bindings from Go structs and enums.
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
//
// # Tables, enums and actions
//
//	//mygostack:table
//	type Item struct {
//	    Price int64 `table:"cost"`
//	    Updated time.Time
//	    Active bool `table:"active,nosort"`
//	}
//
//	//mygostack:fsm
//	type State uint8
//	const (Idle State = iota; Busy)
//
//	//mygostack:actions
//	type Editor struct {
//	    Save struct{} `action:"save" label:"Save" shortcut:"Mod+S;g i" scope:"editor"`
//	}
//
// ItemFields keeps typed projections for ordered fields, bool and time.Time.
// ItemColumns and ItemSortableIDs share lowercase IDs unless overridden.
// Use sort (default), nosort for a display column, or table:"-" to skip.
// State.String names constants for Mermaid. AllStates returns them in source
// order. MatchState requires every StateCases callback, even for other states.
// BindEditor registers EditorSaveID with EditorHandlers.Save and returns
// cleanup and error. Shortcuts must be distinct and prefix-free in overlapping
// scopes, including global actions (empty scope).
//
// # Database repositories
//
//	//mygostack:db
//	type Store struct {
//	    Queries *Queries
//	    Todos int64 `db:"table=todos"`
//	    Get func(context.Context, int64) (Todo, error) `db:"read,row=todos"`
//	    Edit func(context.Context, Params) error `db:"write,row=todos,key=ID"`
//	}
//
// Run sqlc first. NewStoreRepo(pool, queries, hub) wraps same-package Queries.
// UseGet(key, opts ...db.LiveOptions) tracks a comparable key. A parameterless
// read omits key (for example, UseList(opts ...db.LiveOptions)). Edit(ctx, arg)
// runs through WithTx and publishes after commit. Use table=todos for
// table-wide dependencies or write,all for database-wide invalidation. Review
// scopes whenever generated sqlc sources change.
//
// # AI tools
//
//	// QueryLogs searches recent service logs by cluster and severity.
//	//mygostack:tool name=query_logs
//	type QueryLogs struct {
//	    // Target cluster identifier.
//	    Cluster string            `json:"cluster" tool:"enum=prod-us|prod-eu|canary"`
//	    Limit   int               `json:"limit,omitempty" tool:"desc=Maximum rows"`
//	    Tags    []string          `json:"tags,omitempty"`
//	    Labels  map[string]string `json:"labels,omitempty"`
//	    Cursor  *string           `json:"cursor"`
//	    Secret  string            `json:"-"`
//	}
//
// Tool structs emit QueryLogsToolName, QueryLogsToolSchema (json.RawMessage),
// ToolMetadata() and ToolSchema() without runtime reflection, allowing
// ai.DefineTool to adopt the schema and metadata automatically. Names default
// to snake_case of the Go struct name unless overridden with name=...;
// descriptions default to struct and field doc comments unless overridden with
// desc=... (or single-quoted desc='...' when commas appear in a tag). Exported
// non-pointer fields without omitempty or omitzero are listed in required unless
// tagged tool:"optional" (or tool:"required" to require a pointer/omitempty
// field). Pipe-separated enum=a|b|c validates scalar string, integer and float
// literals at generation time.
package main
