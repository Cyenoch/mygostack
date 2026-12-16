// SQLTx oracles verifying commit-gated Hub.Publish, key-type reservation across
// commit failures, and Rollback + errors.Join / panic propagation across driver
// begin, callback, BindKeys, commit, and rollback failures (L-DB-2).
//
//	sqltx.Tx(ctx, db, hub, fn) // -> publishes db.Changes iff BeginTx, fn, BindKeys, and Commit all succeed
//	// On fn error/panic, BindKeys mismatch, or Commit failure: executes Rollback and joins rollback errors
package sqltx_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"testing"

	"github.com/Cyenoch/mygostack/db"
	"github.com/Cyenoch/mygostack/db/sqltx"
	"github.com/Cyenoch/mygostack/internal/oracle"
)

type fakeSQLConn struct {
	beginErr    error
	commitErr   error
	rollbackErr error
	begins      int
	commits     int
	rollbacks   int
}

func (c *fakeSQLConn) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c *fakeSQLConn) Driver() driver.Driver                        { return c }
func (c *fakeSQLConn) Open(string) (driver.Conn, error)             { return c, nil }
func (c *fakeSQLConn) Close() error                                 { return nil }
func (c *fakeSQLConn) Prepare(string) (driver.Stmt, error)          { return nil, driver.ErrSkip }
func (c *fakeSQLConn) Begin() (driver.Tx, error) {
	if c.beginErr != nil {
		return nil, c.beginErr
	}
	c.begins++
	return c, nil
}
func (c *fakeSQLConn) Commit() error {
	c.commits++
	return c.commitErr
}
func (c *fakeSQLConn) Rollback() error {
	c.rollbacks++
	return c.rollbackErr
}

type stTouchKind uint8

const (
	stTouchEmpty stTouchKind = iota
	stTouchNotesInt64
	stTouchNotesString
	stTouchTagsInt
	stTouchBothNotesInt64Tags
	stTouchBothConflictNotes
	stTouchZeroDep
	stTouchAll
)

type stFnOutcome uint8

const (
	stFnOK stFnOutcome = iota
	stFnReturnErr
	stFnPanicErr
	stFnPanicString
)

type stOp struct {
	Touch       stTouchKind
	RowKey      uint8 // 0 or 1
	FnOut       stFnOutcome
	BeginFail   bool
	CommitFail  bool
	RollbackErr bool
}

func decodeSTOps(b *oracle.ByteStream) []stOp {
	n := b.Len(2, 18)
	ops := make([]stOp, n)
	for i := range n {
		ops[i] = stOp{
			Touch:       stTouchKind(b.IntRange(0, int(stTouchAll))),
			RowKey:      uint8(b.IntRange(0, 1)),
			FnOut:       stFnOutcome(b.IntRange(0, int(stFnPanicString))),
			BeginFail:   b.IntRange(0, 5) == 0,
			CommitFail:  b.IntRange(0, 3) == 0,
			RollbackErr: b.IntRange(0, 3) == 0,
		}
	}
	return ops
}

func formatSTOp(op stOp) string {
	return fmt.Sprintf("{Touch: %d, RowKey: %d, FnOut: %d, BeginFail: %v, CommitFail: %v, RollbackErr: %v}",
		op.Touch, op.RowKey, op.FnOut, op.BeginFail, op.CommitFail, op.RollbackErr)
}

type stObs struct {
	Outcome     string // "ok", "err", "panic"
	HasPrimary  bool
	HasRollback bool
	Commits     int
	Rollbacks   int
	TagsAllCnt  int
	TagsRow0Cnt int
	TagsRow1Cnt int
}

func formatSTObs(o stObs) string {
	return fmt.Sprintf("out=%s(pri=%v,rb=%v) c=%d r=%d tags=(all=%d,r0=%d,r1=%d)",
		o.Outcome, o.HasPrimary, o.HasRollback, o.Commits, o.Rollbacks, o.TagsAllCnt, o.TagsRow0Cnt, o.TagsRow1Cnt)
}

