package store_test

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/store"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// forkV88Rewrites is the schema the fork's retired rewrites fork.bodies and
// fork.bodies_zstd made on upstream 1.42's 88 migrations, as the fork's
// Ensure wrote it (build/perf-arch-sl, core/store/bodies.go and
// bodies_zstd.go).
var forkV88Rewrites = []string{
	`CREATE TABLE message_bodies (
	message_id INTEGER PRIMARY KEY,
	body_text TEXT,
	body_html TEXT)`,
	`DROP TRIGGER messages_au`,
	`CREATE TRIGGER messages_au AFTER UPDATE OF subject, from_addr ON messages BEGIN
		UPDATE messages_fts SET subject = new.subject, from_addr = new.from_addr,
			body = COALESCE((SELECT body_text FROM message_bodies WHERE message_id = new.id), new.body_text)
		WHERE rowid = old.id;
	END`,
	`DROP TRIGGER messages_ai`,
	`CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN
		INSERT INTO messages_fts(rowid, subject, from_addr, body)
		VALUES (new.id, new.subject, new.from_addr, COALESCE((SELECT body_text FROM message_bodies WHERE message_id = new.id), new.body_text));
	END`,
	`CREATE TRIGGER messages_bodies_ad AFTER DELETE ON messages BEGIN
		DELETE FROM message_bodies WHERE message_id = old.id;
	END`,
	`CREATE TRIGGER message_bodies_ai AFTER INSERT ON message_bodies
		WHEN new.body_text <> '' AND (SELECT body_text IS NULL FROM messages WHERE id = new.message_id) BEGIN
		UPDATE messages_fts SET body = new.body_text WHERE rowid = new.message_id;
	END`,
	`CREATE TRIGGER message_bodies_au AFTER UPDATE OF body_text ON message_bodies
		WHEN old.body_text IS NOT new.body_text BEGIN
		UPDATE messages_fts SET body = new.body_text WHERE rowid = new.message_id;
	END`,
	`CREATE TRIGGER messages_body_move AFTER INSERT ON messages
		WHEN new.body_text IS NOT NULL OR new.body_html IS NOT NULL BEGIN
		INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (new.id, new.body_text, new.body_html)
			ON CONFLICT(message_id) DO UPDATE SET body_text = COALESCE(excluded.body_text, body_text), body_html = COALESCE(excluded.body_html, body_html);
		UPDATE messages SET body_text = NULL, body_html = NULL WHERE id = new.id;
	END`,
	`CREATE TRIGGER messages_body_move_au AFTER UPDATE OF body_text, body_html ON messages
		WHEN new.body_text IS NOT NULL OR new.body_html IS NOT NULL BEGIN
		INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (new.id, new.body_text, new.body_html)
			ON CONFLICT(message_id) DO UPDATE SET body_text = COALESCE(excluded.body_text, body_text), body_html = COALESCE(excluded.body_html, body_html);
		UPDATE messages SET body_text = NULL, body_html = NULL WHERE id = new.id;
		UPDATE messages_fts SET body = (SELECT body_text FROM message_bodies WHERE message_id = new.id)
			WHERE rowid = new.id AND old.body_text IS NOT new.body_text;
	END`,
	`CREATE TABLE message_bodies_plain (
	message_id INTEGER PRIMARY KEY,
	seq INTEGER NOT NULL DEFAULT 0)`,
	`CREATE TRIGGER message_bodies_zstd_ai AFTER INSERT ON message_bodies
		WHEN typeof(new.body_html) = 'text' AND octet_length(new.body_html) >= 128 BEGIN
		INSERT INTO message_bodies_plain(message_id) VALUES (new.message_id)
			ON CONFLICT(message_id) DO UPDATE SET seq = seq + 1;
	END`,
	`CREATE TRIGGER message_bodies_zstd_au AFTER UPDATE OF body_html ON message_bodies
		WHEN typeof(new.body_html) = 'text' AND octet_length(new.body_html) >= 128 BEGIN
		INSERT INTO message_bodies_plain(message_id) VALUES (new.message_id)
			ON CONFLICT(message_id) DO UPDATE SET seq = seq + 1;
	END`,
}

