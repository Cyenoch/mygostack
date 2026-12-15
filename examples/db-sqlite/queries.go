// Package todos demonstrates sqlc-compatible queries on desktop SQLite.
package todos

import (
	"context"
	"database/sql"
)

// DBTX and Queries follow sqlc's database/sql output. These small bindings
// are handwritten so the example also runs without the sqlc executable.
type DBTX interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	PrepareContext(context.Context, string) (*sql.Stmt, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type Queries struct{ db DBTX }

func New(db DBTX) *Queries                    { return &Queries{db} }
func (q *Queries) WithTx(tx *sql.Tx) *Queries { return New(tx) }

type Todo struct {
	ID       int64
	Title    string
	Revision int64
}
type RenameTodoParams struct {
	Title    string
	ID       int64
	Revision int64
}

func (q *Queries) GetTodo(ctx context.Context, id int64) (Todo, error) {
	const getTodo = `-- name: GetTodo :one
SELECT id, title, revision FROM todos WHERE id=?`
	var v Todo
	err := q.db.QueryRowContext(ctx, getTodo, id).Scan(&v.ID, &v.Title, &v.Revision)
	return v, err
}
func (q *Queries) CreateTodo(ctx context.Context, id int64, title string) error {
	const createTodo = `-- name: CreateTodo :exec
INSERT INTO todos (id, title, revision)
VALUES (?1, ?2, COALESCE((SELECT revision FROM deleted_todos WHERE id=?1), 0) + 1)`
	_, err := q.db.ExecContext(ctx, createTodo, id, title)
	return err
}
func (q *Queries) RenameTodo(ctx context.Context, arg RenameTodoParams) (int64, error) {
	const renameTodo = `-- name: RenameTodo :execrows
UPDATE todos SET title=?, revision=revision+1 WHERE id=? AND revision=?`
	res, err := q.db.ExecContext(ctx, renameTodo, arg.Title, arg.ID, arg.Revision)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
func (q *Queries) DeleteTodo(ctx context.Context, id, revision int64) (int64, error) {
	const deleteTodo = `-- name: DeleteTodo :execrows
DELETE FROM todos WHERE id=? AND revision=?`
	res, err := q.db.ExecContext(ctx, deleteTodo, id, revision)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
