package store_test

import (
	"context"
	"crypto/sha3"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// body is a message's two body columns: nil (NULL) or a string.
type body [2]any

// bodiesMigration is the index in store.Migrations of the migration that
// makes message_bodies.
func bodiesMigration(t *testing.T) int {
	t.Helper()
	i := slices.IndexFunc(store.Migrations, func(m []string) bool {
		return strings.Contains(strings.Join(m, "\n"), "CREATE TABLE message_bodies")
	})
	require.Positive(t, i)
	return i
}

// beforeBodies opens path with the migrations before message_bodies only:
// the schema of a database that holds its bodies inline.
func beforeBodies(t *testing.T, path string) *store.DB {
	t.Helper()
	all := store.Migrations
	store.Migrations = all[:bodiesMigration(t)]
	defer func() { store.Migrations = all }()
	db, err := store.Open(ctx, path)
	require.NoError(t, err)
	return db
}

// inlineDB is a database from before message_bodies, every body inline. It
// holds n messages with every body shape: none, an empty text, text only,
// HTML only, both, and large ones.
func inlineDB(t *testing.T, n int) (string, map[int64]body) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "godwit.db")
	db := beforeBodies(t, path)
	defer db.Close()
	exec(t, db, "INSERT INTO accounts(id, email) VALUES (1, 'a@b.c')")
	r := rand.New(rand.NewPCG(7, 53))
	words := []string{"alpha", "bravo", "charlie", "delta", "écho", "фокстрот", "高尔夫", "hotel"}
	text := func(size int) string {
		var b strings.Builder
		for b.Len() < size {
			b.WriteString(words[r.IntN(len(words))])
			b.WriteByte(' ')
		}
		return b.String()
	}
	want := map[int64]body{}
	for i := range n {
		var b body
		switch i % 7 {
		case 0: // no body
		case 1:
			b[0] = ""
		case 2:
			b[0] = text(200 + r.IntN(4000))
		case 3:
			b[1] = "<p>" + text(500+r.IntN(9000)) + "</p>"
		case 4, 5:
			b[0], b[1] = text(100+r.IntN(3000)), "<div>"+text(1000+r.IntN(30000))+"</div>"
		case 6:
			b[0], b[1] = text(150_000), "<p>"+text(400_000)+"</p>"
		}
		res, err := db.Execute(ctx, "INSERT INTO messages(account_id, subject, from_addr, body_text, body_html) VALUES (1, ?, ?, ?, ?)",
			fmt.Sprintf("subject %d %s", i, words[i%len(words)]), fmt.Sprintf("sender%d@example.com", i), b[0], b[1])
		require.NoError(t, err)
		want[res.LastInsertID] = b
	}
	return path, want
}

func exec(t *testing.T, db *store.DB, sql string, args ...any) {
	t.Helper()
	_, err := db.Execute(ctx, sql, args...)
	require.NoError(t, err, sql)
}

