package store_test

import (
	"testing"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cutMigrations makes store.Open stop at upstream's migration n, as the fork
// build on the release with n migrations did, until the test ends.
func cutMigrations(t *testing.T, n int) {
	t.Helper()
	all, base := store.Migrations, store.ForkBase
	store.Migrations, store.ForkBase = all[:n], n
	t.Cleanup(func() { store.Migrations, store.ForkBase = all, base })
}

// The fork database at 1.48's 104 reaches 1.49's 107: the storage analysis
// column, the cleanup tables and the local archive trigger are upstream's
// alone, so all three run, and every fork column, table and row is kept.
func TestForkUpgrade104To149(t *testing.T) {
	require.Len(t, store.Migrations, 107)
	path := forkDB94(t)
	t.Run("on 1.48", func(t *testing.T) {
		cutMigrations(t, 104)
		db, err := store.Open(t.Context(), path)
		require.NoError(t, err)
		defer db.Close()
		assert.Equal(t, int64(104), userVersion(t, db))
		assert.False(t, hasTable(t, db, "cleanup_batches"))
	})
	db, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	defer db.Close()
	assert.Equal(t, int64(107), userVersion(t, db))
	assert.True(t, hasColumn(t, db, "accounts", "storage_analyzed_at"), "migration 105 ran")
	for _, table := range []string{"cleanup_batches", "cleanup_items", "cleanup_lists", "cleanup_list_items"} {
		assert.True(t, hasTable(t, db, table), "migration 106 made %s", table)
	}
	rows, err := db.Query(t.Context(), `SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = 'ops_local_archive'`)
	require.NoError(t, err)
	require.Len(t, rows.Values, 1)
	assert.Contains(t, rows.Values[0][0], "purge", "migration 107 replaced the trigger")
	for _, m := range store.ForkMigrations {
		for _, s := range m.Stmts {
			ok, err := store.ForkObjectExists(t.Context(), db, s)
			require.NoError(t, err)
			assert.True(t, ok, "%s: %s", m.Name, s)
		}
	}
	rows, err = db.Query(t.Context(), `SELECT headers, read_receipt, identity_id, format FROM drafts WHERE id = 1`)
	require.NoError(t, err)
	require.Len(t, rows.Values, 1)
	assert.Equal(t, `[{"Name":"X-A","Value":"1"}]`, rows.Values[0][0])
	rows, err = db.Query(t.Context(), `SELECT alias FROM apple_relay_mail`)
	require.NoError(t, err)
	assert.Len(t, rows.Values, 1)
}
