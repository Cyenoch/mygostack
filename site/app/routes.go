package app

import (
	"strings"

	"github.com/Cyenoch/mygostack/router"
)

// PackageSearch holds typed URL search parameters for package pages (?tab=native|ui).
type PackageSearch struct {
	Tab string
}

var packageSearchCodec = newPackageSearchCodec()

func newPackageSearchCodec() router.SearchCodec[PackageSearch] {
	codec := router.Search[PackageSearch]().
		Enum("tab", func(s *PackageSearch) *string { return &s.Tab }, "native", "ui")
	if err := codec.Err(); err != nil {
		panic(err)
	}
	return codec
}

var (
	homeRoute           = router.Route("home", router.Path[router.NoParams]())
	gettingStartedRoute = router.Route("getting-started", router.Path[router.NoParams]().Lit("getting-started"))
	codegenRoute        = router.Route("codegen", router.Path[router.NoParams]().Lit("codegen"))
	packageRoute        = router.RouteWithSearch("package", router.StringPath("/packages/:slug"), packageSearchCodec)
)

func buildRouterTree(state *SiteState) (*router.Tree, error) {
	return router.NewTree(
		router.Node(homeRoute, func(rc *router.Context[router.NoParams, router.NoSearch]) {
			renderHomePage(state, rc)
		}),
		router.Node(gettingStartedRoute, func(rc *router.Context[router.NoParams, router.NoSearch]) {
			renderGettingStartedPage(state, rc)
		}),
		router.Node(codegenRoute, func(rc *router.Context[router.NoParams, router.NoSearch]) {
			renderCodegenPage(state, rc)
		}),
		router.Node(packageRoute, func(rc *router.Context[string, PackageSearch]) {
			renderPackagePage(state, rc)
		}),
		router.WithNotFound(func(path string) {
			renderNotFoundPage(state, path)
		}),
	)
}

func navigateByPath(nav *router.Navigator, path string) {
	switch path {
	case "", "/":
		nav.Push(homeRoute.Target())
	case "/getting-started":
		nav.Push(gettingStartedRoute.Target())
	case "/codegen":
		nav.Push(codegenRoute.Target())
	default:
		if slug, ok := strings.CutPrefix(path, "/packages/"); ok && slug != "" {
			nav.Push(packageRoute.To(slug))
			return
		}
		nav.Push(homeRoute.Target())
	}
}
