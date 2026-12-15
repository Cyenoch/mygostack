package router

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// Target represents a concrete, type-safe navigation destination produced by RouteDef.To.
type Target struct {
	routeID  string
	path     string
	location string
	preload  func(ctx context.Context)
}

// Location returns the canonical path and encoded query string (e.g. "/notes/42?tab=comments").
func (t Target) Location() string {
	if t.location == "" {
		return "/"
	}
	return t.location
}

// Path returns the canonical path without query parameters.
func (t Target) Path() string {
	if t.path == "" {
		return "/"
	}
	return t.path
}

// RouteID returns the target route identifier.
func (t Target) RouteID() string {
	return t.routeID
}

// WithHash appends a fragment identifier to the target location.
func (t Target) WithHash(fragment string) Target {
	if fragment == "" {
		return t
	}
	fragment = strings.TrimPrefix(fragment, "#")
	if i := strings.IndexByte(t.location, '#'); i >= 0 {
		t.location = t.location[:i]
	}
	t.location += "#" + fragment
	return t
}

// TargetOption configures a Target produced by RouteDef.To.
type TargetOption[S any] func(*targetConfig[S])

type targetConfig[S any] struct {
	search    S
	hasSearch bool
	hash      string
}

// WithSearchVal attaches typed search parameters to a navigation Target.
func WithSearchVal[S any](s S) TargetOption[S] {
	return func(c *targetConfig[S]) {
		c.search = s
		c.hasSearch = true
	}
}

type anySegment struct {
	kind segKind
	name string
}

type compiledDef interface {
	defID() string
	defSegments() []anySegment
	defIsLayout() bool
	defParent() compiledDef
	defHasParentLens() bool
	defBuildErr() error
	defUIPattern() string
}

// RouteDef defines a typed leaf route with path parameters P and search parameters S.
type RouteDef[P, S any] struct {
	id         string
	path       PathBuilder[P]
	parent     compiledDef
	hasParent  bool
	parentPath func(P) []string
	mergeFrom  func(*P, any)
	search     SearchCodec[S]
	hasSearch  bool
	preload    func(ctx context.Context, p P, s S)
	title      func(p P, s S) string
	hideTabs   bool
	guards     []GuardFunc
	asyncGuard AsyncGuardFunc
	buildErr   error
}

// LayoutDef defines a typed layout route with path parameters LP and search parameters LS.
// Its Child and ChildWithSearch methods derive nested routes with zero angle brackets.
type LayoutDef[LP, LS any] struct {
	id         string
	path       PathBuilder[LP]
	parent     compiledDef
	hasParent  bool
	parentPath func(LP) []string
	mergeFrom  func(*LP, any)
	search     SearchCodec[LS]
	hasSearch  bool
	preload    func(ctx context.Context, p LP, s LS)
	title      func(p LP, s LS) string
	hideTabs   bool
	guards     []GuardFunc
	asyncGuard AsyncGuardFunc
	buildErr   error
}

// Route defines a leaf route without search parameters (S = NoSearch).
func Route[P any](id string, path PathBuilder[P]) *RouteDef[P, NoSearch] {
	return &RouteDef[P, NoSearch]{
		id:       id,
		path:     path,
		buildErr: path.err,
	}
}

// RouteWithSearch defines a leaf route with typed search parameters S.
func RouteWithSearch[P, S any](id string, path PathBuilder[P], codec SearchCodec[S]) *RouteDef[P, S] {
	return &RouteDef[P, S]{
		id:        id,
		path:      path,
		search:    codec,
		hasSearch: true,
		buildErr:  path.err,
	}
}

// Layout defines a prefix layout route without search parameters (LS = NoSearch).
func Layout[LP any](id string, path PathBuilder[LP]) *LayoutDef[LP, NoSearch] {
	return &LayoutDef[LP, NoSearch]{
		id:       id,
		path:     path,
		buildErr: path.err,
	}
}

// LayoutWithSearch defines a prefix layout route with typed search parameters LS.
func LayoutWithSearch[LP, LS any](id string, path PathBuilder[LP], codec SearchCodec[LS]) *LayoutDef[LP, LS] {
	return &LayoutDef[LP, LS]{
		id:        id,
		path:      path,
		search:    codec,
		hasSearch: true,
		buildErr:  path.err,
	}
}

