package syncserver

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"modernc.org/sqlite" // the "sqlite" driver
)

// database is SQLite in Go alone, so that the server is one file to copy to a
// machine. (The app's own SQLite is a library that its package brings along.)
// One connection: what a write read cannot change before it writes.
type database struct{ pool *sql.DB }

// rows are a query's values: nil, int64, float64, string or []byte.
type rows struct{ Values [][]any }

type statement struct {
	SQL  string
	Args []any
}

type querier interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

func openDatabase(path string) (*database, error) {
	pool, err := sql.Open("sqlite", "file:"+strings.NewReplacer("?", "%3f", "#", "%23", "%", "%25").Replace(path)+"?_txlock=immediate&_pragma=busy_timeout(10000)")
	if err != nil {
		return nil, err
	}
	pool.SetMaxOpenConns(1)
	return &database{pool}, nil
}

// diskFull is whether err is SQLite's for a disk with no room (SQLITE_FULL).
func diskFull(err error) bool {
	e := (*sqlite.Error)(nil)
	return errors.As(err, &e) && e.Code()&0xff == 13
}

func (d *database) Close() error { return d.pool.Close() }

func query(ctx context.Context, c querier, q string, args []any) (rows, error) {
	var out rows
	r, err := c.QueryContext(ctx, q, args...)
	if err != nil {
		return out, err
	}
	defer r.Close()
	cols, err := r.Columns()
	if err != nil {
		return out, err
	}
	for r.Next() {
		v, into := make([]any, len(cols)), make([]any, len(cols))
		for i := range v {
			into[i] = &v[i]
		}
		if err := r.Scan(into...); err != nil {
			return out, err
		}
		out.Values = append(out.Values, v)
	}
	return out, r.Err()
}

func execute(ctx context.Context, c querier, q string, args []any) (changes int64, err error) {
	r, err := c.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

func (d *database) Query(ctx context.Context, q string, args ...any) (rows, error) {
	return query(ctx, d.pool, q, args)
}

func (d *database) Execute(ctx context.Context, q string, args ...any) (changes int64, err error) {
	return execute(ctx, d.pool, q, args)
}

// Transaction runs stmts, all or none, and returns the rows each changed.
func (d *database) Transaction(ctx context.Context, stmts []statement) (changes []int64, err error) {
	err = d.TransactionFunc(ctx, func(tx *tx) error {
		for _, s := range stmts {
			n, err := tx.Execute(s.SQL, s.Args...)
			if err != nil {
				return err
			}
			changes = append(changes, n)
		}
		return nil
	})
	return changes, err
}

// tx is a transaction that holds the write lock from its start.
type tx struct {
	ctx context.Context
	tx  *sql.Tx
}

func (t *tx) Query(q string, args ...any) (rows, error) { return query(t.ctx, t.tx, q, args) }

func (t *tx) Execute(q string, args ...any) (changes int64, err error) {
	return execute(t.ctx, t.tx, q, args)
}

func (d *database) TransactionFunc(ctx context.Context, fn func(*tx) error) error {
	t, err := d.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(&tx{ctx, t}); err != nil {
		return errors.Join(err, t.Rollback())
	}
	return t.Commit()
}
