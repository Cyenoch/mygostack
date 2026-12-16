// DB oracles verifying Collection first-insertion order, multi-key Delete index
// compaction, and Tx error/panic/concurrent-conflict isolation (L-DB-1), plus
// UseLive Running -> RunningDirty coalescing and Optimistic overlay lifecycles
// inside testing/synctest bubbles (L-DB-3).
//
//	col.Upsert(r1, r2); col.Upsert(r1Updated) // -> preserves r1's original slot
//	col.Tx(func(b *db.Batch[int, row]) error { ...; panic("abort") }) // -> 0 mutations, 0 Hub events
//	finish, _ := live.Optimistic(patch); finish(nil) // -> holds patch across RunningDirty until read succeeds
package db_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Cyenoch/mygostack/db"
	"github.com/Cyenoch/mygostack/internal/oracle"
	"github.com/egoist/mygo/ui"
)

// =============================================================================
// L-DB-1: Collection Insertion Order, Multi-Delete Compaction & Tx Isolation
// =============================================================================

type dbItem struct {
	Key int
	Val string
}

type dcOpKind uint8

const (
	dcUpsert dcOpKind = iota
	dcDeleteMulti
	dcTxCommit
	dcTxNoOp
	dcTxError
	dcTxPanic
	dcTxConcurrentConflict
)

var dcKindNames = [...]string{
	"dcUpsert", "dcDeleteMulti", "dcTxCommit", "dcTxNoOp",
	"dcTxError", "dcTxPanic", "dcTxConcurrentConflict",
}

type dcOp struct {
	Kind   dcOpKind
	K1     int // 0..5
	K2     int // 0..5
	K3     int // 0..5
	ValTag uint8
}

func decodeDCOps(b *oracle.ByteStream) []dcOp {
	n := b.Len(2, 20)
	ops := make([]dcOp, n)
	for i := range n {
		ops[i] = dcOp{
			Kind:   dcOpKind(b.IntRange(0, int(dcTxConcurrentConflict))),
			K1:     b.IntRange(0, 5),
			K2:     b.IntRange(0, 5),
			K3:     b.IntRange(0, 5),
			ValTag: uint8(b.IntRange(0, 7)),
		}
	}
	return ops
}

func formatDCOp(op dcOp) string {
	k := "dcOpKind(255)"
	if int(op.Kind) < len(dcKindNames) {
		k = dcKindNames[op.Kind]
	}
	return fmt.Sprintf("{Kind: %s, K1: %d, K2: %d, K3: %d, ValTag: %d}",
		k, op.K1, op.K2, op.K3, op.ValTag)
}

type dcObs struct {
	RowsSpec     string
	GetAgrees    bool
	DraftAgreed  bool
	Outcome      string
	AllEvents    int
	RowEventsSum int
}

func formatDCObs(o dcObs) string {
	return fmt.Sprintf("rows=[%s] getOK=%v draftOK=%v out=%s allEv=%d rowEv=%d",
		o.RowsSpec, o.GetAgrees, o.DraftAgreed, o.Outcome, o.AllEvents, o.RowEventsSum)
}

func naiveUpsert(rows []dbItem, items ...dbItem) ([]dbItem, map[int]bool) {
	out := slices.Clone(rows)
	touched := make(map[int]bool)
	for _, it := range items {
		touched[it.Key] = true
		idx := slices.IndexFunc(out, func(r dbItem) bool { return r.Key == it.Key })
		if idx >= 0 {
			out[idx] = it
		} else {
			out = append(out, it)
		}
	}
	return out, touched
}

func naiveDelete(rows []dbItem, keys ...int) ([]dbItem, map[int]bool) {
	touched := make(map[int]bool)
	var out []dbItem
	for _, r := range rows {
		if slices.Contains(keys, r.Key) {
			touched[r.Key] = true
			continue
		}
		out = append(out, r)
	}
	return out, touched
}

