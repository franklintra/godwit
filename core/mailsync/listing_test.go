package mailsync

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The folders of chunkDB: an inbox, an archive and a trash folder.
var (
	chunkInbox   = &folder{id: 10, ref: "INBOX", name: "INBOX", role: "inbox"}
	chunkArchive = &folder{id: 11, ref: "Archive", name: "Archive"}
	chunkTrash   = &folder{id: 12, ref: "Trash", name: "Trash", role: "trash"}
)

// chunkDB is a store with n messages of account 1 spread over threads and
// chunkDB's folders, built the same from the same seed: random flags,
// server refs with gaps, unconfirmed locations, pending flags ops, cached
// attachments and FTS rows.
func chunkDB(t *testing.T, seed uint64, n int) *store.DB {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "mail.db"))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	rnd := rand.New(rand.NewPCG(seed, 1))
	stmts := []sqlite.Statement{
		{SQL: "INSERT INTO accounts(id, email) VALUES (1, 'me@x')"},
		{SQL: "INSERT INTO folders(id, account_id, name, server_ref, role) VALUES (10, 1, 'INBOX', 'INBOX', 'inbox'), (11, 1, 'Archive', 'Archive', ''), (12, 1, 'Trash', 'Trash', 'trash')"},
	}
	threads := max(n/3, 1)
	for i := 1; i <= threads; i++ {
		stmts = append(stmts, sqlite.Statement{SQL: "INSERT INTO threads(id, account_id, last_date) VALUES (?, 1, ?)", Args: []any{i, 1000 + i}})
	}
	flagSets := []string{"", `\Seen`, `\Flagged \Seen`, `$Work`, `\Answered \Seen`}
	uid := map[int64]int{10: 0, 11: 0, 12: 0}
	ref := func(f int64) string {
		uid[f] += 1 + rnd.IntN(3)
		return fmt.Sprintf("0000000007:%010d", uid[f])
	}
	for id := 1; id <= n; id++ {
		tid := 1 + rnd.IntN(threads)
		stmts = append(stmts, sqlite.Statement{
			SQL:  "INSERT INTO messages(id, account_id, thread_id, subject, from_addr, date, flags, body_text, content_hash) VALUES (?, 1, ?, ?, 'a@x', ?, ?, ?, ?)",
			Args: []any{id, tid, fmt.Sprintf("subject %d", id), 2000 + id, flagSets[rnd.IntN(len(flagSets))], fmt.Sprintf("body word%06dx", id), hashFor(rnd, id)},
		})
		home := []*folder{chunkInbox, chunkInbox, chunkInbox, chunkArchive, chunkTrash}[rnd.IntN(5)]
		stmts = append(stmts, sqlite.Statement{SQL: "INSERT INTO message_locations(message_id, folder_id, shown, server_ref, entered_at, date) VALUES (?, ?, 1, ?, 0, ?)",
			Args: []any{id, home.id, ref(home.id), 2000 + id}})
		switch rnd.IntN(10) {
		case 0: // also in the archive (a Gmail label)
			if home != chunkArchive {
				stmts = append(stmts, sqlite.Statement{SQL: "INSERT INTO message_locations(message_id, folder_id, shown, server_ref, entered_at, date) VALUES (?, 11, 0, ?, 0, ?)",
					Args: []any{id, ref(11), 2000 + id}})
			}
		case 1: // moved here, not confirmed yet
			if home != chunkInbox {
				stmts = append(stmts, sqlite.Statement{SQL: "INSERT INTO message_locations(message_id, folder_id, shown, server_ref, entered_at, date) VALUES (?, 10, 1, NULL, 0, ?)",
					Args: []any{id, 2000 + id}})
			}
		}
		if rnd.IntN(12) == 0 {
			stmts = append(stmts, sqlite.Statement{SQL: "INSERT INTO ops(account_id, message_id, kind, state, payload) VALUES (1, ?, 'flags', 'pending', '{}')", Args: []any{id}})
		}
		if rnd.IntN(8) == 0 {
			p := filepath.Join(dir, fmt.Sprintf("att-%d", id))
			require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
			stmts = append(stmts, sqlite.Statement{SQL: "INSERT INTO attachments(message_id, part, filename, cache_path) VALUES (?, '2', 'a.pdf', ?)", Args: []any{id, p}})
		}
	}
	_, err = db.Transaction(ctx, stmts)
	require.NoError(t, err)
	return db
}

