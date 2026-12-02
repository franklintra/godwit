//go:build unix

package store_test

import (
	"math/rand/v2"
	"os"
	osexec "os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The child of TestBodiesZstdKilled: it compresses until it is killed.
func TestBodiesZstdKilledChild(t *testing.T) {
	path := os.Getenv("GODWIT_ZSTD_KILL_DB")
	if path == "" {
		t.Skip("run by TestBodiesZstdKilled")
	}
	db, err := store.Open(ctx, path)
	require.NoError(t, err)
	step := zstdStep(t)
	for {
		res, err := step(ctx, db, store.Batch{Rows: 1, Bytes: 1 << 20})
		require.NoError(t, err)
		if !res.More {
			time.Sleep(time.Hour) // done: wait for the kill
		}
		time.Sleep(time.Millisecond)
	}
}

// A process killed (SIGKILL) in the middle of the compress phase leaves a
// database whose bodies all read as before; the next start goes on.
func TestBodiesZstdKilled(t *testing.T) {
	path, want := movedDB(t, 140)
	kills := 0
	for round := range 3 {
		cmd := osexec.Command(os.Args[0], "-test.run", "^TestBodiesZstdKilledChild$")
		cmd.Env = append(os.Environ(), "GODWIT_ZSTD_KILL_DB="+path)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		require.NoError(t, cmd.Start())
		// Kill once the child has compressed some rows, at a moment that
		// differs from round to round.
		raw, err := sqlite.Open(ctx, path, sqlite.OpenOptions{ReadOnly: true})
		require.NoError(t, err)
		compressed := func() int64 {
			rows, err := raw.Query(ctx, "SELECT count(*) FROM message_bodies WHERE typeof(body_html) = 'blob'")
			if err != nil || len(rows.Values) == 0 {
				return 0
			}
			return store.Int(rows.Values[0][0])
		}
		from, start := compressed(), time.Now()
		for compressed() <= from {
			require.Less(t, time.Since(start), 30*time.Second, "the child compresses nothing")
			time.Sleep(time.Millisecond)
		}
		raw.Close()
		time.Sleep(time.Duration(rand.IntN(20_000)) * time.Microsecond)
		require.NoError(t, syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL))
		_ = cmd.Wait()
		kills++

		db := openPath(t, path)
		ftsIntact(t, db)
		require.Equal(t, want, helperBodies(t, db), "round %d: every body reads as before after the kill", round)
		require.NoError(t, db.Close())
	}
	db := openPath(t, path)
	assert.Equal(t, store.BackfillPending, zstdState(t, db))
	runSteps(t, db, zstdStep(t), store.Batch{Rows: 16, Bytes: 1 << 20}, nil)
	assert.Equal(t, store.BackfillDone, zstdState(t, db))
	assert.Equal(t, want, helperBodies(t, db))
	assert.Positive(t, blobs(t, db))
	assert.Equal(t, 3, kills)
}
