package store

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"
	"unsafe"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/klauspost/compress/zstd"
)

// The fork stores message_bodies.body_html as a zstd frame (ADR 0055).
// The HTML bodies are most of the file; level 3 makes them about a
// quarter of their size and costs well under a millisecond to read back.
//
// The value's type is its format: TEXT is plain HTML, a BLOB that starts
// with the zstd magic number is a compressed frame. No column or flag
// says more, so a row reads right whatever state the rewrite is in, and
// a writer that stores plain TEXT (the sync, stock Godwit, the safety
// triggers) needs no change: a later pass compresses its rows.
// body_text stays TEXT: SQL reads it (full-text triggers, LIKE, instr).
// No statement may read body_html in SQL other than to return it
// (TestBodiesNoSQLOnHTML), because SQL sees only the frame.
//
// Two triggers put the id of every plain HTML body written to
// message_bodies (an insert, or an update of body_html, from any writer)
// in the queue message_bodies_plain, and count the writes in its seq.
// fork.bodies_zstd first feeds the queue with the plain rows that were
// there before the triggers, in id order up to the last id at that time
// (none when Ensure created message_bodies in the same Open: the body
// move then queues every row through the triggers). A batch then
// takes queued ids, compresses their HTML in Go outside any transaction,
// and writes in one short transaction each frame only if the row still
// holds the value the batch read, and takes each id off the queue only
// if its seq did not change: a body written meanwhile is kept and stays
// queued. Once the feed is done and the queue empty, the same rewrite
// gives the freed pages back to the file system in short
// incremental_vacuum steps (the reclaim phase), and records done. Later
// mail is compressed by Reclaim (every 10 minutes) or at the next Open.

const (
	zstdName    = "bodies_zstd"
	zstdState   = "fork." + zstdName
	zstdCursor  = "fork." + zstdName + ".cursor"  // the last message_id the feed passed
	zstdEnd     = "fork." + zstdName + ".end"     // the last message_id the feed looks at
	zstdReclaim = "fork." + zstdName + ".reclaim" // zstdFed or zstdDrainOnly; absent while the feed runs
	zstdUndo    = "undoing"

	// The values of zstdReclaim. zstdFed: the feed is done; once the queue
	// is empty the rewrite gives the freed pages back (the first pass, or
	// one after a trigger was missing). zstdDrainOnly: a later pass that
	// only compresses the queue (Ensure found it not empty) and gives no
	// page back, so Reclaim's own rule decides on free pages.
	zstdFed       = 1
	zstdDrainOnly = 2

	zstdQueue = "message_bodies_plain"

	// zstdMin is the smallest HTML body worth a frame: a frame has about
	// a dozen bytes of header and checksum. The triggers use it too.
	zstdMin = 128
	// zstdLevel is klauspost's SpeedDefault, zstd's level 3.
	zstdLevel = zstd.SpeedDefault

	// zstdPagesPerRow sizes a reclaim step: the rewrite's runner counts a
	// batch in rows (at most 256 a batch), a step frees this many pages
	// a row. The runner's time budget still bounds a step.
	zstdPagesPerRow = 8
	// zstdKeepMax is the most free space the reclaim phase leaves for
	// reuse: Reclaim's share (10 %) of a 4 GB file would be 400 MB.
	zstdKeepMax = 64 << 20
)

// zstdMagic starts every zstd frame (RFC 8878, 3.1.1).
var zstdMagic = []byte{0x28, 0xB5, 0x2F, 0xFD}

var bodiesZstdRewrite = ForkRewrite{Name: zstdName, Ensure: ensureZstd, Backfill: compressBodies, Undo: undoZstd}

const zstdQueueTable = `CREATE TABLE message_bodies_plain (
	message_id INTEGER PRIMARY KEY,
	seq INTEGER NOT NULL DEFAULT 0)`

