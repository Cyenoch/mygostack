// Query oracles verifying reference-counted singleflight deduplication and writeGen fencing,
// SetDataRollback causality with KeepPreviousData and UseMutation owner disposal,
// and offline FetchPaused transitions, online resume, and GCTime cache/tag eviction.
package query_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cyenoch/mygostack/internal/oracle"
	"github.com/Cyenoch/mygostack/query"
	"github.com/egoist/mygo/ui"
)

func drainQueryUI(env *oracle.Env, tt *ui.Tester) {
	for range 4 {
		env.Settle()
		if tt != nil {
			tt.Frame()
		}
	}
	env.Settle()
}

func classifyQueryErr(err error) string {
	switch {
	case err == nil:
		return "nil"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, query.ErrOffline):
		return "offline"
	case errors.Is(err, query.ErrMutationPending):
		return "mut-pending"
	default:
		return "err:" + err.Error()
	}
}

// =============================================================================
// L-QUERY-1: Singleflight Reference Counting & writeGen Fencing
// =============================================================================

type qsOpKind uint8

const (
	qsStartEnsure qsOpKind = iota
	qsCancelWaiter
	qsPrefetchWaiter
	qsPrefetchKeepAlive
	qsSetObserver
	qsSetData
	qsInvalidateKey
	qsInvalidateTag
	qsInvalidateWhereZero
	qsCancelKey
	qsCompleteFetch
	qsAdvanceTime
)

var qsKindNames = [...]string{
	"qsStartEnsure", "qsCancelWaiter", "qsPrefetchWaiter", "qsPrefetchKeepAlive",
	"qsSetObserver", "qsSetData", "qsInvalidateKey", "qsInvalidateTag",
	"qsInvalidateWhereZero", "qsCancelKey", "qsCompleteFetch", "qsAdvanceTime",
}

type qsOp struct {
	Kind    qsOpKind
	Key     uint8 // 0 or 1
	Slot    uint8 // 0, 1 (Ensure), 2 (Prefetch waiter)
	ValTag  uint8
	FlagA   bool // mount or succeed
	FlagB   bool // active or long advance
}

func decodeQSOps(b *oracle.ByteStream) []qsOp {
	n := b.Len(2, 18)
	ops := make([]qsOp, n)
	for i := range n {
		roll := b.IntRange(0, 99)
		var op qsOp
		op.Key = uint8(b.IntRange(0, 1))
		op.Slot = uint8(b.IntRange(0, 2))
		op.ValTag = uint8(b.IntRange(0, 3))
		op.FlagA = b.Bool()
		op.FlagB = b.Bool()
		switch {
		case roll < 20:
			op.Kind = qsStartEnsure
			op.Slot = uint8(b.IntRange(0, 1))
		case roll < 32:
			op.Kind = qsCancelWaiter
		case roll < 40:
			op.Kind = qsPrefetchWaiter
		case roll < 47:
			op.Kind = qsPrefetchKeepAlive
		case roll < 57:
			op.Kind = qsSetObserver
		case roll < 67:
			op.Kind = qsSetData
		case roll < 75:
			op.Kind = qsInvalidateKey
		case roll < 81:
			op.Kind = qsInvalidateTag
		case roll < 86:
			op.Kind = qsInvalidateWhereZero
		case roll < 91:
			op.Kind = qsCancelKey
		case roll < 97:
			op.Kind = qsCompleteFetch
		default:
			op.Kind = qsAdvanceTime
		}
		ops[i] = op
	}
	return ops
}

func formatQSOp(op qsOp) string {
	k := "qsOpKind(255)"
	if int(op.Kind) < len(qsKindNames) {
		k = qsKindNames[op.Kind]
	}
	return fmt.Sprintf("{Kind: %s, Key: %d, Slot: %d, ValTag: %d, FlagA: %v, FlagB: %v}",
		k, op.Key, op.Slot, op.ValTag, op.FlagA, op.FlagB)
}

type qsObs struct {
	MaxInFlight int
	Key0        string
	Key1        string
	Waiters0    int
	Waiters1    int
	FlightAlive [2]bool
	EnsureRes   [2][2]string
	ObsSummary  string
}

func formatQSObs(o qsObs) string {
	return fmt.Sprintf("maxFly=%d k0=%s(w=%d,fly=%v) k1=%s(w=%d,fly=%v) ens=%v obs=%s",
		o.MaxInFlight, o.Key0, o.Waiters0, o.FlightAlive[0], o.Key1, o.Waiters1, o.FlightAlive[1], o.EnsureRes, o.ObsSummary)
}

type qsRefFlight struct {
	seq       int
	waiters   [3]bool // 0,1=Ensure, 2=Prefetch(ctx)
	keepAlive bool
}

func (f *qsRefFlight) waiterCount() int {
	n := 0
	for _, w := range f.waiters {
		if w {
			n++
		}
	}
	return n
}

type qsRefEntry struct {
	exists      bool
	hasData     bool
	data        string
	hasErr      bool
	updatedAtMs int
	invalidated bool
	flight      *qsRefFlight
}

func (e *qsRefEntry) isStale(nowMs int) bool {
	if !e.hasData || e.invalidated {
		return true
	}
	return nowMs-e.updatedAtMs >= 100
}

type qsRefModel struct {
	nowMs       int
	entries     [2]qsRefEntry
	nextSeq     [2]int
	ensureRes   [2][2]string
	obsMounted  bool
	obsActive   bool
}

func (m *qsRefModel) hasObserver(k int) bool {
	return k == 0 && m.obsMounted
}

func (m *qsRefModel) hasActiveObserver(k int) bool {
	return k == 0 && m.obsMounted && m.obsActive
}

func (m *qsRefModel) startOrJoin(k int, keepAlive bool) *qsRefFlight {
	e := &m.entries[k]
	e.exists = true
	if e.flight != nil {
		if keepAlive {
			e.flight.keepAlive = true
		}
		return e.flight
	}
	m.nextSeq[k]++
	f := &qsRefFlight{
		seq:       m.nextSeq[k],
		keepAlive: keepAlive,
	}
	e.flight = f
	return f
}

func (m *qsRefModel) finishFlight(k int, val string, errStr string) {
	e := &m.entries[k]
	f := e.flight
	if f == nil {
		return
	}
	e.flight = nil
	for slot := range 2 {
		if f.waiters[slot] {
			if errStr == "nil" {
				m.ensureRes[k][slot] = "ok:" + val
			} else {
				m.ensureRes[k][slot] = errStr
			}
		}
	}
}

func (m *qsRefModel) cancelFlightIfUnneeded(k int) {
	e := &m.entries[k]
	f := e.flight
	if f == nil {
		return
	}
	if f.waiterCount() == 0 && !f.keepAlive && !m.hasObserver(k) {
		m.finishFlight(k, "", "canceled")
	}
}

func (m *qsRefModel) invalidateEntry(k int) {
	e := &m.entries[k]
	if !e.exists {
		return
	}
	e.invalidated = true
	m.finishFlight(k, "", "canceled")
	if m.hasActiveObserver(k) {
		m.startOrJoin(k, false)
	}
}

func (m *qsRefModel) snapshot() qsObs {
	keySummary := func(k int) string {
		e := &m.entries[k]
		if !e.hasData {
			return "<none>"
		}
		return e.data
	}
	waiters := func(k int) int {
		if f := m.entries[k].flight; f != nil {
			return f.waiterCount()
		}
		return 0
	}
	obsSum := "unmounted"
	if m.obsMounted {
		e := &m.entries[0]
		fetch := "Idle"
		if e.flight != nil {
			fetch = "Fetching"
		}
		phase := query.PhaseLoading
		switch {
		case !e.hasData && e.hasErr && fetch == "Idle":
			phase = query.PhaseError
		case !e.hasData:
			phase = query.PhaseLoading
		case fetch == "Fetching":
			phase = query.PhaseRefreshing
		case e.hasErr:
			phase = query.PhaseStaleError
		default:
			phase = query.PhaseReady
		}
		obsSum = fmt.Sprintf("%s/%s/%q", phase.String(), fetch, e.data)
	}
	return qsObs{
		MaxInFlight: 1,
		Key0:        keySummary(0),
		Key1:        keySummary(1),
		Waiters0:    waiters(0),
		Waiters1:    waiters(1),
		FlightAlive: [2]bool{m.entries[0].flight != nil, m.entries[1].flight != nil},
		EnsureRes:   m.ensureRes,
		ObsSummary:  obsSum,
	}
}

