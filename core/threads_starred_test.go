package core

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"math/rand/v2"
	"strconv"
	"testing"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The starred thread lists read their threads from messages_flagged and
// StarredCounts counts from it too (starred-index).
// These tests hold them to the pages and numbers of the queries they
// replaced, on countsStore's mailbox (read, unread and starred mail,
// threads with no date, deletes waiting or done, server copies of drafts),
// before and after random flag changes and deletes, which the partial
// indexes must follow.

// oldStarredPage is ListThreads's query before starred-index: every
// thread, newest first, with a message of the view. NOT INDEXED reads the
// message rows, so the answer does not depend on the new indexes.
func oldStarredPage(t *testing.T, s *Service, v View, cursor string, n int) []int64 {
	t.Helper()
	cond, args, err := viewCond(v)
	require.NoError(t, err)
	where := "EXISTS (SELECT 1 FROM messages m NOT INDEXED WHERE m.thread_id = t.id AND " + cond + ")"
	if cursor != "" {
		d, id, err := decodeCursor(cursor)
		require.NoError(t, err)
		where += " AND (t.last_date < ? OR (t.last_date = ? AND t.id < ?))"
		args = append(args, d, d, id)
	}
	rows, err := s.db.Query(t.Context(), "SELECT t.id FROM threads t WHERE "+where+" ORDER BY t.last_date DESC, t.id DESC LIMIT ?", append(args, n)...)
	require.NoError(t, err)
	var ids []int64
	for _, r := range rows.Values {
		ids = append(ids, store.Int(r[0]))
	}
	return ids
}

// assertStarredListsMatch walks each starred view in pages of 7 and holds
// every page to the old query from the same cursor.
func assertStarredListsMatch(t *testing.T, s *Service) {
	t.Helper()
	for _, v := range []View{{Unified: "starred"}, {Unified: "starred:1"}, {Unified: "starred:2"}, {Unified: "starred:3"}, {Unified: "starred:9"}} {
		cursor, pages, all := "", 0, 0
		for {
			p, err := s.ListThreads(t.Context(), v, cursor, 7)
			require.NoError(t, err)
			var got []int64
			for _, it := range p.Items {
				got = append(got, it.ID)
				assert.Positive(t, it.Flagged, "%s: thread %d is starred", v.Unified, it.ID)
			}
			want := oldStarredPage(t, s, v, cursor, 8)
			if len(want) > 7 {
				assert.NotEmpty(t, p.NextCursor, "%s page %d has a next page", v.Unified, pages)
				want = want[:7]
			} else {
				assert.Empty(t, p.NextCursor, "%s page %d is the last", v.Unified, pages)
			}
			require.Equal(t, want, got, "%s page %d", v.Unified, pages)
			pages++
			all += len(got)
			if p.NextCursor == "" {
				break
			}
			cursor = p.NextCursor
			require.Less(t, pages, 100)
		}
		if v.Unified == "starred" {
			assert.Greater(t, pages, 2, "the unified starred list spans pages")
		}
		if v.Unified == "starred:9" {
			assert.Zero(t, all, "an account with no mail has no starred thread")
		}
	}
}

// assertStarredCountsMatch holds StarredCounts to the query it had before
// messages_unseen, reading the message rows.
func assertStarredCountsMatch(t *testing.T, s *Service) {
	t.Helper()
	old, err := s.db.Query(t.Context(), `SELECT account_id, count(*) FROM messages m NOT INDEXED
		WHERE instr(flags, '\Flagged') > 0 AND instr(flags, '\Seen') = 0 AND `+notPurgedCond+` GROUP BY account_id`)
	require.NoError(t, err)
	want, wantTotal := map[int64]int{}, 0
	for _, r := range old.Values {
		want[store.Int(r[0])] = int(store.Int(r[1]))
		wantTotal += int(store.Int(r[1]))
	}
	got, total, err := s.StarredCounts(t.Context())
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, wantTotal, total)
}

func TestStarredListsAndCountsMatchOldQueries(t *testing.T) {
	flagSets := []string{"", `\Seen`, `\Flagged`, `\Seen \Flagged`, `\Answered \Flagged`, `\Flagged \Seen \Answered`, `\Answered`}
	for seed := range uint64(5) {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) {
			s := countsStore(t, seed)
			assertStarredListsMatch(t, s)
			assertStarredCountsMatch(t, s)

			// random flag changes, deletes waiting and done, and deleted
			// mail: the partial indexes follow every write
			r := rand.New(rand.NewPCG(seed, 11))
			rows, err := s.db.Query(t.Context(), "SELECT id, account_id FROM messages ORDER BY id")
			require.NoError(t, err)
			for _, row := range rows.Values {
				id, acc := store.Int(row[0]), store.Int(row[1])
				switch r.IntN(8) {
				case 0, 1, 2:
					_, err = s.db.Execute(t.Context(), "UPDATE messages SET flags = ? WHERE id = ?", flagSets[r.IntN(len(flagSets))], id)
				case 3:
					_, err = s.db.Execute(t.Context(), "INSERT INTO ops(account_id, message_id, kind, state) VALUES (?, ?, 'purge', 'pending')", acc, id)
				case 4:
					_, err = s.db.Execute(t.Context(), "UPDATE ops SET state = 'done' WHERE message_id = ?", id)
				case 5:
					if r.IntN(4) == 0 {
						_, err = s.db.Execute(t.Context(), "DELETE FROM messages WHERE id = ?", id)
					}
				}
				require.NoError(t, err)
			}
			assertStarredListsMatch(t, s)
			assertStarredCountsMatch(t, s)

			ok, err := s.db.Query(t.Context(), "PRAGMA integrity_check")
			require.NoError(t, err)
			assert.Equal(t, "ok", store.Str(ok.Values[0][0]))
		})
	}
}