// zstdTriggers queue every plain HTML body worth a frame. The rewrite's
// own writes store BLOBs and do not fire them. An upsert's DO UPDATE
// fires the update trigger.
var zstdTriggers = []forkTrigger{{
	name: "message_bodies_zstd_ai",
	sql: `CREATE TRIGGER message_bodies_zstd_ai AFTER INSERT ON message_bodies
		WHEN typeof(new.body_html) = 'text' AND octet_length(new.body_html) >= 128 BEGIN
		INSERT INTO message_bodies_plain(message_id) VALUES (new.message_id)
			ON CONFLICT(message_id) DO UPDATE SET seq = seq + 1;
	END`,
}, {
	name: "message_bodies_zstd_au",
	sql: `CREATE TRIGGER message_bodies_zstd_au AFTER UPDATE OF body_html ON message_bodies
		WHEN typeof(new.body_html) = 'text' AND octet_length(new.body_html) >= 128 BEGIN
		INSERT INTO message_bodies_plain(message_id) VALUES (new.message_id)
			ON CONFLICT(message_id) DO UPDATE SET seq = seq + 1;
	END`,
}}

// zstdWindow bounds a frame's window: HTML bodies gain nothing from a
// larger one, and a reader needs at most this much history.
const zstdWindow = 1 << 20

// zstdIdle is how long the shared encoder stays after its last use.
const zstdIdle = time.Minute

// One shared decoder for the process, made on first use. One shared
// encoder while bodies are being compressed: compression runs in passes
// (the rewrite at start, Reclaim now and then), and the encoder's tables
// (about 1.5 MB) are dropped zstdIdle after the last use.
var (
	zstdDecoder = sync.OnceValues(func() (*zstd.Decoder, error) {
		return zstd.NewReader(nil, zstd.WithDecoderConcurrency(2), zstd.WithDecoderLowmem(true),
			zstd.WithDecoderMaxMemory(1<<30))
	})
	zstdEnc struct {
		sync.Mutex
		enc   *zstd.Encoder
		used  time.Time
		armed bool // a drop timer is pending
	}
	zstdWarn sync.Once

	// beforeZstdWrite is a test seam, nil in production: it runs between
	// a batch's read and its write.
	beforeZstdWrite func()
)

// isZstd says whether b is a compressed body: a BLOB with the magic.
func isZstd(b []byte) bool { return bytes.HasPrefix(b, zstdMagic) }

// blobBytes is v's bytes when SQL returned a BLOB that may be a frame.
// The sqlite plugin returns a BLOB as []byte; a string that starts with
// the magic is taken as one too, in case a driver returns BLOBs as
// strings. Plain HTML cannot start so: 0xB5 after '(' is not UTF-8.
func blobBytes(v any) ([]byte, bool) {
	switch b := v.(type) {
	case []byte:
		return b, isZstd(b)
	case string:
		if len(b) >= len(zstdMagic) && b[:len(zstdMagic)] == string(zstdMagic) {
			return []byte(b), true
		}
	}
	return nil, false
}

// decodeBody is the plain text of a compressed body. A frame that does
// not decode (it never should) reads as its raw bytes, as before the
// fork compressed anything, and is logged once.
func decodeBody(b []byte) string {
	dec, err := zstdDecoder()
	var out []byte
	if err == nil {
		out, err = dec.DecodeAll(b, nil)
	}
	if err != nil {
		zstdWarn.Do(func() { slog.Default().Warn("a stored mail body does not decompress", "err", err) })
		return string(b)
	}
	if len(out) == 0 {
		return ""
	}
	// out is new and nothing else holds it: no copy.
	return unsafe.String(&out[0], len(out))
}

// zstdEncoder is the shared encoder, made when there is none. Each use
// moves its drop time; the one pending timer checks the last use when it
// fires and waits again when the encoder was used meanwhile, so it never
// drops an encoder used less than zstdIdle ago.
func zstdEncoder() (*zstd.Encoder, error) {
	zstdEnc.Lock()
	defer zstdEnc.Unlock()
	if zstdEnc.enc == nil {
		enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstdLevel), zstd.WithEncoderConcurrency(1),
			zstd.WithWindowSize(zstdWindow), zstd.WithLowerEncoderMem(true), zstd.WithEncoderCRC(true))
		if err != nil {
			return nil, err
		}
		zstdEnc.enc = enc
	}
	zstdEnc.used = time.Now()
	if !zstdEnc.armed {
		zstdEnc.armed = true
		time.AfterFunc(zstdIdle, dropIdleEncoder)
	}
	return zstdEnc.enc, nil
}

