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

// The child of TestBodiesMoveKilled: it moves bodies until it is killed.
func TestBodiesMoveKilledChild(t *testing.T) {
	path := os.Getenv("GODWIT_MOVE_KILL_DB")
	if path == "" {
		t.Skip("run by TestBodiesMoveKilled")
	}
	db, err := store.Open(ctx, path)
	require.NoError(t, err)
	step := moveStep(t)
	for {
		res, err := step(ctx, db, store.Batch{Rows: 1, Bytes: 1 << 20})
		require.NoError(t, err)
		if !res.More {
			time.Sleep(time.Hour) // done: wait for the kill
		}
		time.Sleep(time.Millisecond)
	}
}

// A process killed (SIGKILL) in the middle of the move leaves every body
// in exactly one place, reading as before, and the full-text index intact;
// the next start goes on and ends with the index byte for byte the same.
func TestBodiesMoveKilled(t *testing.T) {
	path, want := inlineDB(t, 140)
	before := func() string {
		db := beforeBodies(t, path)
		defer db.Close()
		return ftsHash(t, db)
	}()
	for round := range 3 {
		cmd := osexec.Command(os.Args[0], "-test.run", "^TestBodiesMoveKilledChild$")
		cmd.Env = append(os.Environ(), "GODWIT_MOVE_KILL_DB="+path)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		require.NoError(t, cmd.Start())
		// Kill once the child has moved some rows, at a moment that differs
		// from round to round.
		moved := func() int64 {
			raw, err := sqlite.Open(ctx, path, sqlite.OpenOptions{ReadOnly: true})
			if err != nil {
				return 0
			}
			defer raw.Close()
			rows, err := raw.Query(ctx, "SELECT count(*) FROM message_bodies")
			if err != nil || len(rows.Values) == 0 {
				return 0
			}
			return store.Int(rows.Values[0][0])
		}
		from, start := moved(), time.Now()
		for moved() <= from {
			require.Less(t, time.Since(start), 30*time.Second, "the child moves nothing")
			time.Sleep(time.Millisecond)
		}
		time.Sleep(time.Duration(rand.IntN(20_000)) * time.Microsecond)
		require.NoError(t, syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL))
		_ = cmd.Wait()

		db := openPath(t, path)
		ftsIntact(t, db)
		onePlace(t, db, want)
		require.Positive(t, countOf(t, db, inlineCount), "round %d: the kill landed before the end of the move", round)
		require.NoError(t, db.Close())
	}
	db := openPath(t, path)
	assert.Equal(t, store.BackfillPending, moveState(t, db))
	step := moveStep(t)
	for {
		res, err := step(ctx, db, store.Batch{Rows: 16, Bytes: 1 << 20})
		require.NoError(t, err)
		if !res.More {
			break
		}
	}
	assert.Equal(t, store.BackfillDone, moveState(t, db))
	onePlace(t, db, want)
	assert.Equal(t, before, ftsHash(t, db))
	ftsIntact(t, db)
}