// hashFor gives some messages an original's content hash.
func hashFor(rnd *rand.Rand, id int) any {
	if rnd.IntN(6) == 0 {
		return fmt.Sprintf("h%d", id)
	}
	return nil
}

// parseFlags is flagString's inverse.
func parseFlags(s string) backend.Flags {
	var fl backend.Flags
	for _, f := range strings.Fields(s) {
		switch f {
		case `\Seen`:
			fl.Seen = true
		case `\Flagged`:
			fl.Flagged = true
		case `\Answered`:
			fl.Answered = true
		case `\Draft`:
			fl.Draft = true
		default:
			fl.Keywords = append(fl.Keywords, f)
		}
	}
	return fl
}

// snapshotOf is a server snapshot of folder f for chunkDB: about one location
// in seven gone, one in three with other flags, the rest as stored, plus refs
// the store has not seen.
func snapshotOf(t *testing.T, db *store.DB, f *folder, seed uint64) map[backend.MessageRef]backend.Flags {
	t.Helper()
	rnd := rand.New(rand.NewPCG(seed, 2))
	rows, err := db.Query(t.Context(), "SELECT l.server_ref, m.flags FROM message_locations l JOIN messages m ON m.id = l.message_id WHERE l.folder_id = ? AND l.server_ref IS NOT NULL ORDER BY l.server_ref", f.id)
	require.NoError(t, err)
	snap := map[backend.MessageRef]backend.Flags{}
	others := []string{"", `\Seen`, `\Flagged`, `$Work \Seen`}
	for _, v := range rows.Values {
		switch rnd.IntN(21) {
		case 0, 1, 2:
			continue // gone from the server
		case 3, 4, 5, 6, 7, 8, 9:
			snap[backend.MessageRef(store.Str(v[0]))] = parseFlags(others[rnd.IntN(len(others))])
		default:
			snap[backend.MessageRef(store.Str(v[0]))] = parseFlags(store.Str(v[1]))
		}
	}
	snap["0000000007:9999999999"] = backend.Flags{Seen: true} // new on the server
	return snap
}

// dumpState is the rows sync writes, sorted, for comparing two stores.
func dumpState(t *testing.T, db *store.DB) map[string][][]any {
	t.Helper()
	out := map[string][][]any{}
	for name, q := range map[string]string{
		"messages":    "SELECT id, thread_id, flags FROM messages ORDER BY id",
		"locations":   "SELECT message_id, folder_id, shown, server_ref FROM message_locations ORDER BY message_id, folder_id",
		"threads":     "SELECT id, last_date FROM threads ORDER BY id",
		"attachments": "SELECT id, message_id, cache_path FROM attachments ORDER BY id",
		"ops":         "SELECT id, message_id, state FROM ops ORDER BY id",
		"fts":         "SELECT rowid FROM messages_fts ORDER BY rowid",
	} {
		rows, err := db.Query(t.Context(), q)
		require.NoError(t, err)
		if name == "attachments" { // each store has its own directory
			for _, v := range rows.Values {
				if v[2] != nil {
					v[2] = filepath.Base(store.Str(v[2]))
				}
			}
		}
		out[name] = rows.Values
	}
	return out
}

// sortedResult is r's id lists, sorted: the order of ids in an event does
// not matter.
func sortedResult(r *result) map[string][]int64 {
	s := func(v []int64) []int64 { return slices.Sorted(slices.Values(v)) }
	return map[string][]int64{"changed": s(r.changed), "changedThreads": s(r.changedThreads), "orphans": s(r.orphans),
		"expunged": s(r.expunged), "dropped": s(slices.Collect(func(yield func(int64) bool) {
			for _, h := range r.dropped {
				var n int64
				fmt.Sscanf(h, "h%d", &n)
				if !yield(n) {
					return
				}
			}
		}))}
}

