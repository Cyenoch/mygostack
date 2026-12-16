package fsm

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Transition describes an accepted transition and binds helpers to its state generation.
type Transition[S, E comparable] struct {
	From     S
	To       S
	Event    E
	Gen      uint64 // monotonic state-entry generation (guards against stale async events)
	Internal bool
	machine  *Machine[S, E]
}

// Run is Machine.Run bound to this transition's entry. Call it from an
// Action or OnEnter hook. An exited or stopped entry starts no work.
func (t Transition[S, E]) Run(work func(context.Context) E) {
	if t.machine != nil {
		t.machine.run(t.Gen, work)
	}
}

// PostSend marshals ev back to the UI thread only if the machine is still in this Gen.
// It is a no-op when the machine is stopped, has moved to another generation, or has no UIContext.
func (t Transition[S, E]) PostSend(ev E) {
	if t.machine == nil || t.Gen == 0 {
		return
	}
	t.machine.postSendIfGen(t.Gen, ev)
}

type edgeSpec[S, E comparable] struct {
	event    E
	target   S
	internal bool
	guard    func() bool
	action   func(Transition[S, E])
}

type stateSpec[S, E comparable] struct {
	edges      []edgeSpec[S, E]
	onEnter    []func(context.Context, Transition[S, E])
	onExit     []func(Transition[S, E])
	afterDelay time.Duration
	afterEvent E
	afterCount int
}

// StateBuilder configures one state declared by [Builder.State].
type StateBuilder[S, E comparable] struct {
	spec *stateSpec[S, E]
}

func (s *StateBuilder[S, E]) state() *stateSpec[S, E] {
	if s == nil || s.spec == nil {
		panic("fsm: obtain a StateBuilder from Builder.State")
	}
	return s.spec
}

// EdgeBuilder configures one edge and promotes the declaring state's methods
// so another edge or hook can follow in the same chain.
type EdgeBuilder[S, E comparable] struct {
	*StateBuilder[S, E]
	index int
}

func (s *StateBuilder[S, E]) addEdge(edge edgeSpec[S, E]) *EdgeBuilder[S, E] {
	spec := s.state()
	spec.edges = append(spec.edges, edge)
	return &EdgeBuilder[S, E]{StateBuilder: s, index: len(spec.edges) - 1}
}

func (e *EdgeBuilder[S, E]) edge() *edgeSpec[S, E] {
	if e == nil || e.StateBuilder == nil || e.spec == nil || e.index >= len(e.spec.edges) {
		panic("fsm: obtain an EdgeBuilder from On or OnInternal")
	}
	return &e.spec.edges[e.index]
}

// On declares a transition edge triggered by ev to target.
func (s *StateBuilder[S, E]) On(ev E, target S) *EdgeBuilder[S, E] {
	return s.addEdge(edgeSpec[S, E]{event: ev, target: target})
}

// OnInternal declares an internal self-transition triggered by ev that does not
// run OnExit/OnEnter, cancel the active state context, or reset After timers.
func (s *StateBuilder[S, E]) OnInternal(ev E) *EdgeBuilder[S, E] {
	return s.addEdge(edgeSpec[S, E]{event: ev, internal: true})
}

// Guard attaches a predicate to the transition edge. Multiple Guard calls are combined
// with logical AND. Guards must be pure and must not call Send.
func (e *EdgeBuilder[S, E]) Guard(fn func() bool) *EdgeBuilder[S, E] {
	if fn == nil {
		return e
	}
	edge := e.edge()
	if prev := edge.guard; prev != nil {
		edge.guard = func() bool { return prev() && fn() }
	} else {
		edge.guard = fn
	}
	return e
}

// Action attaches a transition-specific callback that executes after the state signal
// updates and before OnEnter. Multiple Action calls run in declaration order.
func (e *EdgeBuilder[S, E]) Action(fn func(Transition[S, E])) *EdgeBuilder[S, E] {
	if fn == nil {
		return e
	}
	edge := e.edge()
	if prev := edge.action; prev != nil {
		edge.action = func(t Transition[S, E]) {
			prev(t)
			fn(t)
		}
	} else {
		edge.action = fn
	}
	return e
}