// forkV88SimpleLoginMail is the fork's simplelogin_mail, which predates
// upstream's auth_failed column.
const forkV88SimpleLoginMail = `CREATE TABLE simplelogin_mail (
	message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
	alias TEXT NOT NULL,
	sender_name TEXT NOT NULL DEFAULT '',
	sender_email TEXT NOT NULL DEFAULT '',
	reverse_alias TEXT NOT NULL DEFAULT '')`

// forkZstd compresses as the fork's bodies_zstd did: level 3, a 1 MiB
// window, a checksum.
func forkZstd(t *testing.T, s string) []byte {
	t.Helper()
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1),
		zstd.WithWindowSize(1<<20), zstd.WithLowerEncoderMem(true), zstd.WithEncoderCRC(true))
	require.NoError(t, err)
	defer enc.Close()
	return enc.EncodeAll([]byte(s), nil)
}

const bridgeHTML = `<html><body><p>Quarterly figures attached, see the table below.</p><table><tr><td>revenue</td><td>1234</td></tr></table><p>Regards</p></body></html>`

// forkV88 makes, at path, a database as the fork left it on upstream 1.42:
// user_version 88, the fork steps of that time, the bodies moved to
// message_bodies and the HTML compressed. bodies and zstd are the states
// the rewrites had reached.
func forkV88(t *testing.T, path, bodies, zstdState string) {
	t.Helper()
	all := store.Migrations
	store.Migrations = all[:88]
	db, err := store.Open(t.Context(), path)
	store.Migrations = all
	require.NoError(t, err)
	defer db.Close()
	require.Equal(t, int64(88), userVersion(t, db))
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := db.Execute(t.Context(), q, args...)
		require.NoError(t, err, q)
	}
	for _, m := range store.ForkMigrations {
		for _, s := range m.Stmts {
			if strings.Contains(s, "CREATE TABLE simplelogin_mail (") {
				s = forkV88SimpleLoginMail
			}
			exec(s)
		}
	}
	for _, s := range forkV88Rewrites {
		exec(s)
	}
	exec(`INSERT INTO accounts(id, email) VALUES (1, 'me@example.com')`)
	// Two moved bodies (the safety trigger moves an inline write), one
	// whose HTML the fork compressed, and one too short to compress.
	exec(`INSERT INTO messages(id, account_id, subject, from_addr, body_text, body_html, auth_results) VALUES
		(1, 1, 'Figures', 'Ann <ann@example.com>', 'quarterly figures zebrafish', ?, NULL),
		(2, 1, 'Short', 'Bob <bob@example.com>', 'short note', '<p>hi</p>', NULL),
		(3, 1, 'Via alias', 'Eve - eve at evil.example <reply+x@simplelogin.co>', 'forwarded text', NULL,
			'mx.example; dmarc=fail header.from=simplelogin.co; spf=fail smtp.mailfrom=evil.example')`, bridgeHTML)
	exec(`UPDATE message_bodies SET body_html = ? WHERE message_id = 1`, forkZstd(t, bridgeHTML))
	exec(`DELETE FROM message_bodies_plain`)
	exec(`INSERT INTO identities(id, account_id, name, email, mailbox) VALUES (1, 1, 'Team', 'team@example.com', 'only')`)
	exec(`INSERT INTO drafts(id, account_id, mode, headers, identity_id, group_cc) VALUES (1, 1, 'new', '[{"Name":"X-A","Value":"1"}]', 1, 'team@example.com')`)
	exec(`INSERT INTO simplelogin_aliases(id, email, last_reply_at) VALUES (7, 'shop@alias.example', 42)`)
	exec(`INSERT INTO simplelogin_sent(alias, at) VALUES ('shop@alias.example', 99)`)
	exec(`INSERT INTO simplelogin_mail(message_id, alias, reverse_alias) VALUES (3, 'shop@alias.example', 'reply+x@simplelogin.co')`)
	exec(`INSERT INTO account_openpgp(account_id, key_fpr, sign) VALUES (1, 'ABCD', 1)`)
	exec(`INSERT INTO server_drafts(account_id, draft_id, token, revision, folder, state, created_at) VALUES (1, 1, 'tok', 1, 'Drafts', 'stored', 1)`)
	exec(`UPDATE accounts SET parent_id = NULL, server_drafts = 1`)
	for k, v := range map[string]string{
		"fork.bodies": bodies, "fork.bodies_zstd": zstdState,
		"fork.bodies_zstd.cursor": "2", "fork.bodies_zstd.end": "3",
	} {
		exec(`INSERT INTO meta(key, value) VALUES (?, ?)`, k, v)
	}
}