// dropIdleEncoder drops the shared encoder once it has been idle for
// zstdIdle. A caller that still holds it keeps a working encoder.
func dropIdleEncoder() {
	zstdEnc.Lock()
	defer zstdEnc.Unlock()
	if idle := time.Since(zstdEnc.used); idle < zstdIdle {
		time.AfterFunc(zstdIdle-idle, dropIdleEncoder)
		return
	}
	zstdEnc.enc, zstdEnc.armed = nil, false
}

// compressBody is html as a zstd frame, or nil when a frame would not
// save at least an eighth of it.
func compressBody(html string) ([]byte, error) {
	if len(html) < zstdMin {
		return nil, nil
	}
	enc, err := zstdEncoder()
	if err != nil {
		return nil, err
	}
	z := enc.EncodeAll(unsafe.Slice(unsafe.StringData(html), len(html)), nil)
	if len(z) > len(html)-len(html)/8 {
		return nil, nil
	}
	return z, nil
}

// ensureZstd runs after ensureBodies on every Open. It creates the queue
// and puts back each of its triggers that is missing or differs. A
// trigger put back (or a database that has not had the rewrite, or that
// fork-undo restored) means plain rows may not be queued: the rewrite
// starts over with the feed from the first row. On a database that is up
// to date it reads sqlite_master and meta, and probes the queue: queued
// rows set the rewrite moving again, for a pass that only compresses
// them.
func ensureZstd(ctx context.Context, db *DB) error {
	names := []string{zstdQueue}
	for _, t := range zstdTriggers {
		names = append(names, t.name)
	}
	have, err := db.schemaSQL(ctx, names)
	if err != nil {
		return err
	}
	var stmts []sqlite.Statement
	if _, ok := have[zstdQueue]; !ok {
		stmts = append(stmts, sqlite.Statement{SQL: zstdQueueTable})
	}
	stmts = append(stmts, triggerStmts(zstdTriggers, have)...)
	state, err := db.RewriteState(ctx, zstdName)
	if err != nil {
		return err
	}
	// The feed ends at the last row the triggers did not see; in the same
	// transaction as the triggers, so no row falls between.
	// A database with no mail (a new one) has nothing to compress: the
	// rewrite is done at once, and the triggers queue what comes.
	restart := []sqlite.Statement{{SQL: `INSERT INTO meta(key, value) SELECT ?, CASE WHEN EXISTS (SELECT 1 FROM message_bodies) OR EXISTS (SELECT 1 FROM messages) THEN ? ELSE ? END WHERE true
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, Args: []any{zstdState, RewriteMoving, RewriteDone}}, setMeta(zstdCursor, 0),
		{SQL: "INSERT INTO meta(key, value) SELECT ?, COALESCE(max(message_id), 0) FROM message_bodies WHERE true ON CONFLICT(key) DO UPDATE SET value = excluded.value", Args: []any{zstdEnd}},
		{SQL: "DELETE FROM meta WHERE key = ?", Args: []any{zstdReclaim}}}
	switch {
	case len(stmts) > 0 || (state != RewriteMoving && state != RewriteDone):
		_, err = db.Transaction(ctx, append(stmts, restart...))
		return err
	case state == RewriteMoving:
		return nil
	}
	rows, err := db.Query(ctx, "SELECT EXISTS (SELECT 1 FROM "+zstdQueue+")")
	if err != nil || Int(rows.Values[0][0]) == 0 {
		return err
	}
	_, err = db.Transaction(ctx, []sqlite.Statement{setMeta(zstdState, RewriteMoving), setMeta(zstdReclaim, zstdDrainOnly)})
	return err
}

// compressBodies is one batch of fork.bodies_zstd: queued bodies first
// (up to b.Rows, no more than b.Bytes of them past the first), else, while
// the feed runs, up to b.Rows plain rows past the cursor into the queue,
// else in the reclaim phase one incremental_vacuum step. The rewrite
// waits for fork.bodies: the move writes the rows it compresses.
func compressBodies(ctx context.Context, db *DB, b Batch) (BatchResult, error) {
	if state, err := db.RewriteState(ctx, zstdName); err != nil || state != RewriteMoving {
		return BatchResult{}, err // done, or an undo runs
	}
	if bodies, err := db.RewriteState(ctx, "bodies"); err != nil || bodies != RewriteDone {
		return BatchResult{}, err // not done: the next start goes on
	}
	res, err := db.drainQueue(ctx, b)
	if err != nil || res.Rows > 0 {
		res.More = true
		return res, err
	}
	phase, err := db.metaInt(ctx, zstdReclaim)
	if err != nil {
		return BatchResult{}, err
	}
	switch phase {
	case zstdFed:
		return reclaimStep(ctx, db, b.Rows)
	case zstdDrainOnly:
		_, err = db.Transaction(ctx, []sqlite.Statement{setMeta(zstdState, RewriteDone), {SQL: "DELETE FROM meta WHERE key = ?", Args: []any{zstdReclaim}}})
		return BatchResult{}, err
	}
	res, err = db.feedQueue(ctx, b.Rows)
	if err != nil || res.Rows > 0 {
		res.More = true
		return res, err
	}
	// The feed passed the last row: give the pages back once the queue
	// is empty.
	_, err = db.Transaction(ctx, []sqlite.Statement{setMeta(zstdReclaim, zstdFed)})
	return BatchResult{More: true}, err
}

// feedQueue looks at up to n rows past the cursor (up to the feed's end),
// queues the plain HTML bodies among them and moves the cursor to the
// last. It reads only the rows' headers, and a fixed count of them, so a
// batch stays short when few rows are plain. Rows is the count it looked
// at: 0 once the feed is done.
func (db *DB) feedQueue(ctx context.Context, n int) (BatchResult, error) {
	cursor, err := db.metaInt(ctx, zstdCursor)
	if err != nil {
		return BatchResult{}, err
	}
	end, err := db.metaInt(ctx, zstdEnd)
	if err != nil {
		return BatchResult{}, err
	}
	// typeof and octet_length read only the record header, not the body.
	rows, err := db.Query(ctx, `SELECT message_id, typeof(body_html) = 'text' AND octet_length(body_html) >= ? FROM message_bodies
		WHERE message_id > ? AND message_id <= ? ORDER BY message_id LIMIT ?`, zstdMin, cursor, end, max(n, 1))
	if err != nil || len(rows.Values) == 0 {
		return BatchResult{}, err
	}
	ids := []int64{} // "[]", not "null": json_each('null') is one NULL row
	for _, r := range rows.Values {
		if Int(r[1]) != 0 {
			ids = append(ids, Int(r[0]))
		}
	}
	list, _ := json.Marshal(ids)
	last := Int(rows.Values[len(rows.Values)-1][0])
	_, err = db.Transaction(ctx, []sqlite.Statement{
		{SQL: "INSERT OR IGNORE INTO " + zstdQueue + "(message_id) SELECT value FROM json_each(?)", Args: []any{string(list)}},
		setMeta(zstdCursor, last),
	})
	if err != nil {
		return BatchResult{}, err
	}
	return BatchResult{Rows: len(rows.Values)}, nil
}

// drainQueue compresses the queued bodies in id order: up to b.Rows ids,
// no more than b.Bytes of plain HTML past the first. Rows is the count of
// ids it looked at (compressed, kept plain, or gone), Bytes the HTML it
// read. Each write is guarded by the value read, each dequeue by the seq
// read, so a body written meanwhile stays queued for the next batch.
func (db *DB) drainQueue(ctx context.Context, b Batch) (BatchResult, error) {
	// octet_length reads only the record header; NULL for a row that is
	// gone or holds no plain HTML.
	rows, err := db.Query(ctx, `SELECT q.message_id, q.seq,
			CASE typeof(b.body_html) WHEN 'text' THEN octet_length(b.body_html) END
		FROM message_bodies_plain q LEFT JOIN message_bodies b ON b.message_id = q.message_id
		ORDER BY q.message_id LIMIT ?`, max(b.Rows, 1))
	if err != nil || len(rows.Values) == 0 {
		return BatchResult{}, err
	}
	type queued struct {
		id, seq int64
		plain   bool
	}
	var batch []queued
	var plainIDs []int64
	var size int64
	for _, r := range rows.Values {
		n := r[2]
		if len(batch) > 0 && n != nil && size+Int(n) > b.Bytes {
			break
		}
		q := queued{id: Int(r[0]), seq: Int(r[1]), plain: n != nil}
		batch = append(batch, q)
		if q.plain {
			plainIDs = append(plainIDs, q.id)
			size += Int(n)
		}
	}
	var stmts []sqlite.Statement
	if len(plainIDs) > 0 {
		list, _ := json.Marshal(plainIDs)
		vals, err := db.Query(ctx, `SELECT message_id, body_html FROM message_bodies
			WHERE message_id IN (SELECT value FROM json_each(?)) AND typeof(body_html) = 'text' ORDER BY message_id`, string(list))
		if err != nil {
			return BatchResult{}, err
		}
		for _, r := range vals.Values {
			html := Str(r[1])
			z, err := compressBody(html)
			if err != nil {
				return BatchResult{}, err
			}
			if z == nil {
				continue // too small, or it would save too little: stays plain
			}
			// The guard keeps a body that changed since it was read.
			stmts = append(stmts, sqlite.Statement{SQL: "UPDATE message_bodies SET body_html = ? WHERE message_id = ? AND body_html = ?", Args: []any{z, Int(r[0]), html}})
		}
	}
	for _, q := range batch {
		// A write since the read moved seq: the id stays queued.
		stmts = append(stmts, sqlite.Statement{SQL: "DELETE FROM " + zstdQueue + " WHERE message_id = ? AND seq = ?", Args: []any{q.id, q.seq}})
	}
	if beforeZstdWrite != nil {
		beforeZstdWrite()
	}
	if err := ctx.Err(); err != nil {
		return BatchResult{}, err
	}
	if _, err := db.Transaction(ctx, stmts); err != nil {
		return BatchResult{}, err
	}
	return BatchResult{Rows: len(batch), Bytes: size}, nil
}

// zstdKeepPages is how many free pages the reclaim phase leaves for
// reuse: Reclaim's rule, at most zstdKeepMax.
func zstdKeepPages(size, total int64) int64 {
	if size == 0 {
		return 0
	}
	return max(reclaimKeep/size, min(int64(float64(total)*reclaimKeepShare), zstdKeepMax/size))
}

// reclaimStep gives up to rows*zstdPagesPerRow free pages back to the
// file system (one incremental_vacuum), down to zstdKeepPages. When no
// more is to be given back, the rewrite is done.
func reclaimStep(ctx context.Context, db *DB, rows int) (BatchResult, error) {
	size, free, total, err := db.pageCounts(ctx)
	if err != nil {
		return BatchResult{}, err
	}
	mode, err := db.Query(ctx, "PRAGMA auto_vacuum")
	if err != nil {
		return BatchResult{}, err
	}
	// Without incremental vacuum (its conversion found no room yet) there
	// is nothing to step through: the pages stay free for reuse.
	n := free - zstdKeepPages(size, total)
	if n <= 0 || size == 0 || Int(mode.Values[0][0]) != autoVacuumIncremental {
		_, err = db.Transaction(ctx, []sqlite.Statement{setMeta(zstdState, RewriteDone), {SQL: "DELETE FROM meta WHERE key = ?", Args: []any{zstdReclaim}}})
		if err != nil {
			return BatchResult{}, err
		}
		_, err = db.Query(ctx, "PRAGMA wal_checkpoint(PASSIVE)")
		return BatchResult{}, err
	}
	rows = max(rows, 1)
	step := min(n, int64(rows*zstdPagesPerRow))
	if _, err := db.Query(ctx, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", step)); err != nil {
		return BatchResult{}, err
	}
	// Rows is the step in the runner's unit, so it sizes the next step by
	// the time this one took (and doubles it after a quick full one).
	return BatchResult{Rows: int((step + zstdPagesPerRow - 1) / zstdPagesPerRow), More: true}, nil
}

// compressNew compresses the queued bodies (mail stored since the last
// pass) when fork.bodies_zstd is done; Reclaim calls it now and then.
// It pauses between batches as long as each batch took, so other
// statements keep their turn.
func (db *DB) compressNew(ctx context.Context) error {
	state, err := db.RewriteState(ctx, zstdName)
	if err != nil || state != RewriteDone {
		return err
	}
	for ctx.Err() == nil {
		t := time.Now()
		res, err := db.drainQueue(ctx, Batch{Rows: 64, Bytes: 2 << 20})
		if err != nil || res.Rows == 0 {
			return err
		}
		took := time.Since(t)
		select {
		case <-ctx.Done():
		case <-time.After(max(took, 20*time.Millisecond)):
		}
	}
	return ctx.Err()
}

// undoZstd drops the queue and its triggers, then puts every compressed
// body back as plain TEXT, in batches, each row only if it still holds
// the frame the batch read. A crash leaves state "undoing": the next
// fork-undo goes on, the next fork Open compresses again. undoBodies runs
// it first.
func undoZstd(ctx context.Context, db *DB, progress func(moved int)) error {
	have, err := db.schemaSQL(ctx, []string{"message_bodies"})
	if err != nil {
		return err
	}
	drop := []sqlite.Statement{}
	for _, t := range zstdTriggers {
		drop = append(drop, sqlite.Statement{SQL: "DROP TRIGGER IF EXISTS " + t.name})
	}
	drop = append(drop, sqlite.Statement{SQL: "DROP TABLE IF EXISTS " + zstdQueue})
	clear := sqlite.Statement{SQL: "DELETE FROM meta WHERE key IN (?, ?, ?, ?)", Args: []any{zstdState, zstdCursor, zstdEnd, zstdReclaim}}
	if _, ok := have["message_bodies"]; !ok {
		_, err := db.Transaction(ctx, append(drop, clear))
		return err
	}
	if _, err := db.Transaction(ctx, append(drop, setMeta(zstdState, zstdUndo))); err != nil {
		return err
	}
	done, cursor := 0, int64(0)
	for {
		rows, err := db.Query(ctx, `SELECT message_id, octet_length(body_html) FROM message_bodies
			WHERE message_id > ? AND typeof(body_html) = 'blob' ORDER BY message_id LIMIT 500`, cursor)
		if err != nil {
			return err
		}
		if len(rows.Values) == 0 {
			break
		}
		var ids []int64
		var size int64
		for _, r := range rows.Values {
			if len(ids) > 0 && size+Int(r[1]) > 2<<20 {
				break
			}
			ids = append(ids, Int(r[0]))
			size += Int(r[1])
		}
		list, _ := json.Marshal(ids)
		vals, err := db.Query(ctx, `SELECT message_id, body_html FROM message_bodies
			WHERE message_id IN (SELECT value FROM json_each(?)) AND typeof(body_html) = 'blob' ORDER BY message_id`, string(list))
		if err != nil {
			return err
		}
		var stmts []sqlite.Statement
		for _, r := range vals.Values {
			z, ok := blobBytes(r[1])
			if !ok {
				continue // a BLOB the fork did not write: left as it is
			}
			dec, err := zstdDecoder()
			if err != nil {
				return err
			}
			html, err := dec.DecodeAll(z, nil)
			if err != nil {
				return fmt.Errorf("message %d: decompress its body: %w", Int(r[0]), err)
			}
			// z is bound as a BLOB, so the guard compares the stored frame.
			stmts = append(stmts, sqlite.Statement{SQL: "UPDATE message_bodies SET body_html = ? WHERE message_id = ? AND body_html = ?", Args: []any{string(html), Int(r[0]), z}})
		}
		if len(stmts) > 0 {
			if _, err := db.Transaction(ctx, stmts); err != nil {
				return err
			}
		}
		done += len(stmts)
		cursor = ids[len(ids)-1]
		if progress != nil {
			progress(done)
		}
	}
	_, err = db.Transaction(ctx, []sqlite.Statement{clear})
	return err
}

// metaInt is meta key as an integer, 0 when absent. meta.value is TEXT:
// the cast makes it read back as a number.
func (db *DB) metaInt(ctx context.Context, key string) (int64, error) {
	rows, err := db.Query(ctx, "SELECT CAST(value AS INTEGER) FROM meta WHERE key = ?", key)
	if err != nil || len(rows.Values) == 0 {
		return 0, err
	}
	return Int(rows.Values[0][0]), nil
}
