package store_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/require"
)

// A database from before Apple's private relay gets its two tables empty,
// and messages and drafts stored before stay as they were (ADR 0058).
func TestMigrationAppleRelay(t *testing.T) {
	all := store.Migrations
	i := slices.IndexFunc(all, func(m []string) bool { return strings.Contains(strings.Join(m, "\n"), "apple_relay_mail") })
	require.Positive(t, i)
	store.Migrations = all[:i]
	defer func() { store.Migrations = all }()
	path := filepath.Join(t.TempDir(), "relay.db")
	db, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "INSERT INTO accounts(id,email) VALUES (1,'me@example.com')")
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "INSERT INTO drafts(id,account_id,mode,body_html,updated_at) VALUES (1,1,'reply','',1)")
	require.NoError(t, err)
	require.NoError(t, db.Close())

	store.Migrations = all
	db, err = store.Open(t.Context(), path)
	require.NoError(t, err)
	defer db.Close()
	for _, table := range []string{"apple_relay_mail", "apple_relay_drafts"} {
		rows, err := db.Query(t.Context(), "SELECT count(*) FROM "+table)
		require.NoError(t, err)
		require.Equal(t, int64(0), store.Int(rows.Values[0][0]), table)
	}
	_, err = db.Execute(t.Context(), "INSERT INTO apple_relay_drafts(draft_id, alias) VALUES (1, 'abcde12345@privaterelay.appleid.com')")
	require.NoError(t, err, "a draft from before can bind to an alias")
	_, err = db.Execute(t.Context(), "DELETE FROM drafts WHERE id = 1")
	require.NoError(t, err)
	rows, err := db.Query(t.Context(), "SELECT count(*) FROM apple_relay_drafts")
	require.NoError(t, err)
	require.Equal(t, int64(0), store.Int(rows.Values[0][0]), "the binding goes with its draft")
}