func openPath(t *testing.T, path string) *store.DB {
	t.Helper()
	db, err := store.Open(ctx, path)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

// moveStep is the body move's backfill step.
func moveStep(t *testing.T) func(context.Context, *store.DB, store.Batch) (store.BatchResult, error) {
	t.Helper()
	for _, b := range store.Backfills {
		if b.Name == "bodies_move" {
			return b.Step
		}
	}
	t.Fatal("no bodies_move backfill")
	return nil
}

// readBodies is every message's body as the readers see it.
func readBodies(t *testing.T, db *store.DB) map[int64]body {
	t.Helper()
	rows, err := db.Query(ctx, "SELECT id, "+store.BodyTextSQL("m")+", "+store.BodyHTMLSQL("m")+" FROM messages m")
	require.NoError(t, err)
	out := map[int64]body{}
	for _, r := range rows.Values {
		out[store.Int(r[0])] = body{r[1], r[2]}
	}
	return out
}

func countOf(t *testing.T, db *store.DB, sql string) int64 {
	t.Helper()
	rows, err := db.Query(ctx, sql)
	require.NoError(t, err, sql)
	return store.Int(rows.Values[0][0])
}

const inlineCount = "SELECT count(*) FROM messages WHERE body_text IS NOT NULL OR body_html IS NOT NULL"

// onePlace checks that no message holds a body both inline and in
// message_bodies, and that every body reads as want.
func onePlace(t *testing.T, db *store.DB, want map[int64]body) {
	t.Helper()
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM messages m JOIN message_bodies b ON b.message_id = m.id WHERE m.body_text IS NOT NULL OR m.body_html IS NOT NULL"), "a body in both places")
	assert.Equal(t, want, readBodies(t, db), "a body lost or changed")
}

// ftsHash is a SHA3 of the full-text index's shadow tables: its content
// copy and its index, byte for byte.
func ftsHash(t *testing.T, db *store.DB) string {
	t.Helper()
	h := sha3.New256()
	for _, tb := range []string{"messages_fts_data", "messages_fts_idx", "messages_fts_content", "messages_fts_docsize", "messages_fts_config"} {
		rows, err := db.Query(ctx, "SELECT * FROM "+tb+" ORDER BY 1, 2")
		require.NoError(t, err)
		fmt.Fprintf(h, "%s %d\n", tb, len(rows.Values))
		for _, r := range rows.Values {
			for _, v := range r {
				fmt.Fprintf(h, "%T:%v\x00", v, v)
			}
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func ftsIntact(t *testing.T, db *store.DB) {
	t.Helper()
	_, err := db.Execute(ctx, "INSERT INTO messages_fts(messages_fts) VALUES ('integrity-check')")
	require.NoError(t, err, "FTS integrity-check")
	rows, err := db.Query(ctx, "PRAGMA quick_check")
	require.NoError(t, err)
	require.Equal(t, "ok", store.Str(rows.Values[0][0]))
}

func moveState(t *testing.T, db *store.DB) string {
	t.Helper()
	s, err := db.BackfillState(ctx, "bodies_move")
	require.NoError(t, err)
	return s
}

func withBody(want map[int64]body) int64 {
	n := int64(0)
	for _, b := range want {
		if b[0] != nil || b[1] != nil {
			n++
		}
	}
	return n
}

// A database with its bodies inline: the migration makes the table and
// triggers and touches no body; batches then move bodies with every body
// in one place after each; a stop after some batches loses nothing and the
// next open goes on; at the end no body is inline, every body reads as
// before, and the full-text index is byte for byte the same.
func TestBodiesMoveResumes(t *testing.T) {
	path, want := inlineDB(t, 63)
	before := func() string {
		db := beforeBodies(t, path)
		defer db.Close()
		ftsIntact(t, db)
		return ftsHash(t, db)
	}()
	step := moveStep(t)

	db := openPath(t, path)
	assert.Equal(t, store.BackfillPending, moveState(t, db))
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM message_bodies"), "the migration moves nothing")
	assert.Equal(t, before, ftsHash(t, db), "the migration does not touch the full-text index")
	onePlace(t, db, want)
	for range 3 {
		res, err := step(ctx, db, store.Batch{Rows: 5, Bytes: 64 << 10})
		require.NoError(t, err)
		require.True(t, res.More)
		assert.Positive(t, res.Rows)
		onePlace(t, db, want)
	}
	assert.Positive(t, countOf(t, db, inlineCount), "the move stopped half way")
	require.NoError(t, db.Close())

	db = openPath(t, path) // the next start
	assert.Equal(t, store.BackfillPending, moveState(t, db))
	onePlace(t, db, want)
	batches := 0
	for {
		res, err := step(ctx, db, store.Batch{Rows: 9, Bytes: 256 << 10})
		require.NoError(t, err)
		onePlace(t, db, want)
		if !res.More {
			break
		}
		batches++
		require.Less(t, batches, 200)
	}
	assert.Equal(t, store.BackfillDone, moveState(t, db))
	assert.Zero(t, countOf(t, db, inlineCount))
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM meta WHERE key = 'bodies_move_cursor'"), "the cursor goes when done")
	assert.Equal(t, withBody(want), countOf(t, db, "SELECT count(*) FROM message_bodies"))
	assert.Equal(t, before, ftsHash(t, db), "the move does not touch the full-text index")
	ftsIntact(t, db)
	res, err := step(ctx, db, store.Batch{Rows: 9, Bytes: 1 << 20})
	require.NoError(t, err)
	assert.False(t, res.More, "done stays done")
}

// A new database has nothing to move: the migration marks the move done,
// so no backfill starts.
func TestBodiesNewDatabase(t *testing.T) {
	db := open(t)
	assert.Equal(t, store.BackfillDone, moveState(t, db))
	res, err := moveStep(t)(ctx, db, store.Batch{Rows: 10, Bytes: 1 << 20})
	require.NoError(t, err)
	assert.False(t, res.More)
}

// One large body is moved alone: the byte bound never stops a batch
// before its first row.
func TestBodiesBatchBytes(t *testing.T) {
	path, want := inlineDB(t, 7)
	db := openPath(t, path)
	step := moveStep(t)
	for {
		res, err := step(ctx, db, store.Batch{Rows: 50, Bytes: 1})
		require.NoError(t, err)
		if !res.More {
			break
		}
		assert.LessOrEqual(t, res.Rows, 1)
	}
	onePlace(t, db, want)
}

// A batch interrupted at any point (its context ends) commits all of its
// rows or none of them.
func TestBodiesMoveCancelled(t *testing.T) {
	path, want := inlineDB(t, 70)
	db := openPath(t, path)
	step := moveStep(t)
	interrupted := 0
	for i := 0; ; i++ {
		c, cancel := context.WithTimeout(ctx, time.Duration(i%12)*150*time.Microsecond)
		res, err := step(c, db, store.Batch{Rows: 6, Bytes: 4 << 20})
		cancel()
		onePlace(t, db, want)
		if err != nil {
			interrupted++
			continue
		}
		if !res.More {
			break
		}
		require.Less(t, i, 2000)
	}
	assert.Positive(t, interrupted, "some batches were interrupted")
	assert.Equal(t, store.BackfillDone, moveState(t, db))
	ftsIntact(t, db)
}

// A writer that still stores bodies inline (an older code path, tests)
// ends with them in message_bodies, the index right, and a column it
// leaves out keeps its value. A body stored after its message is indexed
// too, and the sync writers' path (the body first) writes the index row
// once.
func TestBodiesSafetyTriggers(t *testing.T) {
	db := open(t)
	match := func(q string) int64 {
		return countOf(t, db, "SELECT count(*) FROM messages_fts WHERE messages_fts MATCH '"+q+"'")
	}
	exec(t, db, "INSERT INTO accounts(id, email) VALUES (1, 'a@b.c')")
	exec(t, db, "INSERT INTO messages(id, account_id, subject, from_addr, body_text, body_html) VALUES (1, 1, 'hello', 'x@y.z', 'alpha content', '<p>alpha</p>')")
	onePlace(t, db, map[int64]body{1: {"alpha content", "<p>alpha</p>"}})
	assert.Equal(t, int64(1), match("alpha"))

	exec(t, db, "UPDATE messages SET body_html = '<p>beta</p>' WHERE id = 1")
	onePlace(t, db, map[int64]body{1: {"alpha content", "<p>beta</p>"}})
	assert.Equal(t, int64(1), match("alpha"), "an HTML change keeps the text indexed")

	exec(t, db, "UPDATE messages SET body_text = 'bravo content' WHERE id = 1")
	onePlace(t, db, map[int64]body{1: {"bravo content", "<p>beta</p>"}})
	assert.Equal(t, int64(1), match("bravo"))
	assert.Zero(t, match("alpha"))

	exec(t, db, "UPDATE messages SET subject = 'renamed' WHERE id = 1")
	assert.Equal(t, int64(1), match("bravo"), "a subject change keeps the body")
	assert.Equal(t, int64(1), match("renamed"))

	_, err := db.Transaction(ctx, []sqlite.Statement{
		{SQL: "INSERT INTO messages(id, account_id, subject, from_addr) VALUES (2, 1, 'sync', 's@y.z')"},
		{SQL: "INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (last_insert_rowid(), 'charlie text', NULL)"},
	})
	require.NoError(t, err)
	onePlace(t, db, map[int64]body{1: {"bravo content", "<p>beta</p>"}, 2: {"charlie text", nil}})
	assert.Equal(t, int64(1), match("charlie"), "a body stored after its message is indexed")

	exec(t, db, "UPDATE message_bodies SET body_text = 'delta text' WHERE message_id = 2")
	assert.Equal(t, int64(1), match("delta"))
	assert.Zero(t, match("charlie"))
	ftsIntact(t, db)

	// The sync writers' path: the body first, then its message at the id
	// SQLite would give it; the index row is written once, with the body.
	exec(t, db, "INSERT INTO messages(id, account_id, subject, from_addr) VALUES (9, 1, 'gone', 'g@y.z')")
	exec(t, db, "DELETE FROM messages WHERE id = 9") // AUTOINCREMENT: 9 is not given again
	res, err := db.Transaction(ctx, []sqlite.Statement{
		{SQL: store.InsertBodyFirst, Args: []any{"echo text", "<p>echo</p>"}},
		{SQL: "INSERT INTO threads(account_id, subject, last_date) VALUES (1, 'x', 0)"},
		{SQL: "INSERT INTO messages(id, account_id, thread_id, subject, from_addr) VALUES (" + store.NewMessageID + ", 1, last_insert_rowid(), 'first', 'f@y.z')"},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(10), res[0].LastInsertID)
	assert.Equal(t, int64(10), res[2].LastInsertID, "the message takes its body's id")
	assert.Equal(t, res[1].LastInsertID, countOf(t, db, "SELECT thread_id FROM messages WHERE id = 10"), "the thread insert after the body is still last_insert_rowid()")
	onePlace(t, db, map[int64]body{1: {"bravo content", "<p>beta</p>"}, 2: {"delta text", nil}, 10: {"echo text", "<p>echo</p>"}})
	assert.Equal(t, int64(1), match("echo AND first"), "indexed with its body")
	ftsIntact(t, db)

	exec(t, db, "DELETE FROM messages WHERE id = 1")
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM message_bodies WHERE message_id = 1"), "the body goes with its message")
	assert.Zero(t, match("bravo"))
	ftsIntact(t, db)
}

// No batch reads more than moveSpan ids of messages: ids with a gap far
// larger than that move, and the move steps through the gaps in short
// reads. The cursor never passes a row that holds a body inline.
func TestBodiesMoveSpans(t *testing.T) {
	path, want := inlineDB(t, 21)
	db := beforeBodies(t, path)
	for _, id := range []int64{50_000, 50_001, 120_000} {
		exec(t, db, "INSERT INTO messages(id, account_id, subject, from_addr, body_text) VALUES (?, 1, 's', 'x@y.z', ?)", id, fmt.Sprint("far ", id))
		want[id] = body{fmt.Sprint("far ", id), nil}
	}
	require.NoError(t, db.Close())
	db = openPath(t, path)
	step := moveStep(t)
	batches, empty := 0, 0
	for {
		res, err := step(ctx, db, store.Batch{Rows: 4, Bytes: 1 << 20})
		require.NoError(t, err)
		onePlace(t, db, want)
		if !res.More {
			break
		}
		batches++
		if res.Rows == 0 {
			empty++
		}
		require.Less(t, batches, 500)
	}
	assert.Equal(t, store.BackfillDone, moveState(t, db))
	assert.Zero(t, countOf(t, db, inlineCount))
	// 120,000 ids in steps of 4,096: about 30 steps.
	assert.Greater(t, empty, 20, "the move steps through the gaps")
	ftsIntact(t, db)
}

// The cost of each write path per message, in time and WAL bytes: the
// inline insert from before message_bodies, the sync writers' (body
// first), the message before its body, and the safety triggers.
// GODWIT_BODY_WRITECOST=1 runs it; it only reports.
func TestBodyWriteCost(t *testing.T) {
	if os.Getenv("GODWIT_BODY_WRITECOST") == "" {
		t.Skip("GODWIT_BODY_WRITECOST=1 measures the write paths")
	}
	store.SetTestingForTest(t, false) // synchronous = NORMAL, as the app
	html := "<p>" + strings.Repeat("lorem ipsum dolor sit amet ", 1500) + "</p>"
	text := strings.Repeat("lorem ipsum dolor sit amet ", 150)
	const n = 1500
	for _, path := range []string{"inline", "first", "direct", "safety"} {
		dir := t.TempDir()
		var db *store.DB
		if path == "inline" {
			db = beforeBodies(t, filepath.Join(dir, "godwit.db"))
		} else {
			var err error
			db, err = store.Open(ctx, filepath.Join(dir, "godwit.db"))
			require.NoError(t, err)
		}
		exec(t, db, "INSERT INTO accounts(id, email) VALUES (1, 'a@b.c')")
		// GODWIT_BODY_WRITECOST_PREFILL=n: n messages first, so the
		// full-text index and the tables have a real size
		prefill, _ := strconv.Atoi(os.Getenv("GODWIT_BODY_WRITECOST_PREFILL"))
		for i := 0; i < prefill; i += 500 {
			var stmts []sqlite.Statement
			for j := i; j < min(prefill, i+500); j++ {
				stmts = append(stmts, sqlite.Statement{SQL: "INSERT INTO messages(account_id, subject, from_addr, body_text, body_html) VALUES (1, ?, 'x@y.z', ?, ?)",
					Args: []any{fmt.Sprint("p", j), fmt.Sprint(j, " ", text), html}})
			}
			_, err := db.Transaction(ctx, stmts)
			require.NoError(t, err)
		}
		_, err := db.Query(ctx, "PRAGMA wal_autocheckpoint = 0")
		require.NoError(t, err)
		_, err = db.Query(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
		require.NoError(t, err)
		start := time.Now()
		for i := range n {
			var stmts []sqlite.Statement
			switch path {
			case "first": // the sync writers': the body, then its message
				stmts = []sqlite.Statement{
					{SQL: store.InsertBodyFirst, Args: []any{text, html}},
					{SQL: "INSERT INTO messages(id, account_id, subject, from_addr) VALUES (" + store.NewMessageID + ", 1, ?, 'x@y.z')", Args: []any{fmt.Sprint("s", i)}},
				}
			case "direct": // the message, then its body: two writes of the index row
				stmts = []sqlite.Statement{
					{SQL: "INSERT INTO messages(account_id, subject, from_addr) VALUES (1, ?, 'x@y.z')", Args: []any{fmt.Sprint("s", i)}},
					{SQL: "INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (last_insert_rowid(), ?, ?)", Args: []any{text, html}},
				}
			default:
				stmts = []sqlite.Statement{{SQL: "INSERT INTO messages(account_id, subject, from_addr, body_text, body_html) VALUES (1, ?, 'x@y.z', ?, ?)", Args: []any{fmt.Sprint("s", i), text, html}}}
			}
			_, err := db.Transaction(ctx, stmts)
			require.NoError(t, err)
		}
		took := time.Since(start)
		wal := int64(-1024 * n) // -1 KB: no WAL file (a checkpoint ran)
		if fi, err := os.Stat(filepath.Join(dir, "godwit.db-wal")); err == nil {
			wal = fi.Size()
		}
		t.Logf("%s path: %.2f ms and %.1f KB of WAL per message (%d messages, body %d KB)", path,
			float64(took.Microseconds())/1000/n, float64(wal)/1024/n, n, (len(text)+len(html))/1024)
		require.NoError(t, db.Close())
	}
}

// Bodies are read through message_bodies (ADR 0055), so a migration that
// reads or rebuilds from messages.body_text or body_html would see NULL
// for moved mail. These are the statements that name the columns today:
// the first migration's and the one that made message_bodies. A new one
// fails here: read the body through message_bodies, then add it. A
// statement on message_bodies alone is fine.
func TestMigrationsNameBodyColumns(t *testing.T) {
	known := []string{
		"0: CREATE TABLE messages (",
		"0: CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN",
		"0: CREATE TRIGGER messages_au AFTER UPDATE OF subject, from_addr, body_text ON messages BEGIN",
		"0: CREATE TABLE drafts (",
	}
	bodies := bodiesMigration(t)
	re := regexp.MustCompile(`\bbody_(text|html)\b`)
	messages := regexp.MustCompile(`\bmessages\b`) // not message_bodies
	var got []string
	for i, m := range store.Migrations {
		if i == bodies {
			continue
		}
		for _, st := range m {
			if re.MatchString(st) && messages.MatchString(st) {
				first, _, _ := strings.Cut(strings.TrimSpace(st), "\n")
				got = append(got, fmt.Sprintf("%d: %s", i, strings.TrimSpace(first)))
			}
		}
	}
	assert.Equal(t, known, got, "a migration names messages' body columns: read bodies through message_bodies")
}

// A database from before both the count and scan indexes and
// message_bodies, its bodies inline, takes both migrations in one open, in
// that order (the indexes shipped first, so a database may hold them
// already), and a second open runs neither again. The move then finds the
// indexes in place and the bodies as they were.
func TestBodiesMigrationAfterIndexes(t *testing.T) {
	all := store.Migrations
	indexes := slices.IndexFunc(all, func(m []string) bool { return strings.Contains(strings.Join(m, "\n"), "CREATE INDEX messages_unseen") })
	require.Positive(t, indexes)
	require.Equal(t, indexes+1, bodiesMigration(t), "the bodies migration comes right after the indexes")

	path := filepath.Join(t.TempDir(), "godwit.db")
	store.Migrations = all[:indexes]
	db, err := store.Open(ctx, path)
	store.Migrations = all
	require.NoError(t, err)
	exec(t, db, "INSERT INTO accounts(id, email) VALUES (1, 'a@b.c')")
	exec(t, db, `INSERT INTO messages(id, account_id, subject, from_addr, flags, body_text, body_html) VALUES
		(1, 1, 's', 'a@x', '', 'alpha text', '<p>alpha</p>'), (2, 1, 's', 'b@x', '\Flagged', NULL, '<p>bravo</p>')`)
	require.NoError(t, db.Close())

	version := func(db *store.DB) int64 { return countOf(t, db, "PRAGMA user_version") }
	want := map[int64]body{1: {"alpha text", "<p>alpha</p>"}, 2: {nil, "<p>bravo</p>"}}
	db = openPath(t, path)
	assert.Equal(t, int64(len(all)), version(db))
	assert.Equal(t, int64(6), countOf(t, db, `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name IN
		('messages_unseen', 'messages_flagged', 'threads_last_date', 'messages_from', 'messages_from_list', 'signature_images_cid')`))
	assert.Equal(t, store.BackfillPending, moveState(t, db))
	assert.Equal(t, int64(2), countOf(t, db, inlineCount), "the migration moves no body")
	assert.Equal(t, want, readBodies(t, db))
	require.NoError(t, db.Close())

	db = openPath(t, path)
	assert.Equal(t, int64(len(all)), version(db), "a second open runs nothing")
	for {
		res, err := moveStep(t)(ctx, db, store.Batch{Rows: 1, Bytes: 1 << 20})
		require.NoError(t, err)
		if !res.More {
			break
		}
	}
	assert.Equal(t, store.BackfillDone, moveState(t, db))
	assert.Zero(t, countOf(t, db, inlineCount))
	onePlace(t, db, want)
	assert.Equal(t, int64(1), countOf(t, db, `SELECT count(*) FROM messages INDEXED BY messages_flagged WHERE instr(flags, '\Flagged') > 0`))
	ftsIntact(t, db)
}