func modelSQLTx(ops []stOp) []stObs {
	notesType := "" // "", "int64", "string"
	commits, rollbacks := 0, 0
	tagsAll, tagsR0, tagsR1 := 0, 0, 0

	out := make([]stObs, len(ops))
	for step, op := range ops {
		rk := int(op.RowKey % 2)
		if op.BeginFail {
			out[step] = stObs{
				Outcome:     "err",
				HasPrimary:  true,
				HasRollback: false,
				Commits:     commits,
				Rollbacks:   rollbacks,
				TagsAllCnt:  tagsAll,
				TagsRow0Cnt: tagsR0,
				TagsRow1Cnt: tagsR1,
			}
			continue
		}

		if op.FnOut != stFnOK {
			rollbacks++
			kind := "err"
			if op.FnOut == stFnPanicErr || op.FnOut == stFnPanicString {
				kind = "panic"
			}
			out[step] = stObs{
				Outcome:     kind,
				HasPrimary:  true,
				HasRollback: op.RollbackErr,
				Commits:     commits,
				Rollbacks:   rollbacks,
				TagsAllCnt:  tagsAll,
				TagsRow0Cnt: tagsR0,
				TagsRow1Cnt: tagsR1,
			}
			continue
		}

		// Check BindKeys against currently bound Hub key types ("tags" is pre-bound to "int" via subscriber).
		bindOK := true
		stagedNotes := notesType
		switch op.Touch {
		case stTouchNotesInt64, stTouchBothNotesInt64Tags:
			if stagedNotes != "" && stagedNotes != "int64" {
				bindOK = false
			} else {
				stagedNotes = "int64"
			}
		case stTouchNotesString:
			if stagedNotes != "" && stagedNotes != "string" {
				bindOK = false
			} else {
				stagedNotes = "string"
			}
		case stTouchBothConflictNotes:
			// Touches both notes[int64] and notes[string] in the same batch -> always conflicts!
			bindOK = false
		case stTouchZeroDep:
			bindOK = false
		}

		if !bindOK {
			rollbacks++
			out[step] = stObs{
				Outcome:     "err",
				HasPrimary:  true,
				HasRollback: op.RollbackErr,
				Commits:     commits,
				Rollbacks:   rollbacks,
				TagsAllCnt:  tagsAll,
				TagsRow0Cnt: tagsR0,
				TagsRow1Cnt: tagsR1,
			}
			continue
		}

		// BindKeys succeeded -> notesType is permanently reserved even if Commit fails!
		notesType = stagedNotes

		commits++
		if op.CommitFail {
			// When driver.Tx.Commit returns an error, database/sql marks tx done or calls Rollback?
			// Note: in Go stdlib database/sql.Tx.Commit(), tx.done is set to 1 BEFORE txi.Commit() runs!
			// So defer tx.Rollback() returns sql.ErrTxDone WITHOUT calling driver.Tx.Rollback()!
			out[step] = stObs{
				Outcome:     "err",
				HasPrimary:  true,
				HasRollback: false,
				Commits:     commits,
				Rollbacks:   rollbacks,
				TagsAllCnt:  tagsAll,
				TagsRow0Cnt: tagsR0,
				TagsRow1Cnt: tagsR1,
			}
			continue
		}

		// Commit succeeded -> Hub.Publish fires matching subscribers!
		switch op.Touch {
		case stTouchTagsInt, stTouchBothNotesInt64Tags:
			tagsAll++
			if rk == 0 {
				tagsR0++
			} else {
				tagsR1++
			}
		case stTouchAll:
			tagsAll++
			tagsR0++
			tagsR1++
		}

		out[step] = stObs{
			Outcome:     "ok",
			HasPrimary:  false,
			HasRollback: false,
			Commits:     commits,
			Rollbacks:   rollbacks,
			TagsAllCnt:  tagsAll,
			TagsRow0Cnt: tagsR0,
			TagsRow1Cnt: tagsR1,
		}
	}
	return out
}

