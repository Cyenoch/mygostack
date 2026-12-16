package oracle

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	defaultSyncRuns       = 100
	defaultBubbleRuns     = 40
	defaultConstructBases = 5
)

type Law struct {
	ID, Statement, Authority, Limits string
}

type Record[Obs any] struct {
	Step       int
	Checkpoint string
	Value      Obs
}

type Verdict struct {
	Pass                    bool
	LawID, Checkpoint       string
	Step                    int
	Message                 string
}

func OK() Verdict { return Verdict{Pass: true} }

func Violate(step int, checkpoint, lawID, message string) Verdict {
	return Verdict{LawID: lawID, Step: step, Checkpoint: checkpoint, Message: message}
}

func DiffersFunc[V any](step int, cp, lawID string, got, want V, eq func(V, V) bool, format func(V) string) Verdict {
	if eq(got, want) {
		return OK()
	}
	return Violate(step, cp, lawID, "got "+format(got)+", want "+format(want))
}

func Differs[V comparable](step int, cp, lawID string, got, want V, format func(V) string) Verdict {
	return DiffersFunc(step, cp, lawID, got, want, func(a, b V) bool { return a == b }, format)
}

func DiffersSlice[E comparable](step int, cp, lawID string, got, want []E, format func([]E) string) Verdict {
	return DiffersFunc(step, cp, lawID, got, want, slices.Equal, format)
}

type Constructed[Op any] struct {
	Name   string
	Enters []string
	Build  func(base []Op) []Op
}

type Fixed[Op any] struct {
	Name   string
	Ops    []Op
	Enters []string
}

type Calibration[Op, Obs any] struct {
	Name, LawID                string
	ConstructedName, FixedName string
	Corrupt                    func(ops []Op, trace []Record[Obs]) ([]Record[Obs], bool)
	MutantDriver               func(env *Env, ops []Op, observe func(step int, checkpoint string, val Obs))
}

type Property[Op, Obs, Expected any] struct {
	Law            Law
	Owns           []string
	Decode         func(b *ByteStream) []Op
	ShrinkOp       func(op Op) []Op
	FormatOp       func(op Op) string
	DigestObs      func(obs Obs) string
	SyncTest       bool
	StreamBytes    int
	States         []string
	Measured       []string
	FixedSeeds     []uint64
	Runs           int
	ConstructBases int
	Constructed    []Constructed[Op]
	Fixed          []Fixed[Op]
	Model          func(ops []Op) []Expected
	Reached        func(ops []Op, trace []Record[Obs], expected []Expected) []string
	Driver         func(env *Env, ops []Op, observe func(step int, checkpoint string, val Obs))
	Check          func(ops []Op, trace []Record[Obs], expected []Expected) Verdict
	Calibrations   []Calibration[Op, Obs]
}

func FoldModel[Ref, Op, Expected any](initRef func() Ref, step func(Ref, Op) (Ref, Expected)) func([]Op) []Expected {
	return func(ops []Op) []Expected {
		st := initRef()
		out := make([]Expected, len(ops))
		for i, op := range ops {
			st, out[i] = step(st, op)
		}
		return out
	}
}

func (p *Property[Op, Obs, Expected]) streamSize() int {
	return cmp.Or(max(p.StreamBytes, 0), defaultStreamBytes)
}

func (p *Property[Op, Obs, Expected]) validateConfig() (map[string]bool, error) {
	if p.Law.ID == "" || p.Law.Statement == "" || p.Law.Authority == "" {
		return nil, errors.New("oracle: Law requires non-empty ID, Statement, and Authority")
	}
	if len(p.Owns) == 0 || p.Model == nil || p.Driver == nil || p.Check == nil {
		return nil, fmt.Errorf("oracle %s: Owns, Model, Driver, and Check are required", p.Law.ID)
	}
	if p.Decode != nil && len(p.FixedSeeds) == 0 {
		return nil, fmt.Errorf("oracle %s: generated property requires FixedSeeds", p.Law.ID)
	}
	if len(p.Calibrations) == 0 {
		return nil, fmt.Errorf("oracle %s: at least one Calibration is required (ORC-006)", p.Law.ID)
	}
	declared := make(map[string]bool, len(p.States)+len(p.Measured))
	for _, st := range slices.Concat(p.States, p.Measured) {
		declared[st] = true
	}
	covered := make(map[string]bool, len(p.States))
	checkNamed := func(kind, name string, valid bool, seen map[string]bool, enters []string) error {
		if name == "" || !valid || seen[name] {
			return fmt.Errorf("oracle %s: invalid or duplicate %s history %q", p.Law.ID, kind, name)
		}
		seen[name] = true
		for _, st := range enters {
			if len(declared) > 0 && !declared[st] {
				return fmt.Errorf("oracle %s: %s %q enters undeclared state %q", p.Law.ID, kind, name, st)
			}
			covered[st] = true
		}
		return nil
	}
	seenCon, seenFix := make(map[string]bool), make(map[string]bool)
	for _, c := range p.Constructed {
		if err := checkNamed("Constructed", c.Name, c.Build != nil, seenCon, c.Enters); err != nil {
			return nil, err
		}
	}
	for _, fx := range p.Fixed {
		if err := checkNamed("Fixed", fx.Name, true, seenFix, fx.Enters); err != nil {
			return nil, err
		}
	}
	for _, st := range p.States {
		if !covered[st] {
			return nil, fmt.Errorf("oracle %s: required state %q must be entered by Constructed or Fixed (ORC-015)", p.Law.ID, st)
		}
	}
	return declared, nil
}

