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

// The fork stores message_bodies.body_html as a zstd frame (ADR 0053,
// "Compression"). The HTML bodies are most of the file; level 3 makes
// them about a quarter of their size and costs well under a millisecond
// to read back.
//
// The value's type is its format: TEXT is plain HTML, a BLOB that starts
// with the zstd magic number is a compressed frame. No column or flag
// says more, so a row reads right whatever state the rewrite is in, and
// a writer that stores plain TEXT (the sync, stock Godwit, the safety
// triggers) needs no change: a later pass compresses its rows.
// body_text stays TEXT: SQL reads it (full-text triggers, LIKE, instr).
// No statement may read body_html in SQL other than to return it
// (TestBodiesReadThroughHelper), because SQL sees only the frame.
//
// fork.bodies_zstd compresses in batches. A batch reads plain rows past
// its cursor, compresses them in Go outside any transaction, then writes
// them in one short transaction, each row only if it still holds the
// value the batch read: a body that changed meanwhile is kept. Once no
// plain row is left, the same rewrite gives the freed pages back to the
// file system in short incremental_vacuum steps (the reclaim phase), and
// records done. A row stored later is compressed by the next pass: at
// the next Open (Ensure sets the rewrite moving again) or by Reclaim.

const (
	zstdName    = "bodies_zstd"
	zstdState   = "fork." + zstdName
	zstdCursor  = "fork." + zstdName + ".cursor"  // the last message_id the compress phase passed
	zstdReclaim = "fork." + zstdName + ".reclaim" // "1" in the reclaim phase
	zstdUndo    = "undoing"

	// zstdMin is the smallest HTML body worth a frame: a frame has about
	// a dozen bytes of header and checksum.
	zstdMin = 128
	// zstdLevel is klauspost's SpeedDefault, zstd's level 3.
	zstdLevel = zstd.SpeedDefault
)

// zstdMagic starts every zstd frame (RFC 8878, 3.1.1).
var zstdMagic = []byte{0x28, 0xB5, 0x2F, 0xFD}

var bodiesZstdRewrite = ForkRewrite{Name: zstdName, Ensure: ensureZstd, Backfill: compressBodies, Undo: undoZstd}

// zstdWindow bounds a frame's window: HTML bodies gain nothing from a
// larger one, and a reader needs at most this much history.
const zstdWindow = 1 << 20

// One shared decoder for the process, made on first use. One shared
// encoder while bodies are being compressed: compression runs in passes
// (the rewrite at start, Reclaim now and then), and the encoder's tables
// (about 1.5 MB) are dropped a minute after the last use.
var (
	zstdDecoder = sync.OnceValues(func() (*zstd.Decoder, error) {
		return zstd.NewReader(nil, zstd.WithDecoderConcurrency(2), zstd.WithDecoderLowmem(true),
			zstd.WithDecoderMaxMemory(1<<30))
	})
	zstdEnc struct {
		sync.Mutex
		enc  *zstd.Encoder
		drop *time.Timer
	}
	zstdWarn sync.Once

	// beforeZstdWrite is a test seam, nil in production: it runs between
	// a batch's read and its write.
	beforeZstdWrite func()
)

// isZstd says whether b is a compressed body: a BLOB with the magic.
func isZstd(b []byte) bool { return bytes.HasPrefix(b, zstdMagic) }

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

// zstdEncoder is the shared encoder, made when there is none.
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
	if zstdEnc.drop == nil {
		zstdEnc.drop = time.AfterFunc(time.Minute, func() {
			zstdEnc.Lock()
			defer zstdEnc.Unlock()
			zstdEnc.enc, zstdEnc.drop = nil, nil
		})
	} else {
		zstdEnc.drop.Reset(time.Minute)
	}
	return zstdEnc.enc, nil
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

