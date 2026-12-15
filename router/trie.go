package router

import (
	"context"
	"errors"
	"fmt"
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

// TreeNode represents a declarative node inside NewTree.
type TreeNode interface {
	isTreeNode()
}

type leafTreeNode struct {
	def        compiledDef
	guards     []GuardFunc
	asyncGuard AsyncGuardFunc
	decode     func(segs []string, parentVal any) (any, error)
	preload    func(ctx context.Context, p any, loc string)
	render     func(nav *Navigator, r *ui.Route, p any, pageID uint64, pageLocSig *ui.Signal[string], active ui.Reader[bool])
	uiPat      string
	routeID    string
	titleFn    func(p any, loc string) string
	hideTabs   bool
}

func (leafTreeNode) isTreeNode() {}

type layoutTreeNode struct {
	def        compiledDef
	guards     []GuardFunc
	asyncGuard AsyncGuardFunc
	decode     func(segs []string, parentVal any) (any, error)
	preload    func(ctx context.Context, p any, loc string)
	render     func(nav *Navigator, r *ui.Route, p any, pageID uint64, pageLocSig *ui.Signal[string], active ui.Reader[bool], outlet func() ui.Element)
	uiPat      string
	routeID    string
	children   []TreeNode
}

func (layoutTreeNode) isTreeNode() {}

type guardGroupNode struct {
	guards   []GuardFunc
	children []TreeNode
}

func (guardGroupNode) isTreeNode() {}

// Node binds a typed RouteDef[P, S] to its page component func(*Context[P, S]).
func Node[P, S any](def *RouteDef[P, S], render func(*Context[P, S])) TreeNode {
	return leafTreeNode{
		def:        def,
		guards:     def.guards,
		asyncGuard: def.asyncGuard,
		uiPat:      def.defUIPattern(),
		routeID: def.id,
		decode: func(segs []string, parentVal any) (any, error) {
			var p P
			if def.mergeFrom != nil && parentVal != nil {
				def.mergeFrom(&p, parentVal)
			}
			if err := decodeInto(&p, def.path.segments, segs); err != nil {
				return nil, err
			}
			return p, nil
		},
		preload: func(ctx context.Context, rawP any, loc string) {
			if def.preload == nil {
				return
			}
			p := rawP.(P)
			s := decodeSearchFromLocation(loc, def.hasSearch, def.search)
			def.preload(ctx, p, s)
		},
		render: func(nav *Navigator, r *ui.Route, rawP any, pageID uint64, pageLocSig *ui.Signal[string], active ui.Reader[bool]) {
			p := rawP.(P)
			rc := newPageContext(nav, r, def.id, p, def.hasSearch, def.search, pageID, pageLocSig, active)
			if def.title != nil {
				s := rc.Search()
				r.Title(func() string { return def.title(p, s.Get()) })
			}
			if def.hideTabs {
				r.HideTabs(true)
			}
			render(rc)
		},
	}
}

// Index is an alias for Node for readability when declaring a layout's index route.
func Index[P, S any](def *RouteDef[P, S], render func(*Context[P, S])) TreeNode {
	return Node(def, render)
}

// LayoutNode binds a typed LayoutDef[LP, LS] to its shell component and child TreeNodes.
func LayoutNode[LP, LS any](
	def *LayoutDef[LP, LS],
	render func(rc *Context[LP, LS], outlet func() ui.Element),
	children ...TreeNode,
) TreeNode {
	return layoutTreeNode{
		def:        def,
		guards:     def.guards,
		asyncGuard: def.asyncGuard,
		uiPat:      def.defUIPattern(),
		routeID:  def.id,
		children: children,
		decode: func(segs []string, parentVal any) (any, error) {
			var p LP
			if def.mergeFrom != nil && parentVal != nil {
				def.mergeFrom(&p, parentVal)
			}
			if err := decodeInto(&p, def.path.segments, segs); err != nil {
				return nil, err
			}
			return p, nil
		},
		preload: func(ctx context.Context, rawP any, loc string) {
			if def.preload == nil {
				return
			}
			p := rawP.(LP)
			s := decodeSearchFromLocation(loc, def.hasSearch, def.search)
			def.preload(ctx, p, s)
		},
		render: func(nav *Navigator, r *ui.Route, rawP any, pageID uint64, pageLocSig *ui.Signal[string], active ui.Reader[bool], outlet func() ui.Element) {
			p := rawP.(LP)
			rc := newPageContext(nav, r, def.id, p, def.hasSearch, def.search, pageID, pageLocSig, active)
			if def.title != nil {
				s := rc.Search()
				r.Title(func() string { return def.title(p, s.Get()) })
			}
			if def.hideTabs {
				r.HideTabs(true)
			}
			render(rc, outlet)
		},
	}
}

// GuardGroup applies guards to all descendant routes without inserting a ui.Route.View
// layout node (avoiding the ui.Router k=0 pathless layout trap).
func GuardGroup(guard GuardFunc, children ...TreeNode) TreeNode {
	var guards []GuardFunc
	if guard != nil {
		guards = []GuardFunc{guard}
	}
	return guardGroupNode{
		guards:   guards,
		children: children,
	}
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
	isLayout    bool
	routeID     string
	uiPattern   string
	segCount    int
	hasRest     bool
	guards      []GuardFunc
	asyncGuards []AsyncGuardFunc
	decode      func(segs []string, parentVal any) (any, error)
	preload     func(ctx context.Context, p any, loc string)
	renderLeaf  func(nav *Navigator, r *ui.Route, p any, pageID uint64, pageLocSig *ui.Signal[string], active ui.Reader[bool])
	renderShell func(nav *Navigator, r *ui.Route, p any, pageID uint64, pageLocSig *ui.Signal[string], active ui.Reader[bool], outlet func() ui.Element)
}

type compiledRoute struct {
	id    string
	steps []compiledStep
}

// Tree holds the compiled Static > Param > Rest segment trie and fallback renderers.
type Tree struct {
	root     *trieNode
	notFound func(path string)
	paramErr func(err error)
	byID     map[string]*compiledRoute
}

// NewTree compiles the declarative routing tree and fails fast on any path or ID conflicts.
func NewTree(items ...any) (*Tree, error) {
	t := &Tree{
		root: &trieNode{},
		byID: make(map[string]*compiledRoute),
	}
	var nodes []TreeNode
	for _, item := range items {
		switch x := item.(type) {
		case TreeOption:
			if x != nil {
				x(t)
			}
		case TreeNode:
			if x != nil {
				nodes = append(nodes, x)
			}
		case nil:
		default:
			return nil, fmt.Errorf("router: unsupported NewTree argument %T", item)
		}
	}

	for _, n := range nodes {
		if err := t.compileNode(n, nil, nil, nil); err != nil {
			return nil, err
		}
	}
	return t, nil
}

func (t *Tree) compileNode(node TreeNode, expectedParent compiledDef, inheritedGuards []GuardFunc, prefixSteps []compiledStep) error {
	switch n := node.(type) {
	case guardGroupNode:
		combined := append(append([]GuardFunc(nil), inheritedGuards...), n.guards...)
		for _, ch := range n.children {
			if err := t.compileNode(ch, expectedParent, combined, prefixSteps); err != nil {
				return err
			}
		}
		return nil

	case leafTreeNode:
		if err := validateDef(n.def, expectedParent); err != nil {
			return err
		}
		segs := n.def.defSegments()
		var asyncGuards []AsyncGuardFunc
		if n.asyncGuard != nil {
			asyncGuards = []AsyncGuardFunc{n.asyncGuard}
		}
		step := compiledStep{
			isLayout:    false,
			routeID:     n.routeID,
			uiPattern:   n.uiPat,
			segCount:    len(segs),
			hasRest:     len(segs) > 0 && segs[len(segs)-1].kind == segRest,
			guards:      append(append([]GuardFunc(nil), inheritedGuards...), n.guards...),
			asyncGuards: asyncGuards,
			decode:      n.decode,
			preload:     n.preload,
			renderLeaf:  n.render,
		}
		steps := append(append([]compiledStep(nil), prefixSteps...), step)
		cr := &compiledRoute{id: n.routeID, steps: steps}
		return t.insertRoute(cr)

	case layoutTreeNode:
		if err := validateDef(n.def, expectedParent); err != nil {
			return err
		}
		segs := n.def.defSegments()
		if len(segs) == 0 {
			return fmt.Errorf("router: layout %q must declare at least one static/param prefix segment (use GuardGroup for pathless groups)", n.routeID)
		}
		if segs[len(segs)-1].kind == segRest {
			return fmt.Errorf("router: layout %q cannot end with a rest segment", n.routeID)
		}
		var asyncGuards []AsyncGuardFunc
		if n.asyncGuard != nil {
			asyncGuards = []AsyncGuardFunc{n.asyncGuard}
		}
		step := compiledStep{
			isLayout:    true,
			routeID:     n.routeID,
			uiPattern:   n.uiPat,
			segCount:    len(segs),
			guards:      append(append([]GuardFunc(nil), inheritedGuards...), n.guards...),
			asyncGuards: asyncGuards,
			decode:      n.decode,
			preload:     n.preload,
			renderShell: n.render,
		}
		nextPrefix := append(append([]compiledStep(nil), prefixSteps...), step)
		if _, exists := t.byID[n.routeID]; exists {
			return fmt.Errorf("router: duplicate route/layout ID %q", n.routeID)
		}
		t.byID[n.routeID] = nil // reserve layout ID
		for _, ch := range n.children {
			if err := t.compileNode(ch, n.def, nil, nextPrefix); err != nil {
				return err
			}
		}
		return nil

	default:
		return fmt.Errorf("router: unknown TreeNode %T", node)
	}
}

func validateDef(def, expectedParent compiledDef) error {
	if def == nil {
		return errors.New("router: nil route definition")
	}
	if err := def.defBuildErr(); err != nil {
		return err
	}
	if def.defID() == "" {
		return errors.New("router: route ID cannot be empty")
	}
	if def.defParent() != expectedParent {
		return fmt.Errorf("router: route %q parent mismatch in tree structure", def.defID())
	}
	if expectedParent != nil && hasDynamicSegments(expectedParent) && !def.defHasParentLens() {
		return fmt.Errorf("router: child %q under dynamic layout %q must call WithParent(get, set)", def.defID(), expectedParent.defID())
	}
	return nil
}

func (t *Tree) insertRoute(cr *compiledRoute) error {
	if _, exists := t.byID[cr.id]; exists {
		return fmt.Errorf("router: duplicate route ID %q", cr.id)
	}
	t.byID[cr.id] = cr

	cur := t.root
	for stepIdx, step := range cr.steps {
		var segs []anySegment
		if step.isLayout {
			// Reconstruct layout segments from uiPattern minus trailing {__rest...}.
			segs = parsePatternSegments(step.uiPattern, true)
		} else {
			segs = parsePatternSegments(step.uiPattern, false)
		}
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
					return fmt.Errorf("router: conflicting param names %q and %q at same depth (route %q)", cur.param.name, seg.name, cr.id)
				}
				cur = cur.param.next
			case segRest:
				if stepIdx != len(cr.steps)-1 || i != len(segs)-1 {
					return fmt.Errorf("router: rest segment %q must be terminal (route %q)", seg.name, cr.id)
				}
				if cur.rest != nil {
					return fmt.Errorf("router: conflicting rest segments %q and %q (route %q)", cur.rest.name, seg.name, cr.id)
				}
				cur.rest = &trieRestEdge{name: seg.name, leaf: cr}
				return nil
			}
		}
	}
	if cur.leaf != nil {
		return fmt.Errorf("router: duplicate path for routes %q and %q", cur.leaf.id, cr.id)
	}
	cur.leaf = cr
	return nil
}

func parsePatternSegments(pattern string, stripLayoutRest bool) []anySegment {
	trimmed := strings.Trim(pattern, "/")
	if trimmed == "" {
		return nil
	}
	parts := strings.Split(trimmed, "/")
	if stripLayoutRest && len(parts) > 0 && parts[len(parts)-1] == "{__rest...}" {
		parts = parts[:len(parts)-1]
	}
	out := make([]anySegment, 0, len(parts))
	for _, p := range parts {
		if len(p) >= 2 && p[0] == '{' && p[len(p)-1] == '}' {
			inner := p[1 : len(p)-1]
			if name, ok := strings.CutSuffix(inner, "..."); ok {
				out = append(out, anySegment{kind: segRest, name: name})
			} else {
				out = append(out, anySegment{kind: segParam, name: inner})
			}
		} else {
			out = append(out, anySegment{kind: segLiteral, name: p})
		}
	}
	return out
}

type routeMatch struct {
	route      *compiledRoute
	stepParams []any // decoded parameter struct per step in route.steps
}

// Match reports whether loc matches any compiled route in the tree and returns its route ID.
func (t *Tree) Match(loc string) (string, bool) {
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
	return &routeMatch{route: cr, stepParams: decoded}, nil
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