// The chunked folder listing returns the rows one statement returns, in
// order, for every chunk size, in both directions, and stops when asked.
func TestRefChunksEqualOneStatement(t *testing.T) {
	ctx := t.Context()
	db := chunkDB(t, 1, 700)
	const q = "SELECT m.id, l.server_ref, m.flags FROM message_locations l JOIN messages m ON m.id = l.message_id WHERE l.folder_id = ? AND l.server_ref IS NOT NULL"
	for _, desc := range []bool{false, true} {
		order := " ORDER BY l.server_ref"
		if desc {
			order += " DESC"
		}
		for _, f := range []*folder{chunkInbox, chunkArchive, chunkTrash, {id: 99}} {
			want, err := db.Query(ctx, q+order, f.id)
			require.NoError(t, err)
			for _, size := range []int{1, 3, 7, 64, 256, 1000} {
				var got [][]any
				require.NoError(t, refChunksOf(ctx, db, q, []any{f.id}, 1, desc, size, func(rows [][]any) (bool, error) {
					require.LessOrEqual(t, len(rows), size)
					got = append(got, rows...)
					return true, nil
				}))
				if len(want.Values) == 0 { // an empty folder: no chunk at all
					assert.Empty(t, got, "folder %d", f.id)
					continue
				}
				assert.Equal(t, want.Values, got, "folder %d size %d desc %v", f.id, size, desc)

				var head [][]any
				require.NoError(t, refChunksOf(ctx, db, q, []any{f.id}, 1, desc, size, func(rows [][]any) (bool, error) {
					head = append(head, rows...)
					return len(head) < 50, nil
				}))
				n := min(len(want.Values), (49/size+1)*size)
				assert.Equal(t, want.Values[:n], head, "stopped: folder %d size %d desc %v", f.id, size, desc)
			}
		}
	}
}

// Each chunk reads the folder's (folder_id, server_ref) index from its
// cursor: no sort, no scan of other folders.
func TestRefChunksPlan(t *testing.T) {
	ctx := t.Context()
	db := chunkDB(t, 1, 50)
	for _, q := range []string{
		"SELECT messages.id, l.server_ref, flags, thread_id, " + pendingFlags + " FROM message_locations l JOIN messages ON messages.id = l.message_id WHERE l.folder_id = ? AND l.server_ref IS NOT NULL AND l.server_ref > ? ORDER BY l.server_ref LIMIT ?",
		"SELECT m.id,l.server_ref,m.from_addr,m.auth_results IS NULL FROM message_locations l JOIN messages m ON m.id=l.message_id WHERE +m.account_id=? AND l.folder_id=? AND l.server_ref IS NOT NULL AND l.server_ref < ? ORDER BY l.server_ref DESC LIMIT ?",
	} {
		args := []any{10, "0000000007:0000000010", 256}
		if strings.Contains(q, "+m.account_id=?") {
			args = append([]any{1}, args...)
		}
		rows, err := db.Query(ctx, "EXPLAIN QUERY PLAN "+q, args...)
		require.NoError(t, err)
		var plan []string
		for _, v := range rows.Values {
			plan = append(plan, store.Str(v[3]))
		}
		joined := strings.Join(plan, "\n")
		// IS NOT NULL can show as the range's other bound (server_ref>?).
		assert.Regexp(t, `SEARCH l USING (COVERING )?INDEX sqlite_autoindex_message_locations\w* \(folder_id=\? AND server_ref[<>]\?( AND server_ref[<>]\?)?\)`, joined)
		assert.NotContains(t, joined, "TEMP B-TREE", joined)
	}
}

