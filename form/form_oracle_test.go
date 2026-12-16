// Form oracles verifying multi-scope ActiveWhen consecutive-flush settlement,
// async validation generation fencing & UseSubmit cancellation/reentry hooks,
// and AutoRebase snapshot baselines with ArrayField WithListenTo link lifecycles.
package form_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"weak"

	"github.com/Cyenoch/mygostack/form"
	"github.com/Cyenoch/mygostack/internal/oracle"
	"github.com/egoist/mygo/ui"
)

type oracleFieldErr struct {
	msg    string
	fields map[string]string
}

func (e oracleFieldErr) Error() string                  { return e.msg }
func (e oracleFieldErr) FieldErrors() map[string]string { return e.fields }

func drainFormUI(env *oracle.Env, tt *ui.Tester) {
	for range 4 {
		env.Settle()
		if tt != nil {
			tt.Frame()
		}
	}
	env.Settle()
}

func classifySubmitErr(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, form.ErrInvalid):
		return "invalid"
	case errors.Is(err, form.ErrSubmitting):
		return "busy"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "err:" + err.Error()
	}
}

// =============================================================================
// L-FORM-1: Multi-Scope ActiveWhen & SetActive Consecutive-Flush Settlement
// =============================================================================

type fsOpKind uint8

const (
	fsSetVal fsOpKind = iota
	fsToggleA
	fsToggleB
	fsSetActiveA1
	fsCascadeDeactivateAB
	fsRestoreAllScopes
	fsStartUseSubmit
	fsReleaseAsync
	fsApplyServerErrors
	fsRebase
	fsReset
)

var fsKindNames = [...]string{
	"fsSetVal", "fsToggleA", "fsToggleB", "fsSetActiveA1",
	"fsCascadeDeactivateAB", "fsRestoreAllScopes", "fsStartUseSubmit",
	"fsReleaseAsync", "fsApplyServerErrors", "fsRebase", "fsReset",
}

type fsOp struct {
	Kind   fsOpKind
	Target uint8  // 0=root, 1=a.val, 2=a.sub.leaf, 3=b.val
	Val    string // "ok", "alt", "", "clash", "slow-ok", "slow-bad"
	Flag   bool
}

func decodeFSOps(b *oracle.ByteStream) []fsOp {
	n := b.Len(2, 18)
	ops := make([]fsOp, n)
	for i := range n {
		roll := b.IntRange(0, 99)
		var op fsOp
		switch {
		case roll < 26:
			op.Kind = fsSetVal
			op.Target = uint8(b.IntRange(0, 3))
			op.Val = oracle.Pick(b, "ok", "alt", "", "clash", "slow-ok", "slow-bad")
		case roll < 37:
			op.Kind = fsToggleA
			op.Flag = b.Bool()
		case roll < 48:
			op.Kind = fsToggleB
			op.Flag = b.Bool()
		case roll < 57:
			op.Kind = fsSetActiveA1
			op.Flag = b.Bool()
		case roll < 65:
			op.Kind = fsCascadeDeactivateAB
		case roll < 71:
			op.Kind = fsRestoreAllScopes
		case roll < 82:
			op.Kind = fsStartUseSubmit
		case roll < 91:
			op.Kind = fsReleaseAsync
			op.Target = uint8(b.IntRange(0, 1))
		case roll < 95:
			op.Kind = fsApplyServerErrors
		case roll < 98:
			op.Kind = fsRebase
		default:
			op.Kind = fsReset
		}
		ops[i] = op
	}
	return ops
}

func formatFSOp(op fsOp) string {
	k := "fsOpKind(255)"
	if int(op.Kind) < len(fsKindNames) {
		k = fsKindNames[op.Kind]
	}
	return fmt.Sprintf("{Kind: %s, Target: %d, Val: %q, Flag: %v}", k, op.Target, op.Val, op.Flag)
}

type fsObs struct {
	Phase        string
	Dirty        bool
	MemoDirty    bool
	ActiveMask   string
	FieldPhases  string
	FieldSources string
	WaiterAlive  bool
	LastSubmit   string
	LastInvalid  string
}

func formatFSObs(o fsObs) string {
	return fmt.Sprintf("phase=%s dirty=%v/%v mask=%s fields=%s/%s waiter=%v/%s focus=%s",
		o.Phase, o.Dirty, o.MemoDirty, o.ActiveMask, o.FieldPhases, o.FieldSources, o.WaiterAlive, o.LastSubmit, o.LastInvalid)
}

type fsLeafModel struct {
	val      string
	base     string
	phase    form.FieldPhase
	src      form.ErrorSource
	asyncVal string
}

type fsRefModel struct {
	leaves      [4]fsLeafModel
	sigA        bool
	sigB        bool
	activeA1    bool
	cascadeDrop bool
	formPhase   form.FormPhase
	waiterAlive bool
	lastSubmit  string
	lastInvalid string
}

func newFSRefModel() *fsRefModel {
	m := &fsRefModel{
		sigA:      true,
		sigB:      true,
		activeA1:  true,
		formPhase: form.FormIdle,
	}
	for i := range m.leaves {
		m.leaves[i] = fsLeafModel{val: "ok", base: "ok", phase: form.FieldIdle}
	}
	return m
}

func (m *fsRefModel) isActive(i int) bool {
	switch i {
	case 0:
		return true
	case 1:
		return m.sigA && !m.cascadeDrop
	case 2:
		return m.sigA && !m.cascadeDrop && m.activeA1
	case 3:
		return m.sigB
	default:
		return false
	}
}

func fsFullName(i int) string {
	return [...]string{"root", "a.val", "a.sub.leaf", "b.val"}[i]
}

func (m *fsRefModel) cancelAttempt() {
	if m.formPhase != form.FormValidating {
		return
	}
	m.formPhase = form.FormIdle
	for i := range m.leaves {
		if m.leaves[i].phase == form.FieldValidating {
			m.leaves[i].phase = form.FieldIdle
			m.leaves[i].src = form.ErrorNone
		}
	}
	if m.waiterAlive {
		m.waiterAlive = false
		m.lastSubmit = "canceled"
	}
}

func (m *fsRefModel) focusFirstError() {
	for i := range m.leaves {
		if m.isActive(i) && m.leaves[i].phase == form.FieldInvalid {
			m.lastInvalid = fsFullName(i) + ":" + m.leaves[i].src.String()
			return
		}
	}
}

func (m *fsRefModel) flushLeaf(i int) {
	if !m.isActive(i) {
		return
	}
	lf := &m.leaves[i]
	if lf.val == "" {
		lf.phase = form.FieldInvalid
		lf.src = form.ErrorSync
		return
	}
	if i == 1 || i == 3 {
		if lf.phase == form.FieldValidating {
			return
		}
		lf.phase = form.FieldValidating
		lf.src = form.ErrorNone
		lf.asyncVal = lf.val
		return
	}
	lf.phase = form.FieldValid
	lf.src = form.ErrorNone
}

func (m *fsRefModel) drainImmediateAsync() {
	for {
		progressed := false
		for _, idx := range []int{1, 3} {
			lf := &m.leaves[idx]
			if lf.phase == form.FieldValidating && lf.asyncVal != "slow-ok" && lf.asyncVal != "slow-bad" {
				if !m.isActive(idx) {
					lf.phase = form.FieldIdle
				} else {
					lf.phase = form.FieldValid
				}
				lf.src = form.ErrorNone
				m.settle(false)
				progressed = true
			}
		}
		if !progressed {
			return
		}
	}
}

func (m *fsRefModel) settle(initial bool) {
	if m.formPhase != form.FormValidating {
		return
	}
	inspect := func() (invalid, pending, idle bool) {
		for i := range m.leaves {
			if !m.isActive(i) {
				continue
			}
			switch m.leaves[i].phase {
			case form.FieldIdle:
				idle = true
			case form.FieldValidating:
				pending = true
			case form.FieldInvalid:
				invalid = true
			}
		}
		return
	}
	invalid, pending, idle := false, false, false
	if !initial {
		invalid, pending, idle = inspect()
	}
	if initial || (idle && !pending && !invalid) {
		for i := range m.leaves {
			if m.isActive(i) && (initial || m.leaves[i].phase == form.FieldIdle) {
				m.flushLeaf(i)
			}
		}
		invalid, pending, idle = inspect()
	}
	if !invalid && pending {
		return
	}
	if !invalid && !idle && m.leaves[0].val == "clash" {
		for _, idx := range []int{1, 3} {
			if m.isActive(idx) {
				m.leaves[idx].phase = form.FieldInvalid
				m.leaves[idx].src = form.ErrorCross
				invalid = true
			}
		}
	}
	if invalid {
		m.formPhase = form.FormIdle
		m.focusFirstError()
		if m.waiterAlive {
			m.waiterAlive = false
			m.lastSubmit = "invalid"
		}
		return
	}
	if idle {
		m.cancelAttempt()
		return
	}
	m.formPhase = form.FormSubmitted
	if m.waiterAlive {
		m.waiterAlive = false
		m.lastSubmit = "ok"
	}
}