func (p *Property[Op, Obs, Expected]) evalWithDriver(
	t *testing.T,
	ops []Op,
	declared map[string]bool,
	drv func(env *Env, ops []Op, observe func(step int, cp string, v Obs)),
) evalResult[Obs] {
	var trace []Record[Obs]
	sutPanic, bubbleDeadlock := runTrial(t, p.SyncTest, func(env *Env) {
		drv(env, ops, func(step int, cp string, v Obs) {
			trace = append(trace, Record[Obs]{Step: step, Checkpoint: cp, Value: v})
		})
	})
	expected := p.Model(ops)
	var reached []string
	if p.Reached != nil {
		reached = p.Reached(ops, trace, expected)
	}
	lastStep := max(0, len(ops)-1)
	if len(declared) > 0 {
		for _, st := range reached {
			if !declared[st] {
				return evalResult[Obs]{
					fp:      Fingerprint{Kind: failureUndeclaredState, LawID: p.Law.ID, Checkpoint: st},
					verdict: Violate(lastStep, st, p.Law.ID, "history entered undeclared state "+strconv.Quote(st)),
					trace:   trace,
					reached: reached,
				}
			}
		}
	}
	// Prefix-first judgment (ORC-003): recorded observations take precedence over crashes.
	if v := p.Check(ops, trace, expected); !v.Pass {
		v.LawID = cmp.Or(v.LawID, p.Law.ID)
		v.Checkpoint = cmp.Or(v.Checkpoint, "check")
		return evalResult[Obs]{
			fp:      Fingerprint{Kind: failureViolation, LawID: v.LawID, Checkpoint: v.Checkpoint},
			verdict: v,
			trace:   trace,
			reached: reached,
		}
	}
	if bubbleDeadlock != nil {
		msg := fmt.Sprintf("synctest bubble deadlock or leaked goroutine: %v", bubbleDeadlock)
		return evalResult[Obs]{
			fp:      Fingerprint{Kind: failureBubbleDeadlock, LawID: "no-leaked-goroutines", Checkpoint: "bubble-exit"},
			verdict: Violate(lastStep, "bubble-exit", "no-leaked-goroutines", msg),
			trace:   trace,
			reached: reached,
		}
	}
	if sutPanic != nil {
		msg := fmt.Sprintf("production driver panicked: %v", sutPanic)
		return evalResult[Obs]{
			fp:      Fingerprint{Kind: failurePanic, LawID: p.Law.ID, Checkpoint: "panic"},
			verdict: Violate(lastStep, "panic", p.Law.ID, msg),
			trace:   trace,
			reached: reached,
		}
	}
	return evalResult[Obs]{verdict: OK(), trace: trace, reached: reached}
}

func (p *Property[Op, Obs, Expected]) shrinkError(t *testing.T, origin string, ops []Op, init evalResult[Obs], decl map[string]bool) error {
	red, redRes, probes := shrinkOps(ops, init, p.ShrinkOp, func(cand []Op) evalResult[Obs] {
		return p.evalWithDriver(t, cand, decl, p.Driver)
	})
	return errors.New(formatFailureReport(p, origin, len(ops), red, redRes, probes))
}

func (p *Property[Op, Obs, Expected]) RunTest(t *testing.T) {
	t.Helper()
	if err := p.checkSuite(t); err != nil {
		t.Fatalf("%s", err)
	}
}

