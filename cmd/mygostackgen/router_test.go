package main

import "testing"

func TestRouter(t *testing.T) {
	dir := module(t)
	write(t, dir, "app.go", `package demo
//mygostack:route /orgs/:org/notes/:id search=Filters
type NoteParams struct {
    OrgParams
    ID int64
}
//mygostack:route /files/*rest
type Files struct { Rest string }
//mygostack:route /groups/:g/items/:item
type Pair struct { Group int `+"`path:\"g\"`"+`; Item string }
`)
	write(t, dir, "shared.go", `package demo
type (
    //mygostack:route /orgs/:org
    OrgParams struct { Org string }
    //mygostack:search
    Filters struct {
        Page int `+"`default:\"1\"`"+`
        Text string `+"`query:\"q\"`"+`
        Active bool
        After int64
        Tags []string `+"`query:\"tag\"`"+`
    }
)`)
	write(t, dir, "app_test.go", `package demo
import (
    "testing"
    "github.com/Cyenoch/mygostack/router"
    "github.com/egoist/mygo/ui"
)
func TestRoutes(t *testing.T) {
    if _,err := BindRoutes(Handlers{}); err==nil { t.Fatal("missing handler accepted") }
    org := OrgParams{Org:"acme"}
    note := NoteParams{OrgParams:org, ID:42}
    filters := Filters{Page:1,Text:"test", Active:true, After:1<<40, Tags:[]string{"a","b"}}
    target := NoteParamsRoute.To(note,router.WithSearch(filters))
    if target.Location() != "/orgs/acme/notes/42?active=true&after=1099511627776&q=test&tag=a&tag=b" {t.Fatalf("%s %v",target.Location(),target.Err())}
    rendered := false
    tree,err := BindRoutes(Handlers{
        NoteParams:func(rc *router.Context[NoteParams,Filters]) {
            if rc.Params != note || !FiltersCodec.Equal(rc.Search().Get(),filters) { t.Fatal(rc.Params,rc.Search().Get()) }
            rendered=true
        },
        OrgParams:func(*router.Context[OrgParams,router.NoSearch]){},
        Files:func(*router.Context[Files,router.NoSearch]){},
        Pair:func(*router.Context[Pair,router.NoSearch]){},
    })
    if err!=nil {t.Fatal(err)}
    for id,loc := range map[string]string{
        "NoteParams":target.Location(), "OrgParams":OrgParamsRoute.To(org).Location(),
        "Files":FilesRoute.To(Files{"a/b/c"}).Location(), "Pair":PairRoute.To(Pair{2,"abc"}).Location(),
    } {
        if got,ok:=tree.Match(loc); !ok || got!=id { t.Fatal(id,loc,got) }
    }
    nav:=router.NewNavigator(tree,router.WithInitialLocation(target.Location()))
    tt:=ui.NewTester(func(){nav.View()},300,200)
    defer tt.Close()
    if !rendered { t.Fatal("child not mounted") }
}`)
	testGenerated(t, dir, "app_mygostack_gen.go")
}

func TestInvalidRouter(t *testing.T) {
	for _, tc := range []struct{ src, line, want string }{
		{"route /users/:id\ntype User struct{}", "2:", "id"},
		{"route /users\ntype User struct{ID int}", "3:", "id"},
		{"route /users/:id\ntype User struct{ID bool}", "3:", "bool"},
		{"route /:id/:id\ntype User struct{ID int}", "2:", "duplicate"},
		{"route /:id\ntype User struct{ID int; Id string}", "3:", "duplicate"},
		{"route /*rest\ntype User struct{Rest int}", "3:", "string"},
		{"route /*rest/more\ntype User struct{Rest string}", "2:", "rest"},
		{"route /org/:id\ntype Org struct{ID int}\n//mygostack:route /user/:id\ntype User struct{Org}", "4:", "parent"},
		{"route /org/:id\ntype Org struct{ID int}\n//mygostack:route /org/:id/item/:id\ntype Item struct{Org; ID int}", "4:", "duplicate"},
		{"search\ntype Filters struct{Flag float32}", "3:", "float32"},
		{"search\ntype Filters struct{N int `default:\"xx\"`}", "3:", "default"},
		{"route / search=Missing\ntype Home struct{}", "2:", "Missing"},
	} {
		t.Run(tc.want, func(t *testing.T) { invalid(t, "//mygostack:"+tc.src, tc.line, tc.want) })
	}
}