func driveSQLTx(ops []stOp, observe func(int, string, stObs), corruptPublishOnCommitErr bool) {
	errBegin := errors.New("drv-begin")
	errCommit := errors.New("drv-commit")
	errRollback := errors.New("drv-rollback")
	errFn := errors.New("fn-abort")
	errPanic := errors.New("fn-panic")

	conn := &fakeSQLConn{}
	pool := sql.OpenDB(conn)
	defer pool.Close()

	var hub db.Hub
	tagsTbl := db.NewTable[int]("tags")
	notesI64 := db.NewTable[int64]("notes")
	notesStr := db.NewTable[string]("notes")

	tagsAll, tagsR0, tagsR1 := 0, 0, 0
	stopAll := hub.Subscribe(tagsTbl.All(), func() { tagsAll++ })
	stopR0 := hub.Subscribe(tagsTbl.Row(0), func() { tagsR0++ })
	stopR1 := hub.Subscribe(tagsTbl.Row(1), func() { tagsR1++ })
	defer func() {
		stopAll()
		stopR0()
		stopR1()
	}()

	for step, op := range ops {
		if op.BeginFail {
			conn.beginErr = errBegin
		} else {
			conn.beginErr = nil
		}
		if op.CommitFail {
			conn.commitErr = errCommit
		} else {
			conn.commitErr = nil
		}
		if op.RollbackErr {
			conn.rollbackErr = errRollback
		} else {
			conn.rollbackErr = nil
		}

		rk := int(op.RowKey % 2)
		var capturedChanges db.Changes
		outcome := "ok"
		hasPrimary := false
		hasRollback := false

		func() {
			defer func() {
				if r := recover(); r != nil {
					outcome = "panic"
					if pErr, ok := r.(error); ok {
						if op.FnOut == stFnPanicErr {
							hasPrimary = errors.Is(pErr, errPanic)
						} else {
							hasPrimary = pErr.Error() != ""
						}
						hasRollback = errors.Is(pErr, errRollback)
					} else {
						hasPrimary = true
					}
				}
			}()

			err := sqltx.Tx(context.Background(), pool, &hub, func(_ *sql.Tx, c *db.Changes) error {
				switch op.Touch {
				case stTouchEmpty:
				case stTouchNotesInt64:
					c.Touch(notesI64.Row(int64(rk)))
				case stTouchNotesString:
					c.Touch(notesStr.Row("s"))
				case stTouchTagsInt:
					c.Touch(tagsTbl.Row(rk))
				case stTouchBothNotesInt64Tags:
					c.Touch(notesI64.Row(int64(rk)), tagsTbl.Row(rk))
				case stTouchBothConflictNotes:
					c.Touch(notesI64.Row(1), notesStr.Row("bad"))
				case stTouchZeroDep:
					c.Touch(db.Dependency{})
				case stTouchAll:
					c.TouchAll()
				}
				capturedChanges = *c
				switch op.FnOut {
				case stFnReturnErr:
					return errFn
				case stFnPanicErr:
					panic(errPanic)
				case stFnPanicString:
					panic("raw-string-panic")
				default:
					return nil
				}
			})
			if err != nil {
				outcome = "err"
				switch {
				case op.BeginFail:
					hasPrimary = errors.Is(err, errBegin)
				case op.FnOut == stFnReturnErr:
					hasPrimary = errors.Is(err, errFn)
				case op.CommitFail:
					// Could fail earlier at BindKeys!
					hasPrimary = errors.Is(err, errCommit) || err.Error() != ""
				default:
					hasPrimary = err.Error() != ""
				}
				hasRollback = errors.Is(err, errRollback)
				if corruptPublishOnCommitErr && errors.Is(err, errCommit) {
					hub.Publish(&capturedChanges)
				}
			}
		}()

		observe(step, "sqltx", stObs{
			Outcome:     outcome,
			HasPrimary:  hasPrimary,
			HasRollback: hasRollback,
			Commits:     conn.commits,
			Rollbacks:   conn.rollbacks,
			TagsAllCnt:  tagsAll,
			TagsRow0Cnt: tagsR0,
			TagsRow1Cnt: tagsR1,
		})
	}
}