func (p *Property[Op, Obs, Expected]) checkSuite(t *testing.T) error {
	declared, err := p.validateConfig()
	if err != nil {
		return err
	}
	reachCounts := make(map[string]int, len(declared))
	addReach := func(states []string) {
		for _, st := range states {
			reachCounts[st]++
		}
	}
	for _, fx := range p.Fixed {
		ops := slices.Clone(fx.Ops)
		res := p.evalWithDriver(t, ops, declared, p.Driver)
		if res.failed() {
			return p.shrinkError(t, "fixed:"+fx.Name, ops, res, declared)
		}
		addReach(res.reached)
		if err := checkEnteredAll(p.Law.ID, "fixed:"+fx.Name, fx.Enters, res.reached); err != nil {
			return err
		}
	}
	firstSeed := uint64(1)
	if len(p.FixedSeeds) > 0 {
		firstSeed = p.FixedSeeds[0]
	}
	bases := cmp.Or(max(p.ConstructBases, 0), defaultConstructBases)
	for _, c := range p.Constructed {
		if p.Decode == nil {
			return fmt.Errorf("oracle %s: Constructed %q requires Decode", p.Law.ID, c.Name)
		}
		var unionReached []string
		for b := range bases {
			ops := c.Build(p.Decode(StreamFromSeed(p.Law.ID+":constructed:"+c.Name, firstSeed+uint64(b), p.streamSize())))
			res := p.evalWithDriver(t, ops, declared, p.Driver)
			if res.failed() {
				return p.shrinkError(t, fmt.Sprintf("constructed:%s[base=%d]", c.Name, b), ops, res, declared)
			}
			addReach(res.reached)
			unionReached = append(unionReached, res.reached...)
		}
		if err := checkEnteredAll(p.Law.ID, "constructed:"+c.Name, c.Enters, unionReached); err != nil {
			return err
		}
	}
	if p.Decode != nil {
		defRuns := defaultSyncRuns
		if p.SyncTest {
			defRuns = defaultBubbleRuns
		}
		runs := cmp.Or(max(p.Runs, 0), defRuns)
		for _, seed := range p.FixedSeeds {
			domain := p.Law.ID + ":seed:" + strconv.FormatUint(seed, 10)
			for r := range runs {
				ops := p.Decode(StreamFromSeed(domain, uint64(r), p.streamSize()))
				res := p.evalWithDriver(t, ops, declared, p.Driver)
				if res.failed() {
					return p.shrinkError(t, fmt.Sprintf("seed:%d[run=%d]", seed, r), ops, res, declared)
				}
				addReach(res.reached)
			}
		}
	}
	for _, st := range p.States {
		if reachCounts[st] == 0 {
			return fmt.Errorf("oracle %s: declared state %q had 0 hits across all histories", p.Law.ID, st)
		}
	}
	if p.DigestObs != nil {
		if err := p.verifyDeterminism(t, firstSeed, declared); err != nil {
			return err
		}
	}
	return p.verifyCalibrations(t, firstSeed, declared)
}

func (p *Property[Op, Obs, Expected]) verifyDeterminism(t *testing.T, seed uint64, declared map[string]bool) error {
	type sample struct {
		label string
		ops   []Op
	}
	var samples []sample
	for _, fx := range p.Fixed {
		samples = append(samples, sample{"fixed:" + fx.Name, slices.Clone(fx.Ops)})
	}
	if p.Decode != nil {
		for _, c := range p.Constructed {
			base := p.Decode(StreamFromSeed(p.Law.ID+":constructed:"+c.Name, seed, p.streamSize()))
			samples = append(samples, sample{"constructed:" + c.Name, c.Build(base)})
		}
		domain := p.Law.ID + ":seed:" + strconv.FormatUint(seed, 10)
		for i := range 3 {
			ops := p.Decode(StreamFromSeed(domain, uint64(i), p.streamSize()))
			samples = append(samples, sample{fmt.Sprintf("seed:%d[run=%d]", seed, i), ops})
		}
	}
	for _, s := range samples {
		r1 := p.evalWithDriver(t, slices.Clone(s.ops), declared, p.Driver)
		r2 := p.evalWithDriver(t, slices.Clone(s.ops), declared, p.Driver)
		if r1.fp != r2.fp {
			return fmt.Errorf("oracle %s: non-deterministic outcome on %s: %+v vs %+v", p.Law.ID, s.label, r1.fp, r2.fp)
		}
		if len(r1.trace) != len(r2.trace) {
			return fmt.Errorf("oracle %s: non-deterministic trace length on %s: %d vs %d", p.Law.ID, s.label, len(r1.trace), len(r2.trace))
		}
		for i, a := range r1.trace {
			b := r2.trace[i]
			if a.Step != b.Step || a.Checkpoint != b.Checkpoint || p.DigestObs(a.Value) != p.DigestObs(b.Value) {
				return fmt.Errorf("oracle %s: non-deterministic observation on %s at %d (%s): %q vs %q",
					p.Law.ID, s.label, i, a.Checkpoint, p.DigestObs(a.Value), p.DigestObs(b.Value))
			}
		}
		if r1.failed() {
			return p.shrinkError(t, s.label, s.ops, r1, declared)
		}
	}
	return nil
}

