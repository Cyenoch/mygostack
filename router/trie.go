package router

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

// TreeOption configures a compiled routing tree.
type TreeOption func(*Tree)

// WithNotFound sets the fallback renderer when no route matches the path.
func WithNotFound(fn func(path string)) TreeOption {
	return func(t *Tree) {
		t.notFound = fn
	}
}

// WithParamError sets the fallback renderer when a typed parameter fails decoding.
// If unset, parameter decode errors fall back to the NotFound renderer.
func WithParamError(fn func(err error)) TreeOption {
	return func(t *Tree) {
		t.paramErr = fn
	}
}

// TreeItem is a route node or a tree option.
type TreeItem interface{ treeItem() }

func (TreeOption) treeItem() {}

// TreeNode is a page, layout or guard group.
type TreeNode interface {
	TreeItem
	spec() nodeSpec
}

type nodeSpec struct {
	def      compiledDef
	step     compiledStep
	children []TreeNode
	group    bool
}

func (nodeSpec) treeItem()        {}
func (n nodeSpec) spec() nodeSpec { return n }

// BoundNode attaches runtime dependencies without changing a shared definition.
type BoundNode[P, S any] struct {
	nodeSpec
	search SearchCodec[S]
}

// WithGuard appends guards after those on the definition.
func (n BoundNode[P, S]) WithGuard(g ...GuardFunc) BoundNode[P, S] {
	n.step.guards = append(slices.Clip(n.step.guards), g...)
	return n
}

// WithPreload sets the hook for this binding. Hooks run synchronously and must return promptly.
func (n BoundNode[P, S]) WithPreload(fn func(context.Context, P, S)) BoundNode[P, S] {
	n.step.preload = nil
	if fn != nil {
		codec := n.search
		n.step.preload = func(ctx context.Context, raw any, loc string) {
			fn(ctx, unpack[P](raw), decodeSearchFromLocation(loc, codec))
		}
	}
	return n
}

func bindNode[P, S any](
	def compiledDef, path PathBuilder[P], merge func(*P, any), search SearchCodec[S],
	guards []GuardFunc, async AsyncGuardFunc, preload func(context.Context, P, S),
	title func(P, S) string, render func(*Context[P, S], func() ui.Element),
) BoundNode[P, S] {
	n := BoundNode[P, S]{search: search}
	n.def = def
	n.step = compiledStep{routeID: def.defID(), guards: guards, asyncGuard: async,
		decode: func(segs []string, parent any) (any, error) {
			var p P
			if merge != nil {
				merge(&p, parent)
			}
			if err := decodeInto(&p, path.segments, segs); err != nil {
				return nil, err
			}
			return p, nil
		},
		render: func(nav *Navigator, r *ui.Route, raw any, mp *mountedPage, active *routeActiveReader, outlet func() ui.Element) {
			p := unpack[P](raw)
			rc := newPageContext(nav, r, p, search, mp, active)
			if title != nil {
				r.Title(func() string { return title(p, rc.Search().Get()) })
			}
			render(rc, outlet)
		}}
	return n.WithPreload(preload)
}

// Node binds a leaf to its page component.
func Node[P, S any](d *RouteDef[P, S], render func(*Context[P, S])) BoundNode[P, S] {
	if d == nil {
		return BoundNode[P, S]{}
	}
	n := bindNode(d, d.path, d.mergeFrom, d.search, d.guards, d.asyncGuard, d.preload, d.title, func(rc *Context[P, S], _ func() ui.Element) {
		if d.hideTabs {
			rc.UIRoute.HideTabs(true)
		}
		render(rc)
	})
	n.step.motion = d.motion
	n.step.hasKeepAlive = d.hasKeepAlive
	n.step.discard = d.discard
	if d.keepKey != nil {
		n.step.keepKey = func(raw any, loc string) string {
			return d.keepKey(unpack[P](raw), decodeSearchFromLocation(loc, d.search))
		}
	}
	return n
}

// Index binds a layout index route.
func Index[P, S any](d *RouteDef[P, S], render func(*Context[P, S])) BoundNode[P, S] {
	return Node(d, render)
}

// LayoutNode binds a prefix layout to a shell and its children.
func LayoutNode[P, S any](d *LayoutDef[P, S], render func(*Context[P, S], func() ui.Element), children ...TreeNode) BoundNode[P, S] {
	if d == nil {
		return BoundNode[P, S]{}
	}
	n := bindNode(d, d.path, d.mergeFrom, d.search, d.guards, d.asyncGuard, d.preload, d.title, render)
	n.step.isLayout = true
	n.children = children
	return n
}