// Child creates a typed child leaf route nested under this layout (S = NoSearch).
func (l *LayoutDef[LP, LS]) Child[P any](id string, path PathBuilder[P]) *RouteDef[P, NoSearch] {
	return &RouteDef[P, NoSearch]{
		id:       id,
		path:     path,
		parent:   l,
		buildErr: path.err,
	}
}

// ChildWithSearch creates a typed child leaf route nested under this layout with SearchCodec[S].
func (l *LayoutDef[LP, LS]) ChildWithSearch[P, S any](id string, path PathBuilder[P], codec SearchCodec[S]) *RouteDef[P, S] {
	return &RouteDef[P, S]{
		id:        id,
		path:      path,
		parent:    l,
		search:    codec,
		hasSearch: true,
		buildErr:  path.err,
	}
}

// SubLayout creates a nested layout under this layout (LS2 = NoSearch).
func (l *LayoutDef[LP, LS]) SubLayout[P any](id string, path PathBuilder[P]) *LayoutDef[P, NoSearch] {
	return &LayoutDef[P, NoSearch]{
		id:       id,
		path:     path,
		parent:   l,
		buildErr: path.err,
	}
}

// WithSearch attaches or replaces the SearchCodec on a RouteDef, returning the updated typed handle.
func (d *RouteDef[P, S]) WithSearch[NewS any](codec SearchCodec[NewS]) *RouteDef[P, NewS] {
	return &RouteDef[P, NewS]{
		id:         d.id,
		path:       d.path,
		parent:     d.parent,
		hasParent:  d.hasParent,
		parentPath: d.parentPath,
		mergeFrom:  d.mergeFrom,
		search:     codec,
		hasSearch:  true,
		title:      nil,
		hideTabs:   d.hideTabs,
		guards:     d.guards,
		asyncGuard: d.asyncGuard,
		buildErr:   d.buildErr,
	}
}

// WithParent connects child parameter type P to an ancestor layout parameter type LP
// so RouteDef.To(p) encodes ancestor dynamic segments and decoding populates LP inside P.
func (d *RouteDef[P, S]) WithParent[LP any](get func(P) LP, set func(*P, LP)) *RouteDef[P, S] {
	clone := *d
	clone.hasParent = true
	if pLayout, ok := d.parent.(interface{ encodeSegments(LP) []string }); ok {
		clone.parentPath = func(p P) []string {
			return pLayout.encodeSegments(get(p))
		}
		clone.mergeFrom = func(p *P, raw any) {
			if lp, ok := raw.(LP); ok {
				set(p, lp)
			}
		}
	} else {
		clone.buildErr = fmt.Errorf("router: route %q WithParent parent type mismatch", d.id)
	}
	return &clone
}

// WithPreload registers a non-blocking data preload hook run during navigation and Link intent.
func (d *RouteDef[P, S]) WithPreload(fn func(ctx context.Context, p P, s S)) *RouteDef[P, S] {
	clone := *d
	clone.preload = fn
	return &clone
}

// WithTitle sets a dynamic title function for this route.
func (d *RouteDef[P, S]) WithTitle(fn func(p P, s S) string) *RouteDef[P, S] {
	clone := *d
	clone.title = fn
	return &clone
}

// WithHideTabs hides mobile tab bars while this route is displayed (passed to ui.Route.HideTabs).
func (d *RouteDef[P, S]) WithHideTabs(hide bool) *RouteDef[P, S] {
	clone := *d
	clone.hideTabs = hide
	return &clone
}

// WithGuard appends a route guard evaluated before committing navigation to this route.
func (d *RouteDef[P, S]) WithGuard(g ...GuardFunc) *RouteDef[P, S] {
	clone := *d
	clone.guards = append(append([]GuardFunc(nil), d.guards...), g...)
	return &clone
}

// WithAsyncGuard sets an asynchronous guard evaluated after synchronous guards pass.
func (d *RouteDef[P, S]) WithAsyncGuard(g AsyncGuardFunc) *RouteDef[P, S] {
	clone := *d
	clone.asyncGuard = g
	return &clone
}

