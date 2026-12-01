package store

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/egoist/mygo/plugins/sqlite"
)

// The fork keeps mail bodies in their own table, message_bodies (ADR 0053).
// Inline bodies made every scan of messages walk the bodies' overflow
// pages; without them the messages table is small enough to stay in the
// page cache. messages.body_text and messages.body_html stay in the schema
// and are NULL once a message's body has moved: stock Godwit and upstream
// migrations still see the columns they know.
//
// A body is in exactly one place: in message_bodies, or inline in messages
// (a row stock Godwit wrote, or one the move has not reached yet). Readers
// take the body table's value, else the inline one (BodyTextSQL,
// BodyHTMLSQL), so a row in either place reads the same.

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
// messages_ai indexes the body in the message's one full-text insert
// (ADR 0053). The id is the one SQLite would give the message: past every
// id messages has had (AUTOINCREMENT), and past every body row.
const InsertBodyFirst = `INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (max(
		COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'messages'), 0),
		COALESCE((SELECT max(id) FROM messages), 0),
		COALESCE((SELECT max(message_id) FROM message_bodies), 0)) + 1, ?, ?)`

// NewMessageID is the SQL expression of the id for the message whose body
// InsertBodyFirst stored last in this transaction.
const NewMessageID = "(SELECT max(message_id) FROM message_bodies)"

// The body table has no foreign key: the writers store the body before its
// message (InsertBodyFirst). messages_bodies_ad deletes it with its message.
const bodiesTable = `CREATE TABLE message_bodies (
	message_id INTEGER PRIMARY KEY,
	body_text TEXT,
	body_html TEXT)`

// bodyTriggers keep the full-text index and the one-place rule with the
// bodies in message_bodies. The first two replace upstream's: fork-undo
// puts upstream's back (upstreamTrigger).
var bodyTriggers = []forkTrigger{{
	// Upstream's also fires on body_text, so the move, which NULLs the
	// inline body, would empty the index's body. This one fires on the
	// subject and the sender only and keeps the stored body.
	name: "messages_au",
	sql: `CREATE TRIGGER messages_au AFTER UPDATE OF subject, from_addr ON messages BEGIN
		UPDATE messages_fts SET subject = new.subject, from_addr = new.from_addr,
			body = COALESCE((SELECT body_text FROM message_bodies WHERE message_id = new.id), new.body_text)
		WHERE rowid = old.id;
	END`,
}, {
	// Upstream's indexes the inline text. This one takes the body row that
	// InsertBodyFirst stored before the message, else the inline text, so
	// a new message's full-text row is written once.
	name: "messages_ai",
	sql: `CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN
		INSERT INTO messages_fts(rowid, subject, from_addr, body)
		VALUES (new.id, new.subject, new.from_addr, COALESCE((SELECT body_text FROM message_bodies WHERE message_id = new.id), new.body_text));
	END`,
}, {
	// The body goes with its message (the table has no foreign key).
	name: "messages_bodies_ad",
	sql: `CREATE TRIGGER messages_bodies_ad AFTER DELETE ON messages BEGIN
		DELETE FROM message_bodies WHERE message_id = old.id;
	END`,
}, {
	// A body stored here for a message that exists and whose inline text
	// is NULL: a writer that inserted the message without a body, so
	// messages_ai indexed none. Skipped: a body stored before its message
	// (InsertBodyFirst; messages_ai indexes it), and the rows the move and
	// the safety triggers below insert while the inline body is still set,
	// which the index already has.
	name: "message_bodies_ai",
	sql: `CREATE TRIGGER message_bodies_ai AFTER INSERT ON message_bodies
		WHEN new.body_text <> '' AND (SELECT body_text IS NULL FROM messages WHERE id = new.message_id) BEGIN
		UPDATE messages_fts SET body = new.body_text WHERE rowid = new.message_id;
	END`,
}, {
	name: "message_bodies_au",
	sql: `CREATE TRIGGER message_bodies_au AFTER UPDATE OF body_text ON message_bodies
		WHEN old.body_text IS NOT new.body_text BEGIN
		UPDATE messages_fts SET body = new.body_text WHERE rowid = new.message_id;
	END`,
}, {
	// Safety: a writer that still stores a body inline (stock Godwit, a
	// test, an upstream path the fork has not changed) ends with it in
	// message_bodies. A column it leaves NULL keeps the stored value. It
	// costs a second write of the body, so the sync writers never use it.
	name: "messages_body_move",
	sql: `CREATE TRIGGER messages_body_move AFTER INSERT ON messages
		WHEN new.body_text IS NOT NULL OR new.body_html IS NOT NULL BEGIN
		INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (new.id, new.body_text, new.body_html)
			ON CONFLICT(message_id) DO UPDATE SET body_text = COALESCE(excluded.body_text, body_text), body_html = COALESCE(excluded.body_html, body_html);
		UPDATE messages SET body_text = NULL, body_html = NULL WHERE id = new.id;
	END`,
}, {
	// The same for an inline UPDATE, which also re-indexes a changed text
	// (messages_au no longer does).
	name: "messages_body_move_au",
	sql: `CREATE TRIGGER messages_body_move_au AFTER UPDATE OF body_text, body_html ON messages
		WHEN new.body_text IS NOT NULL OR new.body_html IS NOT NULL BEGIN
		INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (new.id, new.body_text, new.body_html)
			ON CONFLICT(message_id) DO UPDATE SET body_text = COALESCE(excluded.body_text, body_text), body_html = COALESCE(excluded.body_html, body_html);
		UPDATE messages SET body_text = NULL, body_html = NULL WHERE id = new.id;
		UPDATE messages_fts SET body = (SELECT body_text FROM message_bodies WHERE message_id = new.id)
			WHERE rowid = new.id AND old.body_text IS NOT new.body_text;
	END`,
}}