// OnEnter registers a callback invoked whenever the machine enters the state.
// The provided ctx is canceled immediately upon leaving the state or calling Stop().
func (s *StateBuilder[S, E]) OnEnter(fn func(context.Context, Transition[S, E])) *StateBuilder[S, E] {
	if fn != nil {
		spec := s.state()
		spec.onEnter = append(spec.onEnter, fn)
	}
	return s
}

// OnExit registers a callback invoked when leaving the state or stopping the machine,
// after the state context has been canceled and any After timer has been stopped.
func (s *StateBuilder[S, E]) OnExit(fn func(Transition[S, E])) *StateBuilder[S, E] {
	if fn != nil {
		spec := s.state()
		spec.onExit = append(spec.onExit, fn)
	}
	return s
}

// After schedules ev to fire automatically if the machine remains in the state for d.
// Leaving the state or stopping the machine cancels the timer immediately.
func (s *StateBuilder[S, E]) After(d time.Duration, ev E) *StateBuilder[S, E] {
	spec := s.state()
	spec.afterCount++
	spec.afterDelay = d
	spec.afterEvent = ev
	return s
}

// Builder collects state and transition declarations before compiling an immutable *Def.
type Builder[S, E comparable] struct {
	initial S
	specs   map[S]*stateSpec[S, E]
	order   []S
}

// New creates a new state machine Builder starting in initial.
// The initial state is automatically registered as a declared state.
func New[S, E comparable](initial S) *Builder[S, E] {
	b := &Builder[S, E]{
		initial: initial,
		specs:   make(map[S]*stateSpec[S, E]),
		order:   []S{initial},
	}
	b.specs[initial] = &stateSpec[S, E]{}
	return b
}

// State declares s. Repeated calls extend the same state in declaration order.
func (b *Builder[S, E]) State(s S) *StateBuilder[S, E] {
	if b == nil || b.specs == nil {
		panic("fsm: create a Builder with New before calling State")
	}
	spec, ok := b.specs[s]
	if !ok {
		spec = &stateSpec[S, E]{}
		b.specs[s] = spec
		b.order = append(b.order, s)
	}
	return &StateBuilder[S, E]{spec: spec}
}

type edgeKey[S, E comparable] struct {
	from  S
	event E
}

type compiledEdge[S, E comparable] struct {
	target   S
	internal bool
	guard    func() bool
	action   func(Transition[S, E])
}

type compiledOutEdge[S, E comparable] struct {
	event    E
	target   S
	internal bool
}

type compiledState[S, E comparable] struct {
	onEnter    []func(context.Context, Transition[S, E])
	onExit     []func(Transition[S, E])
	outEdges   []compiledOutEdge[S, E]
	afterDelay time.Duration
	afterEvent E
	hasAfter   bool
}

// Def is a validated, immutable state machine definition safe to share concurrently
// across any number of Machine instances.
type Def[S, E comparable] struct {
	initial    S
	stateOrder []S
	states     map[S]compiledState[S, E]
	edges      map[edgeKey[S, E]][]compiledEdge[S, E]
}

