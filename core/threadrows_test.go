package core

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// allThreads walks ListThreads to its end, in pages of 200.
func allThreads(t *testing.T, s *Service, v View) []ThreadSummary {
	t.Helper()
	var out []ThreadSummary
	cursor := ""
	for range 100 {
		p, err := s.ListThreads(t.Context(), v, cursor, 200)
		require.NoError(t, err)
		out = append(out, p.Items...)
		if p.NextCursor == "" {
			return out
		}
		cursor = p.NextCursor
	}
	t.Fatal("ListThreads did not end")
	return nil
}

// assertThreadRowsMatch holds ThreadRows, for random sets of ids (members,
// non-members, ids of no thread, repeats), to the rows ListThreads lists
// for the same ids, in the same order, with the same summaries.
func assertThreadRowsMatch(t *testing.T, s *Service, r *rand.Rand, views []View) {
	t.Helper()
	ids, err := s.db.Query(t.Context(), "SELECT id FROM threads ORDER BY id")
	require.NoError(t, err)
	var every []int64
	for _, row := range ids.Values {
		every = append(every, store.Int(row[0]))
	}
	every = append(every, 1_000_000, 1_000_001) // no such thread
	for _, v := range views {
		full := allThreads(t, s, v)
		for round := range 4 {
			var ask []int64
			for _, id := range every {
				if round == 3 || r.IntN(3) == 0 {
					ask = append(ask, id)
					if r.IntN(10) == 0 {
						ask = append(ask, id) // asked twice
					}
				}
			}
			r.Shuffle(len(ask), func(i, j int) { ask[i], ask[j] = ask[j], ask[i] })
			var want []ThreadSummary
			for _, it := range full {
				if slices.Contains(ask, it.ID) {
					want = append(want, it)
				}
			}
			got, err := s.ThreadRows(t.Context(), v, ask)
			require.NoError(t, err)
			require.Equal(t, want, got, "view %+v round %d", v, round)
		}
	}
}

func TestThreadRowsMatchListThreads(t *testing.T) {
	flagSets := []string{"", `\Seen`, `\Flagged`, `\Seen \Flagged`, `\Answered`}
	for seed := range uint64(3) {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) {
			s := threadRowsStore(t, seed)
			r := rand.New(rand.NewPCG(seed, 13))
			views := []View{{Unified: "inbox"}, {Unified: "starred"}, {Unified: "starred:1"}, {Unified: "starred:2"}}
			fs, err := s.db.Query(t.Context(), "SELECT id FROM folders WHERE account_id IN (1, 2) ORDER BY id")
			require.NoError(t, err)
			for _, f := range fs.Values {
				views = append(views, View{FolderID: store.Int(f[0])})
			}
			assertThreadRowsMatch(t, s, r, views)

			// flag changes, deletes and moves between threads: the rows
			// follow, as ListThreads's do
			rows, err := s.db.Query(t.Context(), "SELECT id, thread_id FROM messages ORDER BY id")
			require.NoError(t, err)
			for _, row := range rows.Values {
				id := store.Int(row[0])
				switch r.IntN(10) {
				case 0, 1:
					_, err = s.db.Execute(t.Context(), "UPDATE messages SET flags = ? WHERE id = ?", flagSets[r.IntN(len(flagSets))], id)
				case 2:
					_, err = s.db.Execute(t.Context(), "UPDATE message_locations SET shown = NOT shown WHERE message_id = ?", id)
				case 3:
					_, err = s.db.Execute(t.Context(), "DELETE FROM messages WHERE id = ?", id)
				}
				require.NoError(t, err)
			}
			_, err = s.db.Execute(t.Context(), "UPDATE threads SET last_date = last_date + 7200 WHERE id % 5 = 0")
			require.NoError(t, err)
			assertThreadRowsMatch(t, s, r, views)
		})
	}
}