// GuardGroup applies a guard to descendants without adding a UI layout.
func GuardGroup(guard GuardFunc, children ...TreeNode) TreeNode {
	n := nodeSpec{group: true, children: children}
	if guard != nil {
		n.step.guards = []GuardFunc{guard}
	}
	return n
}

func decodeInto[P any](p *P, specs []segmentSpec[P], segs []string) error {
	for i, spec := range specs {
		switch spec.kind {
		case segLiteral:
			if i >= len(segs) || segs[i] != spec.name {
				return fmt.Errorf("%w: expected %q", ErrInvalidParam, spec.name)
			}
		case segParam:
			if i >= len(segs) {
				return fmt.Errorf("%w: missing %q", ErrInvalidParam, spec.name)
			}
			if err := spec.decode(p, segs[i]); err != nil {
				return err
			}
		case segRest:
			rest := ""
			if i < len(segs) {
				rest = strings.Join(segs[i:], "/")
			}
			if err := spec.decode(p, rest); err != nil {
				return err
			}
			return nil
		}
	}
	return nil
}

type trieNode struct {
	static map[string]*trieNode
	param  *trieParamEdge
	rest   *trieRestEdge

	// Present when a leaf route terminates at this trie node.
	leaf *compiledRoute
}

type trieParamEdge struct {
	name string
	next *trieNode
}

type trieRestEdge struct {
	name string
	leaf *compiledRoute
}

type compiledStep struct {
	motion       motionOverride
	hasKeepAlive bool
	discard      bool
	keepKey      func(any, string) string
	isLayout     bool
	routeID      string
	uiPattern    string
	segCount     int
	hasRest      bool
	guards       []GuardFunc
	asyncGuard   AsyncGuardFunc
	decode       func(segs []string, parentVal any) (any, error)
	preload      func(ctx context.Context, p any, loc string)
	render       func(*Navigator, *ui.Route, any, *mountedPage, *routeActiveReader, func() ui.Element)
}

type compiledRoute struct {
	id         string
	steps      []compiledStep
	hasPreload bool
}

// Tree holds the compiled Static > Param > Rest segment trie and fallback renderers.
type Tree struct {
	root     *trieNode
	notFound func(path string)
	paramErr func(err error)
}

// NewTree compiles the declarative routing tree and fails fast on any path or ID conflicts.
func NewTree(items ...TreeItem) (*Tree, error) {
	t := &Tree{root: &trieNode{}}
	ids := make(map[string]struct{})
	for _, item := range items {
		switch x := item.(type) {
		case TreeOption:
			if x != nil {
				x(t)
			}
		case TreeNode:
			if err := t.compileNode(x, nil, nil, nil, nil, ids); err != nil {
				return nil, err
			}
		case nil:
			return nil, errors.New("router: nil tree item")
		}
	}
	return t, nil
}

func (t *Tree) compileNode(node TreeNode, parent compiledDef, guards []GuardFunc, steps []compiledStep, path []anySegment, ids map[string]struct{}) error {
	if node == nil {
		return errors.New("router: nil child")
	}
	n := node.spec()
	guards = append(slices.Clip(guards), n.step.guards...)
	if !n.group {
		if err := validateDef(n.def, parent); err != nil {
			return err
		}
		step := n.step
		if _, exists := ids[step.routeID]; exists {
			return fmt.Errorf("router: duplicate route/layout ID %q", step.routeID)
		}
		ids[step.routeID] = struct{}{}
		segs := n.def.defSegments()
		path = append(slices.Clip(path), segs...)
		step.segCount = len(segs)
		step.hasRest = len(segs) > 0 && segs[len(segs)-1].kind == segRest
		step.guards = guards
		step.uiPattern = buildUIPattern(segs, step.isLayout)
		steps = append(slices.Clip(steps), step)
		if !step.isLayout {
			cr := &compiledRoute{id: step.routeID, steps: steps, hasPreload: slices.ContainsFunc(steps, func(s compiledStep) bool { return s.preload != nil })}
			return t.insertRoute(cr, path)
		}
		if len(segs) == 0 || step.hasRest {
			return fmt.Errorf("router: layout %q needs a non-empty prefix without rest", step.routeID)
		}
		parent = n.def
		guards = nil
	}
	for _, child := range n.children {
		if err := t.compileNode(child, parent, guards, steps, path, ids); err != nil {
			return err
		}
	}
	return nil
}

