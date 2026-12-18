package router

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// Target represents a concrete, type-safe navigation destination produced by RouteDef.To.
type Target struct {
	err      error
	routeID  string
	path     string
	location string
	preload  func(ctx context.Context)
}

// Err reports a target encoding failure. Navigator rejects invalid targets.
func (t Target) Err() error { return t.err }

// Location returns the canonical path and encoded query string (e.g. "/notes/42?tab=comments").
func (t Target) Location() string {
	if t.err != nil {
		return ""
	}
	if t.location == "" {
		return "/"
	}
	return t.location
}

// Path returns the canonical path without query parameters.
func (t Target) Path() string {
	if t.err != nil {
		return ""
	}
	if t.path == "" {
		return "/"
	}
	return t.path
}

// RouteID returns the target route identifier.
func (t Target) RouteID() string {
	return t.routeID
}

// WithHash affects only the target string. MyGo strips fragments on navigation.
func (t Target) WithHash(fragment string) Target {
	fragment = strings.TrimPrefix(fragment, "#")
	if fragment == "" {
		return t
	}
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
}

// WithSearch attaches typed search parameters to a navigation Target.
func WithSearch[S any](s S) TargetOption[S] {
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
	defParent() compiledDef
	defHasParentLens() bool
	defBuildErr() error
}

// RouteDef defines a typed leaf route with path parameters P and search parameters S.
type RouteDef[P, S any] struct {
	id           string
	path         PathBuilder[P]
	parent       compiledDef
	hasParent    bool
	parentPath   func(P) []string
	mergeFrom    func(*P, any)
	search       SearchCodec[S]
	preload      func(ctx context.Context, p P, s S)
	title        func(p P, s S) string
	motion       motionOverride
	hasKeepAlive bool
	discard      bool
	keepKey      func(P, S) string
	hideTabs     bool
	guards       []GuardFunc
	asyncGuard   AsyncGuardFunc
	buildErr     error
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
	preload    func(ctx context.Context, p LP, s LS)
	title      func(p LP, s LS) string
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
		id:       id,
		path:     path,
		search:   codec,
		buildErr: path.err,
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
		id:       id,
		path:     path,
		search:   codec,
		buildErr: path.err,
	}
}

// Child creates a typed child leaf route nested under this layout (S = NoSearch).
func (l *LayoutDef[LP, LS]) Child[P any](id string, path PathBuilder[P]) *RouteDef[P, NoSearch] {
	if l == nil {
		return &RouteDef[P, NoSearch]{id: id, path: path, buildErr: fmt.Errorf("router: %q has nil parent layout", id)}
	}
	return &RouteDef[P, NoSearch]{
		id:       id,
		path:     path,
		parent:   l,
		buildErr: path.err,
	}
}

// ChildWithSearch creates a typed child leaf route nested under this layout with SearchCodec[S].
func (l *LayoutDef[LP, LS]) ChildWithSearch[P, S any](id string, path PathBuilder[P], codec SearchCodec[S]) *RouteDef[P, S] {
	if l == nil {
		return &RouteDef[P, S]{id: id, path: path, search: codec, buildErr: fmt.Errorf("router: %q has nil parent layout", id)}
	}
	return &RouteDef[P, S]{
		id:       id,
		path:     path,
		parent:   l,
		search:   codec,
		buildErr: path.err,
	}
}

// SubLayout creates a nested layout under this layout (LS2 = NoSearch).
func (l *LayoutDef[LP, LS]) SubLayout[P any](id string, path PathBuilder[P]) *LayoutDef[P, NoSearch] {
	if l == nil {
		return &LayoutDef[P, NoSearch]{id: id, path: path, buildErr: fmt.Errorf("router: %q has nil parent layout", id)}
	}
	return &LayoutDef[P, NoSearch]{
		id:       id,
		path:     path,
		parent:   l,
		buildErr: path.err,
	}
}

