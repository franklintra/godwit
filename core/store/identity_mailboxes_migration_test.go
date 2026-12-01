package store_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/require"
)

// Identities and drafts stored before identity mailboxes existed read as
// identities with no mailbox and drafts with no group Cc (ADR 0052).
func TestMigrationIdentityMailboxes(t *testing.T) {
	all := store.Migrations
	i := slices.IndexFunc(all, func(m []string) bool { return strings.Contains(strings.Join(m, "\n"), "group_cc") })
	require.Positive(t, i)
	store.Migrations = all[:i]
	defer func() { store.Migrations = all }()
	path := filepath.Join(t.TempDir(), "mailboxes.db")
	db, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "INSERT INTO accounts(id,email) VALUES (1,'me@example.com')")
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "INSERT INTO identities(id,account_id,email) VALUES (1,1,'contact@example.com')")
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "INSERT INTO drafts(id,account_id,mode,body_html,updated_at) VALUES (1,1,'reply','',1)")
	require.NoError(t, err)
	require.NoError(t, db.Close())

	store.Migrations = all
	db, err = store.Open(t.Context(), path)
	require.NoError(t, err)
	defer db.Close()
	rows, err := db.Query(t.Context(), "SELECT mailbox FROM identities WHERE id = 1")
	require.NoError(t, err)
	require.Equal(t, "off", store.Str(rows.Values[0][0]))
	rows, err = db.Query(t.Context(), "SELECT group_cc FROM drafts WHERE id = 1")
	require.NoError(t, err)
	require.Equal(t, "", store.Str(rows.Values[0][0]), "a draft's group Cc: none")
}
