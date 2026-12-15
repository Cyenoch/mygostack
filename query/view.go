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
	Content func()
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
				r.Loading()
			}
		case slotError:
			if r.Error != nil {
				r.Error(q.PeekErr(), q.Refetch)
			}
		case slotContent:
			if r.Content != nil {
				r.Content()
			}
		}
	})
}
