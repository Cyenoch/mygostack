package oracle

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

type counterOp struct {
	Kind  string // "add", "reset", "boom"
	Delta int
}

func shrinkCounterOp(op counterOp) []counterOp {
	var out []counterOp
	if op.Delta != 0 {
		if op.Delta > 1 || op.Delta < -1 {
			out = append(out, counterOp{Kind: op.Kind, Delta: op.Delta / 2})
		}
		if op.Delta > 1 {
			out = append(out, counterOp{Kind: op.Kind, Delta: op.Delta - 1})
		}
		out = append(out, counterOp{Kind: op.Kind, Delta: 0})
	}
	return out
}

func TestFailureFidelityShrinkPreservesLawAndCheckpoint(t *testing.T) {
	// Construct a 22-step trace where:
	// - Pre-reset deltas sum to 10 (< 15), so "law-overflow" does NOT fire initially.
	// - Deleting the "reset" step causes 10 + 7 = 17 >= 15, firing rival "law-overflow" at "guard".
	// - Shrinker must reject deleting "reset" and instead reduce to "reset" + minimal adds summing to 10.
	var initial []counterOp
	for range 10 {
		initial = append(initial, counterOp{Kind: "add", Delta: 1})
	}
	initial = append(initial, counterOp{Kind: "reset", Delta: 0})
	for range 8 {
		initial = append(initial, counterOp{Kind: "add", Delta: 0})
	}
	initial = append(initial,
		counterOp{Kind: "add", Delta: 7},
		counterOp{Kind: "add", Delta: 9},
		counterOp{Kind: "add", Delta: 3},
	)

	eval := func(ops []counterOp) evalResult[int] {
		total := 0
		sawReset := false
		for i, op := range ops {
			switch op.Kind {
			case "add":
				total += op.Delta
			case "reset":
				total = 0
				sawReset = true
			}
			if !sawReset && total >= 15 {
				return evalResult[int]{
					fp:      Fingerprint{Kind: failureViolation, LawID: "law-overflow", Checkpoint: "guard"},
					verdict: Violate(i, "guard", "law-overflow", "pre-reset overflow"),
				}
			}
			if sawReset && total >= 10 {
				return evalResult[int]{
					fp:      Fingerprint{Kind: failureViolation, LawID: "law-post-reset", Checkpoint: "total"},
					verdict: Violate(i, "total", "law-post-reset", "post-reset sum >= 10"),
				}
			}
		}
		return evalResult[int]{verdict: OK()}
	}

	initRes := eval(initial)
	if initRes.fp.LawID != "law-post-reset" {
		t.Fatalf("unexpected initial failure: %+v", initRes.fp)
	}
	reduced, redRes, probes := shrinkOps(initial, initRes, shrinkCounterOp, eval)
	if redRes.fp != initRes.fp {
		t.Fatalf("fingerprint drifted: got %+v, want %+v", redRes.fp, initRes.fp)
	}
	if len(reduced) > 3 {
		t.Fatalf("expected <= 3 ops after shrinking 22 ops (took %d probes), got %d: %v", probes, len(reduced), reduced)
	}
	if reduced[0].Kind != "reset" {
		t.Fatalf("expected shrunken witness to retain reset step, got %v", reduced)
	}
	sum := 0
	for _, op := range reduced[1:] {
		sum += op.Delta
	}
	if sum != 10 {
		t.Fatalf("expected parametric shrink to minimize post-reset sum to exact boundary 10, got %d (%v)", sum, reduced)
	}
}