// upstreamTrigger is trigger name as upstream's numbered migrations made
// it last: what fork-undo puts back.
func upstreamTrigger(name string) (string, error) {
	re := regexp.MustCompile(`(?i)^\s*CREATE\s+TRIGGER\s+` + regexp.QuoteMeta(name) + `\b`)
	last := ""
	for _, m := range Migrations {
		for _, s := range m {
			if re.MatchString(s) {
				last = s
			}
		}
	}
	if last == "" {
		return "", fmt.Errorf("store: no upstream trigger %s", name)
	}
	return last, nil
}

const (
	bodiesState  = "fork.bodies"
	bodiesCursor = "fork.bodies.cursor"
	bodiesFound  = "fork.bodies.found" // 1: this pass moved a body, so one more pass checks
	bodiesUndo   = "undoing"           // fork-undo started; a fork Open moves the bodies again
)

// moveSpan is the id range one batch reads past its cursor. A batch never
// scans more of messages than that, so the pass that finds nothing left
// (the last one) is a row of short reads, not one scan of the table.
const moveSpan = 4096

var bodiesRewrite = ForkRewrite{Name: "bodies", Ensure: ensureBodies, Backfill: moveBodies, Undo: undoBodies}

// inlineCond is true for a message row that still holds a body inline. It
// reads only the row's header, not the values.
const inlineCond = "(body_text IS NOT NULL OR body_html IS NOT NULL)"

// ensureBodies creates message_bodies and puts back each body trigger that
// is missing or differs. A trigger put back means some writer may have
// stored bodies inline meanwhile: the move starts over from the first row.
func ensureBodies(ctx context.Context, db *DB) error {
	names := []string{"message_bodies"}
	for _, t := range bodyTriggers {
		names = append(names, t.name)
	}
	have, err := db.schemaSQL(ctx, names)
	if err != nil {
		return err
	}
	var stmts []sqlite.Statement
	if _, ok := have["message_bodies"]; !ok {
		stmts = append(stmts, sqlite.Statement{SQL: bodiesTable})
	}
	stmts = append(stmts, triggerStmts(bodyTriggers, have)...)
	if len(stmts) == 0 {
		state, err := db.RewriteState(ctx, "bodies")
		if err != nil {
			return err
		}
		if state == RewriteMoving || state == RewriteDone {
			return nil
		}
	}
	stmts = append(stmts, setMeta(bodiesState, RewriteMoving), setMeta(bodiesCursor, 0), setMeta(bodiesFound, 0))
	_, err = db.Transaction(ctx, stmts)
	return err
}