func modelQuerySingleflight(ops []qsOp) []qsObs {
	m := &qsRefModel{obsActive: true}
	out := make([]qsObs, len(ops))
	for step, op := range ops {
		k := int(op.Key % 2)
		e := &m.entries[k]
		switch op.Kind {
		case qsStartEnsure:
			slot := int(op.Slot % 2)
			if e.flight == nil || !e.flight.waiters[slot] {
				e.exists = true
				if !e.isStale(m.nowMs) {
					m.ensureRes[k][slot] = "ok:" + e.data
				} else {
					f := m.startOrJoin(k, false)
					f.waiters[slot] = true
					m.ensureRes[k][slot] = "waiting"
				}
			}
		case qsCancelWaiter:
			slot := int(op.Slot % 3)
			if f := e.flight; f != nil && f.waiters[slot] {
				f.waiters[slot] = false
				if slot < 2 {
					m.ensureRes[k][slot] = "canceled"
				}
				m.cancelFlightIfUnneeded(k)
			}
		case qsPrefetchWaiter:
			if e.flight == nil || !e.flight.waiters[2] {
				e.exists = true
				if e.isStale(m.nowMs) {
					f := m.startOrJoin(k, false)
					f.waiters[2] = true
				}
			}
		case qsPrefetchKeepAlive:
			e.exists = true
			if e.isStale(m.nowMs) {
				m.startOrJoin(k, true)
			}
		case qsSetObserver:
			prevMount, prevAct := m.obsMounted, m.obsActive
			m.obsMounted = op.FlagA
			m.obsActive = op.FlagB
			if prevMount && !m.obsMounted {
				m.cancelFlightIfUnneeded(0)
			} else if m.obsMounted {
				e0 := &m.entries[0]
				e0.exists = true
				if (!prevMount || !prevAct) && m.obsActive && e0.flight == nil && e0.isStale(m.nowMs) {
					m.startOrJoin(0, false)
				}
			}
		case qsSetData:
			val := fmt.Sprintf("set%d:%d", k, op.ValTag%4)
			e.exists = true
			e.hasData = true
			e.data = val
			e.hasErr = false
			e.invalidated = false
			e.updatedAtMs = m.nowMs
			m.finishFlight(k, val, "nil")
		case qsInvalidateKey:
			m.invalidateEntry(k)
		case qsInvalidateTag:
			m.invalidateEntry(k)
		case qsInvalidateWhereZero:
			m.invalidateEntry(0)
		case qsCancelKey:
			if e.exists {
				m.finishFlight(k, "", "canceled")
			}
		case qsCompleteFetch:
			if f := e.flight; f != nil {
				if op.FlagA {
					val := fmt.Sprintf("f%d#%d", k, f.seq)
					e.hasData = true
					e.data = val
					e.hasErr = false
					e.invalidated = false
					e.updatedAtMs = m.nowMs
					m.finishFlight(k, val, "nil")
				} else {
					e.hasErr = true
					m.finishFlight(k, "", "err:boom")
				}
			}
		case qsAdvanceTime:
			if op.FlagB {
				m.nowMs += 120
			} else {
				m.nowMs += 40
			}
		}
		out[step] = m.snapshot()
	}
	return out
}

func driveQuerySingleflight(env *oracle.Env, ops []qsOp, observe func(int, string, qsObs), corruptStaleOverwrite bool) {
	gates := env.NewGatePool()
	tagKind := query.NewTag[int]("qs-tag")

	var flightMu sync.Mutex
	var liveCtxs [2][]context.Context
	var inFlight [2]atomic.Int32
	var maxInFlight atomic.Int32
	maxInFlight.Store(1)
	var fetchSeq [2]atomic.Int32
	var outcomeCh [2]chan bool
	outcomeCh[0] = make(chan bool, 4)
	outcomeCh[1] = make(chan bool, 4)

	c := query.NewClient(query.ClientOptions{
		DefaultStaleTime: 100 * time.Millisecond,
		DefaultGCTime:    10 * time.Minute,
		DefaultRetry:     query.NoRetry(),
	})

	def := query.Define(query.Spec[int, string]{
		Name: "qs-items",
		Tags: func(k int) []query.Tag { return []query.Tag{tagKind.Of(k)} },
		Fetch: func(ctx context.Context, k int) (string, error) {
			inFlight[k].Add(1)
			flightMu.Lock()
			liveCtxs[k] = slices.DeleteFunc(liveCtxs[k], func(c context.Context) bool { return c.Err() != nil })
			if ctx.Err() == nil {
				liveCtxs[k] = append(liveCtxs[k], ctx)
			}
			cur := int32(len(liveCtxs[k]))
			if cur > maxInFlight.Load() {
				maxInFlight.Store(cur)
			}
			flightMu.Unlock()
			defer func() {
				flightMu.Lock()
				liveCtxs[k] = slices.DeleteFunc(liveCtxs[k], func(c context.Context) bool { return c == ctx || c.Err() != nil })
				flightMu.Unlock()
				inFlight[k].Add(-1)
			}()

			seq := int(fetchSeq[k].Add(1))
			label := "fetch:0"
			if k == 1 {
				label = "fetch:1"
			}
			if !gates.Await(ctx, label) {
				return "", ctx.Err()
			}
			ok := true
			select {
			case ok = <-outcomeCh[k]:
			default:
			}
			if !ok {
				return "", errors.New("boom")
			}
			return fmt.Sprintf("f%d#%d", k, seq), nil
		},
	})

	obsMountSig := ui.NewSignal(false)
	obsActiveSig := ui.NewSignal(true)
	var obsRes *query.Result[string]
	tt := ui.NewTester(func() {
		scoped := c.WithActive(obsActiveSig)
		ui.Show(obsMountSig.Get, func() {
			obsRes = query.UseKey(scoped, def, 0)
		})
	}, 260, 160)

	type ensureOut struct {
		val string
		err error
	}
	var waiterCancels [2][3]context.CancelFunc
	var ensureCh [2][2]chan ensureOut
	var ensureRes [2][2]string

	env.Defer(func() {
		for k := range 2 {
			for s := range 3 {
				if waiterCancels[k][s] != nil {
					waiterCancels[k][s]()
				}
			}
		}
		c.Close()
		gates.ReleaseAll()
		tt.Close()
		env.Settle()
	})
	drainQueryUI(env, tt)

	collectEnsure := func() {
		for k := range 2 {
			for s := range 2 {
				ch := ensureCh[k][s]
				if ch == nil {
					continue
				}
				select {
				case r := <-ch:
					ensureCh[k][s] = nil
					if waiterCancels[k][s] != nil {
						waiterCancels[k][s]()
						waiterCancels[k][s] = nil
					}
					if r.err == nil {
						ensureRes[k][s] = "ok:" + r.val
					} else {
						ensureRes[k][s] = classifyQueryErr(r.err)
					}
				default:
				}
			}
		}
	}

	var stalePreCancelVal [2]string
	for step, op := range ops {
		k := int(op.Key % 2)
		switch op.Kind {
		case qsStartEnsure:
			slot := int(op.Slot % 2)
			if ensureCh[k][slot] == nil {
				ctx, cancel := context.WithCancel(context.Background())
				waiterCancels[k][slot] = cancel
				ch := make(chan ensureOut, 1)
				ensureCh[k][slot] = ch
				ensureRes[k][slot] = "waiting"
				go func(key int) {
					v, err := c.Ensure(ctx, def, key)
					ch <- ensureOut{val: v, err: err}
				}(k)
			}
		case qsCancelWaiter:
			slot := int(op.Slot % 3)
			if waiterCancels[k][slot] != nil {
				waiterCancels[k][slot]()
				waiterCancels[k][slot] = nil
			}
		case qsPrefetchWaiter:
			if waiterCancels[k][2] == nil {
				ctx, cancel := context.WithCancel(context.Background())
				waiterCancels[k][2] = cancel
				c.Prefetch(ctx, def, k)
				if c.WaiterCount(def, k) == 0 {
					cancel()
					waiterCancels[k][2] = nil
				}
			}
		case qsPrefetchKeepAlive:
			c.Prefetch(context.Background(), def, k)
		case qsSetObserver:
			if !op.FlagA {
				obsMountSig.Set(false)
				obsActiveSig.Set(op.FlagB)
			} else {
				obsActiveSig.Set(op.FlagB)
				obsMountSig.Set(true)
			}
		case qsSetData:
			if inFlight[k].Load() > 0 {
				stalePreCancelVal[k] = fmt.Sprintf("stale-ghost-%d", k)
			}
			c.SetData(def, k, fmt.Sprintf("set%d:%d", k, op.ValTag%4))
			if corruptStaleOverwrite && stalePreCancelVal[k] != "" {
				c.SetData(def, k, stalePreCancelVal[k])
				stalePreCancelVal[k] = ""
			}
		case qsInvalidateKey:
			c.Invalidate(def, k)
		case qsInvalidateTag:
			c.InvalidateTag(tagKind.Of(k))
		case qsInvalidateWhereZero:
			c.InvalidateWhere(def, func(key int) bool { return key == 0 })
		case qsCancelKey:
			c.Cancel(def, k)
		case qsCompleteFetch:
			for len(outcomeCh[k]) > 0 {
				<-outcomeCh[k]
			}
			outcomeCh[k] <- op.FlagA
			label := "fetch:0"
			if k == 1 {
				label = "fetch:1"
			}
			gates.ReleaseLabel(label)
			if waiterCancels[k][2] != nil && inFlight[k].Load() == 0 {
				waiterCancels[k][2]()
				waiterCancels[k][2] = nil
			}
		case qsAdvanceTime:
			if op.FlagB {
				env.Advance(120 * time.Millisecond)
			} else {
				env.Advance(40 * time.Millisecond)
			}
		}
		drainQueryUI(env, tt)
		collectEnsure()
		for key := range 2 {
			if inFlight[key].Load() == 0 && waiterCancels[key][2] != nil {
				waiterCancels[key][2]()
				waiterCancels[key][2] = nil
			}
		}

		keyStr := func(key int) string {
			if v, ok := c.GetData(def, key); ok {
				return v
			}
			return "<none>"
		}
		obsSum := "unmounted"
		if obsMountSig.Peek() && obsRes != nil {
			obsSum = fmt.Sprintf("%s/%s/%q", obsRes.Phase().String(), obsRes.FetchStatus().String(), obsRes.PeekData())
		}
		observe(step, "singleflight-state", qsObs{
			MaxInFlight: int(maxInFlight.Load()),
			Key0:        keyStr(0),
			Key1:        keyStr(1),
			Waiters0:    c.WaiterCount(def, 0),
			Waiters1:    c.WaiterCount(def, 1),
			FlightAlive: [2]bool{inFlight[0].Load() > 0, inFlight[1].Load() > 0},
			EnsureRes:   ensureRes,
			ObsSummary:  obsSum,
		})
	}
}