func formatDBRows(rows []dbItem) string {
	var b strings.Builder
	for i, r := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%d:%s", r.Key, r.Val)
	}
	return b.String()
}

func modelDBCollection(ops []dcOp) []dcObs {
	var rows []dbItem
	allEvents := 0
	var rowEvents [6]int

	publish := func(touched map[int]bool) {
		if len(touched) == 0 {
			return
		}
		allEvents++
		for k := range touched {
			if k >= 0 && k < len(rowEvents) {
				rowEvents[k]++
			}
		}
	}

	out := make([]dcObs, len(ops))
	for step, op := range ops {
		v1 := fmt.Sprintf("v%d", op.ValTag)
		v2 := fmt.Sprintf("w%d", op.ValTag)
		outcome := "ok"
		switch op.Kind {
		case dcUpsert:
			var touched map[int]bool
			rows, touched = naiveUpsert(rows, dbItem{op.K1, v1}, dbItem{op.K2, v2})
			publish(touched)
		case dcDeleteMulti:
			var touched map[int]bool
			rows, touched = naiveDelete(rows, op.K1, op.K2, op.K3)
			publish(touched)
		case dcTxCommit:
			d1, t1 := naiveUpsert(rows, dbItem{op.K1, "tx:" + v1}, dbItem{op.K2, "tx:" + v2})
			d2, t2 := naiveDelete(d1, op.K3)
			for k := range t2 {
				t1[k] = true
			}
			rows = d2
			publish(t1)
		case dcTxNoOp:
			// Concurrent committed write while draft makes zero mutations:
			// no-op Tx must return nil without clobbering the concurrent write or emitting extra Hub events.
			var touched map[int]bool
			rows, touched = naiveUpsert(rows, dbItem{op.K2, "noop-bg:" + v2})
			publish(touched)
		case dcTxError:
			outcome = "err"
		case dcTxPanic:
			outcome = "panic"
		case dcTxConcurrentConflict:
			// Interleaved concurrent Upsert(K2) commits and bumps rev; outer Tx returns ErrConflict.
			var touched map[int]bool
			rows, touched = naiveUpsert(rows, dbItem{op.K2, "win:" + v2})
			publish(touched)
			outcome = "conflict"
		}

		rowSum := 0
		for _, c := range rowEvents {
			rowSum += c
		}
		out[step] = dcObs{
			RowsSpec:     formatDBRows(rows),
			GetAgrees:    true,
			DraftAgreed:  true,
			Outcome:      outcome,
			AllEvents:    allEvents,
			RowEventsSum: rowSum,
		}
	}
	return out
}

func verifyBatchGetAgrees(rows []dbItem, getFn func(int) (dbItem, bool)) bool {
	expected := make(map[int]dbItem, len(rows))
	for _, r := range rows {
		expected[r.Key] = r
	}
	for k := range 6 {
		got, ok := getFn(k)
		want, wantOK := expected[k]
		if ok != wantOK || (ok && got != want) {
			return false
		}
	}
	return true
}