var spaceRE = regexp.MustCompile(`\s+`)

// schemaShape is every table's columns (sorted: a column the fork added
// sits elsewhere than in upstream's CREATE) and every index's and
// trigger's SQL, whitespace folded.
func schemaShape(t *testing.T, db *store.DB) map[string]string {
	t.Helper()
	rows, err := db.Query(t.Context(), `SELECT type, name, COALESCE(sql, '') FROM sqlite_master
		WHERE name NOT LIKE 'sqlite_%' AND name NOT LIKE 'messages_fts_%' ORDER BY name`)
	require.NoError(t, err)
	out := map[string]string{}
	for _, r := range rows.Values {
		typ, name := store.Str(r[0]), store.Str(r[1])
		if typ != "table" {
			out[typ+" "+name] = spaceRE.ReplaceAllString(strings.TrimSpace(store.Str(r[2])), " ")
			continue
		}
		cols, err := db.Query(t.Context(), `SELECT name, type, "notnull", COALESCE(dflt_value, 'NULL'), pk FROM pragma_table_xinfo(?)`, name)
		require.NoError(t, err)
		var cs []string
		for _, c := range cols.Values {
			cs = append(cs, fmt.Sprintf("%s %s nn=%d d=%s pk=%d", store.Str(c[0]), store.Str(c[1]), store.Int(c[2]), store.Str(c[3]), store.Int(c[4])))
		}
		slices.Sort(cs)
		out["table "+name] = strings.Join(cs, ", ")
	}
	return out
}

func metaRows(t *testing.T, db *store.DB) map[string]string {
	t.Helper()
	rows, err := db.Query(t.Context(), "SELECT key, value FROM meta")
	require.NoError(t, err)
	out := map[string]string{}
	for _, r := range rows.Values {
		out[store.Str(r[0])] = store.Str(r[1])
	}
	return out
}

