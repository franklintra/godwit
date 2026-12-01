package store_test

import (
	"path/filepath"
	"testing"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/require"
)

// Accounts and identities stored before attached accounts and identity
// mailboxes existed read as top-level accounts and identities with no
// mailbox; removing a parent account makes its children top-level again.
func TestMigrationLinkedMailboxes(t *testing.T) {
	all := store.ForkMigrations
	var before []store.ForkMigration // every fork step but this one
	for _, m := range all {
		if m.Name != "linked-mailboxes" {
			before = append(before, m)
		}
	}
	store.ForkMigrations = before
	defer func() { store.ForkMigrations = all }()
	path := filepath.Join(t.TempDir(), "linked.db")
	db, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "INSERT INTO accounts(id,email) VALUES (1,'me@example.com'), (2,'shared@example.com')")
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "INSERT INTO identities(id,account_id,email) VALUES (1,1,'contact@example.com')")
	require.NoError(t, err)
	require.NoError(t, db.Close())

	store.ForkMigrations = all
	db, err = store.Open(t.Context(), path)
	require.NoError(t, err)
	defer db.Close()
	rows, err := db.Query(t.Context(), "SELECT a.parent_id, i.mailbox FROM accounts a JOIN identities i ON i.account_id = a.id")
	require.NoError(t, err)
	require.Len(t, rows.Values, 1)
	require.Nil(t, rows.Values[0][0])
	require.Equal(t, "off", store.Str(rows.Values[0][1]))
	_, err = db.Execute(t.Context(), "INSERT INTO drafts(id,account_id,mode,body_html,updated_at) VALUES (1,1,'reply','',1)")
	require.NoError(t, err)
	rows, err = db.Query(t.Context(), "SELECT group_cc FROM drafts WHERE id = 1")
	require.NoError(t, err)
	require.Equal(t, "", store.Str(rows.Values[0][0]), "a draft's group Cc: none")

	_, err = db.Execute(t.Context(), "UPDATE accounts SET parent_id = 1 WHERE id = 2")
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "DELETE FROM accounts WHERE id = 1")
	require.NoError(t, err)
	rows, err = db.Query(t.Context(), "SELECT parent_id FROM accounts WHERE id = 2")
	require.NoError(t, err)
	require.Nil(t, rows.Values[0][0], "ON DELETE SET NULL")
}
