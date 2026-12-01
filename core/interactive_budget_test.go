package core

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shownOutside says what shownFolder IS NOT NULL AND NOT shownIn(left)
// said, for every message: mail with no location, with hidden locations
// only, shown in a left folder only, shown in a left folder and another,
// and a left list that is empty.
func TestShownOutsideMatches(t *testing.T) {
	for seed := range uint64(5) {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) {
			s := scanStore(t, seed)
			ctx := t.Context()
			// mail with no location at all, and with a hidden one only
			for _, shown := range []any{nil, 0} {
				res, err := s.db.Execute(ctx, `INSERT INTO messages(account_id, thread_id, subject, from_addr, date, flags)
					VALUES (1, 1, 's', 'Ann <ann@x.com>', 1700000000, '')`)
				require.NoError(t, err)
				if shown != nil {
					_, err = s.db.Execute(ctx, `INSERT INTO message_locations(message_id, folder_id, shown, entered_at) VALUES (?, 1, ?, 0)`, res.LastInsertID, shown)
					require.NoError(t, err)
				}
			}
			left, err := s.roleFolderIDs(ctx, "sent", "drafts", "trash", "junk")
			require.NoError(t, err)
			require.NotEmpty(t, left)
			for _, l := range [][]any{left, left[:1], nil} {
				in := "(" + placeholders(len(l)) + ")"
				rows, err := s.db.Query(ctx, "SELECT m.id, coalesce("+shownFolder+" IS NOT NULL AND NOT "+shownIn(in)+", 0), coalesce("+shownOutside(in)+", 0) FROM messages m",
					append(append([]any{}, l...), l...)...)
				require.NoError(t, err)
				kinds := map[bool]int{}
				for _, r := range rows.Values {
					assert.Equal(t, r[1], r[2], "message %v, %d left folders", r[0], len(l))
					kinds[r[1] == int64(1)]++
				}
				assert.Positive(t, kinds[true], "some mail passes")
				assert.Positive(t, kinds[false], "some mail fails")
			}
		})
	}
}

// bigTableScan matches a plan step that reads every row of a large table
// (not an index walk).
var bigTableScan = regexp.MustCompile(`(?m)^SCAN (m|l|t|messages|message_locations|message_bodies|threads)$`)

// The interactive statements of a mail click, a list and the contacts
// gathering (Find, the avatars) keep their plans. Without sqlite_stat1
// (Open runs no ANALYZE: TestOpenAddsNoPlannerStats in core/store) the
// planner decides on the schema alone, so these are the plans on a large
// store. TestScanIndexPlans and TestCountAndListPlans hold the indexes
// these statements walk; this test holds that none reads every row of a
// large table and that the contacts statements read a message's
// locations once.
func TestHotPlans(t *testing.T) {
	s := scanStore(t, 1)
	ctx := t.Context()
	left, err := s.roleFolderIDs(ctx, "sent", "drafts", "trash", "junk")
	require.NoError(t, err)
	sent, err := s.roleFolderIDs(ctx, "sent")
	require.NoError(t, err)

	type stmt struct {
		name string
		sql  string
		args []any
	}
	stmts := []stmt{
		{"message open", "SELECT " + msgCols + " FROM messages m WHERE m.id = ?", []any{1}},
		{"thread open", "SELECT " + msgCols + " FROM messages m WHERE m.thread_id = ? ORDER BY m.date, m.id", []any{1}},
		{"body", "SELECT " + bodyHTML("messages") + " FROM messages WHERE id = ?", []any{1}},
		{"newest from", newestFromSQL(len(left)), append([]any{`["Ann <ann@x.com>"]`}, left...)},
	}
	for _, v := range []View{{FolderID: 1}, {Unified: "inbox"}, {Unified: "starred"}} {
		q, args, err := s.listThreadsQuery(ctx, v, "", 51)
		require.NoError(t, err)
		stmts = append(stmts, stmt{fmt.Sprintf("threads %+v", v), q, args})
	}
	for _, acc := range []int64{0, 2} {
		q := contactQueries(left, sent, acc)
		stmts = append(stmts,
			stmt{fmt.Sprint("contacts received ", acc), q.received, q.args},
			stmt{fmt.Sprint("contacts lists ", acc), q.lists, q.args},
			stmt{fmt.Sprint("contacts ours ", acc), q.ours, q.oursArgs})
	}
	for _, st := range stmts {
		p := plan(t, s, st.sql, st.args...)
		t.Logf("%s:\n%s", st.name, p)
		assert.NotRegexp(t, bigTableScan, p, st.name)
		if strings.HasPrefix(st.name, "contacts received") || strings.HasPrefix(st.name, "contacts lists") || st.name == "newest from" {
			// shownOutside: one read of the message's locations by
			// message_id, no join to folders and no sort for it
			assert.Contains(t, p, "SEARCH l USING INDEX sqlite_autoindex_message_locations_1 (message_id=?)", st.name)
			assert.NotContains(t, p, "SEARCH sl", st.name)
			assert.NotContains(t, p, "SEARCH sf", st.name)
		}
	}
}