// ensureZstd runs after ensureBodies on every Open. It starts the
// rewrite on a database that has not had it (or that fork-undo restored)
// and starts it again when plain rows came in after the last pass, or
// when the body move starts over (its rows may land before the cursor).
// On a database that is up to date it reads meta and probes the rows
// past the cursor through the primary key.
func ensureZstd(ctx context.Context, db *DB) error {
	state, err := db.RewriteState(ctx, zstdName)
	if err != nil {
		return err
	}
	restart := []sqlite.Statement{setMeta(zstdState, RewriteMoving), setMeta(zstdCursor, 0), {SQL: "DELETE FROM meta WHERE key = ?", Args: []any{zstdReclaim}}}
	switch state {
	case RewriteMoving:
		return nil
	case RewriteDone:
		bodies, err := db.RewriteState(ctx, "bodies")
		if err != nil {
			return err
		}
		if bodies != RewriteDone {
			_, err = db.Transaction(ctx, restart)
			return err
		}
		cursor, err := db.metaInt(ctx, zstdCursor)
		if err != nil {
			return err
		}
		rows, err := db.Query(ctx, "SELECT EXISTS (SELECT 1 FROM message_bodies WHERE message_id > ? AND typeof(body_html) = 'text')", cursor)
		if err != nil || Int(rows.Values[0][0]) == 0 {
			return err
		}
		_, err = db.Transaction(ctx, []sqlite.Statement{setMeta(zstdState, RewriteMoving), {SQL: "DELETE FROM meta WHERE key = ?", Args: []any{zstdReclaim}}})
		return err
	default: // none yet, or an undo that stopped half way
		_, err = db.Transaction(ctx, restart)
		return err
	}
}

// compressBodies is one batch of fork.bodies_zstd: in the compress phase
// up to b.Rows plain bodies (no more than b.Bytes of them past the
// first), in the reclaim phase one incremental_vacuum step of b.Rows
// pages. The rewrite waits for fork.bodies: rows it moves later could
// land before the cursor.
func compressBodies(ctx context.Context, db *DB, b Batch) (BatchResult, error) {
	if state, err := db.RewriteState(ctx, zstdName); err != nil || state != RewriteMoving {
		return BatchResult{}, err // done, or an undo runs
	}
	if bodies, err := db.RewriteState(ctx, "bodies"); err != nil || bodies != RewriteDone {
		return BatchResult{}, err // not done: the next start goes on (ensureZstd)
	}
	phase, err := db.metaInt(ctx, zstdReclaim)
	if err != nil {
		return BatchResult{}, err
	}
	if phase == 1 {
		return reclaimStep(ctx, db, b.Rows)
	}
	cursor, err := db.metaInt(ctx, zstdCursor)
	if err != nil {
		return BatchResult{}, err
	}
	res, last, err := db.compressAfter(ctx, cursor, b)
	if err != nil {
		return BatchResult{}, err
	}
	if res.Rows == 0 && last == cursor {
		// No plain row is left past the cursor: give the pages back.
		_, err = db.Transaction(ctx, []sqlite.Statement{setMeta(zstdReclaim, 1)})
		return BatchResult{More: true}, err
	}
	res.More = true
	return res, nil
}