func TestPrefixViolationPrecedesSubsequentDriverPanic(t *testing.T) {
	prop := &Property[counterOp, int, int]{
		Law: Law{
			ID:        "accumulator-exact",
			Statement: "For every step, observed accumulator equals the sum of deltas.",
			Authority: "internal/oracle self-test",
		},
		Owns: []string{"internal/oracle/oracle.go"},
		Model: FoldModel(
			func() int { return 0 },
			func(st int, op counterOp) (int, int) { return st + op.Delta, st + op.Delta },
		),
		Driver: func(_ *Env, ops []counterOp, observe func(int, string, int)) {
			sum := 0
			for i, op := range ops {
				if op.Kind == "boom" {
					panic("boom after wrong observation")
				}
				sum += op.Delta + 1
				observe(i, "sum", sum)
			}
		},
		Check: func(_ []counterOp, trace []Record[int], exp []int) Verdict {
			for _, rec := range trace {
				if v := Differs(rec.Step, rec.Checkpoint, "accumulator-exact", rec.Value, exp[rec.Step], strconv.Itoa); !v.Pass {
					return v
				}
			}
			return OK()
		},
		Calibrations: []Calibration[counterOp, int]{{
			Name: "dummy",
			Corrupt: func(_ []counterOp, tr []Record[int]) ([]Record[int], bool) {
				tr[0].Value++
				return tr, true
			},
		}},
	}
	res := prop.evalWithDriver(t, []counterOp{
		{Kind: "add", Delta: 5},
		{Kind: "boom", Delta: 0},
	}, nil, prop.Driver)
	if res.fp.Kind != failureViolation || res.fp.Checkpoint != "sum" || res.verdict.Step != 0 {
		t.Fatalf("expected prefix violation at step 0 to win over step 1 panic, got %+v (%+v)", res.fp, res.verdict)
	}
	report := formatFailureReport(prop, "unit", 2, []counterOp{{Kind: "add", Delta: 5}}, res, 1)
	if !strings.Contains(report, "Ops: []counterOp{") {
		t.Fatalf("expected typed slice literal in failure report, got:\n%s", report)
	}
}

func TestDeterminismReachAndCalibrationRejections(t *testing.T) {
	makeBase := func() Property[int, int, int] {
		return Property[int, int, int]{
			Law: Law{
				ID:        "double-val",
				Statement: "For every x, driver emits 2*x.",
				Authority: "internal/oracle self-test",
			},
			Owns:       []string{"internal/oracle/oracle.go"},
			States:     []string{"negative"},
			Measured:   []string{"non-negative"},
			FixedSeeds: []uint64{42},
			Runs:       5,
			Decode: func(b *ByteStream) []int {
				return []int{b.IntRange(-5, 5)}
			},
			DigestObs: strconv.Itoa,
			Constructed: []Constructed[int]{{
				Name:   "force-negative",
				Enters: []string{"negative"},
				Build:  func(_ []int) []int { return []int{-3} },
			}},
			Model: func(ops []int) []int { return []int{ops[0] * 2} },
			Reached: func(ops []int, _ []Record[int], _ []int) []string {
				if ops[0] < 0 {
					return []string{"negative"}
				}
				return []string{"non-negative"}
			},
			Driver: func(_ *Env, ops []int, observe func(int, string, int)) {
				observe(0, "out", ops[0]*2)
			},
			Check: func(_ []int, trace []Record[int], exp []int) Verdict {
				return Differs(0, "out", "double-val", trace[0].Value, exp[0], strconv.Itoa)
			},
			Calibrations: []Calibration[int, int]{{
				Name:            "off-by-one",
				ConstructedName: "force-negative",
				Corrupt: func(_ []int, tr []Record[int]) ([]Record[int], bool) {
					tr[0].Value++
					return tr, true
				},
			}},
		}
	}

	t.Run("non-deterministic driver rejected", func(t *testing.T) {
		p := makeBase()
		calls := 0
		p.Driver = func(_ *Env, ops []int, observe func(int, string, int)) {
			calls++
			observe(0, "out", ops[0]*2+(calls%2))
		}
		p.Check = func(_ []int, _ []Record[int], _ []int) Verdict { return OK() }
		p.Calibrations = []Calibration[int, int]{{
			Name:            "mutant",
			ConstructedName: "force-negative",
			MutantDriver: func(_ *Env, _ []int, observe func(int, string, int)) {
				observe(0, "out", 999)
			},
		}}
		if err := p.checkSuite(t); err == nil || !strings.Contains(err.Error(), "non-deterministic") {
			t.Fatalf("expected non-deterministic rejection, got %v", err)
		}
	})

	t.Run("non-deterministic post-trace panic rejected", func(t *testing.T) {
		p := makeBase()
		calls := 0
		p.Driver = func(_ *Env, ops []int, observe func(int, string, int)) {
			calls++
			observe(0, "out", ops[0]*2)
			// Only panic during verifyDeterminism (after the initial Constructed + seed passes).
			if calls == 12 {
				panic("flaky teardown panic")
			}
		}
		if err := p.checkSuite(t); err == nil || !strings.Contains(err.Error(), "non-deterministic outcome") {
			t.Fatalf("expected non-deterministic outcome rejection, got %v", err)
		}
	})

	t.Run("unentered constructed state rejected", func(t *testing.T) {
		p := makeBase()
		p.Constructed[0].Build = func(_ []int) []int { return []int{4} } // positive instead of negative!
		if err := p.checkSuite(t); err == nil || !strings.Contains(err.Error(), "did not enter required state") {
			t.Fatalf("expected missing reach rejection, got %v", err)
		}
	})

	t.Run("undeclared reached state rejected", func(t *testing.T) {
		p := makeBase()
		p.Reached = func(_ []int, _ []Record[int], _ []int) []string { return []string{"typo-state"} }
		if err := p.checkSuite(t); err == nil || !strings.Contains(err.Error(), "undeclared state") {
			t.Fatalf("expected undeclared state rejection, got %v", err)
		}
	})

	t.Run("surviving calibration rejected", func(t *testing.T) {
		p := makeBase()
		p.Check = func(_ []int, _ []Record[int], _ []int) Verdict { return OK() }
		if err := p.checkSuite(t); err == nil || !strings.Contains(err.Error(), "SURVIVED") {
			t.Fatalf("expected surviving calibration rejection, got %v", err)
		}
	})

	t.Run("wrong-law calibration rejected", func(t *testing.T) {
		p := makeBase()
		p.Calibrations[0].LawID = "other-law"
		if err := p.checkSuite(t); err == nil || !strings.Contains(err.Error(), "rejected under wrong law") {
			t.Fatalf("expected wrong-law calibration rejection, got %v", err)
		}
	})
}