func driveDBCollection(ops []dcOp, observe func(int, string, dcObs), corruptPublishOnErr bool) {
	col := db.NewCollection(func(r dbItem) int { return r.Key })
	allEvents := 0
	var rowEvents [6]int
	stops := make([]func(), 0, 7)
	stops = append(stops, col.Hub().Subscribe(col.Table().All(), func() { allEvents++ }))
	for k := range 6 {
		key := k
		stops = append(stops, col.Hub().Subscribe(col.Table().Row(key), func() { rowEvents[key]++ }))
	}
	defer func() {
		for _, stop := range stops {
			stop()
		}
	}()

	errAbort := errors.New("tx-abort")

	for step, op := range ops {
		v1 := fmt.Sprintf("v%d", op.ValTag)
		v2 := fmt.Sprintf("w%d", op.ValTag)
		outcome := "ok"
		draftAgreed := true

		switch op.Kind {
		case dcUpsert:
			col.Upsert(dbItem{op.K1, v1}, dbItem{op.K2, v2})
		case dcDeleteMulti:
			col.Delete(op.K1, op.K2, op.K3)
		case dcTxCommit:
			err := col.Tx(func(b *db.Batch[int, dbItem]) error {
				// Concurrent no-op delete of an absent key must NOT bump rev or cause ErrConflict.
				col.Delete(999)
				b.Upsert(dbItem{op.K1, "tx:" + v1}, dbItem{op.K2, "tx:" + v2})
				b.Delete(op.K3)
				draftAgreed = verifyBatchGetAgrees(b.Rows(), b.Get)
				return nil
			})
			if err != nil {
				outcome = "unexpected:" + err.Error()
			}
		case dcTxNoOp:
			err := col.Tx(func(b *db.Batch[int, dbItem]) error {
				b.Delete(999)
				draftAgreed = verifyBatchGetAgrees(b.Rows(), b.Get)
				col.Upsert(dbItem{op.K2, "noop-bg:" + v2})
				return nil
			})
			if err != nil {
				outcome = "unexpected:" + err.Error()
			}
		case dcTxError:
			err := col.Tx(func(b *db.Batch[int, dbItem]) error {
				b.Upsert(dbItem{op.K1, "discard:" + v1})
				b.Delete(op.K2)
				draftAgreed = verifyBatchGetAgrees(b.Rows(), b.Get)
				return errAbort
			})
			if errors.Is(err, errAbort) {
				outcome = "err"
			} else {
				outcome = fmt.Sprintf("wrong:%v", err)
			}
			if corruptPublishOnErr {
				var ch db.Changes
				ch.Touch(col.Table().Row(op.K1))
				col.Hub().Publish(&ch)
			}
		case dcTxPanic:
			func() {
				defer func() {
					if r := recover(); r != nil {
						outcome = "panic"
					}
				}()
				_ = col.Tx(func(b *db.Batch[int, dbItem]) error {
					b.Upsert(dbItem{op.K1, "panic:" + v1})
					b.Delete(op.K2, op.K3)
					panic("tx-boom")
				})
			}()
		case dcTxConcurrentConflict:
			err := col.Tx(func(b *db.Batch[int, dbItem]) error {
				b.Upsert(dbItem{op.K1, "stale-draft:" + v1})
				// Interleaved committed write while draft is open.
				col.Upsert(dbItem{op.K2, "win:" + v2})
				return nil
			})
			if errors.Is(err, db.ErrConflict) {
				outcome = "conflict"
			} else {
				outcome = fmt.Sprintf("wrong:%v", err)
			}
		}

		curRows := col.Rows()
		rowSum := 0
		for _, c := range rowEvents {
			rowSum += c
		}
		observe(step, "collection", dcObs{
			RowsSpec:     formatDBRows(curRows),
			GetAgrees:    verifyBatchGetAgrees(curRows, col.Get),
			DraftAgreed:  draftAgreed,
			Outcome:      outcome,
			AllEvents:    allEvents,
			RowEventsSum: rowSum,
		})
	}
}

