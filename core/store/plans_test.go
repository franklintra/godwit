package store_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Open and Close run no ANALYZE and no PRAGMA optimize, so the database
// holds no sqlite_stat1 and the planner decides on the schema alone: the
// plans the tests pin (TestHotPlans, TestScanIndexPlans,
// TestCountAndListPlans in core) are the plans on every store. A step
// that adds planner statistics must first show that no hot plan gets
// worse with them (docs/perf/PLAN.md, 3C).
func TestOpenAddsNoPlannerStats(t *testing.T) {
	path := filepath.Join(t.TempDir(), "godwit.db")
	for i := range 2 {
		db, err := store.Open(ctx, path)
		require.NoError(t, err)
		_, err = db.Execute(ctx, `INSERT INTO accounts(email) VALUES (?)`, fmt.Sprint(i, "@x"))
		require.NoError(t, err)
		_, err = db.Query(ctx, `SELECT count(*) FROM messages WHERE account_id = 1`)
		require.NoError(t, err)
		require.NoError(t, db.Close())
	}
	db, err := store.Open(ctx, path)
	require.NoError(t, err)
	defer db.Close()
	rows, err := db.Query(ctx, `SELECT count(*) FROM sqlite_master WHERE name LIKE 'sqlite_stat%'`)
	require.NoError(t, err)
	assert.Equal(t, int64(0), store.Int(rows.Values[0][0]))
}
