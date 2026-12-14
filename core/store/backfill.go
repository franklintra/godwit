package store

import (
	"context"

	"github.com/egoist/mygo/plugins/sqlite"
)

// A backfill is a data rewrite too long for a migration's one transaction:
// rewriting every message row would hold the database for minutes at the
// first start. The migration makes the schema and marks the rewrite
// pending in meta; core then runs the backfill in the background
// (core/backfill.go), one short transaction per batch. Each batch leaves
// the database correct and readable, so a crash or a quit between two
// batches loses nothing and the next start goes on from the cursor the
// backfill keeps in meta.

// Batch bounds one backfill step: at most Rows rows and, past the first
// row, Bytes bytes of data.
type Batch struct {
	Rows  int
	Bytes int64
}

// BatchResult is what one step did. More is false once the backfill is
// done; a done backfill returns at once.
type BatchResult struct {
	Rows  int
	Bytes int64
	More  bool
}

// Backfill is one background data rewrite.
type Backfill struct {
	Name string // its meta key
	Step func(ctx context.Context, db *DB, b Batch) (BatchResult, error)
}

// Backfills run one after the other, in this order, at every start until
// each is done: bodies_zstd compresses what bodies_move moved.
var Backfills = []Backfill{{Name: bodiesMove, Step: moveBodies}, {Name: bodiesZstd, Step: compressBodies}}

// Backfill states in meta, under the backfill's Name.
const (
	BackfillPending = "pending"
	BackfillDone    = "done"
)

// BackfillState is backfill name's state: BackfillPending, BackfillDone,
// or "" for a database that never needed it.
func (db *DB) BackfillState(ctx context.Context, name string) (string, error) {
	rows, err := db.Query(ctx, "SELECT value FROM meta WHERE key = ?", name)
	if err != nil || len(rows.Values) == 0 {
		return "", err
	}
	return Str(rows.Values[0][0]), nil
}

// Path is the database's main file, as SQLite opened it.
func (db *DB) Path(ctx context.Context) (string, error) {
	rows, err := db.Query(ctx, "SELECT file FROM pragma_database_list WHERE name = 'main'")
	if err != nil || len(rows.Values) == 0 {
		return "", err
	}
	return Str(rows.Values[0][0]), nil
}

// setMeta is the statement that sets meta key to value.
func setMeta(key string, value any) sqlite.Statement {
	return sqlite.Statement{SQL: "INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", Args: []any{key, value}}
}