func propQuerySingleflight() oracle.Property[qsOp, qsObs, qsObs] {
	const lawID = "singleflight-refcount-and-writegen-fencing"
	return oracle.Property[qsOp, qsObs, qsObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "Across concurrent Ensure, Prefetch, UseKey mount/unmount/active toggles, Invalidate*, Cancel, and SetData: at most one Fetch runs per (def, key), partial waiter cancellation cancels Fetch iff waiters == 0 && !keepAlive && len(observers) == 0, and writeGen fences stale pre-existing flights.",
			Authority: "query/client.go#Client.Ensure, query/client.go#Client.Prefetch, query/client.go#Client.cancelFlightIfUnneededLocked",
		},
		Owns:       []string{"query/client.go#Client.Ensure", "query/client.go#Client.Prefetch", "query/client.go#Client.InvalidateTag"},
		Decode:     decodeQSOps,
		FormatOp:   formatQSOp,
		DigestObs:  formatQSObs,
		SyncTest:   true,
		FixedSeeds: []uint64{0x8101, 0x8102},
		Runs:       40,
		States: []string{
			"partial-waiter-cancel-keeps-flight-alive",
			"all-waiters-canceled-aborts-flight",
			"setdata-fences-inflight-fetch",
		},
		Constructed: []oracle.Constructed[qsOp]{
			{
				Name:   "partial-waiter-cancel-keeps-flight-alive",
				Enters: []string{"partial-waiter-cancel-keeps-flight-alive", "all-waiters-canceled-aborts-flight"},
				Build: func(_ []qsOp) []qsOp {
					return []qsOp{
						{Kind: qsStartEnsure, Key: 0, Slot: 0},
						{Kind: qsStartEnsure, Key: 0, Slot: 1},
						{Kind: qsCancelWaiter, Key: 0, Slot: 0},
						{Kind: qsCancelWaiter, Key: 0, Slot: 1},
					}
				},
			},
			{
				Name:   "setdata-fences-inflight-fetch",
				Enters: []string{"setdata-fences-inflight-fetch"},
				Build: func(_ []qsOp) []qsOp {
					return []qsOp{
						{Kind: qsStartEnsure, Key: 0, Slot: 0},
						{Kind: qsSetData, Key: 0, ValTag: 2},
						{Kind: qsCompleteFetch, Key: 0, FlagA: true},
					}
				},
			},
		},
		Model: modelQuerySingleflight,
		Reached: func(ops []qsOp, trace []oracle.Record[qsObs], _ []qsObs) []string {
			var out []string
			sawPartial, sawAbort, sawFence := false, false, false
			for i := 1; i < len(trace); i++ {
				prev, cur := trace[i-1].Value, trace[i].Value
				k := int(ops[i].Key % 2)
				prevW, curW := prev.Waiters0, cur.Waiters0
				if k == 1 {
					prevW, curW = prev.Waiters1, cur.Waiters1
				}
				if !sawPartial && ops[i].Kind == qsCancelWaiter && prevW >= 2 && curW >= 1 && cur.FlightAlive[k] {
					sawPartial = true
					out = append(out, "partial-waiter-cancel-keeps-flight-alive")
				}
				if !sawAbort && ops[i].Kind == qsCancelWaiter && prev.FlightAlive[k] && !cur.FlightAlive[k] {
					sawAbort = true
					out = append(out, "all-waiters-canceled-aborts-flight")
				}
				if !sawFence && ops[i].Kind == qsSetData && prev.FlightAlive[k] && !cur.FlightAlive[k] {
					sawFence = true
					out = append(out, "setdata-fences-inflight-fetch")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []qsOp, observe func(int, string, qsObs)) {
			driveQuerySingleflight(env, ops, observe, false)
		},
		Check: func(_ []qsOp, trace []oracle.Record[qsObs], expected []qsObs) oracle.Verdict {
			for _, rec := range trace {
				e, a := expected[rec.Step], rec.Value
				if a.MaxInFlight > 1 {
					return oracle.Violate(rec.Step, "singleflight-exclusivity", lawID,
						fmt.Sprintf("concurrent fetches=%d exceeded 1", a.MaxInFlight))
				}
				if v := oracle.Differs(rec.Step, "singleflight-state", lawID, a, e, formatQSObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[qsOp, qsObs]{
			{
				Name:            "stale-flight-overwrites-newer-setdata",
				LawID:           lawID,
				ConstructedName: "setdata-fences-inflight-fetch",
				MutantDriver: func(env *oracle.Env, ops []qsOp, observe func(int, string, qsObs)) {
					driveQuerySingleflight(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleQuerySingleflight(t *testing.T) {
	prop := propQuerySingleflight()
	prop.RunTest(t)
}

func FuzzOracleQuerySingleflight(f *testing.F) {
	prop := propQuerySingleflight()
	prop.RunFuzz(f)
}

// =============================================================================
// L-QUERY-2: SetDataRollback, KeepPreviousData & UseMutation Causality
// =============================================================================

type qrOpKind uint8

const (
	qrSetData qrOpKind = iota
	qrSetDataRollback
	qrCallUndo
	qrInvalidate0
	qrCancel0
	qrEvictUnused
	qrSetObserver
	qrStartEnsure0
	qrCompleteFetch
	qrMutateStart
	qrMutateComplete
	qrToggleMutOwner
	qrAdvanceStale
)

var qrKindNames = [...]string{
	"qrSetData", "qrSetDataRollback", "qrCallUndo", "qrInvalidate0",
	"qrCancel0", "qrEvictUnused", "qrSetObserver", "qrStartEnsure0",
	"qrCompleteFetch", "qrMutateStart", "qrMutateComplete", "qrToggleMutOwner", "qrAdvanceStale",
}

type qrOp struct {
	Kind    qrOpKind
	Key     uint8 // 0 or 1
	Slot    uint8 // 0 or 1
	ValTag  uint8 // 0..3
	Flag    bool
}

func decodeQROps(b *oracle.ByteStream) []qrOp {
	n := b.Len(2, 18)
	ops := make([]qrOp, n)
	for i := range n {
		roll := b.IntRange(0, 99)
		var op qrOp
		op.Key = uint8(b.IntRange(0, 1))
		op.Slot = uint8(b.IntRange(0, 1))
		op.ValTag = uint8(b.IntRange(0, 3))
		op.Flag = b.Bool()
		switch {
		case roll < 13:
			op.Kind = qrSetData
		case roll < 26:
			op.Kind = qrSetDataRollback
		case roll < 39:
			op.Kind = qrCallUndo
		case roll < 46:
			op.Kind = qrInvalidate0
		case roll < 52:
			op.Kind = qrCancel0
		case roll < 58:
			op.Kind = qrEvictUnused
		case roll < 70:
			op.Kind = qrSetObserver
		case roll < 76:
			op.Kind = qrStartEnsure0
		case roll < 84:
			op.Kind = qrCompleteFetch
		case roll < 90:
			op.Kind = qrMutateStart
		case roll < 95:
			op.Kind = qrMutateComplete
		case roll < 98:
			op.Kind = qrToggleMutOwner
		default:
			op.Kind = qrAdvanceStale
		}
		ops[i] = op
	}
	return ops
}

func formatQROp(op qrOp) string {
	k := "qrOpKind(255)"
	if int(op.Kind) < len(qrKindNames) {
		k = qrKindNames[op.Kind]
	}
	return fmt.Sprintf("{Kind: %s, Key: %d, Slot: %d, ValTag: %d, Flag: %v}",
		k, op.Key, op.Slot, op.ValTag, op.Flag)
}

type qrObs struct {
	Cache0       string
	Cache1       string
	FlightAlive  [2]bool
	ObsView      string
	MutPhase     string
	MutUndoCalls int
}

func formatQRObs(o qrObs) string {
	return fmt.Sprintf("c0=%s(fly=%v) c1=%s(fly=%v) obs=%s mut=%s(undo=%d)",
		o.Cache0, o.FlightAlive[0], o.Cache1, o.FlightAlive[1], o.ObsView, o.MutPhase, o.MutUndoCalls)
}

type qrUndoSnap struct {
	valid       bool
	entryID     uint64
	gen         uint64
	hadData     bool
	priorData   string
	priorErr    bool
	priorAtMs   int
	priorInval  bool
	priorVer    uint64
	created     bool
	interrupted bool
}

type qrRefEntry struct {
	id          uint64
	hasData     bool
	data        string
	hasErr      bool
	updatedAtMs int
	invalidated bool
	dataVer     uint64
	writeGen    uint64
	flightSeq   int
}

func (e *qrRefEntry) isStale(nowMs int) bool {
	if !e.hasData || e.invalidated {
		return true
	}
	return nowMs-e.updatedAtMs >= 100
}

type qrRefModel struct {
	nowMs          int
	nextEntryID    uint64
	entries        [2]*qrRefEntry
	nextFetchSeq   [2]int
	ensure0Waiting bool
	obsMounted     bool
	obsKey         int
	obsFreshGen    uint64
	prevEntry      *qrRefEntry
	prevData       string
	prevDataVer    uint64
	undos          [2]qrUndoSnap
	mutMounted     bool
	mutPhase       query.MutationPhase
	mutUndo        qrUndoSnap
	mutUndoCalls   int
}

func (m *qrRefModel) getOrCreate(k int) (*qrRefEntry, bool) {
	if e := m.entries[k]; e != nil {
		return e, false
	}
	m.nextEntryID++
	e := &qrRefEntry{id: m.nextEntryID}
	m.entries[k] = e
	return e, true
}

func (m *qrRefModel) hasObsOn(k int) bool {
	return m.obsMounted && m.obsKey == k
}

func (m *qrRefModel) startFlight(k int) {
	e, _ := m.getOrCreate(k)
	if e.flightSeq != 0 {
		return
	}
	m.nextFetchSeq[k]++
	e.flightSeq = m.nextFetchSeq[k]
}

func (m *qrRefModel) syncObserver() {
	if !m.obsMounted {
		return
	}
	e := m.entries[m.obsKey]
	if e != nil && e.hasData {
		m.prevEntry = e
		m.prevData = e.data
		m.prevDataVer = e.dataVer
	}
}

func (m *qrRefModel) setDataOptimistic(k int, val string, optimistic bool) qrUndoSnap {
	e, created := m.getOrCreate(k)
	same := e.hasData && e.data == val
	snap := qrUndoSnap{
		valid:       optimistic,
		entryID:     e.id,
		hadData:     e.hasData,
		priorData:   e.data,
		priorErr:    e.hasErr,
		priorAtMs:   e.updatedAtMs,
		priorInval:  e.invalidated,
		priorVer:    e.dataVer,
		created:     created,
		interrupted: e.flightSeq != 0,
	}
	e.writeGen++
	if !same {
		e.data = val
		e.dataVer++
	}
	e.hasData = true
	e.hasErr = false
	e.invalidated = false
	e.updatedAtMs = m.nowMs
	e.flightSeq = 0
	m.ensure0Waiting = m.ensure0Waiting && k != 0
	snap.gen = e.writeGen
	m.syncObserver()
	return snap
}

func (m *qrRefModel) applyUndo(snap qrUndoSnap) {
	if !snap.valid {
		return
	}
	e := m.entries[0]
	if e == nil || e.id != snap.entryID || e.writeGen != snap.gen {
		return
	}
	if e.dataVer != snap.priorVer {
		if m.obsMounted && m.prevEntry == e && m.prevDataVer == e.dataVer {
			m.prevEntry = nil
			m.prevData = ""
			m.prevDataVer = 0
		}
		e.dataVer++
	}
	e.writeGen++
	e.hasData = snap.hadData
	e.data = snap.priorData
	e.hasErr = snap.priorErr
	e.updatedAtMs = snap.priorAtMs
	e.invalidated = snap.priorInval

	if snap.created && !m.hasObsOn(0) && e.flightSeq == 0 {
		m.entries[0] = nil
		return
	}
	needsFetch := false
	if e.flightSeq == 0 && m.hasObsOn(0) {
		if snap.interrupted || !e.hasData {
			needsFetch = snap.interrupted || !e.hasErr
		} else if m.obsFreshGen == snap.gen {
			needsFetch = e.isStale(m.nowMs)
		}
	}
	if needsFetch {
		m.startFlight(0)
	}
	m.syncObserver()
}

func (m *qrRefModel) snapshot() qrObs {
	cacheStr := func(k int) string {
		if e := m.entries[k]; e != nil && e.hasData {
			return e.data
		}
		return "<none>"
	}
	fly := [2]bool{
		m.entries[0] != nil && m.entries[0].flightSeq != 0,
		m.entries[1] != nil && m.entries[1].flightSeq != 0,
	}
	obsView := "unmounted"
	if m.obsMounted {
		e := m.entries[m.obsKey]
		hasData, isPlace := false, false
		data := ""
		hasErr := false
		fetch := query.FetchIdle
		if e != nil {
			if e.flightSeq != 0 {
				fetch = query.FetchFetching
			}
			hasErr = e.hasErr
			if e.hasData {
				hasData = true
				data = e.data
			} else if m.prevEntry != nil {
				hasData = true
				isPlace = true
				data = m.prevData
			}
		}
		obsView = fmt.Sprintf("k%d:%v/ph=%v/%q/fly=%s/err=%v", m.obsKey, hasData, isPlace, data, fetch.String(), hasErr)
	}
	mutStr := "unmounted"
	if m.mutMounted {
		mutStr = fmt.Sprintf("p%d", m.mutPhase)
	}
	return qrObs{
		Cache0:       cacheStr(0),
		Cache1:       cacheStr(1),
		FlightAlive:  fly,
		ObsView:      obsView,
		MutPhase:     mutStr,
		MutUndoCalls: m.mutUndoCalls,
	}
}

func modelQueryRollback(ops []qrOp) []qrObs {
	m := &qrRefModel{mutMounted: true}
	out := make([]qrObs, len(ops))
	for step, op := range ops {
		k := int(op.Key % 2)
		val := fmt.Sprintf("v%d", op.ValTag%4)
		switch op.Kind {
		case qrSetData:
			m.setDataOptimistic(k, "set:"+val, false)
		case qrSetDataRollback:
			m.undos[op.Slot%2] = m.setDataOptimistic(0, "opt:"+val, true)
		case qrCallUndo:
			m.applyUndo(m.undos[op.Slot%2])
		case qrInvalidate0:
			if e := m.entries[0]; e != nil {
				e.invalidated = true
				e.writeGen++
				e.flightSeq = 0
				m.ensure0Waiting = false
				if m.hasObsOn(0) {
					m.startFlight(0)
				}
				m.syncObserver()
			}
		case qrCancel0:
			if e := m.entries[0]; e != nil {
				e.writeGen++
				e.flightSeq = 0
				m.ensure0Waiting = false
			}
		case qrEvictUnused:
			for key := range 2 {
				if e := m.entries[key]; e != nil && !m.hasObsOn(key) && e.flightSeq == 0 {
					m.entries[key] = nil
				}
			}
		case qrSetObserver:
			wantMount := op.Flag
			wantKey := k
			if !wantMount {
				if m.obsMounted {
					oldKey := m.obsKey
					m.obsMounted = false
					m.prevEntry = nil
					m.prevData = ""
					m.prevDataVer = 0
					m.obsFreshGen = 0
					if e := m.entries[oldKey]; e != nil && e.flightSeq != 0 && !(oldKey == 0 && m.ensure0Waiting) {
						e.flightSeq = 0
					}
				}
				m.obsKey = wantKey
			} else if !m.obsMounted || m.obsKey != wantKey {
				if m.obsMounted && m.obsKey != wantKey {
					oldKey := m.obsKey
					if e := m.entries[oldKey]; e != nil && e.flightSeq != 0 && !(oldKey == 0 && m.ensure0Waiting) {
						e.flightSeq = 0
					}
				}
				m.obsMounted = true
				m.obsKey = wantKey
				e, _ := m.getOrCreate(wantKey)
				m.obsFreshGen = 0
				if e.flightSeq == 0 {
					if e.isStale(m.nowMs) {
						m.startFlight(wantKey)
					} else {
						m.obsFreshGen = e.writeGen
					}
				}
				m.syncObserver()
			}
		case qrStartEnsure0:
			if !m.ensure0Waiting {
				e, _ := m.getOrCreate(0)
				if e.isStale(m.nowMs) {
					m.ensure0Waiting = true
					m.startFlight(0)
				}
			}
		case qrCompleteFetch:
			if e := m.entries[k]; e != nil && e.flightSeq != 0 {
				seq := e.flightSeq
				e.flightSeq = 0
				if k == 0 {
					m.ensure0Waiting = false
				}
				if op.Flag {
					fVal := fmt.Sprintf("srv%d#%d", k, seq)
					same := e.hasData && e.data == fVal
					e.writeGen++
					if !same {
						e.data = fVal
						e.dataVer++
					}
					e.hasData = true
					e.hasErr = false
					e.invalidated = false
					e.updatedAtMs = m.nowMs
				} else {
					e.hasErr = true
				}
				m.syncObserver()
			}
		case qrMutateStart:
			if m.mutMounted && m.mutPhase != query.MutationPending {
				m.mutPhase = query.MutationPending
				m.mutUndo = m.setDataOptimistic(0, "mut:"+val, true)
			}
		case qrMutateComplete:
			if m.mutMounted && m.mutPhase == query.MutationPending {
				if op.Flag {
					m.mutPhase = query.MutationSuccess
					m.mutUndo = qrUndoSnap{}
				} else {
					m.mutUndoCalls++
					m.applyUndo(m.mutUndo)
					m.mutUndo = qrUndoSnap{}
					m.mutPhase = query.MutationError
				}
			}
		case qrToggleMutOwner:
			if m.mutMounted != op.Flag {
				if m.mutMounted && !op.Flag && m.mutPhase == query.MutationPending {
					m.mutUndoCalls++
					m.applyUndo(m.mutUndo)
					m.mutUndo = qrUndoSnap{}
				}
				m.mutMounted = op.Flag
				if m.mutMounted {
					m.mutPhase = query.MutationIdle
				}
			}
		case qrAdvanceStale:
			m.nowMs += 150
		}
		out[step] = m.snapshot()
	}
	return out
}

func driveQueryRollback(env *oracle.Env, ops []qrOp, observe func(int, string, qrObs), corruptIgnoreWriteGen bool) {
	gates := env.NewGatePool()
	var fetchSeq [2]atomic.Int32
	var flightCount [2]atomic.Int32
	var fetchOutCh [2]chan bool
	fetchOutCh[0] = make(chan bool, 4)
	fetchOutCh[1] = make(chan bool, 4)

	c := query.NewClient(query.ClientOptions{
		DefaultStaleTime: 100 * time.Millisecond,
		DefaultGCTime:    10 * time.Minute,
		DefaultRetry:     query.NoRetry(),
	})

	def := query.Define(query.Spec[int, string]{
		Name:  "qr-items",
		Equal: func(a, b string) bool { return a == b },
		Fetch: func(ctx context.Context, k int) (string, error) {
			flightCount[k].Add(1)
			defer flightCount[k].Add(-1)
			seq := int(fetchSeq[k].Add(1))
			label := "fetch:0"
			if k == 1 {
				label = "fetch:1"
			}
			if !gates.Await(ctx, label) {
				return "", ctx.Err()
			}
			ok := true
			select {
			case ok = <-fetchOutCh[k]:
			default:
			}
			if !ok {
				return "", errors.New("fetch-err")
			}
			return fmt.Sprintf("srv%d#%d", k, seq), nil
		},
	})

	mutOutCh := make(chan bool, 4)
	mutUndoCalls := 0

	obsMountSig := ui.NewSignal(false)
	obsKeySig := ui.NewSignal(0)
	mutMountSig := ui.NewSignal(true)
	var obsRes *query.Result[string]
	var mut *query.Mutation[string, string]

	tt := ui.NewTester(func() {
		ui.Show(obsMountSig.Get, func() {
			obsRes = query.Use(c, def, obsKeySig.Get, query.KeepPreviousData())
		})
		ui.Show(mutMountSig.Get, func() {
			mut = query.UseMutation(c, func(ctx context.Context, in string) (string, error) {
				if !gates.Await(ctx, "mut") {
					return "", ctx.Err()
				}
				ok := true
				select {
				case ok = <-mutOutCh:
				default:
				}
				if !ok {
					return "", errors.New("mut-err")
				}
				return "saved:" + in, nil
			}).OnMutate(func(in string) (func(), error) {
				undo := c.SetDataRollback(def, 0, in)
				return func() {
					mutUndoCalls++
					undo()
				}, nil
			})
		})
	}, 260, 160)

	var ensureCancel context.CancelFunc
	var ensureDone chan struct{}
	env.Defer(func() {
		if ensureCancel != nil {
			ensureCancel()
		}
		c.Close()
		gates.ReleaseAll()
		tt.Close()
		env.Settle()
	})
	drainQueryUI(env, tt)

	var undoSlots [2]func()
	var naivePrior [2]string
	var naiveHad [2]bool

	collectEnsure := func() {
		if ensureDone == nil {
			return
		}
		select {
		case <-ensureDone:
			ensureDone = nil
			if ensureCancel != nil {
				ensureCancel()
				ensureCancel = nil
			}
		default:
		}
	}

	for step, op := range ops {
		k := int(op.Key % 2)
		val := fmt.Sprintf("v%d", op.ValTag%4)
		switch op.Kind {
		case qrSetData:
			c.SetData(def, k, "set:"+val)
		case qrSetDataRollback:
			slot := op.Slot % 2
			naivePrior[slot], naiveHad[slot] = c.GetData(def, 0)
			undoSlots[slot] = c.SetDataRollback(def, 0, "opt:"+val)
		case qrCallUndo:
			slot := op.Slot % 2
			if undoSlots[slot] != nil {
				undoSlots[slot]()
				if corruptIgnoreWriteGen && naiveHad[slot] {
					c.SetData(def, 0, naivePrior[slot])
				}
			}
		case qrInvalidate0:
			c.Invalidate(def, 0)
		case qrCancel0:
			c.Cancel(def, 0)
		case qrEvictUnused:
			c.EvictUnused()
		case qrSetObserver:
			if !op.Flag {
				obsMountSig.Set(false)
				obsKeySig.Set(k)
			} else {
				obsKeySig.Set(k)
				obsMountSig.Set(true)
			}
		case qrStartEnsure0:
			if ensureDone == nil {
				ctx, cancel := context.WithCancel(context.Background())
				ensureCancel = cancel
				ch := make(chan struct{})
				ensureDone = ch
				go func() {
					_, _ = c.Ensure(ctx, def, 0)
					close(ch)
				}()
			}
		case qrCompleteFetch:
			for len(fetchOutCh[k]) > 0 {
				<-fetchOutCh[k]
			}
			fetchOutCh[k] <- op.Flag
			label := "fetch:0"
			if k == 1 {
				label = "fetch:1"
			}
			gates.ReleaseLabel(label)
		case qrMutateStart:
			if mutMountSig.Peek() && mut != nil {
				mut.Mutate("mut:" + val)
			}
		case qrMutateComplete:
			if mutMountSig.Peek() && mut != nil && mut.Pending().Peek() {
				for len(mutOutCh) > 0 {
					<-mutOutCh
				}
				mutOutCh <- op.Flag
				gates.ReleaseLabel("mut")
			}
		case qrToggleMutOwner:
			mutMountSig.Set(op.Flag)
		case qrAdvanceStale:
			env.Advance(150 * time.Millisecond)
		}
		drainQueryUI(env, tt)
		collectEnsure()

		cacheStr := func(key int) string {
			if v, ok := c.GetData(def, key); ok {
				return v
			}
			return "<none>"
		}
		obsView := "unmounted"
		if obsMountSig.Peek() && obsRes != nil {
			obsView = fmt.Sprintf("k%d:%v/ph=%v/%q/fly=%s/err=%v",
				obsKeySig.Peek(), obsRes.HasData(), obsRes.IsPlaceholder(),
				obsRes.PeekData(), obsRes.FetchStatus().String(), obsRes.PeekErr() != nil)
		}
		mutStr := "unmounted"
		if mutMountSig.Peek() && mut != nil {
			mutStr = fmt.Sprintf("p%d", mut.Phase().Peek())
		}
		observe(step, "rollback-state", qrObs{
			Cache0:       cacheStr(0),
			Cache1:       cacheStr(1),
			FlightAlive:  [2]bool{flightCount[0].Load() > 0, flightCount[1].Load() > 0},
			ObsView:      obsView,
			MutPhase:     mutStr,
			MutUndoCalls: mutUndoCalls,
		})
	}
}

func propQueryRollbackAndMutation() oracle.Property[qrOp, qrObs, qrObs] {
	const lawID = "setdatarollback-and-mutation-causality"
	return oracle.Property[qrOp, qrObs, qrObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "SetDataRollback restores prior cache state iff writeGen was not advanced by SetData, Fetch, Invalidate*, Cancel, or eviction; rolling back an interrupted active observer flight triggers a recovery fetch and clears rolled-back KeepPreviousData drafts; UseMutation owner disposal rolls back uncommitted OnMutate work once.",
			Authority: "query/client.go#Client.SetDataRollback, query/client.go#entry.rollback, query/mutation.go#UseMutation",
		},
		Owns:       []string{"query/client.go#Client.SetDataRollback", "query/mutation.go#UseMutation", "query/use.go#KeepPreviousData"},
		Decode:     decodeQROps,
		FormatOp:   formatQROp,
		DigestObs:  formatQRObs,
		SyncTest:   true,
		FixedSeeds: []uint64{0x8201, 0x8202},
		Runs:       40,
		States: []string{
			"rollback-after-interrupted-flight-refetches",
			"rollback-superseded-by-setdata",
			"mutation-disposal-rolls-back-once",
		},
		Constructed: []oracle.Constructed[qrOp]{
			{
				Name:   "rollback-after-interrupted-flight-refetches",
				Enters: []string{"rollback-after-interrupted-flight-refetches"},
				Build: func(_ []qrOp) []qrOp {
					return []qrOp{
						{Kind: qrSetObserver, Key: 0, Flag: true},
						{Kind: qrSetDataRollback, Slot: 0, ValTag: 1},
						{Kind: qrCallUndo, Slot: 0},
					}
				},
			},
			{
				Name:   "rollback-superseded-by-setdata",
				Enters: []string{"rollback-superseded-by-setdata"},
				Build: func(_ []qrOp) []qrOp {
					return []qrOp{
						{Kind: qrSetData, Key: 0, ValTag: 0},
						{Kind: qrSetDataRollback, Slot: 0, ValTag: 1},
						{Kind: qrSetData, Key: 0, ValTag: 2},
						{Kind: qrCallUndo, Slot: 0},
					}
				},
			},
			{
				Name:   "mutation-disposal-rolls-back-once",
				Enters: []string{"mutation-disposal-rolls-back-once"},
				Build: func(_ []qrOp) []qrOp {
					return []qrOp{
						{Kind: qrSetData, Key: 0, ValTag: 1},
						{Kind: qrMutateStart, ValTag: 3},
						{Kind: qrToggleMutOwner, Flag: false},
					}
				},
			},
		},
		Model: modelQueryRollback,
		Reached: func(ops []qrOp, trace []oracle.Record[qrObs], _ []qrObs) []string {
			var out []string
			sawRefetch, sawSuperseded, sawDispose := false, false, false
			interruptedByRollback := false
			supersededAfterRollback := false
			for i := range len(trace) {
				op := ops[i]
				cur := trace[i].Value
				if i > 0 {
					prev := trace[i-1].Value
					if op.Kind == qrSetDataRollback && prev.FlightAlive[0] && !cur.FlightAlive[0] {
						interruptedByRollback = true
						supersededAfterRollback = false
					}
					if op.Kind == qrSetDataRollback {
						supersededAfterRollback = false
					}
					if op.Kind == qrSetData && op.Key%2 == 0 {
						supersededAfterRollback = true
					}
					if !sawRefetch && interruptedByRollback && op.Kind == qrCallUndo && !prev.FlightAlive[0] && cur.FlightAlive[0] {
						sawRefetch = true
						out = append(out, "rollback-after-interrupted-flight-refetches")
					}
					if !sawSuperseded && supersededAfterRollback && op.Kind == qrCallUndo &&
						strings.HasPrefix(prev.Cache0, "set:") && cur.Cache0 == prev.Cache0 {
						sawSuperseded = true
						out = append(out, "rollback-superseded-by-setdata")
					}
					if !sawDispose && op.Kind == qrToggleMutOwner && !op.Flag && cur.MutUndoCalls > prev.MutUndoCalls {
						sawDispose = true
						out = append(out, "mutation-disposal-rolls-back-once")
					}
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []qrOp, observe func(int, string, qrObs)) {
			driveQueryRollback(env, ops, observe, false)
		},
		Check: func(_ []qrOp, trace []oracle.Record[qrObs], expected []qrObs) oracle.Verdict {
			for _, rec := range trace {
				e, a := expected[rec.Step], rec.Value
				if e.Cache0 != a.Cache0 || e.Cache1 != a.Cache1 {
					return oracle.Violate(rec.Step, "rollback-cache-causality", lawID,
						fmt.Sprintf("got cache=(%s,%s), want (%s,%s)", a.Cache0, a.Cache1, e.Cache0, e.Cache1))
				}
				if v := oracle.Differs(rec.Step, "rollback-state", lawID, a, e, formatQRObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[qrOp, qrObs]{
			{
				Name:            "allow-undo-to-overwrite-newer-setdata",
				LawID:           lawID,
				ConstructedName: "rollback-superseded-by-setdata",
				MutantDriver: func(env *oracle.Env, ops []qrOp, observe func(int, string, qrObs)) {
					driveQueryRollback(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleQueryRollbackAndMutation(t *testing.T) {
	prop := propQueryRollbackAndMutation()
	prop.RunTest(t)
}

func FuzzOracleQueryRollbackAndMutation(f *testing.F) {
	prop := propQueryRollbackAndMutation()
	prop.RunFuzz(f)
}

// =============================================================================
// L-QUERY-3: Offline FetchPaused / Online Resume & GCTime Eviction Quarantine
// =============================================================================

type qoOpKind uint8

const (
	qoSetOnline qoOpKind = iota
	qoSetObserver
	qoProbeEnsureColdOrCached
	qoSetData
	qoInvalidate
	qoCompleteAttempt
	qoAdvanceQuantum
)

var qoKindNames = [...]string{
	"qoSetOnline", "qoSetObserver", "qoProbeEnsureColdOrCached",
	"qoSetData", "qoInvalidate", "qoCompleteAttempt", "qoAdvanceQuantum",
}

type qoOp struct {
	Kind    qoOpKind
	FlagA   bool  // online / mount / succeed
	FlagB   bool  // active
	Quantum uint8 // 0=90ms, 1=170ms, 2=310ms
	ValTag  uint8
}

func decodeQOOps(b *oracle.ByteStream) []qoOp {
	n := b.Len(2, 18)
	ops := make([]qoOp, n)
	for i := range n {
		roll := b.IntRange(0, 99)
		var op qoOp
		op.FlagA = b.Bool()
		op.FlagB = b.Bool()
		op.Quantum = uint8(b.IntRange(0, 2))
		op.ValTag = uint8(b.IntRange(0, 3))
		switch {
		case roll < 18:
			op.Kind = qoSetOnline
		case roll < 34:
			op.Kind = qoSetObserver
		case roll < 46:
			op.Kind = qoProbeEnsureColdOrCached
		case roll < 58:
			op.Kind = qoSetData
		case roll < 68:
			op.Kind = qoInvalidate
		case roll < 84:
			op.Kind = qoCompleteAttempt
		default:
			op.Kind = qoAdvanceQuantum
		}
		ops[i] = op
	}
	return ops
}

func formatQOOp(op qoOp) string {
	k := "qoOpKind(255)"
	if int(op.Kind) < len(qoKindNames) {
		k = qoKindNames[op.Kind]
	}
	return fmt.Sprintf("{Kind: %s, FlagA: %v, FlagB: %v, Quantum: %d, ValTag: %d}",
		k, op.FlagA, op.FlagB, op.Quantum, op.ValTag)
}

type qoObs struct {
	CachedVal    string
	WorkerActive bool
	TagBuilds    int
	ObsFetch     string
	ObsPhase     string
	LastProbe    string
}

func formatQOObs(o qoObs) string {
	return fmt.Sprintf("val=%s worker=%v tags=%d obs=%s/%s probe=%s",
		o.CachedVal, o.WorkerActive, o.TagBuilds, o.ObsPhase, o.ObsFetch, o.LastProbe)
}

type qoRefFlight struct {
	retryAttempt int
	workerParked bool
	retryAtMs    int // >0 when sleeping backoff
}

type qoRefModel struct {
	nowMs       int
	online      bool
	entryExists bool
	hasData     bool
	data        string
	hasErr      bool
	updatedAtMs int
	invalidated bool
	fetchStatus query.FetchStatus
	flight      *qoRefFlight
	gcAtMs      int // >0 when GC timer active
	tagBuilds   int
	attemptSeq  int
	obsMounted  bool
	obsActive   bool
	lastProbe   string
}

func newQORefModel() *qoRefModel {
	return &qoRefModel{online: true, obsActive: true}
}

func (m *qoRefModel) isStale() bool {
	if !m.hasData || m.invalidated {
		return true
	}
	return m.nowMs-m.updatedAtMs >= 100
}

func (m *qoRefModel) ensureEntry() {
	if !m.entryExists {
		m.entryExists = true
		m.tagBuilds++
	}
}

func (m *qoRefModel) cancelGC() {
	m.gcAtMs = 0
}

func (m *qoRefModel) scheduleGC() {
	if !m.entryExists || m.obsMounted || m.flight != nil {
		return
	}
	if m.gcAtMs > 0 {
		return
	}
	m.gcAtMs = m.nowMs + 300
}

func (m *qoRefModel) deleteEntry() {
	m.entryExists = false
	m.hasData = false
	m.data = ""
	m.hasErr = false
	m.updatedAtMs = 0
	m.invalidated = false
	m.fetchStatus = query.FetchIdle
	m.flight = nil
	m.gcAtMs = 0
}

func (m *qoRefModel) launchAttempt(f *qoRefFlight) {
	if !m.online {
		m.fetchStatus = query.FetchPaused
		return
	}
	m.fetchStatus = query.FetchFetching
	f.workerParked = true
}

func (m *qoRefModel) startOrJoin() {
	m.ensureEntry()
	m.cancelGC()
	if m.flight != nil {
		return
	}
	if !m.online {
		m.fetchStatus = query.FetchPaused
		if !m.obsMounted {
			m.scheduleGC()
		}
		return
	}
	f := &qoRefFlight{}
	m.flight = f
	m.launchAttempt(f)
}

func (m *qoRefModel) cancelFlightIfUnneeded() {
	if m.flight == nil {
		return
	}
	if !m.obsMounted {
		m.flight = nil
		m.fetchStatus = query.FetchIdle
		m.scheduleGC()
	}
}

func (m *qoRefModel) advanceTo(endMs int) {
	for {
		nextAt := 0
		kind := 0 // 1=retry, 2=gc
		if m.flight != nil && m.flight.retryAtMs > 0 && m.flight.retryAtMs <= endMs {
			nextAt = m.flight.retryAtMs
			kind = 1
		}
		if m.gcAtMs > 0 && m.gcAtMs <= endMs && (nextAt == 0 || m.gcAtMs < nextAt) {
			nextAt = m.gcAtMs
			kind = 2
		}
		if kind == 0 {
			break
		}
		m.nowMs = nextAt
		if kind == 1 {
			m.flight.retryAtMs = 0
			m.launchAttempt(m.flight)
		} else {
			m.gcAtMs = 0
			if m.entryExists && !m.obsMounted && m.flight == nil {
				m.deleteEntry()
			}
		}
	}
	m.nowMs = endMs
}

func (m *qoRefModel) snapshot() qoObs {
	val := "<none>"
	if m.entryExists && m.hasData {
		val = m.data
	}
	worker := m.flight != nil && m.flight.workerParked
	obsFetch, obsPhase := "unmounted", "unmounted"
	if m.obsMounted {
		obsFetch = m.fetchStatus.String()
		phase := query.PhaseLoading
		switch {
		case !m.hasData && m.hasErr && m.fetchStatus == query.FetchIdle:
			phase = query.PhaseError
		case !m.hasData:
			phase = query.PhaseLoading
		case m.fetchStatus == query.FetchFetching || m.fetchStatus == query.FetchPaused:
			phase = query.PhaseRefreshing
		case m.hasErr:
			phase = query.PhaseStaleError
		default:
			phase = query.PhaseReady
		}
		obsPhase = phase.String()
	}
	return qoObs{
		CachedVal:    val,
		WorkerActive: worker,
		TagBuilds:    m.tagBuilds,
		ObsFetch:     obsFetch,
		ObsPhase:     obsPhase,
		LastProbe:    m.lastProbe,
	}
}

func modelQueryOfflineGC(ops []qoOp) []qoObs {
	m := newQORefModel()
	out := make([]qoObs, len(ops))
	for step, op := range ops {
		switch op.Kind {
		case qoSetOnline:
			changed := m.online != op.FlagA
			m.online = op.FlagA
			if changed && m.online && m.entryExists {
				if m.flight != nil {
					if m.fetchStatus == query.FetchPaused {
						if m.obsMounted && m.obsActive {
							m.launchAttempt(m.flight)
						} else {
							m.flight = nil
							m.fetchStatus = query.FetchIdle
							m.hasErr = true
							m.scheduleGC()
						}
					}
				} else if m.obsMounted && m.obsActive && m.isStale() {
					m.startOrJoin()
				} else if m.fetchStatus == query.FetchPaused {
					m.fetchStatus = query.FetchIdle
					m.scheduleGC()
				}
			}
		case qoSetObserver:
			prevMount, prevAct := m.obsMounted, m.obsActive
			m.obsMounted = op.FlagA
			m.obsActive = op.FlagB
			if prevMount && !m.obsMounted {
				m.cancelFlightIfUnneeded()
				if m.flight == nil {
					m.scheduleGC()
				}
			} else if m.obsMounted {
				if !prevMount {
					m.ensureEntry()
					m.cancelGC()
				}
				if (!prevMount || !prevAct) && m.obsActive && m.flight == nil && m.isStale() {
					m.startOrJoin()
				}
			}
		case qoProbeEnsureColdOrCached:
			if !m.online {
				m.ensureEntry()
				if !m.isStale() {
					m.lastProbe = "ok:" + m.data
				} else {
					m.scheduleGC()
					m.lastProbe = "offline"
				}
			}
		case qoSetData:
			m.ensureEntry()
			m.cancelGC()
			m.hasData = true
			m.data = fmt.Sprintf("seed:%d", op.ValTag%4)
			m.hasErr = false
			m.invalidated = false
			m.updatedAtMs = m.nowMs
			m.flight = nil
			m.fetchStatus = query.FetchIdle
			m.scheduleGC()
		case qoInvalidate:
			if m.entryExists {
				m.invalidated = true
				m.flight = nil
				m.fetchStatus = query.FetchIdle
				if m.obsMounted && m.obsActive {
					m.startOrJoin()
				} else if !m.obsMounted {
					m.scheduleGC()
				}
			}
		case qoCompleteAttempt:
			if m.flight != nil && m.flight.workerParked {
				f := m.flight
				f.workerParked = false
				m.attemptSeq++
				if op.FlagA {
					m.hasData = true
					m.data = fmt.Sprintf("net#%d", m.attemptSeq)
					m.hasErr = false
					m.invalidated = false
					m.updatedAtMs = m.nowMs
					m.flight = nil
					m.fetchStatus = query.FetchIdle
					m.scheduleGC()
				} else if f.retryAttempt < 2 {
					f.retryAttempt++
					if !m.online {
						m.fetchStatus = query.FetchPaused
					} else {
						delay := 80
						if f.retryAttempt == 2 {
							delay = 160
						}
						f.retryAtMs = m.nowMs + delay
					}
				} else {
					m.hasErr = true
					m.flight = nil
					m.fetchStatus = query.FetchIdle
					m.scheduleGC()
				}
			}
		case qoAdvanceQuantum:
			deltas := [...]int{90, 170, 310}
			m.advanceTo(m.nowMs + deltas[op.Quantum%3])
		}
		out[step] = m.snapshot()
	}
	return out
}

func driveQueryOfflineGC(env *oracle.Env, ops []qoOp, observe func(int, string, qoObs), corruptOfflineEnsure bool) {
	gates := env.NewGatePool()
	tagKind := query.NewTag[int]("qo-tag")

	var tagBuilds atomic.Int32
	var attemptSeq atomic.Int32
	var workerCount atomic.Int32
	attemptOutCh := make(chan bool, 4)

	c := query.NewClient(query.ClientOptions{
		DefaultStaleTime: 100 * time.Millisecond,
		DefaultGCTime:    300 * time.Millisecond,
		DefaultRetry:     query.ExponentialBackoff(2, 80*time.Millisecond, 500*time.Millisecond),
	})

	def := query.Define(query.Spec[int, string]{
		Name: "qo-item",
		Tags: func(k int) []query.Tag {
			tagBuilds.Add(1)
			return []query.Tag{tagKind.Of(k)}
		},
		Fetch: func(ctx context.Context, _ int) (string, error) {
			workerCount.Add(1)
			defer workerCount.Add(-1)
			if !gates.Await(ctx, "net") {
				return "", ctx.Err()
			}
			seq := int(attemptSeq.Add(1))
			ok := true
			select {
			case ok = <-attemptOutCh:
			default:
			}
			if !ok {
				return "", errors.New("net-fail")
			}
			return fmt.Sprintf("net#%d", seq), nil
		},
	})

	obsMountSig := ui.NewSignal(false)
	obsActiveSig := ui.NewSignal(true)
	var obsRes *query.Result[string]
	tt := ui.NewTester(func() {
		scoped := c.WithActive(obsActiveSig)
		ui.Show(obsMountSig.Get, func() {
			obsRes = query.UseKey(scoped, def, 0)
		})
	}, 240, 140)

	env.Defer(func() {
		c.Close()
		gates.ReleaseAll()
		tt.Close()
		env.Settle()
	})
	drainQueryUI(env, tt)

	onlineNow := true
	var lastProbe string

	for step, op := range ops {
		switch op.Kind {
		case qoSetOnline:
			onlineNow = op.FlagA
			c.SetOnline(op.FlagA)
		case qoSetObserver:
			if !op.FlagA {
				obsMountSig.Set(false)
				obsActiveSig.Set(op.FlagB)
			} else {
				obsActiveSig.Set(op.FlagB)
				obsMountSig.Set(true)
			}
		case qoProbeEnsureColdOrCached:
			if !onlineNow {
				v, err := c.Ensure(context.Background(), def, 0)
				if err == nil {
					lastProbe = "ok:" + v
				} else {
					lastProbe = classifyQueryErr(err)
				}
				if corruptOfflineEnsure && errors.Is(err, query.ErrOffline) {
					lastProbe = "ok:forged-offline"
				}
			}
		case qoSetData:
			c.SetData(def, 0, fmt.Sprintf("seed:%d", op.ValTag%4))
		case qoInvalidate:
			c.InvalidateTag(tagKind.Of(0))
		case qoCompleteAttempt:
			if workerCount.Load() > 0 {
				for len(attemptOutCh) > 0 {
					<-attemptOutCh
				}
				attemptOutCh <- op.FlagA
				gates.ReleaseLabel("net")
			}
		case qoAdvanceQuantum:
			deltas := [...]time.Duration{90 * time.Millisecond, 170 * time.Millisecond, 310 * time.Millisecond}
			env.Advance(deltas[op.Quantum%3])
		}
		drainQueryUI(env, tt)

		val := "<none>"
		if v, ok := c.GetData(def, 0); ok {
			val = v
		}
		obsFetch, obsPhase := "unmounted", "unmounted"
		if obsMountSig.Peek() && obsRes != nil {
			obsFetch = obsRes.FetchStatus().String()
			obsPhase = obsRes.Phase().String()
		}
		observe(step, "offline-gc-state", qoObs{
			CachedVal:    val,
			WorkerActive: workerCount.Load() > 0,
			TagBuilds:    int(tagBuilds.Load()),
			ObsFetch:     obsFetch,
			ObsPhase:     obsPhase,
			LastProbe:    lastProbe,
		})
	}
}

func propQueryOfflineAndGC() oracle.Property[qoOp, qoObs, qoObs] {
	const lawID = "offline-pause-resume-and-gc-quarantine"
	return oracle.Property[qoOp, qoObs, qoObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "SetOnline(false) pauses new/retrying observer fetches into FetchPaused and fails cold/stale Ensure with ErrOffline; SetOnline(true) resumes paused flights with active reconnect observers and clears orphaned paused flights; GCTime evicts entries and cleans tag tables iff unobserved and idle continuously for GCTime.",
			Authority: "query/client.go#Client.SetOnline, query/client.go#table.onOnline, query/client.go#Client.scheduleGCLocked",
		},
		Owns:       []string{"query/client.go#Client.SetOnline", "query/client.go#Client.scheduleGCLocked", "query/client.go#table.deleteEntryLocked"},
		Decode:     decodeQOOps,
		FormatOp:   formatQOOp,
		DigestObs:  formatQOObs,
		SyncTest:   true,
		FixedSeeds: []uint64{0x8301, 0x8302},
		Runs:       40,
		States: []string{
			"offline-retry-pause-then-online-resume",
			"gc-timer-aborted-by-resubscribe",
			"gc-evicts-and-rebuilds-tags",
		},
		Constructed: []oracle.Constructed[qoOp]{
			{
				Name:   "offline-retry-pause-then-online-resume",
				Enters: []string{"offline-retry-pause-then-online-resume"},
				Build: func(_ []qoOp) []qoOp {
					return []qoOp{
						{Kind: qoSetOnline, FlagA: false},
						{Kind: qoProbeEnsureColdOrCached},
						{Kind: qoSetOnline, FlagA: true},
						{Kind: qoSetObserver, FlagA: true, FlagB: true},
						{Kind: qoSetOnline, FlagA: false},
						{Kind: qoCompleteAttempt, FlagA: false},
						{Kind: qoSetOnline, FlagA: true},
						{Kind: qoCompleteAttempt, FlagA: true},
					}
				},
			},
			{
				Name:   "gc-timer-aborted-by-resubscribe",
				Enters: []string{"gc-timer-aborted-by-resubscribe", "gc-evicts-and-rebuilds-tags"},
				Build: func(_ []qoOp) []qoOp {
					return []qoOp{
						{Kind: qoSetData, ValTag: 1},                      // t=0, gc scheduled for t=300
						{Kind: qoAdvanceQuantum, Quantum: 1},              // t=170 (<300)
						{Kind: qoSetObserver, FlagA: true, FlagB: true},   // aborts gc timer
						{Kind: qoCompleteAttempt, FlagA: true},            // refresh completes at t=170
						{Kind: qoAdvanceQuantum, Quantum: 1},              // t=340 (>300, still alive!)
						{Kind: qoSetObserver, FlagA: false, FlagB: true},  // unmounts at t=340 -> new gc at t=640
						{Kind: qoAdvanceQuantum, Quantum: 2},              // t=650 (>640 -> evicted!)
						{Kind: qoSetData, ValTag: 2},                      // rebuilds tags (TagBuilds == 2)
					}
				},
			},
		},
		Model: modelQueryOfflineGC,
		Reached: func(ops []qoOp, trace []oracle.Record[qoObs], _ []qoObs) []string {
			var out []string
			sawPauseResume, sawAbortGC, sawEvictRebuild := false, false, false
			wasPaused := false
			unobservedElapsed := 0
			for i := range len(trace) {
				op := ops[i]
				cur := trace[i].Value
				if cur.ObsFetch == "Paused" {
					wasPaused = true
				} else if !sawPauseResume && wasPaused && cur.ObsFetch == "Fetching" && cur.WorkerActive {
					sawPauseResume = true
					out = append(out, "offline-retry-pause-then-online-resume")
				}
				if cur.ObsFetch == "unmounted" && cur.CachedVal != "<none>" && !cur.WorkerActive {
					if op.Kind == qoAdvanceQuantum {
						deltas := [...]int{90, 170, 310}
						unobservedElapsed += deltas[op.Quantum%3]
					}
				} else if !sawAbortGC && unobservedElapsed > 0 && unobservedElapsed < 300 &&
					cur.ObsFetch != "unmounted" && cur.CachedVal != "<none>" {
					sawAbortGC = true
					out = append(out, "gc-timer-aborted-by-resubscribe")
				} else if cur.CachedVal == "<none>" {
					unobservedElapsed = 0
				}
				if !sawEvictRebuild && cur.TagBuilds >= 2 {
					sawEvictRebuild = true
					out = append(out, "gc-evicts-and-rebuilds-tags")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []qoOp, observe func(int, string, qoObs)) {
			driveQueryOfflineGC(env, ops, observe, false)
		},
		Check: func(_ []qoOp, trace []oracle.Record[qoObs], expected []qoObs) oracle.Verdict {
			for _, rec := range trace {
				e, a := expected[rec.Step], rec.Value
				if v := oracle.Differs(rec.Step, "offline-gc-state", lawID, a, e, formatQOObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[qoOp, qoObs]{
			{
				Name:            "offline-ensure-succeeds-instead-of-erroffline",
				LawID:           lawID,
				ConstructedName: "offline-retry-pause-then-online-resume",
				MutantDriver: func(env *oracle.Env, ops []qoOp, observe func(int, string, qoObs)) {
					driveQueryOfflineGC(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleQueryOfflineAndGC(t *testing.T) {
	prop := propQueryOfflineAndGC()
	prop.RunTest(t)
}

func FuzzOracleQueryOfflineAndGC(f *testing.F) {
	prop := propQueryOfflineAndGC()
	prop.RunFuzz(f)
}