// WithSearch attaches or replaces the SearchCodec on a RouteDef, returning the updated typed handle.
func (d *RouteDef[P, S]) WithSearch[NewS any](codec SearchCodec[NewS]) *RouteDef[P, NewS] {
	err := d.buildErr
	if err == nil && (d.preload != nil || d.title != nil || d.keepKey != nil) {
		err = fmt.Errorf("router: %q must call WithSearch before search-dependent hooks", d.id)
	}
	return &RouteDef[P, NewS]{
		id:           d.id,
		path:         d.path,
		parent:       d.parent,
		hasParent:    d.hasParent,
		parentPath:   d.parentPath,
		mergeFrom:    d.mergeFrom,
		search:       codec,
		motion:       d.motion,
		hasKeepAlive: d.hasKeepAlive,
		discard:      d.discard,
		hideTabs:     d.hideTabs,
		guards:       d.guards,
		asyncGuard:   d.asyncGuard,
		buildErr:     err,
	}
}

// WithParent connects child parameter type P to an ancestor layout parameter type LP
// so RouteDef.To(p) encodes ancestor dynamic segments and decoding populates LP inside P.
// Children under a dynamic layout that introduce their own parameters should use a
// composite parameter struct with WithParent rather than a single-parameter shorthand.
func (d *RouteDef[P, S]) WithParent[LP any](proj func(*P) *LP) *RouteDef[P, S] {
	clone := *d
	clone.hasParent = false
	clone.parentPath = nil
	clone.mergeFrom = nil
	if clone.buildErr == nil {
		parentPath, mergeFrom, err := bindParent(clone.id, clone.parent, proj)
		if err != nil {
			clone.buildErr = err
		} else {
			clone.hasParent = true
			clone.parentPath = parentPath
			clone.mergeFrom = mergeFrom
		}
	}
	return &clone
}

// WithPreload registers a synchronous hook for navigation and Link intent. Return promptly.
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
	err := l.buildErr
	if err == nil && (l.preload != nil || l.title != nil) {
		err = fmt.Errorf("router: %q must call WithSearch before search-dependent hooks", l.id)
	}
	return &LayoutDef[LP, NewS]{
		id:         l.id,
		path:       l.path,
		parent:     l.parent,
		hasParent:  l.hasParent,
		parentPath: l.parentPath,
		mergeFrom:  l.mergeFrom,
		search:     codec,
		guards:     l.guards,
		asyncGuard: l.asyncGuard,
		buildErr:   err,
	}
}

// WithPreload registers a synchronous layout hook. Return promptly.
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
func (l *LayoutDef[LP, LS]) WithParent[ParentP any](proj func(*LP) *ParentP) *LayoutDef[LP, LS] {
	clone := *l
	clone.hasParent = false
	clone.parentPath = nil
	clone.mergeFrom = nil
	if clone.buildErr == nil {
		parentPath, mergeFrom, err := bindParent(clone.id, clone.parent, proj)
		if err != nil {
			clone.buildErr = err
		} else {
			clone.hasParent = true
			clone.parentPath = parentPath
			clone.mergeFrom = mergeFrom
		}
	}
	return &clone
}

func bindParent[P, LP any](id string, parent compiledDef, proj func(*P) *LP) (func(P) []string, func(*P, any), error) {
	if parent == nil {
		return nil, nil, fmt.Errorf("router: %q WithParent requires a parent layout", id)
	}
	layout, ok := parent.(interface{ encodeSegments(LP) []string })
	if !ok || !validProjection(proj) {
		return nil, nil, fmt.Errorf("router: %q WithParent must project parameters of %q (%T), got %T", id, parent.defID(), parent, proj)
	}
	return func(p P) []string { return layout.encodeSegments(*proj(&p)) }, func(p *P, v any) { *proj(p) = unpack[LP](v) }, nil
}

func unpack[P any](v any) (p P) {
	if v == nil {
		return p
	}
	return v.(P)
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
				parts = append(parts, strings.Split(v, "/")...)
			}
		}
	}
	return parts
}

// Target builds a destination for a NoParams route.
func (d *RouteDef[P, S]) Target() Target { return d.noParams() }

// ToSearch builds a parameterless destination with typed search values.
func (d *RouteDef[P, S]) ToSearch(s S) Target { return d.noParams(WithSearch(s)) }