func (m *fsRefModel) invalidateInactivePending(allInactive bool) {
	settled := false
	for i := range m.leaves {
		if !m.isActive(i) {
			if allInactive || m.leaves[i].phase == form.FieldValidating {
				m.leaves[i].phase = form.FieldIdle
				m.leaves[i].src = form.ErrorNone
				settled = true
			}
		}
	}
	if settled || allInactive {
		m.settle(false)
	}
}

func (m *fsRefModel) snapshot() fsObs {
	dirty := false
	var mask, phases, srcs strings.Builder
	for i := range m.leaves {
		if m.isActive(i) {
			mask.WriteByte('1')
			if m.leaves[i].val != m.leaves[i].base {
				dirty = true
			}
		} else {
			mask.WriteByte('0')
		}
		if i > 0 {
			phases.WriteByte(',')
			srcs.WriteByte(',')
		}
		phases.WriteString(m.leaves[i].phase.String())
		srcs.WriteString(m.leaves[i].src.String())
	}
	return fsObs{
		Phase:        m.formPhase.String(),
		Dirty:        dirty,
		MemoDirty:    dirty,
		ActiveMask:   mask.String(),
		FieldPhases:  phases.String(),
		FieldSources: srcs.String(),
		WaiterAlive:  m.waiterAlive,
		LastSubmit:   m.lastSubmit,
		LastInvalid:  m.lastInvalid,
	}
}

func modelFormScope(ops []fsOp) []fsObs {
	m := newFSRefModel()
	out := make([]fsObs, len(ops))
	for step, op := range ops {
		switch op.Kind {
		case fsSetVal:
			idx := int(op.Target % 4)
			lf := &m.leaves[idx]
			if lf.val != op.Val {
				wasPending := lf.phase == form.FieldValidating
				lf.val = op.Val
				lf.phase = form.FieldIdle
				lf.src = form.ErrorNone
				if m.formPhase == form.FormSubmitted || m.formPhase == form.FormSubmitFailed {
					m.formPhase = form.FormIdle
				}
				if m.formPhase == form.FormValidating {
					if wasPending {
						m.cancelAttempt()
					} else {
						m.settle(false)
					}
				}
			}
		case fsToggleA:
			if m.sigA != op.Flag {
				m.sigA = op.Flag
				m.invalidateInactivePending(false)
			}
		case fsToggleB:
			if m.sigB != op.Flag {
				m.sigB = op.Flag
				m.invalidateInactivePending(false)
			}
		case fsSetActiveA1:
			was := m.isActive(2)
			m.activeA1 = op.Flag
			if was && !m.isActive(2) {
				m.invalidateInactivePending(true)
			}
		case fsCascadeDeactivateAB:
			if !m.cascadeDrop {
				m.cascadeDrop = true
				m.invalidateInactivePending(false)
				if m.sigB {
					m.sigB = false
					m.invalidateInactivePending(false)
				}
			}
		case fsRestoreAllScopes:
			m.cascadeDrop = false
			m.sigA = true
			m.sigB = true
			m.activeA1 = true
		case fsStartUseSubmit:
			if m.formPhase == form.FormValidating || m.formPhase == form.FormSubmitting {
				m.lastSubmit = "busy"
			} else {
				m.waiterAlive = true
				m.formPhase = form.FormValidating
				m.settle(true)
			}
		case fsReleaseAsync:
			idx := 1
			if op.Target%2 == 1 {
				idx = 3
			}
			lf := &m.leaves[idx]
			if lf.phase == form.FieldValidating {
				if !m.isActive(idx) {
					lf.phase = form.FieldIdle
					lf.src = form.ErrorNone
				} else if lf.asyncVal == "slow-bad" {
					lf.phase = form.FieldInvalid
					lf.src = form.ErrorAsync
				} else {
					lf.phase = form.FieldValid
					lf.src = form.ErrorNone
				}
				m.settle(false)
			}
		case fsApplyServerErrors:
			hit := false
			for i := range m.leaves {
				if m.isActive(i) {
					m.leaves[i].phase = form.FieldInvalid
					m.leaves[i].src = form.ErrorServer
					hit = true
				}
			}
			if hit {
				m.settle(false)
			}
		case fsRebase:
			for i := range m.leaves {
				m.leaves[i].base = m.leaves[i].val
				if m.leaves[i].phase != form.FieldValidating {
					m.leaves[i].phase = form.FieldIdle
					m.leaves[i].src = form.ErrorNone
				}
			}
			m.settle(false)
		case fsReset:
			m.cancelAttempt()
			for i := range m.leaves {
				m.leaves[i].val = m.leaves[i].base
				m.leaves[i].phase = form.FieldIdle
				m.leaves[i].src = form.ErrorNone
			}
			m.formPhase = form.FormIdle
		}
		m.drainImmediateAsync()
		out[step] = m.snapshot()
	}
	return out
}

func driveFormScope(env *oracle.Env, ops []fsOp, observe func(int, string, fsObs), corruptDirty bool) {
	gates := env.NewGatePool()
	var lastInvalid string
	f := form.New(form.FormOptions{
		InitialMode:    form.ValidateOnSubmit,
		RevalidateMode: form.ValidateOnSubmit,
		OnInvalid: func(first form.FieldInfo) {
			lastInvalid = first.Name + ":" + first.Status.Source.String()
		},
	})

	sigA := ui.NewSignal(true)
	sigB := ui.NewSignal(true)
	cascadeDrop := ui.NewSignal(false)

	scopeA := f.Scope("a")
	scopeA.ActiveWhen(func() bool { return sigA.Get() && !cascadeDrop.Get() })
	scopeA1 := scopeA.Scope("sub")
	scopeB := f.Scope("b")
	scopeB.ActiveWhen(sigB.Get)

	makeAsync := func(label string) func(context.Context, string) (string, error) {
		return func(ctx context.Context, val string) (string, error) {
			if val == "slow-ok" || val == "slow-bad" {
				if !gates.Await(ctx, label) {
					return "", ctx.Err()
				}
				if val == "slow-bad" {
					return label + "-bad", nil
				}
			}
			return "", nil
		}
	}

	root := form.NewField(f, "ok").WithName("root").WithValidate(form.Required("req-root"))
	aVal := form.NewField(scopeA, "ok").WithName("val").WithValidate(form.Required("req-a")).WithAsyncValidate(makeAsync("async-a"), 0)
	a1Leaf := form.NewField(scopeA1, "ok").WithName("leaf").WithValidate(form.Required("req-a1"))
	bVal := form.NewField(scopeB, "ok").WithName("val").WithValidate(form.Required("req-b")).WithAsyncValidate(makeAsync("async-b"), 0)

	f.AddValidator(func(s *form.ErrorSink) {
		if root.Peek() == "clash" {
			s.Set(aVal, "cross-a")
			s.Set(bVal, "cross-b")
		}
	})

	var submitFn func(context.Context) error
	var dirtyMemo *ui.Memo[bool]
	tt := ui.NewTester(func() {
		form.FormField(root, "Root", func(s *ui.Signal[string]) { _ = ui.TextInput(s) })
		form.FormField(aVal, "A", func(s *ui.Signal[string]) { _ = ui.TextInput(s) })
		form.FormField(a1Leaf, "A1", func(s *ui.Signal[string]) { _ = ui.TextInput(s) })
		form.FormField(bVal, "B", func(s *ui.Signal[string]) { _ = ui.TextInput(s) })
		ui.Show(cascadeDrop.Get, func() {
			ui.Watch(cascadeDrop.Get, func(dropped, _ bool) {
				if dropped {
					sigB.Set(false)
				}
			})
		})
		dirtyMemo = ui.NewMemo(f.Dirty)
		submitFn = f.UseSubmit(func() func(context.Context) error {
			return func(context.Context) error { return nil }
		})
	}, 360, 260)
	env.Defer(func() {
		f.CancelSubmit()
		gates.ReleaseAll()
		tt.Close()
		env.Settle()
	})
	drainFormUI(env, tt)

	fields := [4]*form.Field[string]{root, aVal, a1Leaf, bVal}
	var waiterCh chan error
	var lastSubmit string
	activeA1 := true

	collectWaiter := func() {
		if waiterCh == nil {
			return
		}
		select {
		case err := <-waiterCh:
			waiterCh = nil
			lastSubmit = classifySubmitErr(err)
		default:
		}
	}

	for step, op := range ops {
		switch op.Kind {
		case fsSetVal:
			fields[op.Target%4].Set(op.Val)
		case fsToggleA:
			sigA.Set(op.Flag)
		case fsToggleB:
			sigB.Set(op.Flag)
		case fsSetActiveA1:
			activeA1 = op.Flag
			scopeA1.SetActive(op.Flag)
		case fsCascadeDeactivateAB:
			cascadeDrop.Set(true)
		case fsRestoreAllScopes:
			cascadeDrop.Set(false)
			sigA.Set(true)
			sigB.Set(true)
			activeA1 = true
			scopeA1.SetActive(true)
		case fsStartUseSubmit:
			if waiterCh != nil {
				reCh := make(chan error, 1)
				go func() { reCh <- submitFn(context.Background()) }()
				drainFormUI(env, tt)
				lastSubmit = classifySubmitErr(<-reCh)
			} else {
				ch := make(chan error, 1)
				waiterCh = ch
				go func() { ch <- submitFn(context.Background()) }()
			}
		case fsReleaseAsync:
			label := "async-a"
			if op.Target%2 == 1 {
				label = "async-b"
			}
			gates.ReleaseLabel(label)
		case fsApplyServerErrors:
			f.ApplyFieldErrors(map[string]string{
				"root":       "srv-root",
				"a.val":      "srv-a",
				"a.sub.leaf": "srv-a1",
				"b.val":      "srv-b",
			})
		case fsRebase:
			f.Rebase()
		case fsReset:
			f.Reset()
		}
		drainFormUI(env, tt)
		collectWaiter()

		activeA := sigA.Peek() && !cascadeDrop.Peek()
		activeFlags := [4]bool{true, activeA, activeA && activeA1, sigB.Peek()}
		peekDirty := f.PeekDirty()
		memoDirty := dirtyMemo.Peek()
		if corruptDirty {
			for _, fld := range fields {
				if fld.PeekDirty() {
					peekDirty = true
					memoDirty = true
				}
			}
		}
		var mask, phases, srcs strings.Builder
		for i, fld := range fields {
			if activeFlags[i] {
				mask.WriteByte('1')
			} else {
				mask.WriteByte('0')
			}
			st := fld.PeekStatus()
			if i > 0 {
				phases.WriteByte(',')
				srcs.WriteByte(',')
			}
			phases.WriteString(st.Phase.String())
			srcs.WriteString(st.Source.String())
		}
		observe(step, "scope-state", fsObs{
			Phase:        f.PeekPhase().String(),
			Dirty:        peekDirty,
			MemoDirty:    memoDirty,
			ActiveMask:   mask.String(),
			FieldPhases:  phases.String(),
			FieldSources: srcs.String(),
			WaiterAlive:  waiterCh != nil,
			LastSubmit:   lastSubmit,
			LastInvalid:  lastInvalid,
		})
	}
}

