package store_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// forkDB94 is a database as the fork build on upstream 1.45 left it:
// user_version 94 and every fork step, the Apple relay tables included,
// with a row in each fork object the test reads back.
func forkDB94(t *testing.T) string {
	t.Helper()
	all, base := store.Migrations, store.ForkBase
	store.Migrations, store.ForkBase = all[:94], 94
	defer func() { store.Migrations, store.ForkBase = all, base }()
	path := filepath.Join(t.TempDir(), "godwit.db")
	db, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	assert.Equal(t, int64(94), userVersion(t, db))
	require.True(t, hasTable(t, db, "apple_relay_mail"), "the fork step made it")
	for _, q := range []string{
		`INSERT INTO accounts(id, email, server_drafts, compose_format) VALUES (1, 'me@example.com', 1, 'plain')`,
		`INSERT INTO accounts(id, email, parent_id) VALUES (2, 'shared@example.com', 1)`,
		`INSERT INTO identities(id, account_id, email) VALUES (1, 1, 'alias@example.com')`,
		`INSERT INTO drafts(id, account_id, mode, headers, read_receipt, identity_id, format, openpgp_sign) VALUES (1, 1, 'new', '[{"Name":"X-A","Value":"1"}]', 1, 1, 'plain', 1)`,
		`INSERT INTO messages(id, account_id) VALUES (1, 1)`,
		`INSERT INTO apple_relay_mail(message_id, relay, alias, sender_email, verified) VALUES (1, 'no-reply_at_shop_example_x@privaterelay.appleid.com', 'abc@privaterelay.appleid.com', 'no-reply@shop.example', 1)`,
		`INSERT INTO apple_relay_drafts(draft_id, alias) VALUES (1, 'abc@privaterelay.appleid.com')`,
	} {
		_, err := db.Execute(t.Context(), q)
		require.NoError(t, err, q)
	}
	require.NoError(t, db.Close())
	return path
}

// The fork database at 94 reaches 1.48's 104: migration 96 skips the Apple
// relay tables the fork step made, 99 and 101-104 skip the attached account,
// plain text, server drafts and OpenPGP objects the fork steps made, 95, 97,
// 98, 100 and 102 run, and every fork column, table and row is kept.
func TestForkUpgrade94To148(t *testing.T) {
	require.Len(t, store.Migrations, 104)
	path := forkDB94(t)
	db, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	defer db.Close()
	assert.Equal(t, int64(104), userVersion(t, db))
	assert.True(t, hasColumn(t, db, "accounts", "send_username"), "migration 95 ran")
	assert.True(t, hasColumn(t, db, "accounts", "imap_poll_minutes"), "migration 97 ran")
	assert.True(t, hasColumn(t, db, "folders", "snapshot_needed"), "migration 98 ran")
	assert.True(t, hasColumn(t, db, "messages", "sent_at"), "migration 100 ran")
	for _, m := range store.ForkMigrations {
		for _, s := range m.Stmts {
			ok, err := store.ForkObjectExists(t.Context(), db, s)
			require.NoError(t, err)
			assert.True(t, ok, "fork step %s: %s", m.Name, s)
		}
	}
	rows, err := db.Query(t.Context(), `SELECT a.server_drafts, a.compose_format, b.parent_id, d.headers, d.read_receipt, d.identity_id, d.format, d.openpgp_sign
		FROM accounts a, accounts b, drafts d WHERE a.id = 1 AND b.id = 2 AND d.id = 1`)
	require.NoError(t, err)
	require.Len(t, rows.Values, 1)
	r := rows.Values[0]
	assert.Equal(t, int64(1), store.Int(r[0]))
	assert.Equal(t, "plain", store.Str(r[1]))
	assert.Equal(t, int64(1), store.Int(r[2]))
	assert.Equal(t, `[{"Name":"X-A","Value":"1"}]`, store.Str(r[3]))
	assert.Equal(t, int64(1), store.Int(r[4]))
	assert.Equal(t, int64(1), store.Int(r[5]))
	assert.Equal(t, "plain", store.Str(r[6]))
	assert.Equal(t, int64(1), store.Int(r[7]))
	rows, err = db.Query(t.Context(), `SELECT m.verified, d.alias FROM apple_relay_mail m, apple_relay_drafts d WHERE m.message_id = 1 AND d.draft_id = 1`)
	require.NoError(t, err)
	require.Len(t, rows.Values, 1, "the relay rows the fork stored stay")
	assert.Equal(t, int64(1), store.Int(rows.Values[0][0]))
	assert.Equal(t, "abc@privaterelay.appleid.com", store.Str(rows.Values[0][1]))
	require.NoError(t, db.Close())

	db, err = store.Open(t.Context(), path)
	require.NoError(t, err, "a second open changes nothing")
	assert.Equal(t, int64(104), userVersion(t, db))
}

// Without the fork steps (stock 1.46), migration 96 meets the tables the
// fork made and fails: the skip is what lets this build open the database.
func TestStock146FailsOnFork94(t *testing.T) {
	path := forkDB94(t)
	stock := filepath.Join(t.TempDir(), "stock.db")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(stock, data, 0o600))
	all := store.ForkMigrations
	store.ForkMigrations = nil
	defer func() { store.ForkMigrations = all }()
	_, err = store.Open(t.Context(), stock)
	require.ErrorContains(t, err, "apple_relay_mail")
}