// oldApplyFlags is applyFlags before chunks: one listing statement, one
// write transaction. The equivalence tests compare with it.
func oldApplyFlags(ctx context.Context, db *store.DB, stable bool, accountID int64, f *folder, snap map[backend.MessageRef]backend.Flags, refs []backend.MessageRef, r *result) error {
	q := "SELECT messages.id, l.server_ref, flags, thread_id, " + pendingFlags +
		" FROM message_locations l JOIN messages ON messages.id = l.message_id WHERE l.folder_id = ? AND l.server_ref IS NOT NULL"
	var values [][]any
	if refs == nil {
		rows, err := db.Query(ctx, q, f.id)
		if err != nil {
			return err
		}
		values = rows.Values
	}
	for page := range slices.Chunk(refs, 500) {
		rows, err := db.Query(ctx, q+" AND l.server_ref IN ("+marks(len(page))+")", append([]any{f.id}, anys(page)...)...)
		if err != nil {
			return err
		}
		values = append(values, rows.Values...)
	}
	var stmts []sqlite.Statement
	var changed, tids, vanished []int64
	for _, v := range values {
		id, flags := store.Int(v[0]), store.Str(v[2])
		remote, ok := snap[backend.MessageRef(store.Str(v[1]))]
		fl := flagString(remote)
		switch {
		case !ok && r.inboxOnly:
			stmts = append(stmts, unlocate(id, f.id)...)
			tids = append(tids, store.Int(v[3]))
		case !ok:
			stmts = append(stmts, sqlite.Statement{SQL: "DELETE FROM message_locations WHERE message_id = ? AND folder_id = ?", Args: []any{id, f.id}})
			tids, vanished = append(tids, store.Int(v[3])), append(vanished, id)
		case fl != flags && store.Int(v[4]) == 0:
			stmts = append(stmts, sqlite.Statement{SQL: "UPDATE messages SET flags = ? WHERE id = ? AND NOT " + pendingFlags, Args: []any{fl, id}})
			tids = append(tids, store.Int(v[3])) // as applyFlags: a change names its thread (ADR 0051)
		default:
			continue
		}
		changed = append(changed, id)
	}
	if _, err := db.Transaction(ctx, stmts); err != nil {
		return err
	}
	r.gone(changed, tids)
	if f.role == "trash" || f.role == "junk" {
		r.expunged = append(r.expunged, vanished...)
	}
	if r.inboxOnly {
		return nil
	}
	if stable {
		r.orphans = append(r.orphans, vanished...)
		return nil
	}
	return oldDropOrphans(ctx, db, accountID, vanished, false, false, false, r)
}

// oldDropOrphans is dropOrphans before batches: one delete transaction.
func oldDropOrphans(ctx context.Context, db *store.DB, accountID int64, ids []int64, stray, stable, allMail bool, r *result) error {
	which := "id IN (" + marks(len(ids)) + ")"
	if stray {
		which = "(" + which + " OR NOT EXISTS (SELECT 1 FROM message_locations WHERE message_id = messages.id))"
	}
	if len(ids) == 0 && !stray {
		return nil
	}
	where, args := "account_id = ? AND "+which+" AND "+orphaned, append([]any{accountID}, anys(ids)...)
	if stable {
		where += ` AND NOT EXISTS (SELECT 1 FROM ops WHERE message_id = messages.id AND state = 'pending')`
	}
	if allMail {
		where += ` AND (server_id IS NULL OR id IN (` + marks(len(r.expunged)) + `)
				OR EXISTS (SELECT 1 FROM folders WHERE account_id = messages.account_id AND role = 'all'))`
		args = append(args, anys(r.expunged)...)
	}
	gone, tids, err := doomed(ctx, db, where, args...)
	if err != nil || len(gone) == 0 {
		return err
	}
	files, err := db.Query(ctx, "SELECT cache_path FROM attachments WHERE cache_path IS NOT NULL AND message_id IN ("+marks(len(gone))+")", anys(gone)...)
	if err != nil {
		return err
	}
	hashes, err := db.Query(ctx, "SELECT content_hash FROM messages WHERE content_hash IS NOT NULL AND id IN ("+marks(len(gone))+")", anys(gone)...)
	if err != nil {
		return err
	}
	stmts := append([]sqlite.Statement{{SQL: "DELETE FROM messages WHERE id IN (" + marks(len(gone)) + ")", Args: anys(gone)}}, tidyThreads(accountID, tids)...)
	if _, err := db.Transaction(ctx, stmts); err != nil {
		return err
	}
	r.gone(gone, tids)
	for _, h := range hashes.Values {
		r.dropped = append(r.dropped, store.Str(h[0]))
	}
	for _, p := range files.Values {
		os.Remove(store.Str(p[0]))
	}
	return nil
}