func propFormScopeSettlement() oracle.Property[fsOp, fsObs, fsObs] {
	const lawID = "multi-scope-activewhen-flush-settlement"
	return oracle.Property[fsOp, fsObs, fsObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "Across nested Scope trees controlled by ActiveWhen signals and imperative SetActive, including distinct scopes deactivating across consecutive flushes during FormValidating, inactive leaves are excluded from Dirty, Submit, AddValidator, ApplyFieldErrors, and FocusFirstError, and deactivating the last pending scope immediately settles FormValidating.",
			Authority: "form/form.go#Scope.ActiveWhen, form/form.go#Scope.SetActive, form/bind.go#binding.watchPending",
		},
		Owns:       []string{"form/form.go#Scope.ActiveWhen", "form/form.go#Scope.SetActive", "form/bind.go#binding.watchPending"},
		Decode:     decodeFSOps,
		FormatOp:   formatFSOp,
		DigestObs:  formatFSObs,
		SyncTest:   true,
		FixedSeeds: []uint64{0x7101, 0x7102},
		Runs:       40,
		States: []string{
			"consecutive-scopes-deactivate-during-validating",
			"inactive-dirty-excluded-then-restored",
			"cross-error-skips-inactive-scope",
		},
		Constructed: []oracle.Constructed[fsOp]{
			{
				Name:   "consecutive-scopes-deactivate-during-validating",
				Enters: []string{"consecutive-scopes-deactivate-during-validating"},
				Build: func(_ []fsOp) []fsOp {
					return []fsOp{
						{Kind: fsSetVal, Target: 1, Val: "slow-ok"},
						{Kind: fsSetVal, Target: 3, Val: "slow-ok"},
						{Kind: fsStartUseSubmit},
						{Kind: fsCascadeDeactivateAB},
					}
				},
			},
			{
				Name:   "inactive-dirty-excluded-then-restored",
				Enters: []string{"inactive-dirty-excluded-then-restored"},
				Build: func(_ []fsOp) []fsOp {
					return []fsOp{
						{Kind: fsSetVal, Target: 1, Val: "alt"},
						{Kind: fsToggleA, Flag: false},
						{Kind: fsToggleA, Flag: true},
					}
				},
			},
			{
				Name:   "cross-error-skips-inactive-scope",
				Enters: []string{"cross-error-skips-inactive-scope"},
				Build: func(_ []fsOp) []fsOp {
					return []fsOp{
						{Kind: fsToggleA, Flag: false},
						{Kind: fsSetVal, Target: 0, Val: "clash"},
						{Kind: fsStartUseSubmit},
					}
				},
			},
		},
		Model: modelFormScope,
		Reached: func(ops []fsOp, trace []oracle.Record[fsObs], _ []fsObs) []string {
			var out []string
			sawConsecutive, sawDirtyHideShow, sawCrossSkip := false, false, false
			sawCleanAfterDirty := false
			for i := range trace {
				v := trace[i].Value
				if !sawCrossSkip && strings.Contains(v.FieldSources, "Cross") && strings.Contains(v.ActiveMask, "0") {
					sawCrossSkip = true
					out = append(out, "cross-error-skips-inactive-scope")
				}
				if i > 0 {
					prev := trace[i-1].Value
					if prev.Dirty && !v.Dirty {
						sawCleanAfterDirty = true
					} else if sawCleanAfterDirty && v.Dirty && !sawDirtyHideShow {
						sawDirtyHideShow = true
						out = append(out, "inactive-dirty-excluded-then-restored")
					}
					if !sawConsecutive && prev.Phase == "Validating" && ops[i].Kind == fsCascadeDeactivateAB && v.Phase == "Submitted" {
						sawConsecutive = true
						out = append(out, "consecutive-scopes-deactivate-during-validating")
					}
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []fsOp, observe func(int, string, fsObs)) {
			driveFormScope(env, ops, observe, false)
		},
		Check: func(_ []fsOp, trace []oracle.Record[fsObs], expected []fsObs) oracle.Verdict {
			for _, rec := range trace {
				e, a := expected[rec.Step], rec.Value
				if v := oracle.Differs(rec.Step, "form-phase", lawID, a.Phase, e.Phase, func(s string) string { return s }); !v.Pass {
					return v
				}
				if a.Dirty != e.Dirty || a.MemoDirty != e.MemoDirty {
					return oracle.Violate(rec.Step, "dirty", lawID,
						fmt.Sprintf("got (peek=%v,memo=%v), want (%v,%v)", a.Dirty, a.MemoDirty, e.Dirty, e.MemoDirty))
				}
				if v := oracle.Differs(rec.Step, "usesubmit-settlement", lawID, a, e, formatFSObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[fsOp, fsObs]{
			{
				Name:            "include-inactive-leaf-in-dirty",
				LawID:           lawID,
				ConstructedName: "inactive-dirty-excluded-then-restored",
				MutantDriver: func(env *oracle.Env, ops []fsOp, observe func(int, string, fsObs)) {
					driveFormScope(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleFormScopeSettlement(t *testing.T) {
	prop := propFormScopeSettlement()
	prop.RunTest(t)
}

func FuzzOracleFormScopeSettlement(f *testing.F) {
	prop := propFormScopeSettlement()
	prop.RunFuzz(f)
}

// =============================================================================
// L-FORM-2: Async Generations, CancelOnEdit & UseSubmit Cancellation/Reentry
// =============================================================================

type flOpKind uint8

const (
	flSet flOpKind = iota
	flBlur
	flRebase
	flFieldReset
	flFieldResetTo
	flSubmitPrebuilt
	flStartUseSubmit
	flCancelCallerCtx
	flToggleSubmitOwner
	flCancelSubmit
	flReleaseAsync
	flReleaseSubmit
)

var flKindNames = [...]string{
	"flSet", "flBlur", "flRebase", "flFieldReset", "flFieldResetTo",
	"flSubmitPrebuilt", "flStartUseSubmit", "flCancelCallerCtx",
	"flToggleSubmitOwner", "flCancelSubmit", "flReleaseAsync", "flReleaseSubmit",
}

type flOp struct {
	Kind    flOpKind
	Val     string // "init", "good", "slow-ok", "slow-bad", ""
	Outcome uint8  // 0=nil, 1=serverErr, 2=fieldErr
	Mount   bool
}

func decodeFLOps(b *oracle.ByteStream) []flOp {
	n := b.Len(2, 18)
	ops := make([]flOp, n)
	for i := range n {
		roll := b.IntRange(0, 99)
		var op flOp
		switch {
		case roll < 22:
			op.Kind = flSet
			op.Val = oracle.Pick(b, "init", "good", "slow-ok", "slow-bad", "")
		case roll < 30:
			op.Kind = flBlur
		case roll < 36:
			op.Kind = flRebase
		case roll < 42:
			op.Kind = flFieldReset
		case roll < 48:
			op.Kind = flFieldResetTo
			op.Val = oracle.Pick(b, "init", "good")
		case roll < 58:
			op.Kind = flSubmitPrebuilt
		case roll < 70:
			op.Kind = flStartUseSubmit
		case roll < 76:
			op.Kind = flCancelCallerCtx
		case roll < 82:
			op.Kind = flToggleSubmitOwner
			op.Mount = b.Bool()
		case roll < 86:
			op.Kind = flCancelSubmit
		case roll < 93:
			op.Kind = flReleaseAsync
		default:
			op.Kind = flReleaseSubmit
			op.Outcome = uint8(b.IntRange(0, 2))
		}
		ops[i] = op
	}
	return ops
}

func formatFLOp(op flOp) string {
	k := "flOpKind(255)"
	if int(op.Kind) < len(flKindNames) {
		k = flKindNames[op.Kind]
	}
	return fmt.Sprintf("{Kind: %s, Val: %q, Outcome: %d, Mount: %v}", k, op.Val, op.Outcome, op.Mount)
}

type flObs struct {
	FormPhase     string
	FormError     string
	FieldVal      string
	FieldDirty    bool
	FieldTouched  bool
	FieldBlurred  bool
	FieldPhase    string
	FieldSource   string
	SubmittedCnt  int
	ErrorHookCnt  int
	WaiterAlive   bool
	LastUseResult string
}

func formatFLObs(o flObs) string {
	return fmt.Sprintf("form=%s(%q) field=%q(dirty=%v,t=%v,b=%v,%s/%s) hooks=(%d,%d) waiter=%v/%s",
		o.FormPhase, o.FormError, o.FieldVal, o.FieldDirty, o.FieldTouched, o.FieldBlurred,
		o.FieldPhase, o.FieldSource, o.SubmittedCnt, o.ErrorHookCnt, o.WaiterAlive, o.LastUseResult)
}

type flAttemptKind uint8

const (
	flAttemptNone flAttemptKind = iota
	flAttemptPrebuilt
	flAttemptUseSubmit
)

type flRefModel struct {
	val           string
	base          string
	touched       bool
	blurred       bool
	revalidating  bool
	fieldPhase    form.FieldPhase
	fieldSrc      form.ErrorSource
	asyncVal      string
	formPhase     form.FormPhase
	formErr       string
	submitBanner  bool
	submitCount   int
	attempt       flAttemptKind
	ownerMounted  bool
	submittedCnt  int
	errorHookCnt  int
	lastUseResult string
}

func newFLRefModel() *flRefModel {
	return &flRefModel{
		val:          "init",
		base:         "init",
		fieldPhase:   form.FieldIdle,
		formPhase:    form.FormIdle,
		ownerMounted: true,
	}
}

func (m *flRefModel) currentMode() form.ValidateMode {
	if m.revalidating || m.fieldPhase == form.FieldInvalid || m.submitCount > 0 {
		return form.ValidateOnChange
	}
	return form.ValidateOnBlur
}

func (m *flRefModel) cancelFieldPending() {
	if m.fieldPhase == form.FieldValidating {
		m.fieldPhase = form.FieldIdle
		m.fieldSrc = form.ErrorNone
	}
}

func (m *flRefModel) cancelSubmit() {
	if m.attempt == flAttemptNone {
		return
	}
	wasUse := m.attempt == flAttemptUseSubmit
	stopChecks := wasUse && m.formPhase == form.FormValidating
	m.attempt = flAttemptNone
	m.formPhase = form.FormIdle
	if stopChecks {
		m.cancelFieldPending()
	}
	if wasUse {
		m.lastUseResult = "canceled"
	}
}

func (m *flRefModel) validateField() {
	if m.val == "" {
		m.cancelFieldPending()
		m.revalidating = true
		m.fieldPhase = form.FieldInvalid
		m.fieldSrc = form.ErrorSync
		m.settle(false)
		return
	}
	if m.fieldPhase == form.FieldValidating {
		return
	}
	if m.val == "slow-ok" || m.val == "slow-bad" {
		m.fieldPhase = form.FieldValidating
		m.fieldSrc = form.ErrorNone
		m.asyncVal = m.val
		return
	}
	m.fieldPhase = form.FieldValid
	m.fieldSrc = form.ErrorNone
	m.settle(false)
}

func (m *flRefModel) settle(initial bool) {
	if m.formPhase != form.FormValidating || m.attempt == flAttemptNone {
		return
	}
	if initial || m.fieldPhase == form.FieldIdle {
		if m.val == "" {
			m.cancelFieldPending()
			m.revalidating = true
			m.fieldPhase = form.FieldInvalid
			m.fieldSrc = form.ErrorSync
		} else if m.fieldPhase != form.FieldValidating {
			if m.val == "slow-ok" || m.val == "slow-bad" {
				m.fieldPhase = form.FieldValidating
				m.fieldSrc = form.ErrorNone
				m.asyncVal = m.val
			} else {
				m.fieldPhase = form.FieldValid
				m.fieldSrc = form.ErrorNone
			}
		}
	}
	if m.fieldPhase == form.FieldValidating {
		return
	}
	if m.fieldPhase == form.FieldInvalid {
		wasUse := m.attempt == flAttemptUseSubmit
		m.attempt = flAttemptNone
		m.formPhase = form.FormIdle
		m.errorHookCnt++
		if wasUse {
			m.lastUseResult = "invalid"
		}
		return
	}
	if m.fieldPhase == form.FieldIdle {
		m.cancelSubmit()
		return
	}
	m.formPhase = form.FormSubmitting
}

func (m *flRefModel) onFieldEdited() {
	if m.submitBanner {
		m.submitBanner = false
		m.formErr = ""
	}
	if m.formPhase == form.FormSubmitted || m.formPhase == form.FormSubmitFailed {
		m.formPhase = form.FormIdle
	}
	if m.formPhase == form.FormSubmitting {
		m.cancelSubmit()
	}
}

func (m *flRefModel) onValueEdited() {
	if m.formPhase == form.FormValidating && m.attempt == flAttemptPrebuilt {
		m.cancelSubmit()
	}
	m.onFieldEdited()
}

func modelFormLifecycle(ops []flOp) []flObs {
	m := newFLRefModel()
	out := make([]flObs, len(ops))
	for step, op := range ops {
		switch op.Kind {
		case flSet:
			if m.val != op.Val {
				wasPending := m.fieldPhase == form.FieldValidating
				m.val = op.Val
				m.touched = true
				m.fieldPhase = form.FieldIdle
				m.fieldSrc = form.ErrorNone
				m.onValueEdited()
				if m.currentMode() == form.ValidateOnChange {
					m.validateField()
				}
				if m.formPhase == form.FormValidating && m.fieldPhase != form.FieldValidating {
					if wasPending && m.fieldPhase == form.FieldIdle {
						m.cancelSubmit()
					} else {
						m.settle(false)
					}
				}
			}
		case flBlur:
			m.touched = true
			m.blurred = true
			if m.fieldPhase != form.FieldValidating {
				mode := m.currentMode()
				if mode == form.ValidateOnBlur || mode == form.ValidateOnChange {
					m.validateField()
				}
			}
		case flRebase:
			m.base = m.val
			if m.fieldPhase != form.FieldValidating {
				m.revalidating = false
				m.touched = false
				m.blurred = false
				m.fieldPhase = form.FieldIdle
				m.fieldSrc = form.ErrorNone
			}
		case flFieldReset, flFieldResetTo:
			target := m.base
			if op.Kind == flFieldResetTo {
				m.base = op.Val
				target = op.Val
			}
			changed := m.val != target
			wasPending := m.fieldPhase == form.FieldValidating
			m.revalidating = false
			m.val = target
			m.touched = false
			m.blurred = false
			m.fieldPhase = form.FieldIdle
			m.fieldSrc = form.ErrorNone
			if wasPending && m.formPhase == form.FormValidating {
				m.cancelSubmit()
			}
			if changed {
				m.onValueEdited()
			}
			m.settle(false)
		case flSubmitPrebuilt:
			if m.formPhase != form.FormValidating && m.formPhase != form.FormSubmitting {
				m.attempt = flAttemptPrebuilt
				m.formPhase = form.FormValidating
				m.submitCount++
				m.submitBanner = false
				m.formErr = ""
				m.settle(true)
			}
		case flStartUseSubmit:
			if !m.ownerMounted {
				m.lastUseResult = "canceled"
			} else if m.formPhase == form.FormValidating || m.formPhase == form.FormSubmitting {
				m.lastUseResult = "busy"
			} else {
				m.attempt = flAttemptUseSubmit
				m.formPhase = form.FormValidating
				m.submitCount++
				m.submitBanner = false
				m.formErr = ""
				m.settle(true)
			}
		case flCancelCallerCtx:
			if m.attempt == flAttemptUseSubmit {
				m.cancelSubmit()
			}
		case flToggleSubmitOwner:
			if m.ownerMounted != op.Mount {
				m.ownerMounted = op.Mount
				if !op.Mount && m.attempt == flAttemptUseSubmit {
					m.cancelSubmit()
				}
			}
		case flCancelSubmit:
			m.cancelSubmit()
		case flReleaseAsync:
			if m.fieldPhase == form.FieldValidating {
				if m.asyncVal == "slow-bad" {
					m.revalidating = true
					m.fieldPhase = form.FieldInvalid
					m.fieldSrc = form.ErrorAsync
				} else {
					m.fieldPhase = form.FieldValid
					m.fieldSrc = form.ErrorNone
				}
				m.settle(false)
			}
		case flReleaseSubmit:
			if m.formPhase == form.FormSubmitting && m.attempt != flAttemptNone {
				wasUse := m.attempt == flAttemptUseSubmit
				m.attempt = flAttemptNone
				switch op.Outcome % 3 {
				case 0:
					m.formPhase = form.FormSubmitted
					m.submittedCnt++
					if wasUse {
						m.lastUseResult = "ok"
					}
				case 1:
					m.submitBanner = true
					m.formErr = "server-down"
					m.formPhase = form.FormSubmitFailed
					m.errorHookCnt++
					if wasUse {
						m.lastUseResult = "err:server-down"
					}
				case 2:
					m.revalidating = true
					m.fieldPhase = form.FieldInvalid
					m.fieldSrc = form.ErrorServer
					m.formPhase = form.FormSubmitFailed
					m.errorHookCnt++
					if wasUse {
						m.lastUseResult = "err:field-conflict"
					}
				}
			}
		}
		out[step] = flObs{
			FormPhase:     m.formPhase.String(),
			FormError:     m.formErr,
			FieldVal:      m.val,
			FieldDirty:    m.val != m.base,
			FieldTouched:  m.touched,
			FieldBlurred:  m.blurred,
			FieldPhase:    m.fieldPhase.String(),
			FieldSource:   m.fieldSrc.String(),
			SubmittedCnt:  m.submittedCnt,
			ErrorHookCnt:  m.errorHookCnt,
			WaiterAlive:   m.attempt == flAttemptUseSubmit,
			LastUseResult: m.lastUseResult,
		}
	}
	return out
}

func driveFormLifecycle(env *oracle.Env, ops []flOp, observe func(int, string, flObs), corruptHookOnCancel bool) {
	gates := env.NewGatePool()
	var submittedCnt, errorHookCnt int
	f := form.New(form.FormOptions{
		CancelOnEdit:   true,
		InitialMode:    form.ValidateOnBlur,
		RevalidateMode: form.ValidateOnChange,
		OnSubmitted:    func() { submittedCnt++ },
		OnSubmitError:  func(error) { errorHookCnt++ },
	})

	name := form.NewField(f, "init").WithName("name").
		WithValidate(form.Required("req")).
		WithAsyncValidate(func(ctx context.Context, val string) (string, error) {
			if val == "slow-ok" || val == "slow-bad" {
				if !gates.Await(ctx, "async") {
					return "", ctx.Err()
				}
				if val == "slow-bad" {
					return "taken", nil
				}
			}
			return "", nil
		}, 0)

	var submitOutcome uint8
	outcomeCh := make(chan uint8, 4)
	makeSubmitWork := func(ctx context.Context) error {
		if !gates.Await(ctx, "submit") {
			return ctx.Err()
		}
		out := submitOutcome
		select {
		case v := <-outcomeCh:
			out = v
		default:
		}
		switch out % 3 {
		case 0:
			return nil
		case 1:
			return errors.New("server-down")
		default:
			return oracleFieldErr{msg: "field-conflict", fields: map[string]string{"name": "conflict"}}
		}
	}

	ownerSig := ui.NewSignal(true)
	var submitFn func(context.Context) error
	tt := ui.NewTester(func() {
		form.BindField(name)
		ui.Show(ownerSig.Get, func() {
			submitFn = f.UseSubmit(func() func(context.Context) error {
				return makeSubmitWork
			})
		})
	}, 320, 220)
	var activeCancel context.CancelFunc
	env.Defer(func() {
		if activeCancel != nil {
			activeCancel()
		}
		f.CancelSubmit()
		gates.ReleaseAll()
		tt.Close()
		env.Settle()
	})
	drainFormUI(env, tt)

	var waiterCh chan error
	var lastUseResult string
	collectWaiter := func() {
		if waiterCh == nil {
			return
		}
		select {
		case err := <-waiterCh:
			waiterCh = nil
			if activeCancel != nil {
				activeCancel()
				activeCancel = nil
			}
			lastUseResult = classifySubmitErr(err)
			if corruptHookOnCancel && errors.Is(err, context.Canceled) {
				submittedCnt++
			}
		default:
		}
	}

	for step, op := range ops {
		switch op.Kind {
		case flSet:
			name.Set(op.Val)
		case flBlur:
			name.Blur()
		case flRebase:
			name.Rebase()
		case flFieldReset:
			name.Reset()
		case flFieldResetTo:
			name.ResetTo(op.Val)
		case flSubmitPrebuilt:
			f.Submit(makeSubmitWork)
		case flStartUseSubmit:
			fn := submitFn
			if !ownerSig.Peek() {
				lastUseResult = classifySubmitErr(fn(context.Background()))
			} else if waiterCh != nil || f.IsSubmitting() {
				reCh := make(chan error, 1)
				go func() { reCh <- fn(context.Background()) }()
				drainFormUI(env, tt)
				lastUseResult = classifySubmitErr(<-reCh)
			} else {
				ctx, cancel := context.WithCancel(context.Background())
				activeCancel = cancel
				ch := make(chan error, 1)
				waiterCh = ch
				go func() { ch <- fn(ctx) }()
			}
		case flCancelCallerCtx:
			if activeCancel != nil {
				activeCancel()
				activeCancel = nil
			}
		case flToggleSubmitOwner:
			ownerSig.Set(op.Mount)
		case flCancelSubmit:
			f.CancelSubmit()
		case flReleaseAsync:
			gates.ReleaseLabel("async")
		case flReleaseSubmit:
			submitOutcome = op.Outcome
			for len(outcomeCh) > 0 {
				<-outcomeCh
			}
			outcomeCh <- op.Outcome
			gates.ReleaseLabel("submit")
		}
		drainFormUI(env, tt)
		collectWaiter()

		st := name.PeekStatus()
		observe(step, "lifecycle-state", flObs{
			FormPhase:     f.PeekPhase().String(),
			FormError:     f.FormError(),
			FieldVal:      name.Peek(),
			FieldDirty:    name.PeekDirty(),
			FieldTouched:  name.Touched(),
			FieldBlurred:  name.Blurred(),
			FieldPhase:    st.Phase.String(),
			FieldSource:   st.Source.String(),
			SubmittedCnt:  submittedCnt,
			ErrorHookCnt:  errorHookCnt,
			WaiterAlive:   waiterCh != nil,
			LastUseResult: lastUseResult,
		})
	}
}

func propFormAsyncAndSubmitLifecycle() oracle.Property[flOp, flObs, flObs] {
	const lawID = "async-generation-and-usesubmit-cancellation"
	return oracle.Property[flOp, flObs, flObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "Stale async validation callbacks, edits during FormValidating (aborting snapshotted Submit(fn)), CancelOnEdit edits during FormSubmitting, caller ctx cancellation, and UseSubmit owner unmount never apply stale errors, never invoke OnSubmitted or OnSubmitError on canceled or reentrant ErrSubmitting attempts, and leak zero goroutines or timers.",
			Authority: "form/form.go#Form.Submit, form/bind.go#Form.UseSubmit, form/field.go#Field.scheduleAsync",
		},
		Owns:       []string{"form/form.go#Form.Submit", "form/bind.go#Form.UseSubmit", "form/field.go#Field.scheduleAsync"},
		Decode:     decodeFLOps,
		FormatOp:   formatFLOp,
		DigestObs:  formatFLObs,
		SyncTest:   true,
		FixedSeeds: []uint64{0x7201, 0x7202},
		Runs:       40,
		States: []string{
			"prebuilt-submit-aborted-by-edit-during-validating",
			"usesubmit-unmounted-mid-submission",
			"cancel-on-edit-aborts-inflight-submitting",
		},
		Constructed: []oracle.Constructed[flOp]{
			{
				Name:   "prebuilt-submit-aborted-by-edit-during-validating",
				Enters: []string{"prebuilt-submit-aborted-by-edit-during-validating"},
				Build: func(_ []flOp) []flOp {
					return []flOp{
						{Kind: flSet, Val: "slow-bad"},
						{Kind: flSubmitPrebuilt},
						{Kind: flSet, Val: "good"},
					}
				},
			},
			{
				Name:   "usesubmit-unmounted-mid-submission",
				Enters: []string{"usesubmit-unmounted-mid-submission"},
				Build: func(_ []flOp) []flOp {
					return []flOp{
						{Kind: flStartUseSubmit},
						{Kind: flToggleSubmitOwner, Mount: false},
					}
				},
			},
			{
				Name:   "cancel-on-edit-aborts-inflight-submitting",
				Enters: []string{"cancel-on-edit-aborts-inflight-submitting"},
				Build: func(_ []flOp) []flOp {
					return []flOp{
						{Kind: flStartUseSubmit},
						{Kind: flSet, Val: "good"},
					}
				},
			},
		},
		Model: modelFormLifecycle,
		Reached: func(ops []flOp, trace []oracle.Record[flObs], _ []flObs) []string {
			var out []string
			sawPrebuiltAbort, sawUnmount, sawCancelEdit := false, false, false
			for i := 1; i < len(trace); i++ {
				prev, cur := trace[i-1].Value, trace[i].Value
				if !sawPrebuiltAbort && ops[i-1].Kind == flSubmitPrebuilt && prev.FormPhase == "Validating" &&
					ops[i].Kind == flSet && cur.FormPhase == "Idle" {
					sawPrebuiltAbort = true
					out = append(out, "prebuilt-submit-aborted-by-edit-during-validating")
				}
				if !sawUnmount && prev.WaiterAlive && ops[i].Kind == flToggleSubmitOwner && !ops[i].Mount &&
					!cur.WaiterAlive && cur.LastUseResult == "canceled" {
					sawUnmount = true
					out = append(out, "usesubmit-unmounted-mid-submission")
				}
				if !sawCancelEdit && prev.FormPhase == "Submitting" && ops[i].Kind == flSet && cur.FormPhase == "Idle" {
					sawCancelEdit = true
					out = append(out, "cancel-on-edit-aborts-inflight-submitting")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []flOp, observe func(int, string, flObs)) {
			driveFormLifecycle(env, ops, observe, false)
		},
		Check: func(_ []flOp, trace []oracle.Record[flObs], expected []flObs) oracle.Verdict {
			for _, rec := range trace {
				e, a := expected[rec.Step], rec.Value
				if e.SubmittedCnt != a.SubmittedCnt || e.ErrorHookCnt != a.ErrorHookCnt {
					return oracle.Violate(rec.Step, "completion-hooks", lawID,
						fmt.Sprintf("got hooks=(ok=%d,err=%d), want (ok=%d,err=%d)", a.SubmittedCnt, a.ErrorHookCnt, e.SubmittedCnt, e.ErrorHookCnt))
				}
				if v := oracle.Differs(rec.Step, "lifecycle-state", lawID, a, e, formatFLObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[flOp, flObs]{
			{
				Name:            "fire-onsubmitted-on-canceled-usesubmit",
				LawID:           lawID,
				ConstructedName: "usesubmit-unmounted-mid-submission",
				MutantDriver: func(env *oracle.Env, ops []flOp, observe func(int, string, flObs)) {
					driveFormLifecycle(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleFormAsyncAndSubmitLifecycle(t *testing.T) {
	prop := propFormAsyncAndSubmitLifecycle()
	prop.RunTest(t)
}

func FuzzOracleFormAsyncAndSubmitLifecycle(f *testing.F) {
	prop := propFormAsyncAndSubmitLifecycle()
	prop.RunFuzz(f)
}

// =============================================================================
// L-FORM-3: AutoRebase Snapshot Baseline & ArrayField WithListenTo Lifecycle
// =============================================================================

type oracleLinkedRow struct {
	form.RowScope
	ID  int
	Val *form.Field[string]
}

//go:noinline
func appendLinkAndDropWeak(
	rows *form.ArrayField[*oracleLinkedRow],
	lead *form.Field[string],
	audit *form.Field[string],
) weak.Pointer[oracleLinkedRow] {
	r := &oracleLinkedRow{ID: 999}
	r.Val = form.NewField(&r.RowScope, lead.Peek()).WithName("val").WithMatch(lead, "mismatch")
	rows.Append(r)
	audit.WithListenTo(r.Val)
	rows.Remove(r.Key())
	return weak.Make(r)
}

type arOpKind uint8

const (
	arSetLead arOpKind = iota
	arSetRow
	arAppendNew
	arRemoveToStash
	arEditStashed
	arReappendStashed
	arReverseRows
	arStartSubmit
	arCompleteSubmit
	arResetForm
	arProbeWeakGC
)

var arKindNames = [...]string{
	"arSetLead", "arSetRow", "arAppendNew", "arRemoveToStash",
	"arEditStashed", "arReappendStashed", "arReverseRows",
	"arStartSubmit", "arCompleteSubmit", "arResetForm", "arProbeWeakGC",
}

type arOp struct {
	Kind    arOpKind
	Slot    uint8
	Val     string // "v0", "v1", "v2", "v3"
	Outcome uint8  // 0=nil, 1=row0FieldErr
}

func decodeAROps(b *oracle.ByteStream) []arOp {
	n := b.Len(2, 16)
	ops := make([]arOp, n)
	usedGC := false
	for i := range n {
		roll := b.IntRange(0, 99)
		var op arOp
		switch {
		case roll < 18:
			op.Kind = arSetLead
			op.Val = oracle.Pick(b, "v0", "v1", "v2", "v3")
		case roll < 34:
			op.Kind = arSetRow
			op.Slot = uint8(b.IntRange(0, 3))
			op.Val = oracle.Pick(b, "v0", "v1", "v2", "v3")
		case roll < 44:
			op.Kind = arAppendNew
			op.Val = oracle.Pick(b, "v0", "v1", "v2", "v3")
		case roll < 54:
			op.Kind = arRemoveToStash
			op.Slot = uint8(b.IntRange(0, 3))
		case roll < 61:
			op.Kind = arEditStashed
			op.Val = oracle.Pick(b, "v0", "v1", "v2", "v3")
		case roll < 69:
			op.Kind = arReappendStashed
		case roll < 76:
			op.Kind = arReverseRows
		case roll < 86:
			op.Kind = arStartSubmit
		case roll < 94:
			op.Kind = arCompleteSubmit
			op.Outcome = uint8(b.IntRange(0, 1))
		case roll < 98 || usedGC:
			op.Kind = arResetForm
		default:
			usedGC = true
			op.Kind = arProbeWeakGC
		}
		ops[i] = op
	}
	return ops
}

func formatAROp(op arOp) string {
	k := "arOpKind(255)"
	if int(op.Kind) < len(arKindNames) {
		k = arKindNames[op.Kind]
	}
	return fmt.Sprintf("{Kind: %s, Slot: %d, Val: %q, Outcome: %d}", k, op.Slot, op.Val, op.Outcome)
}

type arObs struct {
	FormPhase   string
	FormDirty   bool
	LeadVal     string
	LeadDirty   bool
	RowSummary  string
	AuditCalls  int
	WeakCleared bool
}

func formatARObs(o arObs) string {
	return fmt.Sprintf("phase=%s dirty=%v lead=%s(%v) rows=[%s] audit=%d weak=%v",
		o.FormPhase, o.FormDirty, o.LeadVal, o.LeadDirty, o.RowSummary, o.AuditCalls, o.WeakCleared)
}

type arRefRow struct {
	id             int
	val            string
	base           string
	touched        bool
	unconsumedEdit bool
	phase          form.FieldPhase
	errMsg         string
}

type arRefSnap struct {
	leadSnap  string
	rowOrder  []*arRefRow
	rowValues []string
	row0AtSub *arRefRow
}

type arRefModel struct {
	leadVal      string
	leadBase     string
	rows         []*arRefRow
	baseRows     []*arRefRow
	stashed      *arRefRow
	nextID       int
	formPhase    form.FormPhase
	submitCount  int
	inFlight     *arRefSnap
	auditTouched bool
	auditPhase   form.FieldPhase
	auditCalls   int
	weakCleared  bool
}

func newARRefModel() *arRefModel {
	r0 := &arRefRow{id: 1, val: "v0", base: "v0", phase: form.FieldIdle}
	return &arRefModel{
		leadVal:      "v0",
		leadBase:     "v0",
		rows:         []*arRefRow{r0},
		baseRows:     []*arRefRow{r0},
		nextID:       2,
		formPhase:    form.FormIdle,
		auditTouched: true,
		auditPhase:   form.FieldValid,
		auditCalls:   1,
		weakCleared:  true,
	}
}

func (m *arRefModel) validateRow(r *arRefRow) {
	if r.unconsumedEdit {
		r.unconsumedEdit = false
		r.touched = true
		m.auditPhase = form.FieldIdle
	}
	if r.val != m.leadVal {
		r.phase = form.FieldInvalid
		r.errMsg = "mismatch"
	} else {
		r.phase = form.FieldValid
		r.errMsg = ""
	}
}

func (m *arRefModel) triggerAudit() {
	m.auditCalls++
	m.auditPhase = form.FieldValid
}

func (m *arRefModel) syncDetachedEdits() {
	for _, r := range m.rows {
		if r.unconsumedEdit {
			r.unconsumedEdit = false
			r.touched = true
			r.phase = form.FieldIdle
			r.errMsg = ""
			if m.formPhase == form.FormSubmitted || m.formPhase == form.FormSubmitFailed {
				m.formPhase = form.FormIdle
			}
			m.auditPhase = form.FieldIdle
		}
	}
}

func (m *arRefModel) isDirty() bool {
	if m.leadVal != m.leadBase || len(m.rows) != len(m.baseRows) {
		return true
	}
	for i, r := range m.rows {
		if r != m.baseRows[i] || r.val != r.base {
			return true
		}
	}
	return false
}

func (m *arRefModel) snapshot() arObs {
	var sb strings.Builder
	for i, r := range m.rows {
		if i > 0 {
			sb.WriteByte('|')
		}
		fmt.Fprintf(&sb, "%d:%s/%s/%s(%v)", r.id, r.val, r.phase.String(), r.errMsg, r.val != r.base)
	}
	return arObs{
		FormPhase:   m.formPhase.String(),
		FormDirty:   m.isDirty(),
		LeadVal:     m.leadVal,
		LeadDirty:   m.leadVal != m.leadBase,
		RowSummary:  sb.String(),
		AuditCalls:  m.auditCalls,
		WeakCleared: m.weakCleared,
	}
}

func modelFormAutoRebase(ops []arOp) []arObs {
	m := newARRefModel()
	out := make([]arObs, len(ops))
	for step, op := range ops {
		switch op.Kind {
		case arSetLead:
			if m.leadVal != op.Val {
				m.leadVal = op.Val
				if m.formPhase == form.FormSubmitted || m.formPhase == form.FormSubmitFailed {
					m.formPhase = form.FormIdle
				}
				for _, r := range m.rows {
					if r.touched || r.val != r.base || m.submitCount > 0 {
						m.validateRow(r)
					}
				}
			}
		case arSetRow:
			if len(m.rows) > 0 {
				r := m.rows[int(op.Slot)%len(m.rows)]
				if r.val != op.Val || r.unconsumedEdit {
					r.val = op.Val
					r.touched = true
					r.unconsumedEdit = false
					if m.formPhase == form.FormSubmitted || m.formPhase == form.FormSubmitFailed {
						m.formPhase = form.FormIdle
					}
					m.validateRow(r)
					if m.auditTouched || m.submitCount > 0 {
						m.triggerAudit()
					}
				}
			}
		case arAppendNew:
			if len(m.rows) < 4 {
				r := &arRefRow{id: m.nextID, val: op.Val, base: op.Val, phase: form.FieldIdle}
				m.nextID++
				m.rows = append(m.rows, r)
				if m.formPhase == form.FormSubmitted || m.formPhase == form.FormSubmitFailed {
					m.formPhase = form.FormIdle
				}
			}
		case arRemoveToStash:
			if m.stashed == nil && len(m.rows) > 0 {
				idx := int(op.Slot) % len(m.rows)
				r := m.rows[idx]
				m.rows = slices.Delete(slices.Clone(m.rows), idx, idx+1)
				r.phase = form.FieldIdle
				r.errMsg = ""
				m.stashed = r
				if m.formPhase == form.FormSubmitted || m.formPhase == form.FormSubmitFailed {
					m.formPhase = form.FormIdle
				}
			}
		case arEditStashed:
			if m.stashed != nil && m.stashed.val != op.Val {
				m.stashed.val = op.Val
				m.stashed.unconsumedEdit = true
			}
		case arReappendStashed:
			if m.stashed != nil {
				r := m.stashed
				m.stashed = nil
				m.rows = append(m.rows, r)
				m.auditPhase = form.FieldIdle
				if m.formPhase == form.FormSubmitted || m.formPhase == form.FormSubmitFailed {
					m.formPhase = form.FormIdle
				}
			}
		case arReverseRows:
			if len(m.rows) > 1 {
				slices.Reverse(m.rows)
				if m.formPhase == form.FormSubmitted || m.formPhase == form.FormSubmitFailed {
					m.formPhase = form.FormIdle
				}
			}
		case arStartSubmit:
			if m.inFlight == nil {
				m.syncDetachedEdits()
				snap := &arRefSnap{
					leadSnap:  m.leadVal,
					rowOrder:  slices.Clone(m.rows),
					rowValues: make([]string, len(m.rows)),
				}
				for i, r := range m.rows {
					snap.rowValues[i] = r.val
				}
				if len(m.rows) > 0 {
					snap.row0AtSub = m.rows[0]
				}
				m.submitCount++
				invalid := false
				for _, r := range m.rows {
					m.validateRow(r)
					if r.phase == form.FieldInvalid {
						invalid = true
					}
				}
				m.triggerAudit()
				if invalid {
					m.formPhase = form.FormIdle
				} else {
					m.inFlight = snap
					m.formPhase = form.FormSubmitting
				}
			}
		case arCompleteSubmit:
			if m.inFlight != nil {
				snap := m.inFlight
				m.inFlight = nil
				if op.Outcome%2 == 0 {
					m.leadBase = snap.leadSnap
					m.baseRows = slices.Clone(snap.rowOrder)
					for i, r := range snap.rowOrder {
						r.base = snap.rowValues[i]
						if r.val == snap.rowValues[i] {
							r.touched = false
							r.unconsumedEdit = false
							r.phase = form.FieldIdle
							r.errMsg = ""
						}
					}
					m.auditTouched = false
					m.auditPhase = form.FieldIdle
					m.formPhase = form.FormSubmitted
				} else {
					if snap.row0AtSub != nil && slices.Contains(m.rows, snap.row0AtSub) {
						snap.row0AtSub.phase = form.FieldInvalid
						snap.row0AtSub.errMsg = "row0-server-err"
					}
					m.formPhase = form.FormSubmitFailed
				}
			}
		case arResetForm:
			m.inFlight = nil
			m.leadVal = m.leadBase
			for _, r := range m.rows {
				if !slices.Contains(m.baseRows, r) {
					r.phase = form.FieldIdle
					r.errMsg = ""
				}
			}
			for _, r := range m.baseRows {
				r.val = r.base
				r.touched = false
				r.unconsumedEdit = false
				r.phase = form.FieldIdle
				r.errMsg = ""
			}
			m.rows = slices.Clone(m.baseRows)
			if m.stashed != nil && slices.Contains(m.rows, m.stashed) {
				m.stashed = nil
			}
			m.auditTouched = false
			m.auditPhase = form.FieldIdle
			m.submitCount = 0
			m.formPhase = form.FormIdle
		case arProbeWeakGC:
			if m.inFlight == nil {
				if m.formPhase == form.FormSubmitted || m.formPhase == form.FormSubmitFailed {
					m.formPhase = form.FormIdle
				}
			}
		}
		out[step] = m.snapshot()
	}
	return out
}

func driveFormAutoRebase(env *oracle.Env, ops []arOp, observe func(int, string, arObs), corruptRebaseLive bool) {
	gates := env.NewGatePool()
	f := form.New(form.FormOptions{
		AutoRebase:     true,
		CancelOnEdit:   false,
		InitialMode:    form.ValidateOnChange,
		RevalidateMode: form.ValidateOnChange,
	})

	lead := form.NewField(f, "v0").WithName("lead")
	auditCalls := 0
	audit := form.NewField(f, "ok").WithName("audit").WithValidate(func(string) string {
		auditCalls++
		return ""
	})

	nextID := 1
	buildRow := func(initVal string) *oracleLinkedRow {
		r := &oracleLinkedRow{ID: nextID}
		nextID++
		r.Val = form.NewField(&r.RowScope, initVal).WithName("val").WithMatch(lead, "mismatch")
		audit.WithListenTo(r.Val)
		return r
	}
	rows := form.NewArrayField(f, []string{"v0"}, buildRow).WithName("items")
	audit.Blur()

	tt := ui.NewTester(func() { form.BindField(lead) }, 300, 180)
	env.Defer(func() {
		f.CancelSubmit()
		gates.ReleaseAll()
		tt.Close()
		env.Settle()
	})
	drainFormUI(env, tt)

	outcomeCh := make(chan uint8, 4)
	makeSubmitFn := func(ctx context.Context) error {
		if !gates.Await(ctx, "submit") {
			return ctx.Err()
		}
		var out uint8
		select {
		case out = <-outcomeCh:
		default:
		}
		if out%2 == 1 {
			return oracleFieldErr{
				msg:    "submit-failed",
				fields: map[string]string{"items[0].val": "row0-server-err"},
			}
		}
		return nil
	}

	var stashed *oracleLinkedRow
	weakCleared := true

	for step, op := range ops {
		switch op.Kind {
		case arSetLead:
			lead.Set(op.Val)
		case arSetRow:
			cur := rows.PeekItems()
			if len(cur) > 0 {
				cur[int(op.Slot)%len(cur)].Val.Set(op.Val)
			}
		case arAppendNew:
			if len(rows.PeekItems()) < 4 {
				rows.Append(buildRow(op.Val))
			}
		case arRemoveToStash:
			cur := rows.PeekItems()
			if stashed == nil && len(cur) > 0 {
				r := cur[int(op.Slot)%len(cur)]
				rows.Remove(r.Key())
				stashed = r
			}
		case arEditStashed:
			if stashed != nil {
				stashed.Val.Set(op.Val)
			}
		case arReappendStashed:
			if stashed != nil {
				rows.Append(stashed)
				stashed = nil
			}
		case arReverseRows:
			if len(rows.PeekItems()) > 1 {
				rows.MoveMany(func(cur []*oracleLinkedRow) []*oracleLinkedRow {
					slices.Reverse(cur)
					return cur
				})
			}
		case arStartSubmit:
			if !f.IsSubmitting() {
				f.Submit(makeSubmitFn)
			}
		case arCompleteSubmit:
			if f.PeekPhase() == form.FormSubmitting {
				for len(outcomeCh) > 0 {
					<-outcomeCh
				}
				outcomeCh <- op.Outcome
				gates.ReleaseLabel("submit")
				drainFormUI(env, tt)
				if corruptRebaseLive && op.Outcome%2 == 0 {
					lead.SetBaseline(lead.Peek())
				}
			}
		case arResetForm:
			f.Reset()
			if stashed != nil && slices.Contains(rows.PeekItems(), stashed) {
				stashed = nil
			}
		case arProbeWeakGC:
			if !f.IsSubmitting() {
				wp := appendLinkAndDropWeak(rows, lead, audit)
				runtime.GC()
				runtime.GC()
				weakCleared = wp.Value() == nil
				runtime.KeepAlive(f)
			}
		}
		drainFormUI(env, tt)

		var sb strings.Builder
		for i, r := range rows.PeekItems() {
			if i > 0 {
				sb.WriteByte('|')
			}
			st := r.Val.PeekStatus()
			fmt.Fprintf(&sb, "%d:%s/%s/%s(%v)", r.ID, r.Val.Peek(), st.Phase.String(), st.Msg, r.Val.PeekDirty())
		}
		observe(step, "autorebase-array-state", arObs{
			FormPhase:   f.PeekPhase().String(),
			FormDirty:   f.PeekDirty(),
			LeadVal:     lead.Peek(),
			LeadDirty:   lead.PeekDirty(),
			RowSummary:  sb.String(),
			AuditCalls:  auditCalls,
			WeakCleared: weakCleared,
		})
	}
}

func propFormAutoRebaseAndArrayLinks() oracle.Property[arOp, arObs, arObs] {
	const lawID = "autorebase-snapshot-and-array-link-lifecycle"
	return oracle.Property[arOp, arObs, arObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "Under AutoRebase: true and CancelOnEdit: false, editing a field from submitted value v1 to v2 during FormSubmitting rebases baseline to v1 on nil completion (preserving v2 with Dirty() == true); server FieldErrors map to submitted row paths; removing and re-appending ArrayField rows detaches and restores WithListenTo links without retaining removed rows.",
			Authority: "form/form.go#Form.snapshot, form/array.go#ArrayField.Remove, form/links.go#links.detach",
		},
		Owns:       []string{"form/form.go#Form.snapshot", "form/array.go#ArrayField.Remove", "form/links.go#links.detach"},
		Decode:     decodeAROps,
		FormatOp:   formatAROp,
		DigestObs:  formatARObs,
		SyncTest:   true,
		FixedSeeds: []uint64{0x7301, 0x7302},
		Runs:       40,
		States: []string{
			"edit-during-inflight-submit-with-autorebase",
			"array-row-remove-edit-reappend-linked",
			"submitted-row-path-error-after-reorder",
		},
		Constructed: []oracle.Constructed[arOp]{
			{
				Name:   "edit-during-inflight-submit-with-autorebase",
				Enters: []string{"edit-during-inflight-submit-with-autorebase"},
				Build: func(_ []arOp) []arOp {
					return []arOp{
						{Kind: arSetLead, Val: "v1"},
						{Kind: arSetRow, Slot: 0, Val: "v1"},
						{Kind: arStartSubmit},
						{Kind: arSetLead, Val: "v2"},
						{Kind: arCompleteSubmit, Outcome: 0},
					}
				},
			},
			{
				Name:   "array-row-remove-edit-reappend-linked",
				Enters: []string{"array-row-remove-edit-reappend-linked"},
				Build: func(_ []arOp) []arOp {
					return []arOp{
						{Kind: arRemoveToStash, Slot: 0},
						{Kind: arEditStashed, Val: "v2"},
						{Kind: arReappendStashed},
						{Kind: arStartSubmit},
						{Kind: arSetLead, Val: "v2"},
						{Kind: arProbeWeakGC},
					}
				},
			},
			{
				Name:   "submitted-row-path-error-after-reorder",
				Enters: []string{"submitted-row-path-error-after-reorder"},
				Build: func(_ []arOp) []arOp {
					return []arOp{
						{Kind: arAppendNew, Val: "v0"},
						{Kind: arStartSubmit},
						{Kind: arReverseRows},
						{Kind: arCompleteSubmit, Outcome: 1},
					}
				},
			},
		},
		Model: modelFormAutoRebase,
		Reached: func(ops []arOp, trace []oracle.Record[arObs], _ []arObs) []string {
			var out []string
			editedInFlight, reorderedInFlight := false, false
			sawEditRebase, sawRemoveReappend, sawReorderErr := false, false, false
			stage := 0
			for i := range len(trace) {
				op := ops[i]
				v := trace[i].Value
				if i > 0 && trace[i-1].Value.FormPhase == "Submitting" {
					if op.Kind == arSetLead {
						editedInFlight = true
					}
					if op.Kind == arReverseRows {
						reorderedInFlight = true
					}
				}
				if !sawEditRebase && editedInFlight && op.Kind == arCompleteSubmit && op.Outcome%2 == 0 &&
					v.FormPhase == "Submitted" && v.LeadDirty {
					sawEditRebase = true
					out = append(out, "edit-during-inflight-submit-with-autorebase")
				}
				if !sawReorderErr && reorderedInFlight && op.Kind == arCompleteSubmit && op.Outcome%2 == 1 &&
					strings.Contains(v.RowSummary, "row0-server-err") {
					sawReorderErr = true
					out = append(out, "submitted-row-path-error-after-reorder")
				}
				switch {
				case stage == 0 && op.Kind == arRemoveToStash:
					stage = 1
				case stage == 1 && op.Kind == arEditStashed:
					stage = 2
				case stage == 2 && op.Kind == arReappendStashed && !sawRemoveReappend:
					sawRemoveReappend = true
					out = append(out, "array-row-remove-edit-reappend-linked")
				}
			}
			return out
		},
		Driver: func(env *oracle.Env, ops []arOp, observe func(int, string, arObs)) {
			driveFormAutoRebase(env, ops, observe, false)
		},
		Check: func(_ []arOp, trace []oracle.Record[arObs], expected []arObs) oracle.Verdict {
			for _, rec := range trace {
				e, a := expected[rec.Step], rec.Value
				if !a.WeakCleared {
					return oracle.Violate(rec.Step, "weak-gc-retention", lawID, "removed linked ArrayField row retained after GC")
				}
				if e.FormDirty != a.FormDirty || e.LeadDirty != a.LeadDirty {
					return oracle.Violate(rec.Step, "autorebase-dirty-baseline", lawID,
						fmt.Sprintf("got (formDirty=%v,leadDirty=%v), want (%v,%v)", a.FormDirty, a.LeadDirty, e.FormDirty, e.LeadDirty))
				}
				if v := oracle.Differs(rec.Step, "autorebase-array-state", lawID, a, e, formatARObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[arOp, arObs]{
			{
				Name:            "rebase-to-live-value-instead-of-snapshot",
				LawID:           lawID,
				ConstructedName: "edit-during-inflight-submit-with-autorebase",
				MutantDriver: func(env *oracle.Env, ops []arOp, observe func(int, string, arObs)) {
					driveFormAutoRebase(env, ops, observe, true)
				},
			},
		},
	}
}

func TestOracleFormAutoRebaseAndArrayLinks(t *testing.T) {
	prop := propFormAutoRebaseAndArrayLinks()
	prop.RunTest(t)
}

func FuzzOracleFormAutoRebaseAndArrayLinks(f *testing.F) {
	prop := propFormAutoRebaseAndArrayLinks()
	prop.RunFuzz(f)
}