// compressAfter compresses the plain bodies past cursor (one batch) and
// moves the cursor to the last row the batch looked at. It returns that
// row's id, or cursor when there is none.
func (db *DB) compressAfter(ctx context.Context, cursor int64, b Batch) (BatchResult, int64, error) {
	// typeof and octet_length read only the record header, not the body.
	rows, err := db.Query(ctx, `SELECT message_id, octet_length(body_html) FROM message_bodies
		WHERE message_id > ? AND typeof(body_html) = 'text' ORDER BY message_id LIMIT ?`, cursor, max(b.Rows, 1))
	if err != nil || len(rows.Values) == 0 {
		return BatchResult{}, cursor, err
	}
	var ids []int64
	var size int64
	for _, r := range rows.Values {
		if len(ids) > 0 && size+Int(r[1]) > b.Bytes {
			break
		}
		ids = append(ids, Int(r[0]))
		size += Int(r[1])
	}
	list, _ := json.Marshal(ids)
	vals, err := db.Query(ctx, `SELECT message_id, body_html FROM message_bodies
		WHERE message_id IN (SELECT value FROM json_each(?)) AND typeof(body_html) = 'text' ORDER BY message_id`, string(list))
	if err != nil {
		return BatchResult{}, cursor, err
	}
	var stmts []sqlite.Statement
	n := 0
	for _, r := range vals.Values {
		html := Str(r[1])
		z, err := compressBody(html)
		if err != nil {
			return BatchResult{}, cursor, err
		}
		if z == nil {
			continue
		}
		// The guard keeps a body that changed since it was read.
		stmts = append(stmts, sqlite.Statement{SQL: "UPDATE message_bodies SET body_html = ? WHERE message_id = ? AND body_html = ?", Args: []any{z, Int(r[0]), html}})
		n++
	}
	last := ids[len(ids)-1]
	stmts = append(stmts, setMeta(zstdCursor, last))
	if beforeZstdWrite != nil {
		beforeZstdWrite()
	}
	if err := ctx.Err(); err != nil {
		return BatchResult{}, cursor, err
	}
	if _, err := db.Transaction(ctx, stmts); err != nil {
		return BatchResult{}, cursor, err
	}
	return BatchResult{Rows: n, Bytes: size}, last, nil
}

// reclaimStep gives up to pages free pages back to the file system (one
// incremental_vacuum), down to what Reclaim keeps for reuse. When no more
// is to be given back, the rewrite is done.
func reclaimStep(ctx context.Context, db *DB, pages int) (BatchResult, error) {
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
	n := free - reclaimKeepPages(size, total)
	if n <= 0 || size == 0 || Int(mode.Values[0][0]) != autoVacuumIncremental {
		_, err = db.Transaction(ctx, []sqlite.Statement{setMeta(zstdState, RewriteDone), {SQL: "DELETE FROM meta WHERE key = ?", Args: []any{zstdReclaim}}})
		if err != nil {
			return BatchResult{}, err
		}
		_, err = db.Query(ctx, "PRAGMA wal_checkpoint(PASSIVE)")
		return BatchResult{}, err
	}
	step := min(n, int64(max(pages, 8)))
	if _, err := db.Query(ctx, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", step)); err != nil {
		return BatchResult{}, err
	}
	// Rows is the step in pages, so the caller sizes the next step by time.
	return BatchResult{Rows: int(step), More: true}, nil
}

// compressNew compresses the plain bodies stored since the last pass,
// when fork.bodies_zstd is done (Reclaim calls it now and then; the
// rewrite itself does the rows while it runs). It pauses between batches
// as long as each batch took, so other statements keep their turn.
func (db *DB) compressNew(ctx context.Context) error {
	state, err := db.RewriteState(ctx, zstdName)
	if err != nil || state != RewriteDone {
		return err
	}
	for ctx.Err() == nil {
		cursor, err := db.metaInt(ctx, zstdCursor)
		if err != nil {
			return err
		}
		t := time.Now()
		_, last, err := db.compressAfter(ctx, cursor, Batch{Rows: 64, Bytes: 2 << 20})
		if err != nil || last == cursor {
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

// undoZstd puts every compressed body back as plain TEXT, in batches,
// each row only if it still holds the frame the batch read. A crash
// leaves state "undoing": the next fork-undo goes on, the next fork Open
// compresses again. undoBodies runs it first.
func undoZstd(ctx context.Context, db *DB, progress func(moved int)) error {
	have, err := db.schemaSQL(ctx, []string{"message_bodies"})
	if err != nil {
		return err
	}
	clear := sqlite.Statement{SQL: "DELETE FROM meta WHERE key IN (?, ?, ?)", Args: []any{zstdState, zstdCursor, zstdReclaim}}
	if _, ok := have["message_bodies"]; !ok {
		_, err := db.Transaction(ctx, []sqlite.Statement{clear})
		return err
	}
	if _, err := db.Transaction(ctx, []sqlite.Statement{setMeta(zstdState, zstdUndo)}); err != nil {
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
			z, _ := r[1].([]byte)
			if !isZstd(z) {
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
