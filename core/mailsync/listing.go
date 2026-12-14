package mailsync

import (
	"context"
	"errors"
	"slices"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/store"
)

// listChunk is how many rows one statement of a background listing reads.
// All of Godwit's queries share one SQLite connection, so a background
// statement stays near 100 ms or less on a large database: while it runs,
// a click's query waits, and its read snapshot keeps the WAL from
// restarting.
const listChunk = 256

// deleteBatch is how many messages one delete transaction removes. Each
// delete also deletes the message's FTS row, attachments and locations, so a
// large batch holds the writer for a long time.
const deleteBatch = 100

// BetweenChunks, when set, runs before each chunk of a folder listing but
// the first: a write there commits between two of its statements. Tests only.
var BetweenChunks func()

// errStopListing ends a listing from its each function.
var errStopListing = errors.New("mailsync: listing stopped")

// refChunks runs q, a SELECT over the located rows of one folder, as one
// statement per chunk of listChunk rows through store.Chunks, in server_ref
// order (desc: last first). q's alias for message_locations is l, its WHERE
// already selects the folder and l.server_ref IS NOT NULL, it has no ORDER
// BY or LIMIT, and its column number key is l.server_ref; args are its
// arguments.
// The key is the folder's unique (folder_id, server_ref) index, so a chunk
// reads only its own rows. Any further condition in q must hold for nearly
// every row, or a chunk scans far past its listChunk results.
//
// each gets the rows of each chunk in order and returns false to stop.
// Each chunk is its own snapshot: a row changed between two chunks shows as
// it is when its chunk runs, a row added past the cursor shows, and one
// added before it does not.
func refChunks(ctx context.Context, db store.Querier, q string, args []any, key int, desc bool, each func(rows [][]any) (more bool, err error)) error {
	return refChunksOf(ctx, db, q, args, key, desc, listChunk, each)
}

func refChunksOf(ctx context.Context, db store.Querier, q string, args []any, key int, desc bool, size int, each func(rows [][]any) (more bool, err error)) error {
	after, order := " AND l.server_ref > ?", " ORDER BY l.server_ref LIMIT ?"
	if desc {
		after, order = " AND l.server_ref < ?", " ORDER BY l.server_ref DESC LIMIT ?"
	}
	var cursor any // the last chunk's last server_ref; nil before the first
	var seen int64 // store.Chunks' key: rows seen so far, which always grows
	err := store.Chunks(ctx, db, 0, size, func(_ int64, limit int) (string, []any) {
		if cursor == nil {
			return q + order, append(slices.Clone(args), limit)
		}
		if BetweenChunks != nil {
			BetweenChunks()
		}
		return q + after + order, append(slices.Clone(args), cursor, limit)
	}, func(rows sqlite.Rows) (int64, error) {
		cursor = rows.Values[len(rows.Values)-1][key]
		more, err := each(rows.Values)
		if err != nil {
			return 0, err
		}
		if !more {
			return 0, errStopListing
		}
		seen += int64(len(rows.Values))
		return seen, nil
	})
	if errors.Is(err, errStopListing) {
		return nil
	}
	return err
}
