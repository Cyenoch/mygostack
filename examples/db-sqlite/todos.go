package todos

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"

	"github.com/Cyenoch/mygostack/db"
	"github.com/Cyenoch/mygostack/db/sqltx"
	_ "modernc.org/sqlite"
)

var Todos = db.NewTable[int64]("todos")

type Repository struct {
	pool    *sql.DB
	queries *Queries
	Hub     db.Hub
}

// Open creates a single-connection pool with bounded write contention.
func Open(ctx context.Context, path string) (*Repository, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(absolute), RawQuery: "_pragma=busy_timeout(2000)&_pragma=foreign_keys(1)"}
	pool, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	pool.SetMaxOpenConns(1)
	var mode string
	if err = pool.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err == nil && mode != "wal" {
		err = fmt.Errorf("todos: unexpected journal mode %q", mode)
	}
	if err == nil {
		// Remember only the last deleted revision per ID. The trigger runs
		// in the deleting transaction, including for rows from older databases.
		_, err = pool.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS todos (
 id INTEGER PRIMARY KEY, title TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS deleted_todos (
 id INTEGER PRIMARY KEY, revision INTEGER NOT NULL
);
CREATE TRIGGER IF NOT EXISTS remember_todo_revision AFTER DELETE ON todos BEGIN
 INSERT OR REPLACE INTO deleted_todos (id, revision) VALUES (OLD.id, OLD.revision);
END`)
	}
	if err != nil {
		return nil, errors.Join(err, pool.Close())
	}
	return &Repository{pool: pool, queries: New(pool)}, nil
}
func (r *Repository) Close() error { return r.pool.Close() }
func (r *Repository) GetTodo(ctx context.Context, id int64) (Todo, error) {
	return r.queries.GetTodo(ctx, id)
}
func (r *Repository) write(ctx context.Context, id int64, fn func(*Queries) (int64, error)) error {
	return sqltx.Tx(ctx, r.pool, &r.Hub, func(tx *sql.Tx, changes *db.Changes) error {
		n, err := fn(r.queries.WithTx(tx))
		if err != nil {
			return err
		}
		if n != 1 {
			return db.ErrConflict
		}
		changes.Touch(Todos.Row(id))
		return nil
	})
}
func (r *Repository) Create(ctx context.Context, id int64, title string) error {
	return r.write(ctx, id, func(q *Queries) (int64, error) { return 1, q.CreateTodo(ctx, id, title) })
}
func (r *Repository) Rename(ctx context.Context, arg RenameTodoParams) error {
	return r.write(ctx, arg.ID, func(q *Queries) (int64, error) { return q.RenameTodo(ctx, arg) })
}
func (r *Repository) Delete(ctx context.Context, id, revision int64) error {
	return r.write(ctx, id, func(q *Queries) (int64, error) { return q.DeleteTodo(ctx, id, revision) })
}