func propDBCollection() oracle.Property[dcOp, dcObs, dcObs] {
	const lawID = "collection-insertion-order-and-tx-isolation"
	return oracle.Property[dcOp, dcObs, dcObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "Across Upsert, multi-key Delete, and Collection.Tx (commit, no-op, error, panic, and concurrent ErrConflict), Rows preserves first-insertion order on updates and compacts deletions cleanly, Get agrees with Rows at every key, and failed/panicking/conflicted Tx calls leave Rows and Hub subscribers unchanged.",
			Authority: "db/collection.go#Collection, db/collection.go#Collection.Tx, db/hub.go#Hub.Publish GoDoc",
		},
		Owns:       []string{"db/collection.go#Collection.Upsert", "db/collection.go#Batch.Delete", "db/collection.go#Collection.Tx"},
		Decode:     decodeDCOps,
		FormatOp:   formatDCOp,
		DigestObs:  formatDCObs,
		FixedSeeds: []uint64{0xA101, 0xA102},
		Runs:       100,
		States: []string{
			"collection-tx-panic-mid-batch",
			"collection-tx-concurrent-conflict",
			"multi-delete-index-compaction",
		},
		Constructed: []oracle.Constructed[dcOp]{
			{
				Name:   "multi-delete-panic-and-conflict",
				Enters: []string{"collection-tx-panic-mid-batch", "collection-tx-concurrent-conflict", "multi-delete-index-compaction"},
				Build: func(_ []dcOp) []dcOp {
					return []dcOp{
						{Kind: dcUpsert, K1: 0, K2: 1, ValTag: 1},
						{Kind: dcUpsert, K1: 2, K2: 3, ValTag: 2},
						{Kind: dcDeleteMulti, K1: 0, K2: 2, K3: 5},
						{Kind: dcTxPanic, K1: 4, K2: 1, K3: 3, ValTag: 3},
						{Kind: dcTxConcurrentConflict, K1: 1, K2: 4, ValTag: 4},
						{Kind: dcTxCommit, K1: 1, K2: 2, K3: 4, ValTag: 6},
						{Kind: dcTxNoOp, K1: 0, K2: 5, ValTag: 7},
						{Kind: dcTxError, K1: 1, K2: 3, ValTag: 5},
					}
				},
			},
		},
		Model: modelDBCollection,
		Reached: func(ops []dcOp, trace []oracle.Record[dcObs], _ []dcObs) []string {
			var out []string
			sawPanic, sawConflict, sawMultiDel := false, false, false
			for i := range len(trace) {
				op := ops[i]
				cur := trace[i].Value
				if !sawPanic && op.Kind == dcTxPanic && cur.Outcome == "panic" {
					sawPanic = true
					out = append(out, "collection-tx-panic-mid-batch")
				}
				if !sawConflict && op.Kind == dcTxConcurrentConflict && cur.Outcome == "conflict" {
					sawConflict = true
					out = append(out, "collection-tx-concurrent-conflict")
				}
				if !sawMultiDel && i > 0 && op.Kind == dcDeleteMulti &&
					strings.Count(trace[i-1].Value.RowsSpec, ":")-strings.Count(cur.RowsSpec, ":") >= 2 {
					sawMultiDel = true
					out = append(out, "multi-delete-index-compaction")
				}
			}
			return out
		},
		Driver: func(_ *oracle.Env, ops []dcOp, observe func(int, string, dcObs)) {
			driveDBCollection(ops, observe, false)
		},
		Check: func(_ []dcOp, trace []oracle.Record[dcObs], expected []dcObs) oracle.Verdict {
			for _, rec := range trace {
				e, a := expected[rec.Step], rec.Value
				if !a.GetAgrees || !a.DraftAgreed {
					return oracle.Violate(rec.Step, "get-rows-index-agreement", lawID,
						fmt.Sprintf("Get disagreed with Rows (col=%v, draft=%v)", a.GetAgrees, a.DraftAgreed))
				}
				if e.AllEvents != a.AllEvents || e.RowEventsSum != a.RowEventsSum {
					return oracle.Violate(rec.Step, "hub-publish-isolation", lawID,
						fmt.Sprintf("got hub=(all=%d,rows=%d), want (all=%d,rows=%d)", a.AllEvents, a.RowEventsSum, e.AllEvents, e.RowEventsSum))
				}
				if v := oracle.Differs(rec.Step, "collection", lawID, a, e, formatDCObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[dcOp, dcObs]{
			{
				Name:            "publish-hub-event-on-aborted-tx",
				LawID:           lawID,
				ConstructedName: "multi-delete-panic-and-conflict",
				MutantDriver: func(_ *oracle.Env, ops []dcOp, observe func(int, string, dcObs)) {
					driveDBCollection(ops, observe, true)
				},
			},
		},
	}
}

func TestOracleDBCollection(t *testing.T) {
	prop := propDBCollection()
	prop.RunTest(t)
}

func FuzzOracleDBCollection(f *testing.F) {
	prop := propDBCollection()
	prop.RunFuzz(f)
}

// =============================================================================
// L-DB-3: UseLive Running -> RunningDirty Convergence & Optimistic Overlay
// =============================================================================

func drainDBUI(env *oracle.Env, tt *ui.Tester) {
	for range 4 {
		env.Settle()
		if tt != nil {
			tt.Frame()
		}
	}
	env.Settle()
}

type dlOpKind uint8

const (
	dlUpsertKey dlOpKind = iota
	dlCompleteRead
	dlRefresh
	dlOptimisticStart
	dlOptimisticFinish
	dlSetActive
	dlSwitchKey
	dlSetMounted
)

var dlKindNames = [...]string{
	"dlUpsertKey", "dlCompleteRead", "dlRefresh", "dlOptimisticStart",
	"dlOptimisticFinish", "dlSetActive", "dlSwitchKey", "dlSetMounted",
}

type dlOp struct {
	Kind   dlOpKind
	Key    int // 0 or 1
	ValTag uint8
	Flag   bool // succeed / active / mounted
}

func decodeDLOps(b *oracle.ByteStream) []dlOp {
	n := b.Len(2, 18)
	ops := make([]dlOp, n)
	for i := range n {
		roll := b.IntRange(0, 99)
		var op dlOp
		op.Key = b.IntRange(0, 1)
		op.ValTag = uint8(b.IntRange(0, 5))
		op.Flag = b.Bool()
		switch {
		case roll < 22:
			op.Kind = dlUpsertKey
		case roll < 46:
			op.Kind = dlCompleteRead
		case roll < 56:
			op.Kind = dlRefresh
		case roll < 68:
			op.Kind = dlOptimisticStart
		case roll < 80:
			op.Kind = dlOptimisticFinish
		case roll < 88:
			op.Kind = dlSetActive
		case roll < 95:
			op.Kind = dlSwitchKey
		default:
			op.Kind = dlSetMounted
		}
		ops[i] = op
	}
	return ops
}

func formatDLOp(op dlOp) string {
	k := "dlOpKind(255)"
	if int(op.Kind) < len(dlKindNames) {
		k = dlKindNames[op.Kind]
	}
	return fmt.Sprintf("{Kind: %s, Key: %d, ValTag: %d, Flag: %v}",
		k, op.Key, op.ValTag, op.Flag)
}

type dlObs struct {
	State        string
	Value        string
	HasErr       bool
	WorkerParked bool
	OptRejected  bool
}

func formatDLObs(o dlObs) string {
	return fmt.Sprintf("state=%s val=%q err=%v worker=%v optRej=%v",
		o.State, o.Value, o.HasErr, o.WorkerParked, o.OptRejected)
}

func liveStateStr(s db.LiveState) string {
	switch s {
	case db.Idle:
		return "Idle"
	case db.Running:
		return "Running"
	case db.RunningDirty:
		return "RunningDirty"
	case db.Paused:
		return "Paused"
	case db.Closed:
		return "Closed"
	default:
		return "Unknown"
	}
}

type dlRefPatch struct {
	val       string
	committed bool
}

type dlRefModel struct {
	dbVals       [2]string
	mounted      bool
	active       bool
	key          int
	state        db.LiveState
	baseVal      string
	baseErr      bool
	patch        *dlRefPatch
	workerParked bool
}

func newDLRefModel() *dlRefModel {
	return &dlRefModel{
		dbVals:       [2]string{"init0", "init1"},
		mounted:      true,
		active:       true,
		key:          0,
		state:        db.Running,
		workerParked: true,
	}
}

func (m *dlRefModel) refresh() {
	if !m.mounted {
		return
	}
	switch m.state {
	case db.Idle:
		m.state = db.Running
		m.workerParked = true
	case db.Running:
		m.state = db.RunningDirty
	}
}

func (m *dlRefModel) visibleVal() string {
	if m.patch != nil {
		return m.patch.val
	}
	return m.baseVal
}

func modelDBUseLive(ops []dlOp) []dlObs {
	m := newDLRefModel()
	out := make([]dlObs, len(ops))
	for step, op := range ops {
		optRej := false
		k := op.Key % 2
		val := fmt.Sprintf("v%d:%d", k, op.ValTag)
		switch op.Kind {
		case dlUpsertKey:
			m.dbVals[k] = val
			if m.mounted && m.active && m.key == k {
				m.refresh()
			}
		case dlCompleteRead:
			if m.mounted && m.active && m.workerParked {
				if m.state == db.RunningDirty {
					// Dirty read restarts a fresh worker immediately.
					m.state = db.Running
					m.workerParked = true
				} else {
					m.workerParked = false
					if op.Flag {
						m.baseVal = m.dbVals[m.key]
						m.baseErr = false
						if m.patch != nil && m.patch.committed {
							m.patch = nil
						}
					} else {
						m.baseErr = true
					}
					m.state = db.Idle
				}
			}
		case dlRefresh:
			if m.mounted {
				m.refresh()
			}
		case dlOptimisticStart:
			if !m.mounted || m.patch != nil || m.state == db.Paused || m.state == db.Closed {
				optRej = true
			} else {
				m.patch = &dlRefPatch{val: fmt.Sprintf("opt(%s):%d", m.baseVal, op.ValTag)}
			}
		case dlOptimisticFinish:
			if m.mounted && m.patch != nil && !m.patch.committed {
				if !op.Flag {
					m.patch = nil
				} else {
					m.patch.committed = true
					m.refresh()
				}
			}
		case dlSetActive:
			if m.active != op.Flag {
				m.active = op.Flag
				if m.mounted {
					if !m.active {
						m.workerParked = false
						m.state = db.Paused
					} else {
						m.state = db.Running
						m.workerParked = true
					}
				}
			}
		case dlSwitchKey:
			if m.key != k {
				m.key = k
				if m.mounted {
					m.workerParked = false
					m.baseVal = ""
					m.baseErr = false
					m.patch = nil
					if !m.active {
						m.state = db.Paused
					} else {
						m.state = db.Running
						m.workerParked = true
					}
				}
			}
		case dlSetMounted:
			if m.mounted != op.Flag {
				m.mounted = op.Flag
				if !m.mounted {
					m.workerParked = false
					m.patch = nil
					m.state = db.Closed
				} else {
					m.baseVal = ""
					m.baseErr = false
					m.patch = nil
					if !m.active {
						m.state = db.Paused
						m.workerParked = false
					} else {
						m.state = db.Running
						m.workerParked = true
					}
				}
			}
		}

		out[step] = dlObs{
			State:        liveStateStr(m.state),
			Value:        m.visibleVal(),
			HasErr:       m.baseErr,
			WorkerParked: m.workerParked,
			OptRejected:  optRej,
		}
	}
	return out
}

func driveDBUseLive(env *oracle.Env, ops []dlOp, observe func(int, string, dlObs), corruptDropDirtyReread bool) {
	gates := env.NewGatePool()
	col := db.NewCollection(func(r dbItem) int { return r.Key })
	col.Upsert(dbItem{0, "init0"}, dbItem{1, "init1"})

	var workerCount atomic.Int32
	readOutCh := make(chan bool, 4)

	mountSig := ui.NewSignal(true)
	activeSig := ui.NewSignal(true)
	keySig := ui.NewSignal(0)
	var live *db.Live[string]

	tt := ui.NewTester(func() {
		ui.Show(mountSig.Get, func() {
			live = db.UseLive(
				col.Hub(),
				keySig.Get,
				func(k int) db.Dependency { return col.Table().Row(k) },
				func(ctx context.Context, k int) (string, error) {
					workerCount.Add(1)
					defer workerCount.Add(-1)
					if !gates.Await(ctx, "live-read") {
						return "", ctx.Err()
					}
					ok := true
					select {
					case ok = <-readOutCh:
					default:
					}
					if !ok {
						return "", errors.New("read-fail")
					}
					item, exists := col.Get(k)
					if !exists {
						return "", nil
					}
					return item.Val, nil
				},
				db.LiveOptions{Active: activeSig},
			)
		})
	}, 240, 140)

	env.Defer(func() {
		gates.ReleaseAll()
		tt.Close()
		env.Settle()
	})
	drainDBUI(env, tt)

	var finishOpt func(error)

	for step, op := range ops {
		optRej := false
		k := op.Key % 2
		val := fmt.Sprintf("v%d:%d", k, op.ValTag)
		wasDirtyBeforeComplete := live != nil && live.Peek().State == db.RunningDirty

		switch op.Kind {
		case dlUpsertKey:
			col.Upsert(dbItem{k, val})
		case dlCompleteRead:
			if workerCount.Load() > 0 {
				for len(readOutCh) > 0 {
					<-readOutCh
				}
				readOutCh <- op.Flag
				gates.ReleaseLabel("live-read")
			}
		case dlRefresh:
			if mountSig.Peek() && live != nil {
				live.Refresh()
			}
		case dlOptimisticStart:
			if !mountSig.Peek() || live == nil {
				optRej = true
			} else {
				fin, err := live.Optimistic(func(base string) string {
					return fmt.Sprintf("opt(%s):%d", base, op.ValTag)
				})
				if err != nil {
					optRej = true
				} else {
					finishOpt = fin
				}
			}
		case dlOptimisticFinish:
			if mountSig.Peek() && finishOpt != nil {
				fn := finishOpt
				finishOpt = nil
				if op.Flag {
					fn(nil)
				} else {
					fn(errors.New("write-failed"))
				}
			}
		case dlSetActive:
			activeSig.Set(op.Flag)
		case dlSwitchKey:
			if keySig.Peek() != k {
				finishOpt = nil
				keySig.Set(k)
			}
		case dlSetMounted:
			if mountSig.Peek() != op.Flag {
				finishOpt = nil
				mountSig.Set(op.Flag)
			}
		}
		drainDBUI(env, tt)

		res := live.Peek()
		stateStr := liveStateStr(res.State)
		if corruptDropDirtyReread && op.Kind == dlCompleteRead && wasDirtyBeforeComplete {
			stateStr = "Idle"
		}
		observe(step, "uselive", dlObs{
			State:        stateStr,
			Value:        res.Value,
			HasErr:       res.Err != nil,
			WorkerParked: workerCount.Load() > 0,
			OptRejected:  optRej,
		})
	}
}

func propDBUseLive() oracle.Property[dlOp, dlObs, dlObs] {
	const lawID = "uselive-running-dirty-convergence-and-optimistic"
	return oracle.Property[dlOp, dlObs, dlObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "When Hub.Publish invalidates a watched dependency while UseLive's read goroutine is in flight (Running -> RunningDirty), UseLive schedules a follow-up read and converges to the latest Collection snapshot; Optimistic error immediately uncovers base.Value, while Optimistic commit holds the optimistic value until a post-commit read succeeds.",
			Authority: "db/live.go#UseLive, db/live.go#Live.Optimistic GoDoc",
		},
		Owns:       []string{"db/live.go#UseLive", "db/live.go#Live.Refresh", "db/live.go#Live.Optimistic"},
		Decode:     decodeDLOps,
		FormatOp:   formatDLOp,
		DigestObs:  formatDLObs,
		SyncTest:   true,
		FixedSeeds: []uint64{0xA301, 0xA302},
		Runs:       45,
		States: []string{
			"uselive-publish-during-inflight-read",
			"optimistic-commit-held-until-refresh-succeeds",
			"optimistic-error-uncovers-base",
		},
		Constructed: []oracle.Constructed[dlOp]{
			{
				Name:   "publish-during-inflight-read-coalesces-dirty",
				Enters: []string{"uselive-publish-during-inflight-read"},
				Build: func(_ []dlOp) []dlOp {
					return []dlOp{
						{Kind: dlUpsertKey, Key: 0, ValTag: 2}, // Running -> RunningDirty
						{Kind: dlCompleteRead, Flag: true},     // restarts follow-up Running
						{Kind: dlCompleteRead, Flag: true},     // converges to v0:2 Idle
					}
				},
			},
			{
				Name:   "optimistic-commit-and-error-lifecycles",
				Enters: []string{"optimistic-commit-held-until-refresh-succeeds", "optimistic-error-uncovers-base"},
				Build: func(_ []dlOp) []dlOp {
					return []dlOp{
						{Kind: dlCompleteRead, Flag: true},      // base = "init0", Idle
						{Kind: dlOptimisticStart, ValTag: 1},    // "opt(init0):1"
						{Kind: dlOptimisticFinish, Flag: false}, // error -> uncovers "init0"
						{Kind: dlOptimisticStart, ValTag: 2},    // "opt(init0):2"
						{Kind: dlUpsertKey, Key: 0, ValTag: 4},  // collection = "v0:4", Running
						{Kind: dlOptimisticFinish, Flag: true},  // commit -> RunningDirty, holds "opt(init0):2"
						{Kind: dlCompleteRead, Flag: true},      // dirty restart -> still holds "opt(init0):2"!
						{Kind: dlCompleteRead, Flag: false},     // read error -> STILL holds "opt(init0):2"!
						{Kind: dlRefresh},                       // retry read
						{Kind: dlCompleteRead, Flag: true},      // succeeds -> uncovers "v0:4"!
					}
				},
			},
		},
		Model: modelDBUseLive,
		Reached: func(ops []dlOp, trace []oracle.Record[dlObs], _ []dlObs) []string {
			var out []string
			sawDirty, sawOptHold, sawOptUndo := false, false, false
			for i := range len(trace) {
				op := ops[i]
				cur := trace[i].Value
				if !sawDirty && cur.State == "RunningDirty" {
					sawDirty = true
					out = append(out, "uselive-publish-during-inflight-read")
				}
				if i > 0 {
					prev := trace[i-1].Value
					if !sawOptUndo && op.Kind == dlOptimisticFinish && !op.Flag &&
						strings.HasPrefix(prev.Value, "opt(") && !strings.HasPrefix(cur.Value, "opt(") {
						sawOptUndo = true
						out = append(out, "optimistic-error-uncovers-base")
					}
					if !sawOptHold && op.Kind == dlOptimisticFinish && op.Flag &&
						strings.HasPrefix(cur.Value, "opt(") && (cur.State == "Running" || cur.State == "RunningDirty") {
						sawOptHold = true
						out = append(out, "optimistic-commit-held-until-refresh-succeeds")
					}
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []dlOp, observe func(int, string, dlObs)) {
			driveDBUseLive(env, ops, observe, false)
		},
		Check: func(_ []dlOp, trace []oracle.Record[dlObs], expected []dlObs) oracle.Verdict {
			for _, rec := range trace {
				e, a := expected[rec.Step], rec.Value
				if v := oracle.Differs(rec.Step, "uselive", lawID, a, e, formatDLObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[dlOp, dlObs]{
			{
				Name:            "drop-running-dirty-followup-read",
				LawID:           lawID,
				ConstructedName: "publish-during-inflight-read-coalesces-dirty",
				MutantDriver: func(env *oracle.Env, ops []dlOp, observe func(int, string, dlObs)) {
					driveDBUseLive(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleDBUseLive(t *testing.T) {
	prop := propDBUseLive()
	prop.RunTest(t)
}

func FuzzOracleDBUseLive(f *testing.F) {
	prop := propDBUseLive()
	prop.RunFuzz(f)
}
