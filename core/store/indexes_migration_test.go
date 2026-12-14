package store_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The count and scan indexes are built on a database that already has
// mail, and hold what their conditions say: unread mail, starred mail
// (following flag changes), list mail (octet_length is 0 for an empty
// value and NULL for NULL, as the test on list_unsubscribe it stands for).
func TestMigrationCountAndScanIndexes(t *testing.T) {
	all := store.Migrations
	// Up to the migration under test, which need not stay the last one.
	i := slices.IndexFunc(all, func(m []string) bool { return strings.Contains(strings.Join(m, "\n"), "messages_unseen") })
	require.Positive(t, i)
	store.Migrations = all[:i]
	defer func() { store.Migrations = all }()
	path := filepath.Join(t.TempDir(), "indexes.db")
	db, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "INSERT INTO accounts(id, email) VALUES (1, 'me@example.com')")
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), `INSERT INTO messages(id, account_id, from_addr, date, flags, list_unsubscribe) VALUES
		(1, 1, 'a@x', 1, '', NULL), (2, 1, 'b@x', 2, '\Seen', ''), (3, 1, 'c@x', 3, '\Flagged', '<mailto:u@x>'),
		(4, 1, 'c@x', 4, '\Seen \Flagged', '<https://x/u>'), (5, 1, 'd@x', 5, '\Answered \Flagged', NULL)`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	store.Migrations = all
	db, err = store.Open(t.Context(), path)
	require.NoError(t, err)
	defer db.Close()
	ids := func(q string) []int64 {
		t.Helper()
		rows, err := db.Query(t.Context(), q)
		require.NoError(t, err)
		var out []int64
		for _, r := range rows.Values {
			out = append(out, store.Int(r[0]))
		}
		return out
	}
	unseen := `SELECT id FROM messages INDEXED BY messages_unseen WHERE account_id = 1 AND instr(flags, '\Seen') = 0 ORDER BY id`
	flagged := `SELECT id FROM messages INDEXED BY messages_flagged WHERE instr(flags, '\Flagged') > 0 ORDER BY id`
	flaggedUnseen := `SELECT id FROM messages INDEXED BY messages_flagged WHERE instr(flags, '\Seen') = 0 AND instr(flags, '\Flagged') > 0 ORDER BY id`
	lists := `SELECT id FROM messages INDEXED BY messages_from_list WHERE octet_length(list_unsubscribe) > 0 ORDER BY id`
	assert.Equal(t, []int64{1, 3, 5}, ids(unseen), "the unread mail")
	assert.Equal(t, []int64{3, 4, 5}, ids(flagged), "the starred mail")
	assert.Equal(t, []int64{3, 5}, ids(flaggedUnseen), "and its unread part")
	assert.Equal(t, []int64{3, 4}, ids(lists), "the list mail")
	assert.Equal(t, []int64{1, 2, 3, 4, 5}, ids(`SELECT id FROM messages INDEXED BY messages_from WHERE from_addr > '' ORDER BY id`))

	_, err = db.Execute(t.Context(), `UPDATE messages SET flags = CASE id WHEN 1 THEN '\Flagged' WHEN 3 THEN '\Seen \Flagged' WHEN 5 THEN '' ELSE flags END`)
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 3, 4}, ids(flagged), "the index follows flag changes")
	assert.Equal(t, []int64{1}, ids(flaggedUnseen))
	assert.Equal(t, []int64{1, 5}, ids(unseen))
	for _, ix := range []string{"threads_last_date", "signature_images_cid"} {
		assert.Len(t, ids("SELECT 1 FROM sqlite_master WHERE type = 'index' AND name = '"+ix+"'"), 1, ix)
	}
}