// A thread with starred mail of one account only is in that account's
// list; a starred server copy of a draft or a starred message whose delete
// waits does not make its thread starred.
func TestStarredListLeavesOutCopiesAndPurges(t *testing.T) {
	s := newMailContextService(t)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := s.db.Execute(t.Context(), q, args...)
		require.NoError(t, err, q)
	}
	exec(`UPDATE accounts SET server_drafts = 1 WHERE id = 1`)
	exec(`INSERT INTO accounts(id, email) VALUES (2, 'b@x')`)
	exec(`INSERT INTO threads(id, account_id, last_date) VALUES (1, 1, 10), (2, 1, 20), (3, 1, 30), (4, 2, 40), (5, 1, 50)`)
	exec(`INSERT INTO messages(id, account_id, thread_id, message_id, flags, date) VALUES
		(1, 1, 1, '<a@x>', '\Flagged', 10),
		(2, 1, 2, '<b@x>', '\Flagged \Seen', 20),
		(3, 1, 3, '<c@x>', '\Flagged', 30),
		(4, 2, 4, '<d@x>', '\Flagged', 40),
		(5, 1, 5, '<e@x>', '\Seen', 50)`)
	exec(`INSERT INTO server_drafts(account_id, token, message_id_hdr, message_id, revision, folder, state, created_at)
		VALUES (1, 't', '<b@x>', NULL, 1, 'Drafts', 'stored', 0)`)
	exec(`INSERT INTO ops(account_id, message_id, kind, state) VALUES (1, 3, 'purge', 'pending')`)

	ids := func(v View) []int64 {
		p, err := s.ListThreads(t.Context(), v, "", 50)
		require.NoError(t, err)
		var out []int64
		for _, it := range p.Items {
			out = append(out, it.ID)
		}
		return out
	}
	assert.Equal(t, []int64{4, 1}, ids(View{Unified: "starred"}), "2 is a draft's copy, 3 waits for its delete, 5 is not starred")
	assert.Equal(t, []int64{1}, ids(View{Unified: "starred:1"}))
	assert.Equal(t, []int64{4}, ids(View{Unified: "starred:2"}))
	got, total, err := s.StarredCounts(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[int64]int{1: 1, 2: 1}, got)
	assert.Equal(t, 2, total)

	exec(`UPDATE messages SET flags = '' WHERE id = 1`)
	assert.Equal(t, []int64{4}, ids(View{Unified: "starred"}), "unstarred: out of the list at once")
}

// The starred lists read their threads from messages_flagged and the
// starred counts their unread mail, without a message row:
// without sqlite_stat1 the planner decides on the schema alone, so the
// plans here are the plans on a large store. SQLite uses a partial index
// only when the query's WHERE holds its terms as written, so these plans
// fail if viewCond or StarredCounts change a term's spelling.
func TestStarredPlans(t *testing.T) {
	s := countsStore(t, 1)
	for _, v := range []View{{Unified: "starred"}, {Unified: "starred:2"}} {
		for _, cursor := range []string{"", encodeCursor(1_700_050_000, 99)} {
			q, args, err := s.listThreadsQuery(t.Context(), v, cursor, 51)
			require.NoError(t, err)
			p := plan(t, s, q, args...)
			t.Logf("ListThreads %s, cursor %q:\n%s", v.Unified, cursor, p)
			assert.Regexp(t, `COVERING INDEX messages_flagged\b`, p, "the starred mail from the index alone")
			assert.NotRegexp(t, `(SCAN|SEARCH) m\b( USING INDEX| USING INTEGER|$|\n)`, p, "no message row")
		}
	}
	// StarredCounts' own query, read from core/service.go: a change of its
	// spelling there fails here
	p := plan(t, s, starredCountsSource(t))
	t.Logf("StarredCounts:\n%s", p)
	assert.Regexp(t, `COVERING INDEX messages_flagged\b`, p, "the unread starred mail from the index alone")
	assert.NotRegexp(t, `(SCAN|SEARCH) m\b( USING INDEX| USING INTEGER|$|\n)`, p, "no message row")
}

// starredCountsSource returns the SQL that StarredCounts passes to Query,
// read from the source of core/service.go. The query is string literals
// joined with + and the constants below, which the test resolves.
func starredCountsSource(t *testing.T) string {
	t.Helper()
	consts := map[string]string{"notPurgedCond": notPurgedCond}
	f, err := parser.ParseFile(token.NewFileSet(), "service.go", nil, 0)
	require.NoError(t, err)
	var eval func(e ast.Expr) string
	eval = func(e ast.Expr) string {
		switch e := e.(type) {
		case *ast.BasicLit:
			s, err := strconv.Unquote(e.Value)
			require.NoError(t, err)
			return s
		case *ast.Ident:
			v, ok := consts[e.Name]
			require.True(t, ok, "StarredCounts' SQL uses %s: add it to consts", e.Name)
			return v
		case *ast.BinaryExpr:
			require.Equal(t, token.ADD, e.Op)
			return eval(e.X) + eval(e.Y)
		case *ast.ParenExpr:
			return eval(e.X)
		}
		t.Fatalf("StarredCounts' SQL: unexpected %T", e)
		return ""
	}
	var sql string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "StarredCounts" || fn.Recv == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || sql != "" {
				return sql == ""
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Query" && len(call.Args) >= 2 {
				sql = eval(call.Args[1])
			}
			return true
		})
	}
	require.NotEmpty(t, sql, "StarredCounts calls Query")
	return sql
}