// applyFlags with chunked listing and batched writes leaves the store and
// the round's result as the single statement and transaction did: for a
// whole-folder snapshot and for a change set's refs, with every identity
// and folder role.
func TestApplyFlagsChunkedEqualsOneStatement(t *testing.T) {
	ctx := t.Context()
	const n = 900 // several listing chunks and write batches per folder
	for seed := uint64(1); seed <= 3; seed++ {
		for _, f := range []*folder{chunkInbox, chunkArchive, chunkTrash} {
			for _, mode := range []struct {
				name              string
				stable, inboxOnly bool
				refs              bool
			}{{"snapshot", false, false, false}, {"stable", true, false, false}, {"inboxonly", false, true, false}, {"refs", false, false, true}} {
				name := fmt.Sprintf("seed%d/%s/%s", seed, f.name, mode.name)
				t.Run(name, func(t *testing.T) {
					oldDB, newDB := chunkDB(t, seed, n), chunkDB(t, seed, n)
					snap := snapshotOf(t, oldDB, f, seed)
					var refs []backend.MessageRef
					if mode.refs { // the change set's increments: some refs, some unknown
						rnd := rand.New(rand.NewPCG(seed, 3))
						rows, err := oldDB.Query(ctx, "SELECT server_ref FROM message_locations WHERE folder_id = ? AND server_ref IS NOT NULL", f.id)
						require.NoError(t, err)
						for _, v := range rows.Values {
							if rnd.IntN(3) == 0 {
								refs = append(refs, backend.MessageRef(store.Str(v[0])))
							}
						}
						refs = append(refs, "0000000007:8888888888")
					}
					oldR, newR := &result{inboxOnly: mode.inboxOnly}, &result{inboxOnly: mode.inboxOnly}
					require.NoError(t, oldApplyFlags(ctx, oldDB, mode.stable, 1, f, snap, refs, oldR))
					require.NoError(t, applyFlags(ctx, newDB, mode.stable, 1, f, snap, refs, newR))
					assert.Equal(t, dumpState(t, oldDB), dumpState(t, newDB))
					assert.Equal(t, sortedResult(oldR), sortedResult(newR))
				})
			}
		}
	}
}

// Writes that commit between two chunks of the listing: the local flag
// change wins (its pending op is seen in a later chunk, or the UPDATE's
// guard stops the write of an earlier one), a message deleted locally is
// not brought back, and the rest of the folder still gets the server's
// flags.
func TestApplyFlagsChunkedWithConcurrentWrites(t *testing.T) {
	ctx := t.Context()
	db := chunkDB(t, 7, 900)
	_, err := db.Execute(ctx, "DELETE FROM ops")
	require.NoError(t, err)
	rows, err := db.Query(ctx, "SELECT message_id, server_ref FROM message_locations WHERE folder_id = 10 AND server_ref IS NOT NULL ORDER BY server_ref")
	require.NoError(t, err)
	require.Greater(t, len(rows.Values), 2*listChunk+10)
	early, late, deleted := store.Int(rows.Values[3][0]), store.Int(rows.Values[listChunk+5][0]), store.Int(rows.Values[2*listChunk+3][0])
	snap := map[backend.MessageRef]backend.Flags{}
	for _, v := range rows.Values {
		snap[backend.MessageRef(store.Str(v[1]))] = backend.Flags{Seen: true, Keywords: []string{"$Server"}}
	}
	calls := 0
	BetweenChunks = func() {
		calls++
		if calls != 1 {
			return
		}
		// The user flags two messages (one listed, one not yet) and deletes a third.
		for _, id := range []int64{early, late} {
			_, err := db.Transaction(ctx, []sqlite.Statement{
				{SQL: "UPDATE messages SET flags = 'local' WHERE id = ?", Args: []any{id}},
				{SQL: "INSERT INTO ops(account_id, message_id, kind, state, payload) VALUES (1, ?, 'flags', 'pending', '{}')", Args: []any{id}},
			})
			require.NoError(t, err)
		}
		_, err := db.Execute(ctx, "DELETE FROM messages WHERE id = ?", deleted)
		require.NoError(t, err)
	}
	t.Cleanup(func() { BetweenChunks = nil })
	r := &result{}
	require.NoError(t, applyFlags(ctx, db, false, 1, chunkInbox, snap, nil, r))
	require.GreaterOrEqual(t, calls, 2, "the listing ran in chunks")
	flags, err := db.Query(ctx, "SELECT id, flags FROM messages WHERE id IN (?, ?, ?) ORDER BY id", early, late, deleted)
	require.NoError(t, err)
	assert.Equal(t, [][]any{{early, "local"}, {late, "local"}}, sortRows(flags.Values, early, late))
	stale, err := db.Query(ctx, `SELECT count(*) FROM message_locations l JOIN messages m ON m.id = l.message_id
		WHERE l.folder_id = 10 AND l.server_ref IS NOT NULL AND m.flags != '$Server \Seen' AND m.id NOT IN (?, ?)`, early, late)
	require.NoError(t, err)
	assert.Equal(t, int64(0), store.Int(stale.Values[0][0]), "every other message has the server's flags")
}

