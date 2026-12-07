package core

import (
	"context"
	"encoding/json"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// forkBackfills run after store.Backfills: the fork's own background
// passes (FORK.md). They work like upstream's and use the same runner.
var forkBackfills = []store.Backfill{{Name: store.SimpleLoginAuthBackfill, Step: simpleLoginAuthStep}}

// slAuthCursor is the largest simplelogin_mail.message_id the pass has set.
const slAuthCursor = store.SimpleLoginAuthBackfill + ".cursor"

// simpleLoginAuthStep sets auth_failed on the next rows of simplelogin_mail
// that the fork stored before the column existed, as upstream's sync and
// rescan set it (mail.AuthFailed of the message's From and
// Authentication-Results). A row the sync stored since keeps its value:
// both read the same headers.
func simpleLoginAuthStep(ctx context.Context, db *store.DB, b store.Batch) (store.BatchResult, error) {
	state, err := db.BackfillState(ctx, store.SimpleLoginAuthBackfill)
	if err != nil || state != store.BackfillPending {
		return store.BatchResult{}, err
	}
	pos, err := db.Query(ctx, "SELECT CAST(COALESCE((SELECT value FROM meta WHERE key = ?), 0) AS INTEGER)", slAuthCursor)
	if err != nil {
		return store.BatchResult{}, err
	}
	cursor := store.Int(pos.Values[0][0])
	rows, err := db.Query(ctx, `SELECT f.message_id, COALESCE(m.from_addr, ''), COALESCE(m.auth_results, '')
		FROM simplelogin_mail f JOIN messages m ON m.id = f.message_id
		WHERE f.message_id > ? ORDER BY f.message_id LIMIT ?`, cursor, max(b.Rows, 1))
	if err != nil {
		return store.BatchResult{}, err
	}
	if len(rows.Values) == 0 {
		_, err := db.Transaction(ctx, []sqlite.Statement{{SQL: "DELETE FROM meta WHERE key IN (?, ?)", Args: []any{store.SimpleLoginAuthBackfill, slAuthCursor}}})
		return store.BatchResult{}, err
	}
	var failed []int64
	for _, r := range rows.Values {
		if mail.AuthFailed(store.Str(r[1]), store.Str(r[2])) {
			failed = append(failed, store.Int(r[0]))
		}
	}
	last := store.Int(rows.Values[len(rows.Values)-1][0])
	list, _ := json.Marshal(failed)
	_, err = db.Transaction(ctx, []sqlite.Statement{
		{SQL: "UPDATE simplelogin_mail SET auth_failed = 1 WHERE message_id IN (SELECT value FROM json_each(?))", Args: []any{string(list)}},
		{SQL: "INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", Args: []any{slAuthCursor, last}},
	})
	if err != nil {
		return store.BatchResult{}, err
	}
	return store.BatchResult{Rows: len(rows.Values), More: true}, nil
}