// WithSearch attaches or replaces the SearchCodec on a LayoutDef.
func (l *LayoutDef[LP, LS]) WithSearch[NewS any](codec SearchCodec[NewS]) *LayoutDef[LP, NewS] {
	return &LayoutDef[LP, NewS]{
		id:         l.id,
		path:       l.path,
		parent:     l.parent,
		hasParent:  l.hasParent,
		parentPath: l.parentPath,
		mergeFrom:  l.mergeFrom,
		search:     codec,
		hasSearch:  true,
		hideTabs:   l.hideTabs,
		guards:     l.guards,
		asyncGuard: l.asyncGuard,
		buildErr:   l.buildErr,
	}
}

// WithPreload registers a non-blocking preload hook on the layout.
func (l *LayoutDef[LP, LS]) WithPreload(fn func(ctx context.Context, p LP, s LS)) *LayoutDef[LP, LS] {
	clone := *l
	clone.preload = fn
	return &clone
}

// WithTitle sets a dynamic title function on the layout.
func (l *LayoutDef[LP, LS]) WithTitle(fn func(p LP, s LS) string) *LayoutDef[LP, LS] {
	clone := *l
	clone.title = fn
	return &clone
}

// WithGuard appends guards evaluated whenever entering this layout.
func (l *LayoutDef[LP, LS]) WithGuard(g ...GuardFunc) *LayoutDef[LP, LS] {
	clone := *l
	clone.guards = append(append([]GuardFunc(nil), l.guards...), g...)
	return &clone
}

// WithAsyncGuard sets an asynchronous guard evaluated when entering this layout.
func (l *LayoutDef[LP, LS]) WithAsyncGuard(g AsyncGuardFunc) *LayoutDef[LP, LS] {
	clone := *l
	clone.asyncGuard = g
	return &clone
}

// WithParent connects nested layout parameter type LP to its parent layout parameter type ParentP.
func (l *LayoutDef[LP, LS]) WithParent[ParentP any](get func(LP) ParentP, set func(*LP, ParentP)) *LayoutDef[LP, LS] {
	clone := *l
	clone.hasParent = true
	if pLayout, ok := l.parent.(interface{ encodeSegments(ParentP) []string }); ok {
		clone.parentPath = func(p LP) []string {
			return pLayout.encodeSegments(get(p))
		}
		clone.mergeFrom = func(p *LP, raw any) {
			if lp, ok := raw.(ParentP); ok {
				set(p, lp)
			}
		}
	} else {
		clone.buildErr = fmt.Errorf("router: layout %q WithParent parent type mismatch", l.id)
	}
	return &clone
}

func (l *LayoutDef[LP, LS]) encodeSegments(p LP) []string {
	var parts []string
	if l.parent != nil {
		if l.parentPath != nil {
			parts = append(parts, l.parentPath(p)...)
		} else if staticLayout, ok := l.parent.(interface{ staticSegments() []string }); ok {
			parts = append(parts, staticLayout.staticSegments()...)
		}
	}
	parts = append(parts, encodeSegments(l.path.segments, p)...)
	return parts
}

func (l *LayoutDef[LP, LS]) staticSegments() []string {
	var parts []string
	if l.parent != nil {
		if staticParent, ok := l.parent.(interface{ staticSegments() []string }); ok {
			parts = append(parts, staticParent.staticSegments()...)
		}
	}
	for _, seg := range l.path.segments {
		if seg.kind == segLiteral {
			parts = append(parts, escapeSegment(seg.name))
		}
	}
	return parts
}

func encodeSegments[P any](specs []segmentSpec[P], p P) []string {
	var parts []string
	for _, seg := range specs {
		switch seg.kind {
		case segLiteral:
			parts = append(parts, escapeSegment(seg.name))
		case segParam:
			parts = append(parts, seg.encode(p))
		case segRest:
			if v := seg.encode(p); v != "" {
				parts = append(parts, v)
			}
		}
	}
	return parts
}