// More ids than one statement takes are read in chunks, in one order.
func TestThreadRowsChunks(t *testing.T) {
	s := threadRowsStore(t, 4)
	full := allThreads(t, s, View{Unified: "inbox"})
	require.NotEmpty(t, full)
	var ask []int64
	for i := range int64(threadRowsChunk*2 + 7) {
		ask = append(ask, i+1)
	}
	got, err := s.ThreadRows(t.Context(), View{Unified: "inbox"}, ask)
	require.NoError(t, err)
	var want []ThreadSummary
	for _, it := range full {
		if it.ID <= int64(len(ask)) {
			want = append(want, it)
		}
	}
	require.Equal(t, want, got)

	none, err := s.ThreadRows(t.Context(), View{Unified: "inbox"}, nil)
	require.NoError(t, err)
	require.Empty(t, none)
	_, err = s.ThreadRows(t.Context(), View{}, []int64{1})
	require.Error(t, err, "a view of nothing")
}

// threadRowsStore is a mailbox of 3 accounts with random threads, flags,
// locations (some hidden) and pending or done purges and moves.
func threadRowsStore(t *testing.T, seed uint64) *Service {
	t.Helper()
	keyring.MockInit()
	s, err := New(t.Context(), Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	r := rand.New(rand.NewPCG(seed, 7))
	exec := func(q string, args ...any) int64 {
		t.Helper()
		res, err := s.db.Execute(t.Context(), q, args...)
		require.NoError(t, err, q)
		return res.LastInsertID
	}
	exec(`INSERT INTO accounts(id, email) VALUES (1, 'a@x'), (2, 'b@x'), (3, 'c@x')`)
	roles := []string{"inbox", "sent", "drafts", "trash", "junk", "archive", "", "", ""}
	folders := map[int64][]int64{}
	for acc := int64(1); acc <= 3; acc++ {
		for i, role := range roles {
			id := exec(`INSERT INTO folders(account_id, name, role) VALUES (?, ?, ?)`, acc, fmt.Sprintf("F%d-%d", acc, i), role)
			folders[acc] = append(folders[acc], id)
		}
		if acc == 1 { // Gmail's Starred and All Mail
			folders[acc] = append(folders[acc],
				exec(`INSERT INTO folders(account_id, name, role) VALUES (1, '[Gmail]/Starred', 'flagged')`),
				exec(`INSERT INTO folders(account_id, name, role) VALUES (1, '[Gmail]/All Mail', 'all')`))
		}
		exec(`INSERT INTO folders(account_id, name, role) VALUES (?, 'Empty', '')`, acc)
	}
	flagSets := []string{"", `\Seen`, `\Flagged`, `\Seen \Flagged`, `\Answered`, `\Seen \Answered`, `\Flagged \Answered`}
	for acc := int64(1); acc <= 3; acc++ {
		var threads []int64
		for i := range 40 {
			var last any = 1_700_000_000 + r.Int64N(30)*3600 // ties on purpose
			if i == 0 {
				last = nil
			}
			threads = append(threads, exec(`INSERT INTO threads(account_id, subject, last_date) VALUES (?, ?, ?)`, acc, fmt.Sprint("t", i), last))
		}
		for i := range 160 {
			mid := fmt.Sprintf("<%d.%d@x>", acc, i)
			if r.IntN(10) == 0 {
				mid = "<shared@x>" // the same Message-ID in several messages and accounts
			}
			date := 1_700_000_000 + r.Int64N(30)*3600
			id := exec(`INSERT INTO messages(account_id, thread_id, message_id, subject, from_addr, date, flags, label_fp)
				VALUES (?, ?, ?, 's', 'p@x', ?, ?, ?)`, acc, threads[r.IntN(len(threads))], mid, date, flagSets[r.IntN(len(flagSets))], mid)
			n := 1
			if acc == 1 {
				n = 1 + r.IntN(3)
			}
			fs := folders[acc]
			for _, k := range r.Perm(len(fs))[:n] {
				shown := 1
				if r.IntN(5) == 0 {
					shown = 0
				}
				exec(`INSERT INTO message_locations(message_id, folder_id, shown, entered_at, date) VALUES (?, ?, ?, 0, ?)`, id, fs[k], shown, date)
			}
			switch r.IntN(12) {
			case 0:
				exec(`INSERT INTO ops(account_id, message_id, kind, state) VALUES (?, ?, 'purge', 'pending')`, acc, id)
			case 1:
				exec(`INSERT INTO ops(account_id, message_id, kind, state) VALUES (?, ?, 'purge', 'done')`, acc, id)
			case 2:
				exec(`INSERT INTO ops(account_id, message_id, kind, state) VALUES (?, ?, 'move', 'pending')`, acc, id)
			}
		}
	}
	return s
}