// Build validates the declared states and transitions and compiles an immutable *Def.
func (b *Builder[S, E]) Build() (*Def[S, E], error) {
	if b == nil {
		return nil, errors.New("fsm: nil builder")
	}
	if _, ok := b.specs[b.initial]; !ok {
		return nil, fmt.Errorf("fsm: undeclared initial state %v", b.initial)
	}

	states := make(map[S]compiledState[S, E], len(b.specs))
	edges := make(map[edgeKey[S, E]][]compiledEdge[S, E])
	unguarded := make(map[edgeKey[S, E]]bool)

	for _, s := range b.order {
		spec := b.specs[s]
		if spec.afterCount > 1 {
			return nil, fmt.Errorf("fsm: duplicate After declaration on state %v", s)
		}
		if spec.afterCount == 1 && spec.afterDelay < 0 {
			return nil, fmt.Errorf("fsm: negative After duration %v on state %v", spec.afterDelay, s)
		}

		outEdges := make([]compiledOutEdge[S, E], 0, len(spec.edges))
		for _, e := range spec.edges {
			target := e.target
			if e.internal {
				target = s
			} else if _, ok := b.specs[target]; !ok {
				return nil, fmt.Errorf("fsm: undeclared target state %v from state %v on event %v", target, s, e.event)
			}

			key := edgeKey[S, E]{from: s, event: e.event}
			if unguarded[key] {
				return nil, fmt.Errorf("fsm: duplicate or shadowed edge for state %v and event %v", s, e.event)
			}
			if e.guard == nil {
				unguarded[key] = true
			}

			edges[key] = append(edges[key], compiledEdge[S, E]{
				target:   target,
				internal: e.internal,
				guard:    e.guard,
				action:   e.action,
			})
			outEdges = append(outEdges, compiledOutEdge[S, E]{
				event:    e.event,
				target:   target,
				internal: e.internal,
			})
		}

		states[s] = compiledState[S, E]{
			onEnter:    slices.Clone(spec.onEnter),
			onExit:     slices.Clone(spec.onExit),
			outEdges:   outEdges,
			afterDelay: spec.afterDelay,
			afterEvent: spec.afterEvent,
			hasAfter:   spec.afterCount == 1,
		}
	}

	return &Def[S, E]{
		initial:    b.initial,
		stateOrder: slices.Clone(b.order),
		states:     states,
		edges:      edges,
	}, nil
}

// MustBuild calls Build and panics if validation fails.
func (b *Builder[S, E]) MustBuild() *Def[S, E] {
	def, err := b.Build()
	if err != nil {
		panic(err)
	}
	return def
}

// UnreachableStates returns all declared states that cannot be reached from the
// initial state via any sequence of transitions (ignoring runtime guards).
func (d *Def[S, E]) UnreachableStates() []S {
	if d == nil || len(d.stateOrder) == 0 {
		return nil
	}
	visited := make(map[S]struct{}, len(d.stateOrder))
	queue := []S{d.initial}
	visited[d.initial] = struct{}{}

	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		for _, e := range d.states[cur].outEdges {
			if e.internal {
				continue
			}
			if _, seen := visited[e.target]; !seen {
				visited[e.target] = struct{}{}
				queue = append(queue, e.target)
			}
		}
	}

	var unreachable []S
	for _, s := range d.stateOrder {
		if _, seen := visited[s]; !seen {
			unreachable = append(unreachable, s)
		}
	}
	return unreachable
}

// Mermaid formats the state machine definition as a Mermaid stateDiagram-v2 graph.
// If stateName or eventName is nil, fmt.Sprint is used as a fallback.
func (d *Def[S, E]) Mermaid(stateName func(S) string, eventName func(E) string) string {
	if d == nil {
		return ""
	}
	if stateName == nil {
		stateName = func(s S) string { return fmt.Sprint(s) }
	}
	if eventName == nil {
		eventName = func(e E) string { return fmt.Sprint(e) }
	}

	hasIncoming := make(map[S]bool, len(d.stateOrder))
	for _, s := range d.stateOrder {
		for _, e := range d.states[s].outEdges {
			if !e.internal {
				hasIncoming[e.target] = true
			}
		}
	}

	var sb strings.Builder
	sb.WriteString("stateDiagram-v2\n")
	sb.WriteString("    [*] --> ")
	sb.WriteString(stateName(d.initial))
	sb.WriteByte('\n')

	for _, s := range d.stateOrder {
		st := d.states[s]
		fromName := stateName(s)
		if len(st.outEdges) == 0 && !hasIncoming[s] && s != d.initial {
			sb.WriteString("    ")
			sb.WriteString(fromName)
			sb.WriteByte('\n')
			continue
		}
		for _, e := range st.outEdges {
			sb.WriteString("    ")
			sb.WriteString(fromName)
			sb.WriteString(" --> ")
			sb.WriteString(stateName(e.target))
			sb.WriteString(": ")
			sb.WriteString(eventName(e.event))
			if e.internal {
				sb.WriteString(" (internal)")
			}
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}