// A write batch that fails still leaves the committed batches' vanished
// messages orphan-checked: the next round cannot find them again.
func TestApplyFlagsFailedBatchDropsCommittedOrphans(t *testing.T) {
	ctx := t.Context()
	db := chunkDB(t, 7, 900)
	rows, err := db.Query(ctx, "SELECT message_id FROM message_locations WHERE folder_id = 10 AND server_ref IS NOT NULL ORDER BY server_ref")
	require.NoError(t, err)
	require.Greater(t, len(rows.Values), 2*deleteBatch)
	var first []any // the first write batch's messages
	for _, v := range rows.Values[:deleteBatch] {
		first = append(first, v[0])
	}
	_, err = db.Execute(ctx, fmt.Sprintf(`CREATE TRIGGER fail_batch BEFORE DELETE ON message_locations
		WHEN old.message_id = %d AND old.folder_id = 10 BEGIN SELECT RAISE(ABORT, 'boom'); END`, store.Int(rows.Values[deleteBatch+5][0])))
	require.NoError(t, err)
	r := &result{}
	require.Error(t, applyFlags(ctx, db, false, 1, chunkInbox, map[backend.MessageRef]backend.Flags{}, nil, r))
	left, err := db.Query(ctx, "SELECT count(*) FROM messages WHERE id IN ("+marks(len(first))+") AND "+orphaned, first...)
	require.NoError(t, err)
	assert.Equal(t, int64(0), store.Int(left.Values[0][0]), "the first batch's orphans are dropped")
}

// sortRows orders rows of (id, flags) as the ids given.
func sortRows(rows [][]any, ids ...int64) [][]any {
	out := make([][]any, 0, len(rows))
	for _, id := range ids {
		for _, r := range rows {
			if store.Int(r[0]) == id {
				out = append(out, []any{id, r[1]})
			}
		}
	}
	return out
}

