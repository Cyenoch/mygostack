package sqltx_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/Cyenoch/mygostack/db"
	"github.com/Cyenoch/mygostack/db/sqltx"
)

// A database/sql driver exposes failures that are hard to induce on disk.
type connection struct{ commit, rollback error }

func (c *connection) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c *connection) Driver() driver.Driver                        { return c }
func (c *connection) Open(string) (driver.Conn, error)             { return c, nil }
func (c *connection) Begin() (driver.Tx, error)                    { return c, nil }
func (c *connection) Close() error                                 { return nil }
func (c *connection) Prepare(string) (driver.Stmt, error)          { return nil, driver.ErrSkip }
func (c *connection) Commit() error                                { return c.commit }
func (c *connection) Rollback() error                              { return c.rollback }

func TestKeyMismatchRollsBackBeforeCommit(t *testing.T) {
	conn := &connection{commit: errors.New("commit failed"), rollback: errors.New("rollback failed")}
	pool := sql.OpenDB(conn)
	defer pool.Close()
	var hub db.Hub
	sent := 0
	defer hub.Subscribe(db.NewTable[int]("other").All(), func() { sent++ })()
	run := func(d db.Dependency) error {
		return sqltx.Tx(t.Context(), pool, &hub, func(_ *sql.Tx, c *db.Changes) error {
			c.TouchAll()
			c.Touch(d)
			return nil
		})
	}
	// A failed commit still reserves the key type for subsequent transactions.
	if err := run(db.NewTable[int64]("todos").Row(1)); !errors.Is(err, conn.commit) {
		t.Fatal(err)
	}
	conn.commit = nil
	err := run(db.NewTable[int]("todos").All())
	if !errors.Is(err, conn.rollback) || !strings.Contains(err.Error(), "todos") || sent != 0 {
		t.Fatal(err, sent)
	}
}

func TestCommitOnly(t *testing.T) {
	conn := &connection{commit: errors.New("commit"), rollback: errors.New("rollback")}
	pool := sql.OpenDB(conn)
	defer pool.Close()
	hub := new(db.Hub)
	table := db.NewTable[int]("todos")
	sent := 0
	defer hub.Subscribe(table.All(), func() { sent++ })()
	run := func(action func() error) error {
		return sqltx.Tx(t.Context(), pool, hub, func(_ *sql.Tx, c *db.Changes) error {
			c.Touch(table.Row(1), table.Row(1), table.Row(2))
			return action()
		})
	}
	abort := errors.New("abort")
	if err := run(func() error { return abort }); !errors.Is(err, abort) || !errors.Is(err, conn.rollback) {
		t.Fatal(err)
	}
	func() {
		defer func() {
			err, ok := recover().(error)
			if !ok || !errors.Is(err, abort) || !errors.Is(err, conn.rollback) {
				t.Fatal(err)
			}
		}()
		_ = run(func() error { panic(abort) })
	}()
	if err := run(func() error { return nil }); !errors.Is(err, conn.commit) || sent != 0 {
		t.Fatal(err, sent)
	}
	conn.commit = nil
	if err := run(func() error { return nil }); err != nil || sent != 1 {
		t.Fatal(err, sent)
	}
}