// To constructs a type-safe navigation Target for this route.
func (d *RouteDef[P, S]) To(p P, opts ...TargetOption[S]) Target {
	var cfg targetConfig[S]
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	var parts []string
	if d.parent != nil {
		if d.parentPath != nil {
			parts = append(parts, d.parentPath(p)...)
		} else if staticParent, ok := d.parent.(interface{ staticSegments() []string }); ok {
			parts = append(parts, staticParent.staticSegments()...)
		}
	}
	parts = append(parts, encodeSegments(d.path.segments, p)...)

	pathStr := "/" + strings.Join(parts, "/")
	loc := pathStr

	var searchVal S
	if cfg.hasSearch {
		searchVal = cfg.search
	} else if d.hasSearch && d.search.Decode != nil {
		searchVal = d.search.Decode(NewQueryReader(nil))
	}

	if d.hasSearch && d.search.Encode != nil {
		w := NewQueryWriter()
		d.search.Encode(searchVal, w)
		if encoded := w.Encode(); encoded != "" {
			loc += "?" + encoded
		}
	}

	var preloadFn func(context.Context)
	if d.preload != nil {
		fn := d.preload
		sv := searchVal
		preloadFn = func(ctx context.Context) {
			fn(ctx, p, sv)
		}
	}

	return Target{
		routeID:  d.id,
		path:     pathStr,
		location: loc,
		preload:  preloadFn,
	}
}

func (d *RouteDef[P, S]) ID() string { return d.id }
func (l *LayoutDef[LP, LS]) ID() string { return l.id }

func (d *RouteDef[P, S]) defID() string      { return d.id }
func (d *RouteDef[P, S]) defIsLayout() bool  { return false }
func (d *RouteDef[P, S]) defParent() compiledDef { return d.parent }
func (d *RouteDef[P, S]) defHasParentLens() bool { return d.hasParent }
func (d *RouteDef[P, S]) defBuildErr() error { return d.buildErr }
func (d *RouteDef[P, S]) defSegments() []anySegment {
	return toAnySegments(d.path.segments)
}
func (d *RouteDef[P, S]) defUIPattern() string {
	return buildUIPattern(d.path.segments, false)
}

func (l *LayoutDef[LP, LS]) defID() string      { return l.id }
func (l *LayoutDef[LP, LS]) defIsLayout() bool  { return true }
func (l *LayoutDef[LP, LS]) defParent() compiledDef { return l.parent }
func (l *LayoutDef[LP, LS]) defHasParentLens() bool { return l.hasParent }
func (l *LayoutDef[LP, LS]) defBuildErr() error { return l.buildErr }
func (l *LayoutDef[LP, LS]) defSegments() []anySegment {
	return toAnySegments(l.path.segments)
}
func (l *LayoutDef[LP, LS]) defUIPattern() string {
	return buildUIPattern(l.path.segments, true)
}

func toAnySegments[P any](specs []segmentSpec[P]) []anySegment {
	out := make([]anySegment, len(specs))
	for i, s := range specs {
		out[i] = anySegment{kind: s.kind, name: s.name}
	}
	return out
}

func buildUIPattern[P any](specs []segmentSpec[P], isLayout bool) string {
	parts := make([]string, 0, len(specs)+1)
	for _, s := range specs {
		switch s.kind {
		case segLiteral:
			parts = append(parts, s.name)
		case segParam:
			parts = append(parts, "{"+s.name+"}")
		case segRest:
			parts = append(parts, "{"+s.name+"...}")
		}
	}
	if isLayout {
		parts = append(parts, "{__rest...}")
	}
	return "/" + strings.Join(parts, "/")
}

func hasDynamicSegments(def compiledDef) bool {
	for cur := def; cur != nil; cur = cur.defParent() {
		for _, s := range cur.defSegments() {
			if s.kind != segLiteral {
				return true
			}
		}
	}
	return false
}

func decodeSearchFromLocation[S any](loc string, hasSearch bool, codec SearchCodec[S]) S {
	if !hasSearch || codec.Decode == nil {
		var zero S
		return zero
	}
	u, err := url.Parse(loc)
	if err != nil {
		return codec.Decode(NewQueryReader(nil))
	}
	return codec.Decode(NewQueryReader(u.Query()))
}
