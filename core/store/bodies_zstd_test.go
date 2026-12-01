package store_test

import (
	"context"
	"crypto/sha3"
	"fmt"
	"math/rand/v2"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/store"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fork compresses message_bodies.body_html with zstd
// (fork.bodies_zstd, ADR 0053). These tests require every body to read
// the same through store.BodyString before, during and after it, and
// after its undo.

func zstdRewrite(t *testing.T) store.ForkRewrite {
	r, ok := store.Rewrite("bodies_zstd")
	require.True(t, ok)
	return r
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

// rawHash is a SHA3 of every message_bodies row as stored.
func rawHash(t *testing.T, db *store.DB) string {
	t.Helper()
	rows, err := db.Query(ctx, "SELECT message_id, typeof(body_text), body_text, typeof(body_html), body_html FROM message_bodies ORDER BY message_id")
	require.NoError(t, err)
	h := sha3.New256()
	for _, r := range rows.Values {
		for _, v := range r {
			fmt.Fprintf(h, "%T:%d:%s\x00", v, len(store.Str(v)), store.Str(v))
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func zstdState(t *testing.T, db *store.DB) string {
	t.Helper()
	s, err := db.RewriteState(ctx, "bodies_zstd")
	require.NoError(t, err)
	return s
}

// runRewrite runs r's batches to the end, calling each after every one.
func runRewrite(t *testing.T, db *store.DB, r store.ForkRewrite, b store.Batch, each func()) int {
	t.Helper()
	batches := 0
	for {
		res, err := r.Backfill(ctx, db, b)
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

// movedDB is stockDB with its bodies moved to message_bodies.
func movedDB(t *testing.T, n int) (string, map[int64]body) {
	t.Helper()
	path, want := stockDB(t, n)
	db := openPath(t, path)
	runRewrite(t, db, bodiesRewrite(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	require.Equal(t, store.RewriteDone, state(t, db))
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
	assert.Equal(t, store.RewriteMoving, zstdState(t, db), "Open starts the rewrite")
	assert.Zero(t, blobs(t, db), "Open compresses nothing")
	require.Equal(t, want, helperBodies(t, db))
	runRewrite(t, db, zstdRewrite(t), store.Batch{Rows: 3, Bytes: 64 << 10}, func() {
		require.Equal(t, want, helperBodies(t, db))
	})
	assert.Equal(t, store.RewriteDone, zstdState(t, db))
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
	assert.Equal(t, store.RewriteDone, zstdState(t, db), "an Open of a database that is up to date starts nothing")
	assert.Equal(t, want, helperBodies(t, db))
}

// A batch interrupted at any point (its context ends) writes all of its
// rows or none, and every body reads the same after it.
func TestBodiesZstdCancelled(t *testing.T) {
	path, want := movedDB(t, 70)
	db := openPath(t, path)
	r := zstdRewrite(t)
	interrupted, done := 0, 0
	start := time.Now()
	for i := 0; ; i++ {
		// Every other batch has a short deadline that ends it at some point
		// (or not at all); the others run to their end, so the rewrite moves.
		c, cancel := context.WithCancel(ctx)
		if i%2 == 0 {
			c, cancel = context.WithTimeout(ctx, time.Duration(i/2%10)*300*time.Microsecond)
		}
		res, err := r.Backfill(c, db, store.Batch{Rows: 8, Bytes: 4 << 20})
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
	assert.Equal(t, store.RewriteDone, zstdState(t, db))
	assert.Positive(t, blobs(t, db))
	ftsIntact(t, db)
}

// The child of TestBodiesZstdKilled: it compresses until it is killed.
func TestBodiesZstdKilledChild(t *testing.T) {
	path := os.Getenv("GODWIT_ZSTD_KILL_DB")
	if path == "" {
		t.Skip("run by TestBodiesZstdKilled")
	}
	db, err := store.Open(ctx, path)
	require.NoError(t, err)
	r := zstdRewrite(t)
	for {
		res, err := r.Backfill(ctx, db, store.Batch{Rows: 1, Bytes: 1 << 20})
		require.NoError(t, err)
		if !res.More {
			time.Sleep(time.Hour) // done: wait for the kill
		}
		time.Sleep(time.Millisecond)
	}
}

// A process killed (SIGKILL) in the middle of the compress phase leaves a
// database whose bodies all read as before; the next start goes on.
func TestBodiesZstdKilled(t *testing.T) {
	path, want := movedDB(t, 140)
	kills := 0
	for round := range 3 {
		cmd := osexec.Command(os.Args[0], "-test.run", "^TestBodiesZstdKilledChild$")
		cmd.Env = append(os.Environ(), "GODWIT_ZSTD_KILL_DB="+path)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		require.NoError(t, cmd.Start())
		// Kill once the child has compressed some rows, at a moment that
		// differs from round to round.
		raw, err := sqlite.Open(ctx, path, sqlite.OpenOptions{ReadOnly: true})
		require.NoError(t, err)
		compressed := func() int64 {
			rows, err := raw.Query(ctx, "SELECT count(*) FROM message_bodies WHERE typeof(body_html) = 'blob'")
			if err != nil || len(rows.Values) == 0 {
				return 0
			}
			return store.Int(rows.Values[0][0])
		}
		from, start := compressed(), time.Now()
		for compressed() <= from {
			require.Less(t, time.Since(start), 30*time.Second, "the child compresses nothing")
			time.Sleep(time.Millisecond)
		}
		raw.Close()
		time.Sleep(time.Duration(rand.IntN(20_000)) * time.Microsecond)
		require.NoError(t, syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL))
		_ = cmd.Wait()
		kills++

		db := openPath(t, path)
		ftsIntact(t, db)
		require.Equal(t, want, helperBodies(t, db), "round %d: every body reads as before after the kill", round)
		require.NoError(t, db.Close())
	}
	db := openPath(t, path)
	assert.Equal(t, store.RewriteMoving, zstdState(t, db))
	runRewrite(t, db, zstdRewrite(t), store.Batch{Rows: 16, Bytes: 1 << 20}, nil)
	assert.Equal(t, store.RewriteDone, zstdState(t, db))
	assert.Equal(t, want, helperBodies(t, db))
	assert.Positive(t, blobs(t, db))
	assert.Equal(t, 3, kills)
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
	res, err := zstdRewrite(t).Backfill(ctx, db, store.Batch{Rows: 50, Bytes: 8 << 20})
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
	runRewrite(t, db, zstdRewrite(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	assert.Equal(t, "blob", kind(), "the next batch compresses the newer body")
	assert.Equal(t, want, helperBodies(t, db))
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM message_bodies_plain"))
}

// Mail stored after the rewrite is done stays plain until a later pass:
// Reclaim's, or the next Open's, which starts the rewrite again. The
// body move starting over starts the compression over too.
func TestBodiesZstdLaterPasses(t *testing.T) {
	path, _ := movedDB(t, 21)
	db := openPath(t, path)
	runRewrite(t, db, zstdRewrite(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	require.Equal(t, store.RewriteDone, zstdState(t, db))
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
	assert.Equal(t, store.RewriteMoving, zstdState(t, db), "new plain rows start the rewrite again")
	require.NoError(t, db.Reclaim(ctx)) // the rewrite runs: Reclaim leaves the rows to it
	assert.Equal(t, "text", kind(1001))
	runRewrite(t, db, zstdRewrite(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	assert.Equal(t, "blob", kind(1001))
	assert.Equal(t, html, store.BodyString(func() any {
		rows, err := db.Query(ctx, "SELECT "+store.BodyHTMLSQL("m")+" FROM messages m WHERE id = 1001")
		require.NoError(t, err)
		return rows.Values[0][0]
	}()))

	// The body move starts over (stock Godwit ran without the safety
	// triggers and stored a body inline, for a message below every
	// cursor): the move's write is queued, the compression waits for the
	// move, then compresses it.
	for _, tr := range []string{"messages_body_move", "messages_body_move_au"} {
		exec(t, db, "DROP TRIGGER "+tr)
	}
	low := countOf(t, db, "SELECT min(message_id) FROM message_bodies")
	exec(t, db, "UPDATE messages SET body_html = ? WHERE id = ?", html, low)
	require.NoError(t, db.Close())
	db = openPath(t, path)
	assert.Equal(t, store.RewriteMoving, state(t, db))
	res, err := zstdRewrite(t).Backfill(ctx, db, store.Batch{Rows: 50, Bytes: 8 << 20})
	require.NoError(t, err)
	assert.False(t, res.More, "it waits for the move")
	runRewrite(t, db, bodiesRewrite(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	assert.Equal(t, "text", kind(low), "the move stores it plain")
	assert.Positive(t, countArgs(t, db, "SELECT count(*) FROM message_bodies_plain WHERE message_id = ?", low), "and queues it")
	require.NoError(t, db.Close())
	db = openPath(t, path)
	assert.Equal(t, store.RewriteMoving, zstdState(t, db))
	runRewrite(t, db, zstdRewrite(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	assert.Equal(t, "blob", kind(low))
	assert.Equal(t, store.RewriteDone, zstdState(t, db))
}

// A new database has nothing to compress: its rewrite is done at its
// first Open, and the mail that comes in is queued
// for Reclaim's pass.
func TestBodiesZstdNewDatabase(t *testing.T) {
	db := openPath(t, filepath.Join(t.TempDir(), "godwit.db"))
	assert.Equal(t, store.RewriteDone, zstdState(t, db))
	exec(t, db, "INSERT INTO accounts(id, email) VALUES (1, 'a@b.c')")
	html := "<div>" + strings.Repeat("the first mail of a new database ", 40) + "</div>"
	exec(t, db, "INSERT INTO messages(id, account_id, subject) VALUES (1, 1, 'first')")
	exec(t, db, "INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (1, 'x', ?)", html)
	assert.Equal(t, int64(1), countOf(t, db, "SELECT count(*) FROM message_bodies_plain"))
	require.NoError(t, db.Reclaim(ctx))
	assert.Equal(t, int64(1), blobs(t, db))
	assert.Equal(t, html, helperBodies(t, db)[1][1])
}

// Every plain HTML body written after the rewrite is queued, whatever its
// id and whichever path wrote it: a later update of an old message's body
// (a body fetched after its headers), an upsert, an inline write that the
// safety trigger moves, a new message. Small bodies are not. Reclaim
// compresses the queue and empties it.
func TestBodiesZstdQueuesEveryWrite(t *testing.T) {
	path, _ := movedDB(t, 35)
	db := openPath(t, path)
	runRewrite(t, db, zstdRewrite(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	require.Equal(t, store.RewriteDone, zstdState(t, db))
	require.Zero(t, countOf(t, db, "SELECT count(*) FROM message_bodies_plain"))
	html := func(tag string) string {
		return "<div>" + strings.Repeat(tag+" written after the rewrite, a long html body ", 40) + "</div>"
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

// The rewrite only compresses: the pages it frees stay free while it
// runs, and Reclaim leaves them. Once it is done, Reclaim gives them back
// in paced steps, down to what it keeps for reuse.
func TestBodiesZstdReclaims(t *testing.T) {
	// The mail comes in before the fork compresses (only the body move
	// runs): a new database has nothing to compress, so its rewrite is
	// done at once.
	path := filepath.Join(t.TempDir(), "godwit.db")
	all := store.ForkRewrites
	store.ForkRewrites = all[:1]
	t.Cleanup(func() { store.ForkRewrites = all })
	db := openPath(t, path)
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
		exec(t, db, "INSERT INTO messages(id, account_id, subject) VALUES (?, 1, 's')", id)
		exec(t, db, "INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (?, 't', ?)", id, b.String())
		want[id] = b.String()
	}
	pages := func(p string) int64 { return countOf(t, db, "SELECT * FROM pragma_"+p) }
	runRewrite(t, db, bodiesRewrite(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	require.Equal(t, store.RewriteDone, state(t, db))
	require.NoError(t, db.Close())
	store.ForkRewrites = all
	db = openPath(t, path)
	require.Equal(t, store.RewriteMoving, zstdState(t, db))
	before := pages("page_count")
	zr := zstdRewrite(t)
	for range 10 {
		res, err := zr.Backfill(ctx, db, store.Batch{Rows: 8, Bytes: 8 << 20})
		require.NoError(t, err)
		require.True(t, res.More)
	}
	require.Positive(t, pages("freelist_count"))
	mid := pages("page_count")
	require.NoError(t, db.Reclaim(ctx))
	assert.Equal(t, mid, pages("page_count"), "Reclaim waits for the rewrite")
	runRewrite(t, db, zr, store.Batch{Rows: 40, Bytes: 8 << 20}, nil)
	assert.Equal(t, store.RewriteDone, zstdState(t, db))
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

// The undo puts plain TEXT back, byte for byte what the rows held before
// the compression (SHA3 of the stored rows), and the fork's next Open
// compresses again. fork-undo bodies decompresses before it moves the
// bodies inline: stock Godwit then reads every body as before.
func TestBodiesZstdUndo(t *testing.T) {
	path, want := movedDB(t, 49)
	db := openPath(t, path)
	plain := rawHash(t, db)
	runRewrite(t, db, zstdRewrite(t), store.Batch{Rows: 8, Bytes: 1 << 20}, nil)
	require.Positive(t, blobs(t, db))
	require.NotEqual(t, plain, rawHash(t, db))
	var progress []int
	require.NoError(t, zstdRewrite(t).Undo(ctx, db, func(n int) { progress = append(progress, n) }))
	assert.NotEmpty(t, progress)
	assert.Zero(t, blobs(t, db))
	assert.Equal(t, plain, rawHash(t, db), "the stored rows are as before the compression")
	assert.Equal(t, want, readBodies(t, db), "plain values, no helper needed")
	assert.Empty(t, zstdState(t, db))
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM meta WHERE key LIKE 'fork.bodies_zstd%'"))
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM sqlite_master WHERE name LIKE 'message_bodies_zstd%' OR name = 'message_bodies_plain'"), "no queue, no trigger")
	require.NoError(t, db.Close())

	db = openPath(t, path) // the fork again: the feed queues the plain rows
	assert.Equal(t, store.RewriteMoving, zstdState(t, db))
	assert.Equal(t, countOf(t, db, "SELECT max(message_id) FROM message_bodies"),
		countOf(t, db, "SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'fork.bodies_zstd.end'"))
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM message_bodies_plain"))
	runRewrite(t, db, zstdRewrite(t), store.Batch{Rows: 8, Bytes: 1 << 20}, nil)
	require.Positive(t, blobs(t, db))
	html := int64(0)
	for _, b := range want {
		if s, ok := b[1].(string); ok && len(s) >= 128 {
			html++
		}
	}
	assert.Equal(t, html, blobs(t, db), "the feed saw every row")
	require.NoError(t, bodiesRewrite(t).Undo(ctx, db, nil))
	require.NoError(t, db.Close())

	all := store.ForkRewrites
	store.ForkRewrites = nil // stock Godwit
	db = openPath(t, path)
	store.ForkRewrites = all
	assert.Equal(t, want, inlineBodies(t, db), "stock Godwit reads every body inline, plain")
	assert.False(t, hasTable(t, db, "message_bodies"))
	assert.Zero(t, countOf(t, db, "SELECT count(*) FROM meta WHERE key LIKE 'fork.bodies%'"))
}

// BodyString: NULL, TEXT, a BLOB that is not a frame and a frame that does
// not decode read as before compression existed.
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
	runRewrite(t, db, zstdRewrite(t), store.Batch{Rows: 50, Bytes: 8 << 20}, nil)
	rows, err := db.Query(ctx, "SELECT body_html, body_text FROM message_bodies WHERE typeof(body_html) = 'blob' AND typeof(body_text) = 'text' LIMIT 1")
	require.NoError(t, err)
	require.Len(t, rows.Values, 1)
	assert.IsType(t, []byte(nil), rows.Values[0][0])
	assert.IsType(t, "", rows.Values[0][1])
}