// moveBodies moves the next inline bodies, in id order, to message_bodies
// in one transaction: b.Rows rows at most, no more than b.Bytes of body
// past the first row, and only rows in the moveSpan ids past the cursor.
// The selection is the rows that still hold a body inline; the cursor in
// meta only lets it skip the rows before. A pass ends past the largest id.
// A pass that moved a body is followed by one more pass, which must find
// none (a writer may have stored some while a trigger was missing): only
// then is the move done.
func moveBodies(ctx context.Context, db *DB, b Batch) (BatchResult, error) {
	// meta.value is TEXT: cast, or the values read back as strings.
	pos, err := db.Query(ctx, `SELECT CAST(COALESCE((SELECT value FROM meta WHERE key = ?), 0) AS INTEGER),
		CAST(COALESCE((SELECT value FROM meta WHERE key = ?), 0) AS INTEGER), COALESCE((SELECT max(id) FROM messages), 0),
		COALESCE((SELECT value FROM meta WHERE key = ?), '')`,
		bodiesCursor, bodiesFound, bodiesState)
	if err != nil {
		return BatchResult{}, err
	}
	cursor, found, top := Int(pos.Values[0][0]), Int(pos.Values[0][1]), Int(pos.Values[0][2])
	if Str(pos.Values[0][3]) != RewriteMoving {
		return BatchResult{}, nil // done (Ensure starts it again when a writer may have stored inline)
	}
	if cursor >= top {
		if found == 0 {
			_, err = db.Transaction(ctx, []sqlite.Statement{setMeta(bodiesState, RewriteDone),
				{SQL: "DELETE FROM meta WHERE key IN (?, ?)", Args: []any{bodiesCursor, bodiesFound}}})
			return BatchResult{}, err
		}
		_, err = db.Transaction(ctx, []sqlite.Statement{setMeta(bodiesCursor, 0), setMeta(bodiesFound, 0)})
		return BatchResult{More: true}, err
	}
	end := cursor + moveSpan
	limit := max(b.Rows, 1)
	rows, err := db.Query(ctx, `SELECT id, COALESCE(octet_length(body_text), 0) + COALESCE(octet_length(body_html), 0)
		FROM messages WHERE id > ? AND id <= ? AND `+inlineCond+` ORDER BY id LIMIT ?`, cursor, end, limit)
	if err != nil {
		return BatchResult{}, err
	}
	if len(rows.Values) == 0 {
		next := setMeta(bodiesCursor, end)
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
	// A row in message_bodies already (a writer stored inline over a moved
	// body while a trigger was missing): the inline value is the newer, as
	// the safety triggers would have stored it.
	_, err = db.Transaction(ctx, []sqlite.Statement{{
		SQL: `INSERT INTO message_bodies(message_id, body_text, body_html)
			SELECT id, body_text, body_html FROM messages WHERE ` + in + ` AND ` + inlineCond + ` ORDER BY id
			ON CONFLICT(message_id) DO UPDATE SET body_text = COALESCE(excluded.body_text, body_text), body_html = COALESCE(excluded.body_html, body_html)`,
		Args: []any{string(list)},
	}, {
		SQL:  "UPDATE messages SET body_text = NULL, body_html = NULL WHERE " + in + " AND " + inlineCond,
		Args: []any{string(list)},
	}, setMeta(bodiesCursor, next), setMeta(bodiesFound, 1)})
	if err != nil {
		return BatchResult{}, err
	}
	return BatchResult{Rows: len(ids), Bytes: bytes, More: true}, nil
}

// undoBodies puts every body back inline and the schema back to stock
// Godwit's (upstream's messages_au, no message_bodies), in batches that
// each leave every body in one place. A crash leaves state "undoing": the
// next fork-undo goes on, the next fork Open moves the bodies again.
// Compressed bodies (fork.bodies_zstd) are decompressed first.
func undoBodies(ctx context.Context, db *DB, progress func(moved int)) error {
	// Stock Godwit reads plain bodies only: decompress first.
	if err := undoZstd(ctx, db, nil); err != nil {
		return fmt.Errorf("decompress the bodies: %w", err)
	}
	have, err := db.schemaSQL(ctx, []string{"message_bodies"})
	if err != nil {
		return err
	}
	upAU, err := upstreamTrigger("messages_au")
	if err != nil {
		return err
	}
	upAI, err := upstreamTrigger("messages_ai")
	if err != nil {
		return err
	}
	restore := []sqlite.Statement{
		{SQL: "DROP TRIGGER IF EXISTS messages_au"}, {SQL: upAU},
		{SQL: "DROP TRIGGER IF EXISTS messages_ai"}, {SQL: upAI},
		{SQL: "DROP TRIGGER IF EXISTS messages_bodies_ad"},
		{SQL: "DELETE FROM meta WHERE key IN (?, ?, ?)", Args: []any{bodiesState, bodiesCursor, bodiesFound}},
	}
	if _, ok := have["message_bodies"]; !ok {
		_, err := db.Transaction(ctx, restore)
		return err
	}
	// Without the safety triggers the inline writes stay inline; the fork's
	// messages_au keeps the index as it is while they do, and its
	// messages_ai and messages_bodies_ad still serve either place.
	stmts := []sqlite.Statement{}
	for _, t := range bodyTriggers {
		stmts = append(stmts, sqlite.Statement{SQL: "DROP TRIGGER IF EXISTS " + t.name})
	}
	for _, t := range bodyTriggers[:3] {
		stmts = append(stmts, sqlite.Statement{SQL: t.sql})
	}
	stmts = append(stmts, setMeta(bodiesState, bodiesUndo))
	if _, err := db.Transaction(ctx, stmts); err != nil {
		return err
	}
	moved := 0
	for {
		rows, err := db.Query(ctx, `SELECT message_id, COALESCE(octet_length(body_text), 0) + COALESCE(octet_length(body_html), 0)
			FROM message_bodies ORDER BY message_id LIMIT 500`)
		if err != nil {
			return err
		}
		if len(rows.Values) == 0 {
			break
		}
		var ids []int64
		var bytes int64
		for _, r := range rows.Values {
			if len(ids) > 0 && bytes+Int(r[1]) > 8<<20 {
				break
			}
			ids = append(ids, Int(r[0]))
			bytes += Int(r[1])
		}
		list, _ := json.Marshal(ids)
		// An inline value wins over the stored one, as in the move.
		_, err = db.Transaction(ctx, []sqlite.Statement{{
			SQL: `UPDATE messages SET body_text = COALESCE(messages.body_text, b.body_text), body_html = COALESCE(messages.body_html, b.body_html)
				FROM message_bodies b WHERE b.message_id = messages.id AND messages.id IN (SELECT value FROM json_each(?))`,
			Args: []any{string(list)},
		}, {
			SQL:  "DELETE FROM message_bodies WHERE message_id IN (SELECT value FROM json_each(?))",
			Args: []any{string(list)},
		}})
		if err != nil {
			return err
		}
		moved += len(ids)
		if progress != nil {
			progress(moved)
		}
	}
	_, err = db.Transaction(ctx, append(restore, sqlite.Statement{SQL: "DROP TABLE message_bodies"}))
	if err != nil {
		return fmt.Errorf("restore the stock schema: %w", err)
	}
	return nil
}