// A database the fork rewrote on upstream 1.42 (v88, bodies moved and
// compressed) opens on upstream 1.45's migrations: it reaches upstream's
// version and schema, keeps every body readable and searchable and every
// fork row, and upstream's backfills find their work done.
func TestForkBridgeFromV88(t *testing.T) {
	fresh, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "fresh.db"))
	require.NoError(t, err)
	want := schemaShape(t, fresh)
	require.NoError(t, fresh.Close())

	path := filepath.Join(t.TempDir(), "godwit.db")
	forkV88(t, path, "done", "done")
	db, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	assert.Equal(t, int64(len(store.Migrations)), userVersion(t, db))
	got := schemaShape(t, db)
	for k, v := range want {
		assert.Equal(t, v, got[k], k)
	}
	for k := range got {
		_, ok := want[k]
		assert.True(t, ok, "%s is not in a new database", k)
	}

	meta := metaRows(t, db)
	assert.Equal(t, store.BackfillDone, meta["bodies_move"])
	assert.Equal(t, store.BackfillDone, meta["bodies_zstd"])
	assert.Equal(t, store.BackfillPending, meta[store.SimpleLoginAuthBackfill])
	for k := range meta {
		assert.False(t, strings.HasPrefix(k, "fork.bodies"), "fork key %s left", k)
		assert.NotContains(t, []string{"bodies_move_cursor", "bodies_zstd_cursor", "bodies_zstd_end"}, k)
	}

	rows, err := db.Query(t.Context(), `SELECT id, `+store.BodyTextSQL("m")+`, `+store.BodyHTMLSQL("m")+`, typeof(`+store.BodyHTMLSQL("m")+`) FROM messages m ORDER BY id`)
	require.NoError(t, err)
	require.Len(t, rows.Values, 3)
	assert.Equal(t, "quarterly figures zebrafish", store.BodyString(rows.Values[0][1]))
	assert.Equal(t, bridgeHTML, store.BodyString(rows.Values[0][2]), "the fork's zstd frame reads back")
	assert.Equal(t, "blob", store.Str(rows.Values[0][3]))
	assert.Equal(t, "<p>hi</p>", store.BodyString(rows.Values[1][2]))
	rows, err = db.Query(t.Context(), `SELECT rowid FROM messages_fts WHERE messages_fts MATCH 'zebrafish'`)
	require.NoError(t, err)
	require.Len(t, rows.Values, 1, "full-text search finds a moved body")
	assert.Equal(t, int64(1), store.Int(rows.Values[0][0]))

	for q, want := range map[string]any{
		`SELECT headers FROM drafts WHERE id = 1`:                                            `[{"Name":"X-A","Value":"1"}]`,
		`SELECT identity_id FROM drafts WHERE id = 1`:                                        int64(1),
		`SELECT group_cc FROM drafts WHERE id = 1`:                                           "team@example.com",
		`SELECT mailbox FROM identities WHERE id = 1`:                                        "only",
		`SELECT last_reply_at FROM simplelogin_aliases WHERE id = 7`:                         int64(42),
		`SELECT at FROM simplelogin_sent`:                                                    int64(99),
		`SELECT auth_failed FROM simplelogin_mail WHERE message_id = 3`:                      int64(0),
		`SELECT key_fpr FROM account_openpgp WHERE account_id = 1`:                           "ABCD",
		`SELECT token FROM server_drafts WHERE draft_id = 1`:                                 "tok",
		`SELECT server_drafts FROM accounts WHERE id = 1`:                                    int64(1),
		`SELECT count(*) FROM messages WHERE body_text IS NOT NULL OR body_html IS NOT NULL`: int64(0),
	} {
		rows, err := db.Query(t.Context(), q)
		require.NoError(t, err, q)
		require.Len(t, rows.Values, 1, q)
		switch w := want.(type) {
		case string:
			assert.Equal(t, w, store.Str(rows.Values[0][0]), q)
		default:
			assert.Equal(t, w, store.Int(rows.Values[0][0]), q)
		}
	}

	// A body written after the bridge goes through upstream's triggers.
	_, err = db.Execute(t.Context(), `INSERT INTO messages(id, account_id, subject, body_text, body_html) VALUES (4, 1, 'New', 'okapi', ?)`, bridgeHTML)
	require.NoError(t, err)
	rows, err = db.Query(t.Context(), `SELECT (SELECT count(*) FROM message_bodies WHERE message_id = 4), (SELECT count(*) FROM message_bodies_plain WHERE message_id = 4),
		(SELECT count(*) FROM messages_fts WHERE messages_fts MATCH 'okapi')`)
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 1, 1}, []int64{store.Int(rows.Values[0][0]), store.Int(rows.Values[0][1]), store.Int(rows.Values[0][2])})
	_, err = db.Execute(t.Context(), `DELETE FROM messages WHERE id = 4`)
	require.NoError(t, err)
	shape, before := schemaShape(t, db), metaRows(t, db)
	require.NoError(t, db.Close())

	db, err = store.Open(t.Context(), path)
	require.NoError(t, err, "a second open")
	defer db.Close()
	assert.Equal(t, shape, schemaShape(t, db), "a second open changes no schema")
	assert.Equal(t, before, metaRows(t, db), "nor meta")
}

// A database whose rewrites had not finished: upstream's backfills go on
// with what is left, the compression from where the fork's stopped.
func TestForkBridgeUnfinished(t *testing.T) {
	path := filepath.Join(t.TempDir(), "godwit.db")
	forkV88(t, path, "moving", "moving")
	db, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	defer db.Close()
	meta := metaRows(t, db)
	assert.Equal(t, store.BackfillPending, meta["bodies_move"])
	assert.Equal(t, store.BackfillPending, meta["bodies_zstd"])
	assert.Equal(t, "2", meta["bodies_zstd_cursor"])
	assert.Equal(t, "3", meta["bodies_zstd_end"])
	for k := range meta {
		assert.False(t, strings.HasPrefix(k, "fork.bodies"), "fork key %s left", k)
	}
	for _, b := range store.Backfills {
		for range 100 {
			res, err := b.Step(t.Context(), db, store.Batch{Rows: 64, Bytes: 1 << 20})
			require.NoError(t, err)
			if !res.More {
				break
			}
		}
	}
	meta = metaRows(t, db)
	assert.Equal(t, store.BackfillDone, meta["bodies_move"])
	assert.Equal(t, store.BackfillDone, meta["bodies_zstd"])
	rows, err := db.Query(t.Context(), `SELECT `+store.BodyHTMLSQL("m")+` FROM messages m WHERE id = 1`)
	require.NoError(t, err)
	assert.Equal(t, bridgeHTML, store.BodyString(rows.Values[0][0]))
}
