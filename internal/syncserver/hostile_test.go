package syncserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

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

// A request that a device began before it was taken out writes nothing after.
func TestRemovedWhileWriting(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	e.joinAs(tokenA, e.code(), bothKeys)
	e.joinAs(tokenB, e.code(), bothKeys)
	raw, err := json.Marshal(map[string]any{"writes": []Write{write("shared", rec1, 0, 1, "late")}})
	require.NoError(t, err)
	slow := func(method, path string, body []byte) (end func() int) {
		r, w := io.Pipe()
		req, err := http.NewRequest(method, e.url+path, r)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+tokenB)
		got := make(chan int, 1)
		go func() {
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				got <- 0
				return
			}
			res.Body.Close()
			got <- res.StatusCode
		}()
		_, err = w.Write(body[:len(body)/2])
		require.NoError(t, err)
		return func() int {
			_, _ = w.Write(body[len(body)/2:])
			w.Close()
			return <-got
		}
	}
	records := slow("POST", "/v1/records", raw)
	file := slow("PUT", "/v1/blobs/shared/"+rec2, []byte("late file"))
	time.Sleep(100 * time.Millisecond) // both are past the check of their token
	st, _ := e.do(tokenA, "DELETE", "/v1/devices/"+deviceID(e, tokenB), nil)
	require.Equal(t, 204, st)
	require.Equal(t, 401, records())
	require.Equal(t, 401, file())
	require.Empty(t, e.feed(tokenA, "since=0").Records)
}

// A device that was taken out does not come back with a key it made before.
func TestRemovedWithInvite(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	e.joinAs(tokenA, e.code(), bothKeys)
	e.joinAs(tokenB, e.code(), bothKeys)
	invite := func(token string) string {
		st, out := e.do(token, "POST", "/v1/invites", map[string]any{"scopes": Scopes})
		require.Equal(t, 200, st)
		var in struct{ Code string }
		require.NoError(t, json.Unmarshal(out, &in))
		return in.Code
	}
	code := invite(tokenB)
	st, _ := e.do(tokenA, "DELETE", "/v1/devices/"+deviceID(e, tokenB), nil)
	require.Equal(t, 204, st)
	st, _ = e.joinAs(tokenC, code, bothKeys)
	require.Equal(t, 403, st)

	// One that leaves by itself may come back with the key it was given: a
	// set-up code has it do that.
	e.joinAs(tokenB, e.code(), bothKeys)
	code = invite(tokenA)
	st, _ = e.do(tokenB, "DELETE", "/v1/devices/self", nil)
	require.Equal(t, 204, st)
	st, _ = e.joinAs(tokenC, code, bothKeys)
	require.Equal(t, 200, st)
}

// A disk that takes nothing more still gives what it has, and says what is wrong.
func TestReadsOnFullDisk(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	e.joinAs(tokenA, e.code(), bothKeys)
	e.put(tokenA, write("shared", rec1, 0, 1, "one"))
	_, err := e.store.db.Execute(context.Background(), "CREATE TRIGGER full BEFORE UPDATE OF seen_at ON devices BEGIN SELECT RAISE(FAIL, 'full'); END")
	require.NoError(t, err)
	e.store.now = func() time.Time { return time.Now().Add(time.Hour) } // when it was seen is to be written
	require.Len(t, e.feed(tokenA, "since=0").Records, 1)

	_, err = e.store.db.Query(context.Background(), "PRAGMA max_page_count = 1")
	require.NoError(t, err)
	st, out := e.do(tokenA, "PUT", "/v1/blobs/shared/"+rec2, make([]byte, 1<<20))
	require.Equal(t, 507, st, string(out))
}