// Batched orphan deletes leave the store as one transaction did: messages,
// their locations, attachments and FTS rows gone, empty threads deleted and
// last_date recomputed, the originals' hashes and the cached files handed
// back; with the stray check too.
func TestDropOrphansBatchesEqualOneTransaction(t *testing.T) {
	ctx := t.Context()
	for _, stray := range []bool{false, true} {
		t.Run(fmt.Sprintf("stray=%v", stray), func(t *testing.T) {
			oldDB, newDB := chunkDB(t, 11, 700), chunkDB(t, 11, 700)
			var ids []int64
			for _, db := range []*store.DB{oldDB, newDB} {
				// Drop the server locations of every message in the inbox, and
				// leave a few others with no location at all (strays).
				rows, err := db.Query(ctx, "SELECT message_id FROM message_locations WHERE folder_id = 10 AND server_ref IS NOT NULL ORDER BY message_id")
				require.NoError(t, err)
				ids = ids[:0]
				for _, v := range rows.Values {
					ids = append(ids, store.Int(v[0]))
				}
				_, err = db.Transaction(ctx, []sqlite.Statement{
					{SQL: "DELETE FROM message_locations WHERE folder_id = 10"},
					{SQL: "DELETE FROM message_locations WHERE message_id % 17 = 0"},
				})
				require.NoError(t, err)
			}
			require.Greater(t, len(ids), 2*deleteBatch, "several batches")
			oldR, newR := &result{}, &result{}
			require.NoError(t, oldDropOrphans(ctx, oldDB, 1, ids, stray, false, false, oldR))
			require.NoError(t, dropOrphans(ctx, newDB, 1, ids, stray, false, false, newR))
			assert.Equal(t, dumpState(t, oldDB), dumpState(t, newDB))
			assert.Equal(t, sortedResult(oldR), sortedResult(newR))
			_, err := newDB.Execute(ctx, "INSERT INTO messages_fts(messages_fts) VALUES ('integrity-check')")
			require.NoError(t, err)
			left, err := newDB.Query(ctx, `SELECT (SELECT count(*) FROM attachments WHERE message_id NOT IN (SELECT id FROM messages)),
				(SELECT count(*) FROM message_locations WHERE message_id NOT IN (SELECT id FROM messages)),
				(SELECT count(*) FROM messages_fts WHERE rowid NOT IN (SELECT id FROM messages)),
				(SELECT count(*) FROM threads t WHERE NOT EXISTS (SELECT 1 FROM messages WHERE thread_id = t.id))`)
			require.NoError(t, err)
			assert.Equal(t, [][]any{{int64(0), int64(0), int64(0), int64(0)}}, left.Values, "the deletes cascade")
		})
	}
}

// A message that gets a location back while the deletes run is kept, and so
// are its original and its cached files; the rest of its batch goes, with
// theirs.
func TestDropOrphansKeepsRelocatedMessage(t *testing.T) {
	ctx := t.Context()
	db := chunkDB(t, 11, 700)
	rows, err := db.Query(ctx, "SELECT message_id FROM message_locations WHERE folder_id = 10 AND server_ref IS NOT NULL ORDER BY message_id")
	require.NoError(t, err)
	var ids []int64
	for _, v := range rows.Values {
		ids = append(ids, store.Int(v[0]))
	}
	_, err = db.Execute(ctx, "DELETE FROM message_locations WHERE folder_id = 10")
	require.NoError(t, err)
	require.Greater(t, len(ids), 2*deleteBatch, "several batches")
	stay := map[int64]bool{} // not orphaned: kept anyway
	rows, err = db.Query(ctx, "SELECT id FROM messages WHERE id IN ("+marks(len(ids))+") AND NOT ("+orphaned+")", anys(ids)...)
	require.NoError(t, err)
	for _, v := range rows.Values {
		stay[store.Int(v[0])] = true
	}

	// Before the second batch, a hashed message and one with a cached file
	// of that batch get a location again.
	var keep []int64
	var keptFiles, goneFiles []string
	calls := 0
	BeforeDropBatch = func(batch []int64) {
		if calls++; calls != 2 {
			return
		}
		pick := func(q string) int64 {
			rows, err := db.Query(ctx, q+" IN ("+marks(len(batch))+") LIMIT 1", anys(batch)...)
			require.NoError(t, err)
			require.NotEmpty(t, rows.Values)
			return store.Int(rows.Values[0][0])
		}
		keep = []int64{pick("SELECT id FROM messages WHERE content_hash IS NOT NULL AND id"), pick("SELECT message_id FROM attachments WHERE message_id")}
		for i, id := range keep {
			_, err := db.Execute(ctx, "INSERT INTO message_locations(message_id, folder_id, shown, server_ref, entered_at) VALUES (?, 11, 1, ?, 0)", id, fmt.Sprintf("back-%d", i))
			require.NoError(t, err)
		}
		files, err := db.Query(ctx, "SELECT message_id, cache_path FROM attachments WHERE message_id IN ("+marks(len(batch))+")", anys(batch)...)
		require.NoError(t, err)
		for _, v := range files.Values {
			if slices.Contains(keep, store.Int(v[0])) {
				keptFiles = append(keptFiles, store.Str(v[1]))
			} else {
				goneFiles = append(goneFiles, store.Str(v[1]))
			}
		}
	}
	t.Cleanup(func() { BeforeDropBatch = nil })
	r := &result{}
	require.NoError(t, dropOrphans(ctx, db, 1, ids, false, false, false, r))
	require.GreaterOrEqual(t, calls, 3)

	left, err := db.Query(ctx, "SELECT id FROM messages WHERE id IN ("+marks(len(ids))+") ORDER BY id", anys(ids)...)
	require.NoError(t, err)
	var got []int64
	for _, v := range left.Values {
		got = append(got, store.Int(v[0]))
	}
	for _, id := range keep {
		stay[id] = true
	}
	assert.Equal(t, slices.Sorted(maps.Keys(stay)), got, "only the relocated messages and those not orphaned stay")
	for _, id := range keep {
		assert.NotContains(t, r.dropped, fmt.Sprintf("h%d", id), "a kept message keeps its original")
	}
	assert.NotEmpty(t, r.dropped)
	for _, f := range keptFiles {
		assert.FileExists(t, f)
	}
	require.NotEmpty(t, goneFiles)
	for _, f := range goneFiles {
		assert.NoFileExists(t, f)
	}
}

