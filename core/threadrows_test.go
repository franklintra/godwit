package core

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/require"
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
			s := countsStore(t, seed)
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
	s := countsStore(t, 4)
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
