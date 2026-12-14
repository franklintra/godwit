package store_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/store"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// message_bodies.body_html is compressed with zstd (the bodies_zstd
// backfill, ADR 0056). These tests require every body to read the same
// through store.BodyString before, during and after it.

type stepFunc = func(context.Context, *store.DB, store.Batch) (store.BatchResult, error)

// zstdStep is the compression's backfill step.
func zstdStep(t *testing.T) stepFunc {
	t.Helper()
	for _, b := range store.Backfills {
		if b.Name == "bodies_zstd" {
			return b.Step
		}
	}
	t.Fatal("no bodies_zstd backfill")
	return nil
}

// helperBodies is every message's body as the readers see it: the SQL
// helper's value through store.BodyString (NULL stays nil).
func helperBodies(t *testing.T, db *store.DB) map[int64]body {
	t.Helper()
	rows, err := db.Query(ctx, "SELECT id, "+store.BodyTextSQL("m")+", "+store.BodyHTMLSQL("m")+" FROM messages m")
	require.NoError(t, err)
	out := map[int64]body{}
	for _, r := range rows.Values {
		var b body
		for i, v := range r[1:] {
			if v != nil {
				b[i] = store.BodyString(v)
			}
		}
		out[store.Int(r[0])] = b
	}
	return out
}

func zstdState(t *testing.T, db *store.DB) string {
	t.Helper()
	s, err := db.BackfillState(ctx, "bodies_zstd")
	require.NoError(t, err)
	return s
}

// runSteps runs step's batches to the end, calling each after every one.
func runSteps(t *testing.T, db *store.DB, step stepFunc, b store.Batch, each func()) int {
	t.Helper()
	batches := 0
	for {
		res, err := step(ctx, db, b)
		require.NoError(t, err)
		if each != nil {
			each()
		}
		if !res.More {
			return batches
		}
		batches++
		require.Less(t, batches, 100_000)
	}
}