func TestPropertyEndToEndReachDeterminismCalibrationAndSynctest(t *testing.T) {
	prop := Property[int, string, string]{
		Law: Law{
			ID:        "ordered-gate-release",
			Statement: "For every async batch inside synctest, GatePool releases tasks in deterministic label-sorted choice order after virtual timer delay.",
			Authority: "internal/oracle bubble specification",
		},
		Owns:       []string{"internal/oracle/bubble.go#GatePool.ReleaseOne"},
		SyncTest:   true,
		States:     []string{"two-concurrent-workers"},
		Measured:   []string{"single-worker"},
		FixedSeeds: []uint64{20261217},
		Runs:       15,
		Decode: func(b *ByteStream) []int {
			n := b.Len(1, 4)
			out := make([]int, n)
			for i := range out {
				out[i] = b.IntRange(0, 5)
			}
			return out
		},
		FormatOp:  strconv.Itoa,
		DigestObs: func(s string) string { return s },
		Constructed: []Constructed[int]{{
			Name:   "at-least-two-choices",
			Enters: []string{"two-concurrent-workers"},
			Build: func(base []int) []int {
				if len(base) < 2 {
					return []int{1, 0}
				}
				return base
			},
		}},
		Model: func(choices []int) []string {
			labels := []string{"alpha", "beta", "gamma"}
			if len(choices) == 1 {
				labels = []string{"alpha"}
			}
			pending := slices.Clone(labels)
			var released []string
			for _, ch := range choices {
				if len(pending) == 0 {
					break
				}
				idx := ch % len(pending)
				released = append(released, pending[idx])
				pending = slices.Delete(pending, idx, idx+1)
			}
			for len(pending) > 0 {
				released = append(released, pending[0])
				pending = pending[1:]
			}
			return []string{strings.Join(released, ",")}
		},
		Reached: func(choices []int, _ []Record[string], _ []string) []string {
			if len(choices) >= 2 {
				return []string{"two-concurrent-workers"}
			}
			return []string{"single-worker"}
		},
		Driver: func(env *Env, choices []int, observe func(int, string, string)) {
			gates := env.NewGatePool()
			ctx, cancel := context.WithCancel(context.Background())
			env.Defer(cancel)

			labels := []string{"gamma", "alpha", "beta"}
			if len(choices) == 1 {
				labels = []string{"alpha"}
			}
			var muOrder []string
			doneCh := make(chan string, len(labels))
			for _, lbl := range labels {
				go func(l string) {
					time.Sleep(50 * time.Millisecond)
					if gates.Await(ctx, l) {
						doneCh <- l
					}
				}(lbl)
			}
			env.Advance(50 * time.Millisecond)
			for _, ch := range choices {
				if _, ok := gates.ReleaseOne(ch); ok {
					muOrder = append(muOrder, <-doneCh)
				}
			}
			for gates.PendingCount() > 0 {
				if _, ok := gates.ReleaseOne(0); ok {
					muOrder = append(muOrder, <-doneCh)
				}
			}
			observe(0, "order", strings.Join(muOrder, ","))
		},
		Check: func(_ []int, trace []Record[string], exp []string) Verdict {
			if len(trace) != 1 {
				return Violate(0, "order", "ordered-gate-release", "missing observation")
			}
			return Differs(0, "order", "ordered-gate-release", trace[0].Value, exp[0], strconv.Quote)
		},
		Calibrations: []Calibration[int, string]{{
			Name:            "reversed-release-order-rejected",
			ConstructedName: "at-least-two-choices",
			Corrupt: func(_ []int, trace []Record[string]) ([]Record[string], bool) {
				trace[0].Value = "gamma,beta,alpha"
				return trace, true
			},
		}},
	}
	prop.RunTest(t)
}