func (p *Property[Op, Obs, Expected]) verifyCalibrations(t *testing.T, seed uint64, declared map[string]bool) error {
	for _, cal := range p.Calibrations {
		if (cal.Corrupt == nil) == (cal.MutantDriver == nil) {
			return fmt.Errorf("oracle %s: calibration %q requires exactly one of Corrupt or MutantDriver", p.Law.ID, cal.Name)
		}
		wantLaw := cmp.Or(cal.LawID, p.Law.ID)
		ops, enters, err := p.resolveCalibrationOps(cal, seed)
		if err != nil {
			return err
		}
		clean := p.evalWithDriver(t, slices.Clone(ops), declared, p.Driver)
		if clean.failed() {
			return fmt.Errorf("oracle %s: calibration %q baseline failed: %s", p.Law.ID, cal.Name, clean.verdict.Message)
		}
		if err := checkEnteredAll(p.Law.ID, "calibration:"+cal.Name, enters, clean.reached); err != nil {
			return err
		}
		var got Verdict
		if cal.Corrupt != nil {
			corrupted, ok := cal.Corrupt(slices.Clone(ops), slices.Clone(clean.trace))
			if !ok {
				return fmt.Errorf("oracle %s: calibration %q Corrupt did not apply", p.Law.ID, cal.Name)
			}
			got = p.Check(ops, corrupted, p.Model(ops))
		} else {
			got = p.evalWithDriver(t, slices.Clone(ops), declared, cal.MutantDriver).verdict
		}
		if got.Pass {
			return fmt.Errorf("oracle %s: calibration %q SURVIVED (expected rejection under law %q)", p.Law.ID, cal.Name, wantLaw)
		}
		if gotLaw := cmp.Or(got.LawID, p.Law.ID); gotLaw != wantLaw {
			return fmt.Errorf("oracle %s: calibration %q rejected under wrong law %q, want %q", p.Law.ID, cal.Name, gotLaw, wantLaw)
		}
	}
	return nil
}

func (p *Property[Op, Obs, Expected]) resolveCalibrationOps(cal Calibration[Op, Obs], seed uint64) ([]Op, []string, error) {
	if cal.FixedName != "" || (cal.ConstructedName == "" && len(p.Constructed) == 0 && len(p.Fixed) > 0) {
		target := cal.FixedName
		if target == "" {
			target = p.Fixed[0].Name
		}
		for _, fx := range p.Fixed {
			if fx.Name == target {
				return slices.Clone(fx.Ops), fx.Enters, nil
			}
		}
		return nil, nil, fmt.Errorf("oracle %s: calibration %q unknown Fixed %q", p.Law.ID, cal.Name, target)
	}
	if cal.ConstructedName != "" || len(p.Constructed) > 0 {
		target := cal.ConstructedName
		if target == "" {
			target = p.Constructed[0].Name
		}
		for _, c := range p.Constructed {
			if c.Name == target {
				stream := StreamFromSeed(p.Law.ID+":cal:"+cal.Name+":"+c.Name, seed, p.streamSize())
				return c.Build(p.Decode(stream)), c.Enters, nil
			}
		}
		return nil, nil, fmt.Errorf("oracle %s: calibration %q unknown Constructed %q", p.Law.ID, cal.Name, target)
	}
	return nil, nil, fmt.Errorf("oracle %s: calibration %q must bind to Fixed or Constructed", p.Law.ID, cal.Name)
}

func checkEnteredAll(lawID, label string, required, actual []string) error {
	var missing []string
	for _, req := range required {
		if !slices.Contains(actual, req) {
			missing = append(missing, req)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("oracle %s: %s did not enter required state(s) [%s]; entered [%s]",
			lawID, label, strings.Join(missing, ", "), strings.Join(actual, ", "))
	}
	return nil
}

func (p *Property[Op, Obs, Expected]) RunFuzz(f *testing.F) {
	f.Helper()
	if p.Decode == nil {
		f.Fatalf("oracle %s: RunFuzz requires Decode", p.Law.ID)
	}
	declared, err := p.validateConfig()
	if err != nil {
		f.Fatalf("%s", err)
	}
	f.Add([]byte{})
	f.Add([]byte{0})
	for _, seed := range p.FixedSeeds {
		f.Add(StreamFromSeed(p.Law.ID+":fuzzseed", seed, min(p.streamSize(), 128)).buf)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		ops := p.Decode(NewByteStream(data))
		if res := p.evalWithDriver(t, ops, declared, p.Driver); res.failed() {
			t.Fatalf("%s", p.shrinkError(t, "fuzz", ops, res, declared))
		}
	})
}