func validateDef(def, expectedParent compiledDef) error {
	if def == nil {
		return errors.New("router: nil route definition")
	}
	if err := def.defBuildErr(); err != nil {
		return fmt.Errorf("router: %q: %w", def.defID(), err)
	}
	if def.defID() == "" {
		return errors.New("router: route ID cannot be empty")
	}
	if def.defParent() != expectedParent {
		return fmt.Errorf("router: route %q parent mismatch in tree structure", def.defID())
	}
	if expectedParent != nil && hasDynamicSegments(expectedParent) && !def.defHasParentLens() {
		return fmt.Errorf("router: child %q under dynamic layout %q must call WithParent(projection)", def.defID(), expectedParent.defID())
	}
	return nil
}

func (t *Tree) insertRoute(cr *compiledRoute, segs []anySegment) error {
	cur := t.root
	for i, seg := range segs {
		switch seg.kind {
		case segLiteral:
			if cur.static == nil {
				cur.static = make(map[string]*trieNode)
			}
			next := cur.static[seg.name]
			if next == nil {
				next = &trieNode{}
				cur.static[seg.name] = next
			}
			cur = next
		case segParam:
			if cur.param == nil {
				cur.param = &trieParamEdge{name: seg.name, next: &trieNode{}}
			} else if cur.param.name != seg.name {
				return fmt.Errorf("router: conflicting param names %q and %q at %q (route %q)", cur.param.name, seg.name, buildUIPattern(segs[:i+1], false), cr.id)
			}
			cur = cur.param.next
		case segRest:
			if cur.rest != nil {
				return fmt.Errorf("router: conflicting rest segments %q and %q at %q (route %q)", cur.rest.name, seg.name, buildUIPattern(segs, false), cr.id)
			}
			cur.rest = &trieRestEdge{name: seg.name, leaf: cr}
			return nil
		}
	}
	if cur.leaf != nil {
		return fmt.Errorf("router: duplicate path %q for routes %q and %q", buildUIPattern(segs, false), cur.leaf.id, cr.id)
	}
	cur.leaf = cr
	return nil
}

type routeMatch struct {
	segments   []string
	route      *compiledRoute
	stepParams []any // decoded parameter struct per step in route.steps
}

// Match reports whether loc matches any compiled route in the tree and returns its route ID.
func (t *Tree) Match(loc string) (string, bool) {
	loc, ok := resolveLocation("/", loc)
	if !ok {
		return "", false
	}
	m, err := t.matchSegments(segmentsOfLocation(loc))
	if err != nil || m == nil {
		return "", false
	}
	return m.route.id, true
}

// matchSegments resolves raw path segments against the compiled Static > Param > Rest trie.
func (t *Tree) matchSegments(segs []string) (*routeMatch, error) {
	cr := matchTrie(t.root, segs, 0)
	if cr == nil {
		return nil, nil
	}
	decoded := make([]any, len(cr.steps))
	pos := 0
	var parentVal any
	for i, step := range cr.steps {
		var slice []string
		if step.hasRest {
			slice = segs[min(pos, len(segs)):]
			pos = len(segs)
		} else {
			end := min(pos+step.segCount, len(segs))
			slice = segs[pos:end]
			pos = end
		}
		val, err := step.decode(slice, parentVal)
		if err != nil {
			return nil, err
		}
		decoded[i] = val
		parentVal = val
	}
	return &routeMatch{segments: segs, route: cr, stepParams: decoded}, nil
}

// matchTrie follows strict Static > Param > Rest priority with backtracking.
func matchTrie(node *trieNode, segs []string, idx int) *compiledRoute {
	if node == nil {
		return nil
	}
	if idx == len(segs) {
		if node.leaf != nil {
			return node.leaf
		}
		if node.rest != nil {
			return node.rest.leaf
		}
		return nil
	}
	seg := segs[idx]
	if node.static != nil {
		if next := node.static[seg]; next != nil {
			if m := matchTrie(next, segs, idx+1); m != nil {
				return m
			}
		}
	}
	if node.param != nil {
		if m := matchTrie(node.param.next, segs, idx+1); m != nil {
			return m
		}
	}
	if node.rest != nil {
		return node.rest.leaf
	}
	return nil
}
