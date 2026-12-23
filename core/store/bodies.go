package store

import (
	"context"
	"encoding/json"

	"github.com/egoist/mygo/plugins/sqlite"
)

// Mail bodies live in their own table, message_bodies (ADR 0055). Inline
// bodies made every scan of messages (lists, counts, views, the security
// scan) walk the bodies' overflow pages; without them the messages table
// is small enough to stay in the page cache. messages.body_text and
// messages.body_html stay in the schema and are NULL once a body moved.
//
// A body is in exactly one place: in message_bodies, or inline in messages
// (a row from before the move, which the bodies_move backfill has not
// reached yet). Readers take the body table's value, else the inline one
// (BodyTextSQL, BodyHTMLSQL), so a row in either place reads the same.

// BodyTextSQL is the SQL expression of the text body of the message whose
// alias (or table name) in the statement is a, wherever it is stored.
func BodyTextSQL(a string) string {
	return "COALESCE((SELECT bdy.body_text FROM message_bodies bdy WHERE bdy.message_id = " + a + ".id), " + a + ".body_text)"
}

// BodyHTMLSQL is BodyTextSQL for the HTML body.
func BodyHTMLSQL(a string) string {
	return "COALESCE((SELECT bdy.body_html FROM message_bodies bdy WHERE bdy.message_id = " + a + ".id), " + a + ".body_html)"
}

// BodyString is a body value as SQL returned it (BodyTextSQL, BodyHTMLSQL):
// "" for NULL, the plain text of a compressed body (a zstd BLOB, see
// bodies_zstd.go), else the value as it is. Every Go read of a body goes
// through it, so the stored form changes no reader.
func BodyString(v any) string {
	if b, ok := blobBytes(v); ok {
		return decodeBody(b)
	}
	return Str(v)
}

// InsertBodyFirst stores a new message's body (args: text, html) before
// the message, at the id the message then takes (NewMessageID). So
// messages_ai indexes the body in the message's one full-text insert. The
// id is the one SQLite would give the message: past every id messages has
// had (AUTOINCREMENT), and past every body row.
const InsertBodyFirst = `INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (max(
		COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'messages'), 0),
		COALESCE((SELECT max(id) FROM messages), 0),
		COALESCE((SELECT max(message_id) FROM message_bodies), 0)) + 1, ?, ?)`

// SetBody replaces a stored message's body (args: text, HTML or NULL,
// message id), wherever it is: the messages triggers move it to the body table
// and index its text. A NULL HTML keeps the one stored.
const SetBody = "UPDATE messages SET body_text = ?, body_html = ? WHERE id = ?"

// NewMessageID is the SQL expression of the id for the message whose body
// InsertBodyFirst stored last in this transaction.
const NewMessageID = "(SELECT max(message_id) FROM message_bodies)"

// bodiesMove is the backfill that moves the bodies a database held inline
// before the migration that made message_bodies; bodiesMoveCursor is the
// largest message id it has passed.
const (
	bodiesMove       = "bodies_move"
	bodiesMoveCursor = "bodies_move_cursor"
)

// moveSpan is the id range one batch reads past its cursor. A batch never
// scans more of messages than that, so a stretch of ids with nothing left
// to move is a row of short reads, not one scan of the table.
const moveSpan = 4096

// inlineCond is true for a message row that still holds a body inline. It
// reads only the row's header, not the values.
const inlineCond = "(body_text IS NOT NULL OR body_html IS NOT NULL)"

// moveBodies moves the next inline bodies, in id order, to message_bodies
// in one transaction: b.Rows rows at most, no more than b.Bytes of body
// past the first row, and only rows in the moveSpan ids past the cursor.
// The selection is the rows that still hold a body inline; the cursor only
// lets it skip the rows before. Since the migration, the body triggers
// move any body written inline at once, so no row behind the cursor can
// hold one again: the move is done when the cursor passes the largest id.
func moveBodies(ctx context.Context, db *DB, b Batch) (BatchResult, error) {
	// meta.value is TEXT: cast, or the cursor reads back as a string.
	pos, err := db.Query(ctx, `SELECT COALESCE((SELECT value FROM meta WHERE key = ?), ''),
		CAST(COALESCE((SELECT value FROM meta WHERE key = ?), 0) AS INTEGER), COALESCE((SELECT max(id) FROM messages), 0)`,
		bodiesMove, bodiesMoveCursor)
	if err != nil {
		return BatchResult{}, err
	}
	state, cursor, top := Str(pos.Values[0][0]), Int(pos.Values[0][1]), Int(pos.Values[0][2])
	if state != BackfillPending {
		return BatchResult{}, nil
	}
	if cursor >= top {
		_, err = db.Transaction(ctx, []sqlite.Statement{setMeta(bodiesMove, BackfillDone),
			{SQL: "DELETE FROM meta WHERE key = ?", Args: []any{bodiesMoveCursor}}})
		return BatchResult{}, err
	}
	end := cursor + moveSpan
	limit := max(b.Rows, 1)
	rows, err := db.Query(ctx, `SELECT id, COALESCE(octet_length(body_text), 0) + COALESCE(octet_length(body_html), 0)
		FROM messages WHERE id > ? AND id <= ? AND `+inlineCond+` ORDER BY id LIMIT ?`, cursor, end, limit)
	if err != nil {
		return BatchResult{}, err
	}
	if len(rows.Values) == 0 {
		next := setMeta(bodiesMoveCursor, end)
		_, err := db.Execute(ctx, next.SQL, next.Args...)
		return BatchResult{More: true}, err
	}
	var ids []int64
	var bytes int64
	for _, r := range rows.Values {
		if len(ids) > 0 && bytes+Int(r[1]) > b.Bytes {
			break
		}
		ids = append(ids, Int(r[0]))
		bytes += Int(r[1])
	}
	next := ids[len(ids)-1]
	if len(ids) == len(rows.Values) && len(rows.Values) < limit {
		next = end // every inline row of the span is in this batch
	}
	list, _ := json.Marshal(ids)
	in := "id IN (SELECT value FROM json_each(?))"
	// The selection is read again inside the transaction, so a row that
	// changed since is moved as it is now. A body row that already exists
	// keeps a column the inline row leaves NULL, as the triggers do.
	_, err = db.Transaction(ctx, []sqlite.Statement{{
		SQL: `INSERT INTO message_bodies(message_id, body_text, body_html)
			SELECT id, body_text, body_html FROM messages WHERE ` + in + ` AND ` + inlineCond + ` ORDER BY id
			ON CONFLICT(message_id) DO UPDATE SET body_text = COALESCE(excluded.body_text, body_text), body_html = COALESCE(excluded.body_html, body_html)`,
		Args: []any{string(list)},
	}, {
		SQL:  "UPDATE messages SET body_text = NULL, body_html = NULL WHERE " + in + " AND " + inlineCond,
		Args: []any{string(list)},
	}, setMeta(bodiesMoveCursor, next)})
	if err != nil {
		return BatchResult{}, err
	}
	return BatchResult{Rows: len(ids), Bytes: bytes, More: true}, nil
}