func TestSynctestBubbleCatchesAndShrinksGoroutineLeak(t *testing.T) {
	prop := &Property[bool, int, int]{
		Law: Law{
			ID:        "worker-cleanup",
			Statement: "Every spawned worker exits before trial completion.",
			Authority: "internal/oracle self-test",
		},
		Owns:     []string{"internal/oracle/bubble.go"},
		SyncTest: true,
		Model:    func(ops []bool) []int { return make([]int, len(ops)) },
		Driver: func(_ *Env, ops []bool, observe func(int, string, int)) {
			for i, leak := range ops {
				if leak {
					ch := make(chan struct{})
					go func() { <-ch }()
				}
				observe(i, "step", i)
			}
		},
		Check: func(_ []bool, _ []Record[int], _ []int) Verdict { return OK() },
	}
	initial := []bool{false, false, false, true, false, false}
	res := prop.evalWithDriver(t, initial, nil, prop.Driver)
	if res.fp.Kind != failureBubbleDeadlock {
		t.Fatalf("expected failureBubbleDeadlock on leaked goroutine, got %+v", res.fp)
	}
	reduced, redRes, _ := shrinkOps(initial, res, nil, func(cand []bool) evalResult[int] {
		return prop.evalWithDriver(t, cand, nil, prop.Driver)
	})
	if redRes.fp.Kind != failureBubbleDeadlock || !slices.Equal(reduced, []bool{true}) {
		t.Fatalf("expected leaked goroutine trace to shrink to [true], got %v (%+v)", reduced, redRes.fp)
	}
}

func TestGatePoolReleaseLabelFIFOByLabel(t *testing.T) {
	var order []string
	sutPanic, deadlock := runTrial(t, true, func(env *Env) {
		gp := env.NewGatePool()
		out := make(chan string, 3)
		for _, item := range []struct {
			label string
			tag   string
		}{{"alpha", "a1"}, {"beta", "b1"}, {"alpha", "a2"}} {
			go func(lbl, tag string) {
				if gp.Await(context.Background(), lbl) {
					out <- tag
				}
			}(item.label, item.tag)
			env.Settle()
		}
		if gp.ReleaseLabel("missing") {
			panic("unexpected match for missing label")
		}
		for _, wantLbl := range []string{"beta", "alpha", "alpha"} {
			if !gp.ReleaseLabel(wantLbl) {
				panic("missing parked worker for " + wantLbl)
			}
			order = append(order, <-out)
		}
	})
	if sutPanic != nil || deadlock != nil || !slices.Equal(order, []string{"b1", "a1", "a2"}) {
		t.Fatalf("unexpected ReleaseLabel outcome: panic=%v deadlock=%v order=%v", sutPanic, deadlock, order)
	}
}

