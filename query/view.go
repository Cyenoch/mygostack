package query

import "github.com/egoist/mygo/ui"

type viewSlot uint8

const (
	slotLoading viewSlot = iota
	slotError
	slotContent
)

// Render defines the 3 coarse UI slots used by View.
type Render[V any] struct {
	Loading func()
	Error   func(err error, retry func())
	Content func(data ui.Reader[V]) ui.Element
}

// View maps the 6-state query Phase into 3 coarse UI slots via ui.DynamicOn so that
// background SWR transitions (PhaseReady <-> PhaseRefreshing <-> PhaseStaleError <-> PhasePlaceholder)
// never destroy or rebuild the mounted Content subtree.
func View[V any](q *Result[V], r Render[V]) {
	ui.DynamicOn(func() viewSlot {
		switch q.Phase() {
		case PhaseLoading:
			return slotLoading
		case PhaseError:
			return slotError
		default:
			return slotContent
		}
	}, func(slot viewSlot) {
		switch slot {
		case slotLoading:
			if r.Loading != nil {
				ui.Show(func() bool { return q.FetchStatus() != FetchIdle }, r.Loading)
			}
		case slotError:
			if r.Error != nil {
				ui.Dynamic(func() {
					if err := q.Err(); err != nil {
						r.Error(err, q.Refetch)
					}
				})
			}
		case slotContent:
			if r.Content != nil {
				r.Content(q.dataSig)
			}
		}
	})
}

// View mounts content with optional loading and error slots.
func (q *Result[V]) View(r Render[V]) { View(q, r) }

// Async bridges q into a native *ui.Async[V] via ui.NewAsyncSource for ui.Loading,
// ui.Errored, ui.IsPending, and ui.Refresh. Must be called inside a component.
// Each call returns an owner-scoped *ui.Async[V]; cached hits resolve synchronously
// before the first read for zero Loading flash.
func (q *Result[V]) Async() *ui.Async[V] {
	a, src := ui.NewAsyncSource[V]()
	src.OnRetry(q.Refetch)

	type snap struct {
		phase   Phase
		hasData bool
		data    V
		dataVer uint64
		err     error
		fetch   FetchStatus
	}
	var (
		resolved    bool
		resolvedVer uint64
		pending     bool
		errored     bool
		lastVal     V
	)
	resolveIfChanged := func(s snap) {
		if s.hasData && (!resolved || s.dataVer != resolvedVer) {
			src.Resolve(s.data)
			resolved = true
			resolvedVer = s.dataVer
			lastVal = s.data
			errored = false
			pending = false
		}
	}
	sync := func(s snap) {
		switch s.phase {
		case PhaseReady:
			if !resolved || errored || s.dataVer != resolvedVer || pending {
				src.Resolve(s.data)
				resolved = true
				resolvedVer = s.dataVer
				lastVal = s.data
				errored = false
				pending = false
			}
		case PhaseRefreshing, PhasePlaceholder:
			resolveIfChanged(s)
			src.SetPending()
			errored = false
			pending = resolved
		case PhaseError:
			if s.err != nil {
				src.Reject(s.err)
				errored = true
				pending = false
			}
		case PhaseStaleError:
			resolveIfChanged(s)
			if s.err != nil {
				src.Reject(s.err)
				errored = true
				pending = false
			}
		case PhaseLoading:
			if s.fetch != FetchIdle {
				src.SetPending()
				errored = false
				pending = resolved
			} else if resolved && pending {
				src.Resolve(lastVal)
				errored = false
				pending = false
			}
		}
	}

	sync(snap{
		phase:   q.phaseSig.Peek(),
		hasData: q.hasDataSig.Peek(),
		data:    q.dataSig.Peek(),
		dataVer: q.dataVer,
		err:     q.errSig.Peek(),
		fetch:   q.fetchSig.Peek(),
	})
	first := true
	ui.WatchFunc(func() snap {
		return snap{
			phase:   q.phaseSig.Get(),
			hasData: q.hasDataSig.Get(),
			data:    q.dataSig.Get(),
			dataVer: q.dataVer,
			err:     q.errSig.Get(),
			fetch:   q.fetchSig.Get(),
		}
	}, func(cur, _ snap) {
		if first {
			first = false
			return
		}
		sync(cur)
	}, nil)
	return a
}
