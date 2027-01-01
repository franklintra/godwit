package syncserver

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Deleted records take room too: a stolen token cannot fill the disk with them.
func TestDeletedTakeRoom(t *testing.T) {
	e := start(t, t.TempDir(), 1<<20)
	e.joinAs(tokenA, e.code(), bothKeys)
	big := write("shared", rec1, 0, 1, strings.Repeat("x", 2<<20))
	big.Deleted = true
	st, out := e.do(tokenA, "POST", "/v1/records", map[string]any{"writes": []Write{big}})
	require.Equal(t, 507, st, string(out))
	small := write("shared", rec2, 0, 1, "gone")
	small.Deleted = true
	e.put(tokenA, small)
}

// A full server still hears that a device sends a draft, which is a little
// more in a record it has: no mail waits for room.
func TestLittleMoreFits(t *testing.T) {
	e := start(t, t.TempDir(), 1<<20)
	e.joinAs(tokenA, e.code(), bothKeys)
	e.put(tokenA, write("shared", rec1, 0, 1, strings.Repeat("x", 500<<10)))
	e.put(tokenA, write("shared", rec2, 0, 1, strings.Repeat("x", 200<<10)))
	for n := 64 << 10; n > 0; n /= 2 { // to the last page
		for i := 0; ; i++ {
			if st, _ := e.do(tokenA, "PUT", fmt.Sprintf("/v1/blobs/shared/bbbbbbbbbbbbbbbb%dn%d", n, i), make([]byte, n)); st != 204 {
				break
			}
		}
	}
	st, _ := e.do(tokenA, "POST", "/v1/records", map[string]any{"writes": []Write{write("shared", "cccccccccccccccc1", 0, 1, strings.Repeat("x", 8<<10))}})
	require.Equal(t, 507, st)
	e.put(tokenA, write("shared", rec1, 1, 2, strings.Repeat("x", 500<<10+200)))
}

// No version leaves the next device without one to write.
func TestLastVersion(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	e.joinAs(tokenA, e.code(), bothKeys)
	st, _ := e.do(tokenA, "POST", "/v1/records", map[string]any{"writes": []Write{write("shared", rec1, 0, math.MaxInt64, "x")}})
	require.Equal(t, 400, st)
	e.put(tokenA, write("shared", rec1, 0, 5000, "a server put back gets the version the device has"))
}
