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
