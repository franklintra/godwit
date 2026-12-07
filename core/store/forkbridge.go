package store

import (
	"context"

	"github.com/egoist/mygo/plugins/sqlite"
)

// The fork ran two data rewrites of its own before upstream 1.43 adopted
// them as numbered migrations and backfills (FORK.md, "Retired fork
// rewrites"): fork.bodies moved the mail bodies to message_bodies, and
// fork.bodies_zstd compressed their HTML. Upstream's migrations 90 and 91
// make the same tables and triggers, with the same SQL, and its backfills
// bodies_move and bodies_zstd do the same work on the same layout: a zstd
// frame in a BLOB, level 3, no dictionary, read by BodyString.
//
// A database the fork rewrote meets those migrations with the objects
// already there. skipForkObjects skips the tables and drops each trigger
// before upstream's CREATE, so upstream's definitions are the ones kept.
// bridgeRetired then hands the rewrites' progress in meta to upstream's
// backfills, so they do not walk work the fork finished, and removes the
// fork's keys. It also gives simplelogin_mail the column upstream's table
// has and the fork's lacked (auth_failed), which core fills in the
// background (SimpleLoginAuthBackfill). Every step is guarded by what the
// database holds, so a second Open, or a database the fork never rewrote,
// changes nothing.

// retiredTables and retiredTriggers are what the retired rewrites made.
var (
	retiredTables   = map[string]bool{"message_bodies": true, "message_bodies_plain": true}
	retiredTriggers = map[string]bool{
		"messages_bodies_ad": true, "message_bodies_ai": true, "message_bodies_au": true,
		"messages_body_move": true, "messages_body_move_au": true,
		"message_bodies_zstd_ai": true, "message_bodies_zstd_au": true,
	}
)

// The meta keys of the retired rewrites.
const (
	forkBodies       = "fork.bodies"
	forkBodiesCursor = "fork.bodies.cursor"
	forkBodiesFound  = "fork.bodies.found"
	forkZstd         = "fork.bodies_zstd"
	forkZstdCursor   = "fork.bodies_zstd.cursor"
	forkZstdEnd      = "fork.bodies_zstd.end"
	forkDone         = "done"
	forkMoving       = "moving"
)

// SimpleLoginAuthBackfill is the meta key of the background pass that sets
// simplelogin_mail.auth_failed on the rows the fork stored before the
// column existed: pending until core has read each row's
// Authentication-Results; the key goes when it is done.
const SimpleLoginAuthBackfill = "fork.simplelogin_auth"

// bridgeRetired runs after the numbered migrations and the fork steps.
func (db *DB) bridgeRetired(ctx context.Context) error {
	rows, err := db.Query(ctx, "SELECT key, value FROM meta WHERE key IN (?, ?, ?, ?)", forkBodies, forkZstd, forkZstdCursor, forkZstdEnd)
	if err != nil {
		return err
	}
	fork := map[string]string{}
	for _, r := range rows.Values {
		fork[Str(r[0])] = Str(r[1])
	}
	var stmts []sqlite.Statement
	if len(fork) > 0 {
		// The fork's move ended with a pass that found no inline body, and
		// upstream's triggers keep every later write out of messages: the
		// move is done. Anything else (moving, an undo that stopped) leaves
		// upstream's move pending from its first row; it moves what is
		// still inline.
		if fork[forkBodies] == forkDone {
			stmts = append(stmts,
				sqlite.Statement{SQL: "UPDATE meta SET value = ? WHERE key = ?", Args: []any{BackfillDone, bodiesMove}},
				sqlite.Statement{SQL: "DELETE FROM meta WHERE key = ?", Args: []any{bodiesMoveCursor}})
		}
		switch fork[forkZstd] {
		case forkDone:
			// Every body the triggers did not queue is compressed; the queue
			// (message_bodies_plain) is the same table, kept for Reclaim.
			stmts = append(stmts,
				sqlite.Statement{SQL: "UPDATE meta SET value = ? WHERE key = ?", Args: []any{BackfillDone, bodiesZstd}},
				sqlite.Statement{SQL: "DELETE FROM meta WHERE key IN (?, ?)", Args: []any{zstdCursor, zstdEnd}})
		case forkMoving:
			// The feed goes on where the fork's stopped, up to the same end.
			if c, ok := fork[forkZstdCursor]; ok {
				stmts = append(stmts, setMeta(zstdCursor, c))
			}
			if e, ok := fork[forkZstdEnd]; ok {
				stmts = append(stmts, setMeta(zstdEnd, e))
			}
		}
		stmts = append(stmts, sqlite.Statement{SQL: "DELETE FROM meta WHERE key IN (?, ?, ?, ?, ?, ?)",
			Args: []any{forkBodies, forkBodiesCursor, forkBodiesFound, forkZstd, forkZstdCursor, forkZstdEnd}})
	}
	// The fork's simplelogin_mail predates auth_failed.
	if ok, err := db.exists(ctx, schemaObject{"table", "", "simplelogin_mail"}); err != nil {
		return err
	} else if ok {
		has, err := db.exists(ctx, schemaObject{"column", "simplelogin_mail", "auth_failed"})
		if err != nil {
			return err
		}
		if !has {
			stmts = append(stmts,
				sqlite.Statement{SQL: "ALTER TABLE simplelogin_mail ADD COLUMN auth_failed INTEGER NOT NULL DEFAULT 0"},
				sqlite.Statement{SQL: "INSERT INTO meta(key, value) SELECT ?, ? WHERE EXISTS (SELECT 1 FROM simplelogin_mail) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
					Args: []any{SimpleLoginAuthBackfill, BackfillPending}})
		}
	}
	if len(stmts) == 0 {
		return nil
	}
	_, err = db.Transaction(ctx, stmts)
	return err
}