// movedDB is inlineDB with its bodies moved to message_bodies, not yet
// compressed.
func movedDB(t *testing.T, n int) (string, map[int64]body) {
	t.Helper()
	path, want := inlineDB(t, n)
	db := openPath(t, path)
	runSteps(t, db, moveStep(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	require.Equal(t, store.BackfillDone, moveState(t, db))
	require.NoError(t, db.Close())
	return path, want
}

// countArgs is countOf with arguments.
func countArgs(t *testing.T, db *store.DB, sql string, args ...any) int64 {
	t.Helper()
	rows, err := db.Query(ctx, sql, args...)
	require.NoError(t, err, sql)
	return store.Int(rows.Values[0][0])
}

func blobs(t *testing.T, db *store.DB) int64 {
	return countOf(t, db, "SELECT count(*) FROM message_bodies WHERE typeof(body_html) = 'blob'")
}

// Every body of every shape reads byte for byte the same through the
// helper after each batch; HTML bodies become zstd frames, small ones
// and body_text stay TEXT; the full-text index does not change.
func TestBodiesZstdSameBytes(t *testing.T) {
	path, want := movedDB(t, 70)
	db := openPath(t, path)
	fts := ftsHash(t, db)
	assert.Equal(t, store.BackfillPending, zstdState(t, db), "the migration marks it pending")
	assert.Zero(t, blobs(t, db), "the move compresses nothing")
	require.Equal(t, want, helperBodies(t, db))
	runSteps(t, db, zstdStep(t), store.Batch{Rows: 3, Bytes: 64 << 10}, func() {
		require.Equal(t, want, helperBodies(t, db))
	})
	assert.Equal(t, store.BackfillDone, zstdState(t, db))
	html := int64(0)
	for _, b := range want {
		if s, ok := b[1].(string); ok && len(s) >= 128 {
			html++
		}
	}
	assert.Equal(t, html, blobs(t, db), "every HTML body worth it is compressed")
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM message_bodies WHERE typeof(body_html) = 'blob' AND substr(body_html, 1, 4) <> x'28B52FFD'"))
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM message_bodies WHERE typeof(body_text) = 'blob'"), "body_text stays TEXT")
	plainSize := int64(0)
	for _, b := range want {
		if s, ok := b[1].(string); ok && len(s) >= 128 {
			plainSize += int64(len(s))
		}
	}
	assert.Less(t, 3*countOf(t, db, "SELECT sum(length(body_html)) FROM message_bodies WHERE typeof(body_html) = 'blob'"), plainSize,
		"the frames are less than a third of the HTML")
	assert.Equal(t, fts, ftsHash(t, db), "the full-text index does not change")
	ftsIntact(t, db)
	require.NoError(t, db.Close())

	db = openPath(t, path)
	assert.Equal(t, store.BackfillDone, zstdState(t, db), "done stays done")
	assert.Equal(t, want, helperBodies(t, db))
}

// A batch interrupted at any point (its context ends) writes all of its
// rows or none, and every body reads the same after it.
func TestBodiesZstdCancelled(t *testing.T) {
	path, want := movedDB(t, 70)
	db := openPath(t, path)
	step := zstdStep(t)
	interrupted, done := 0, 0
	start := time.Now()
	for i := 0; ; i++ {
		// Every other batch has a short deadline that ends it at some point
		// (or not at all); the others run to their end, so the rewrite moves.
		c, cancel := context.WithCancel(ctx)
		if i%2 == 0 {
			c, cancel = context.WithTimeout(ctx, time.Duration(i/2%10)*300*time.Microsecond)
		}
		res, err := step(c, db, store.Batch{Rows: 8, Bytes: 4 << 20})
		cancel()
		if i%200 == 0 {
			t.Logf("batch %d: %d done, %d interrupted, %s", i, done, interrupted, time.Since(start).Round(time.Millisecond))
		}
		require.Equal(t, want, helperBodies(t, db))
		if err != nil {
			interrupted++
			continue
		}
		done++
		if !res.More {
			break
		}
		require.Less(t, done, 5000)
		require.Less(t, i, 50_000)
	}
	assert.Positive(t, interrupted, "some batches were interrupted")
	assert.Equal(t, store.BackfillDone, zstdState(t, db))
	assert.Positive(t, blobs(t, db))
	ftsIntact(t, db)
}

// A body that changes between a batch's read and its write is kept: the
// batch writes each row only if it still holds what it read, and the id
// stays queued (its seq moved), so the next batch compresses the newer
// body.
func TestBodiesZstdKeepsConcurrentChange(t *testing.T) {
	path, want := movedDB(t, 14)
	db := openPath(t, path)
	var target int64 = -1
	for id, b := range want {
		if s, ok := b[1].(string); ok && len(s) >= 128 && (target < 0 || id < target) {
			target = id
		}
	}
	require.Positive(t, target)
	changed := "<p>" + strings.Repeat("a newer body ", 40) + "</p>"
	once := false
	store.SetBeforeZstdWrite(t, func() {
		if !once {
			once = true
			exec(t, db, "UPDATE message_bodies SET body_html = ? WHERE message_id = ?", changed, target)
		}
	})
	kind := func() string {
		rows, err := db.Query(ctx, "SELECT typeof(body_html) FROM message_bodies WHERE message_id = ?", target)
		require.NoError(t, err)
		return store.Str(rows.Values[0][0])
	}
	res, err := zstdStep(t)(ctx, db, store.Batch{Rows: 50, Bytes: 8 << 20})
	require.NoError(t, err)
	require.True(t, res.More)
	require.True(t, once, "the batch read the queued bodies")
	b := want[target]
	b[1] = changed
	want[target] = b
	assert.Equal(t, want, helperBodies(t, db), "the newer body is kept, the others compressed")
	assert.Equal(t, "text", kind())
	assert.Positive(t, blobs(t, db))
	assert.Equal(t, int64(1), countArgs(t, db, "SELECT count(*) FROM message_bodies_plain WHERE message_id = ?", target), "it stays queued")
	runSteps(t, db, zstdStep(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	assert.Equal(t, "blob", kind(), "the next batch compresses the newer body")
	assert.Equal(t, want, helperBodies(t, db))
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM message_bodies_plain"))
}

// Mail stored after the compression is done stays plain until Reclaim's
// next pass, which compresses it; a restart does not start the backfill
// again.
func TestBodiesZstdLaterPasses(t *testing.T) {
	path, _ := movedDB(t, 21)
	db := openPath(t, path)
	runSteps(t, db, zstdStep(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	require.Equal(t, store.BackfillDone, zstdState(t, db))
	html := "<div>" + strings.Repeat("new mail arrives with a long html body ", 60) + "</div>"
	add := func(id int64) {
		// the sync writers' path: no inline body, then the body row
		exec(t, db, "INSERT INTO messages(id, account_id, subject) VALUES (?, 1, 'later')", id)
		exec(t, db, "INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (?, 'later', ?)", id, html)
	}
	kind := func(id int64) string {
		rows, err := db.Query(ctx, "SELECT typeof(body_html) FROM message_bodies WHERE message_id = ?", id)
		require.NoError(t, err)
		return store.Str(rows.Values[0][0])
	}
	add(1000)
	assert.Equal(t, "text", kind(1000), "writers store plain HTML")
	require.NoError(t, db.Reclaim(ctx))
	assert.Equal(t, "blob", kind(1000), "Reclaim compresses what came in")

	add(1001)
	require.NoError(t, db.Close())
	db = openPath(t, path)
	assert.Equal(t, store.BackfillDone, zstdState(t, db))
	assert.Equal(t, "text", kind(1001))
	require.NoError(t, db.Reclaim(ctx))
	assert.Equal(t, "blob", kind(1001))
	assert.Equal(t, html, store.BodyString(func() any {
		rows, err := db.Query(ctx, "SELECT "+store.BodyHTMLSQL("m")+" FROM messages m WHERE id = 1001")
		require.NoError(t, err)
		return rows.Values[0][0]
	}()))
}

// The compression waits for the body move: it compresses what the move
// wrote, and the move queues every body it moves.
func TestBodiesZstdWaitsForMove(t *testing.T) {
	path, want := inlineDB(t, 21)
	db := openPath(t, path)
	res, err := zstdStep(t)(ctx, db, store.Batch{Rows: 50, Bytes: 8 << 20})
	require.NoError(t, err)
	assert.False(t, res.More, "it waits for the move")
	assert.Equal(t, store.BackfillPending, zstdState(t, db))
	runSteps(t, db, moveStep(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	assert.Positive(t, countOf(t, db, "SELECT count(*) FROM message_bodies_plain"), "the move's writes are queued")
	runSteps(t, db, zstdStep(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	assert.Equal(t, store.BackfillDone, zstdState(t, db))
	assert.Positive(t, blobs(t, db))
	assert.Equal(t, want, helperBodies(t, db))
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM meta WHERE key IN ('bodies_zstd_cursor', 'bodies_zstd_end')"), "the cursor goes when done")
}

// A new database has nothing to compress: the migration marks the
// compression done, and the mail that comes in is queued for Reclaim's
// pass.
func TestBodiesZstdNewDatabase(t *testing.T) {
	db := openPath(t, filepath.Join(t.TempDir(), "godwit.db"))
	assert.Equal(t, store.BackfillDone, zstdState(t, db))
	exec(t, db, "INSERT INTO accounts(id, email) VALUES (1, 'a@b.c')")
	html := "<div>" + strings.Repeat("the first mail of a new database ", 40) + "</div>"
	exec(t, db, "INSERT INTO messages(id, account_id, subject) VALUES (1, 1, 'first')")
	exec(t, db, "INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (1, 'x', ?)", html)
	assert.Equal(t, int64(1), countOf(t, db, "SELECT count(*) FROM message_bodies_plain"))
	require.NoError(t, db.Reclaim(ctx))
	assert.Equal(t, int64(1), blobs(t, db))
	assert.Equal(t, html, helperBodies(t, db)[1][1])
}

// Every plain HTML body written after the compression is queued, whatever its
// id and whichever path wrote it: a later update of an old message's body
// (a body fetched after its headers), an upsert, an inline write that the
// body triggers move, a new message. Small bodies are not. Reclaim
// compresses the queue and empties it.
func TestBodiesZstdQueuesEveryWrite(t *testing.T) {
	path, _ := movedDB(t, 35)
	db := openPath(t, path)
	runSteps(t, db, zstdStep(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	require.Equal(t, store.BackfillDone, zstdState(t, db))
	require.Zero(t, countOf(t, db, "SELECT count(*) FROM message_bodies_plain"))
	html := func(tag string) string {
		return "<div>" + strings.Repeat(tag+" written after the compression, a long html body ", 40) + "</div>"
	}
	ids := func(q string) []int64 {
		rows, err := db.Query(ctx, q)
		require.NoError(t, err)
		var out []int64
		for _, r := range rows.Values {
			out = append(out, store.Int(r[0]))
		}
		return out
	}
	low := ids("SELECT message_id FROM message_bodies ORDER BY message_id LIMIT 3")
	require.Len(t, low, 3)
	want := map[int64]string{}
	exec(t, db, "UPDATE message_bodies SET body_html = ? WHERE message_id = ?", html("update"), low[0])
	want[low[0]] = html("update")
	exec(t, db, "INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (?, 'x', ?) ON CONFLICT(message_id) DO UPDATE SET body_html = excluded.body_html", low[1], html("upsert"))
	want[low[1]] = html("upsert")
	exec(t, db, "UPDATE messages SET body_html = ? WHERE id = ?", html("inline"), low[2])
	want[low[2]] = html("inline")
	newID := countOf(t, db, "SELECT max(id) FROM messages") + 1
	exec(t, db, "INSERT INTO messages(id, account_id, subject) VALUES (?, 1, 'new')", newID)
	exec(t, db, "INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (?, 'y', ?)", newID, html("new"))
	want[newID] = html("new")
	exec(t, db, "UPDATE message_bodies SET body_html = '<p>small</p>' WHERE message_id = (SELECT max(message_id) FROM message_bodies WHERE message_id < ?)", newID)

	assert.Equal(t, int64(len(want)), countOf(t, db, "SELECT count(*) FROM message_bodies_plain"), "each plain write is queued, the small one is not")
	require.NoError(t, db.Reclaim(ctx))
	for id, h := range want {
		rows, err := db.Query(ctx, "SELECT typeof(b.body_html), "+store.BodyHTMLSQL("m")+" FROM messages m JOIN message_bodies b ON b.message_id = m.id WHERE m.id = ?", id)
		require.NoError(t, err)
		require.Len(t, rows.Values, 1)
		assert.Equal(t, "blob", store.Str(rows.Values[0][0]), "message %d", id)
		assert.Equal(t, h, store.BodyString(rows.Values[0][1]), "message %d", id)
	}
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM message_bodies_plain"))
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM messages WHERE body_html IS NOT NULL"), "nothing stays inline")
	ftsIntact(t, db)
}

// The compression only compresses: Reclaim leaves the queue to it while
// it runs, and gives the pages it frees back in paced steps, down to what
// it keeps for reuse.
func TestBodiesZstdReclaims(t *testing.T) {
	path := filepath.Join(t.TempDir(), "godwit.db")
	db := beforeBodies(t, path)
	exec(t, db, "INSERT INTO accounts(id, email) VALUES (1, 'a@b.c')")
	r := rand.New(rand.NewPCG(1, 2))
	words := []string{"table", "cell", "style", "font", "padding", "margin", "color", "div"}
	want := map[int64]string{}
	for i := range 500 {
		var b strings.Builder
		for b.Len() < 200_000 {
			fmt.Fprintf(&b, "<td style=\"%s:%d\">%s</td>", words[r.IntN(len(words))], r.IntN(50), words[r.IntN(len(words))])
		}
		id := int64(i + 1)
		exec(t, db, "INSERT INTO messages(id, account_id, subject, body_text, body_html) VALUES (?, 1, 's', 't', ?)", id, b.String())
		want[id] = b.String()
	}
	require.NoError(t, db.Close())
	db = openPath(t, path)
	pages := func(p string) int64 { return countOf(t, db, "SELECT * FROM pragma_"+p) }
	runSteps(t, db, moveStep(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	require.Equal(t, store.BackfillDone, moveState(t, db))
	require.Equal(t, store.BackfillPending, zstdState(t, db))
	before := pages("page_count")
	step := zstdStep(t)
	for range 10 {
		res, err := step(ctx, db, store.Batch{Rows: 8, Bytes: 8 << 20})
		require.NoError(t, err)
		require.True(t, res.More)
	}
	require.Positive(t, pages("freelist_count"))
	mid := pages("page_count")
	require.NoError(t, db.Reclaim(ctx))
	assert.LessOrEqual(t, pages("page_count"), mid, "Reclaim may give pages back meanwhile")
	assert.Equal(t, store.BackfillPending, zstdState(t, db), "Reclaim leaves the compression to the backfill")
	runSteps(t, db, step, store.Batch{Rows: 40, Bytes: 8 << 20}, nil)
	assert.Equal(t, store.BackfillDone, zstdState(t, db))
	compressed := pages("page_count")
	assert.LessOrEqual(t, compressed, before+before/100, "compressing frees pages, gives none back")
	assert.Greater(t, pages("freelist_count"), before/2)
	start := time.Now()
	require.NoError(t, db.Reclaim(ctx))
	assert.Greater(t, time.Since(start), 30*time.Millisecond, "in paced steps")
	assert.Less(t, pages("page_count"), before*2/3)
	size := pages("page_size")
	assert.LessOrEqual(t, pages("freelist_count")*size, max(int64(16<<20), compressed*size/10)+size,
		"it keeps Reclaim's share for reuse")
	for id, html := range want {
		rows, err := db.Query(ctx, "SELECT "+store.BodyHTMLSQL("m")+" FROM messages m WHERE id = ?", id)
		require.NoError(t, err)
		require.Equal(t, html, store.BodyString(rows.Values[0][0]), "message %d", id)
	}
	rows, err := db.Query(ctx, "PRAGMA quick_check")
	require.NoError(t, err)
	assert.Equal(t, "ok", store.Str(rows.Values[0][0]))
}

// BodyString: NULL, TEXT, a BLOB that is not a frame and a frame that does
// not decode read as their bytes.
func TestBodyString(t *testing.T) {
	assert.Equal(t, "", store.BodyString(nil))
	assert.Equal(t, "<p>x</p>", store.BodyString("<p>x</p>"))
	assert.Equal(t, "raw", store.BodyString([]byte("raw")))
	bad := []byte{0x28, 0xB5, 0x2F, 0xFD, 1, 2, 3}
	assert.Equal(t, string(bad), store.BodyString(bad))
	assert.Equal(t, string(bad), store.BodyString(string(bad)))
	assert.Equal(t, "42", store.BodyString(int64(42)))
	enc, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	html := "<p>" + strings.Repeat("a frame read back ", 30) + "</p>"
	frame := enc.EncodeAll([]byte(html), nil)
	assert.Equal(t, html, store.BodyString(frame))
	assert.Equal(t, html, store.BodyString(string(frame)), "a driver that returns BLOBs as strings")
}

// The sqlite plugin returns a BLOB column as []byte and a TEXT one as
// string: BodyString relies on it to tell a frame from plain HTML.
func TestBodiesZstdColumnTypes(t *testing.T) {
	path, _ := movedDB(t, 14)
	db := openPath(t, path)
	runSteps(t, db, zstdStep(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	rows, err := db.Query(ctx, "SELECT body_html, body_text FROM message_bodies WHERE typeof(body_html) = 'blob' AND typeof(body_text) = 'text' LIMIT 1")
	require.NoError(t, err)
	require.Len(t, rows.Values, 1)
	assert.IsType(t, []byte(nil), rows.Values[0][0])
	assert.IsType(t, "", rows.Values[0][1])
}