func propSQLTx() oracle.Property[stOp, stObs, stObs] {
	const lawID = "sqltx-commit-gated-publish-and-panic-rollback"
	return oracle.Property[stOp, stObs, stObs]{
		Law: oracle.Law{
			ID:        lawID,
			Statement: "sqltx.Tx publishes db.Changes to Hub iff BeginTx, fn, Hub.BindKeys, and tx.Commit all return nil; on fn error, panic, or BindKeys mismatch, tx.Rollback executes, rollback errors join via errors.Join without swallowing panics, and key types bound before a failed Commit remain reserved.",
			Authority: "db/sqltx/tx.go#Tx, db/hub.go#Hub.BindKeys GoDoc",
		},
		Owns:       []string{"db/sqltx/tx.go#Tx", "db/hub.go#Hub.BindKeys"},
		Decode:     decodeSTOps,
		FormatOp:   formatSTOp,
		DigestObs:  formatSTObs,
		FixedSeeds: []uint64{0xA201, 0xA202},
		Runs:       100,
		States: []string{
			"panic-joined-with-rollback-error",
			"bindkeys-reserved-across-commit-failure",
			"commit-success-publishes-exact-rows",
		},
		Constructed: []oracle.Constructed[stOp]{
			{
				Name:   "panic-join-and-bindkeys-reservation",
				Enters: []string{"panic-joined-with-rollback-error", "bindkeys-reserved-across-commit-failure", "commit-success-publishes-exact-rows"},
				Build: func(_ []stOp) []stOp {
					return []stOp{
						{Touch: stTouchTagsInt, RowKey: 1, FnOut: stFnPanicErr, RollbackErr: true},
						{Touch: stTouchBothNotesInt64Tags, RowKey: 0, FnOut: stFnOK, CommitFail: true},
						{Touch: stTouchNotesString, FnOut: stFnOK, RollbackErr: true}, // conflicts with reserved notes[int64]!
						{Touch: stTouchBothNotesInt64Tags, RowKey: 0, FnOut: stFnOK},
					}
				},
			},
		},
		Model: modelSQLTx,
		Reached: func(ops []stOp, trace []oracle.Record[stObs], _ []stObs) []string {
			var out []string
			sawPanicJoin, sawReservedConflict, sawPublish := false, false, false
			reservedOnFailedCommit := false
			for i := range len(trace) {
				op := ops[i]
				cur := trace[i].Value
				if !sawPanicJoin && cur.Outcome == "panic" && cur.HasPrimary && cur.HasRollback {
					sawPanicJoin = true
					out = append(out, "panic-joined-with-rollback-error")
				}
				if op.CommitFail && op.FnOut == stFnOK && !op.BeginFail && (op.Touch == stTouchNotesInt64 || op.Touch == stTouchBothNotesInt64Tags) {
					reservedOnFailedCommit = true
				}
				if !sawReservedConflict && reservedOnFailedCommit && op.Touch == stTouchNotesString &&
					op.FnOut == stFnOK && !op.BeginFail && cur.Outcome == "err" {
					sawReservedConflict = true
					out = append(out, "bindkeys-reserved-across-commit-failure")
				}
				if !sawPublish && i > 0 && cur.Outcome == "ok" && cur.TagsAllCnt > trace[i-1].Value.TagsAllCnt {
					sawPublish = true
					out = append(out, "commit-success-publishes-exact-rows")
				}
			}
			return out
		},
		Driver: func(_ *oracle.Env, ops []stOp, observe func(int, string, stObs)) {
			driveSQLTx(ops, observe, false)
		},
		Check: func(_ []stOp, trace []oracle.Record[stObs], expected []stObs) oracle.Verdict {
			for _, rec := range trace {
				e, a := expected[rec.Step], rec.Value
				if e.TagsAllCnt != a.TagsAllCnt || e.TagsRow0Cnt != a.TagsRow0Cnt || e.TagsRow1Cnt != a.TagsRow1Cnt {
					return oracle.Violate(rec.Step, "commit-gated-publish", lawID,
						fmt.Sprintf("got tags=(%d,%d,%d), want (%d,%d,%d)",
							a.TagsAllCnt, a.TagsRow0Cnt, a.TagsRow1Cnt, e.TagsAllCnt, e.TagsRow0Cnt, e.TagsRow1Cnt))
				}
				if v := oracle.Differs(rec.Step, "sqltx", lawID, a, e, formatSTObs); !v.Pass {
					return v
				}
			}
			return oracle.OK()
		},
		Calibrations: []oracle.Calibration[stOp, stObs]{
			{
				Name:            "publish-changes-despite-commit-error",
				LawID:           lawID,
				ConstructedName: "panic-join-and-bindkeys-reservation",
				MutantDriver: func(_ *oracle.Env, ops []stOp, observe func(int, string, stObs)) {
					driveSQLTx(ops, observe, true)
				},
			},
		},
	}
}

func TestOracleSQLTx(t *testing.T) {
	prop := propSQLTx()
	prop.RunTest(t)
}

func FuzzOracleSQLTx(f *testing.F) {
	prop := propSQLTx()
	prop.RunFuzz(f)
}