// The auth-results refresh asks the server, round after round, for the
// refs the single statement picked: the newest 50 without results.
func TestRefreshFolderChunkedEqualsOneStatement(t *testing.T) {
	ctx := t.Context()
	db := chunkDB(t, 5, 900)
	_, err := db.Execute(ctx, "UPDATE messages SET auth_results = iif(id % 3 = 0 OR id > 800, NULL, 'mx; none')")
	require.NoError(t, err)
	h := &recordingHeaders{}
	for round := 0; ; round++ {
		require.Less(t, round, 50)
		want, err := db.Query(ctx, `SELECT l.server_ref FROM message_locations l JOIN messages m ON m.id=l.message_id
			WHERE m.account_id=? AND l.folder_id=? AND l.server_ref IS NOT NULL AND m.auth_results IS NULL ORDER BY l.server_ref DESC LIMIT 50`, 1, 10)
		require.NoError(t, err)
		h.asked = nil
		more, err := refreshFolder(ctx, db, h, 1, chunkInbox, &result{})
		require.NoError(t, err)
		var wantRefs []backend.MessageRef
		for _, v := range want.Values {
			wantRefs = append(wantRefs, backend.MessageRef(store.Str(v[0])))
		}
		assert.Equal(t, wantRefs, h.asked, "round %d", round)
		if !more {
			assert.Less(t, len(wantRefs), 50)
			break
		}
	}
	left, err := db.Query(ctx, `SELECT count(*) FROM message_locations l JOIN messages m ON m.id=l.message_id WHERE l.folder_id = 10 AND l.server_ref IS NOT NULL AND m.auth_results IS NULL`)
	require.NoError(t, err)
	assert.Equal(t, int64(0), store.Int(left.Values[0][0]))
}

// recordingHeaders answers every ref with headers and records what it was asked.
type recordingHeaders struct {
	backend.Receiver
	asked []backend.MessageRef
}

func (h *recordingHeaders) Headers(_ context.Context, _ backend.FolderRef, refs []backend.MessageRef, _ []string) (map[backend.MessageRef][]byte, error) {
	h.asked = append(h.asked, refs...)
	out := map[backend.MessageRef][]byte{}
	for _, r := range refs {
		out[r] = []byte("Authentication-Results: mx.receiver.test; dkim=pass header.d=company.example\r\nFrom: Alice <alice@company.example>\r\n\r\n")
	}
	return out, nil
}