func (d *RouteDef[P, S]) noParams(opts ...TargetOption[S]) Target {
	var p P
	if _, ok := any(p).(NoParams); !ok {
		return Target{routeID: d.id, err: fmt.Errorf("%w: %q requires To(params)", ErrInvalidParam, d.id)}
	}
	return d.To(p, opts...)
}

// To constructs a type-safe navigation Target for this route.
func (d *RouteDef[P, S]) To(p P, opts ...TargetOption[S]) Target {
	for cur := compiledDef(d); cur != nil; cur = cur.defParent() {
		if err := cur.defBuildErr(); err != nil {
			return Target{routeID: d.id, err: err}
		}
	}
	if missing := missingParentLens(d); missing != nil {
		return Target{routeID: d.id, err: fmt.Errorf("%w: %q under dynamic layout %q requires WithParent(projection)", ErrInvalidParam, missing.defID(), missing.defParent().defID())}
	}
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

	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return Target{routeID: d.id, err: fmt.Errorf("%w: %q contains an empty or dot segment", ErrInvalidParam, d.id)}
		}
	}
	pathStr := "/" + strings.Join(parts, "/")
	loc := pathStr

	var searchVal S
	if cfg.hasSearch {
		searchVal = cfg.search
	} else if d.search.Decode != nil {
		searchVal = d.search.Decode(NewQueryReader(nil))
	}

	if d.search.Encode != nil {
		w := NewQueryWriter(d.search.writerOpts)
		d.search.Encode(searchVal, w)
		if encoded := w.Encode(); encoded != "" {
			loc += "?" + encoded
		}
	}

	var preloadFn func(context.Context)
	if d.preload != nil {
		preloadFn = func(ctx context.Context) {
			s := searchVal
			if d.search.Decode != nil {
				s = decodeSearchFromLocation(loc, d.search)
			}
			d.preload(ctx, p, s)
		}
	}

	return Target{
		routeID:  d.id,
		path:     pathStr,
		location: loc,
		preload:  preloadFn,
	}
}

func (d *RouteDef[P, S]) ID() string    { return d.id }
func (l *LayoutDef[LP, LS]) ID() string { return l.id }

func (d *RouteDef[P, S]) defID() string          { return d.id }
func (d *RouteDef[P, S]) defParent() compiledDef { return d.parent }
func (d *RouteDef[P, S]) defHasParentLens() bool { return d.hasParent }
func (d *RouteDef[P, S]) defBuildErr() error {
	if d.buildErr != nil {
		return d.buildErr
	}
	return d.search.err
}
func (d *RouteDef[P, S]) defSegments() []anySegment {
	return toAnySegments(d.path.segments)
}

func (l *LayoutDef[LP, LS]) defID() string          { return l.id }
func (l *LayoutDef[LP, LS]) defParent() compiledDef { return l.parent }
func (l *LayoutDef[LP, LS]) defHasParentLens() bool { return l.hasParent }
func (l *LayoutDef[LP, LS]) defBuildErr() error {
	if l.buildErr != nil {
		return l.buildErr
	}
	return l.search.err
}
func (l *LayoutDef[LP, LS]) defSegments() []anySegment {
	return toAnySegments(l.path.segments)
}

func toAnySegments[P any](specs []segmentSpec[P]) []anySegment {
	out := make([]anySegment, len(specs))
	for i, s := range specs {
		out[i] = anySegment{kind: s.kind, name: s.name}
	}
	return out
}

func buildUIPattern(specs []anySegment, isLayout bool) string {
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

func missingParentLens(def compiledDef) compiledDef {
	for cur := def; cur != nil && cur.defParent() != nil; cur = cur.defParent() {
		if hasDynamicSegments(cur.defParent()) && !cur.defHasParentLens() {
			return cur
		}
	}
	return nil
}

func decodeSearchFromLocation[S any](loc string, codec SearchCodec[S]) S {
	if codec.Decode == nil {
		var zero S
		return zero
	}
	u, err := url.Parse(loc)
	if err != nil {
		return codec.Decode(NewQueryReader(nil))
	}
	return codec.Decode(NewQueryReader(u.Query()))
}
