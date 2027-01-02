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

// slow begins a request and sends half of it; end sends the rest.
func (e *env) slow(token, method, path string, body []byte) (end func() int) {
	r, w := io.Pipe()
	req, err := http.NewRequest(method, e.url+path, r)
	require.NoError(e.t, err)
	req.Header.Set("Authorization", "Bearer "+token)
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
	require.NoError(e.t, err)
	return func() int {
		_, _ = w.Write(body[len(body)/2:])
		w.Close()
		return <-got
	}
}

// A request that a device began before it was taken out writes nothing after.
func TestRemovedWhileWriting(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	e.joinAs(tokenA, e.code(), bothKeys)
	e.joinAs(tokenB, e.code(), bothKeys)
	raw, err := json.Marshal(map[string]any{"writes": []Write{write("shared", rec1, 0, 1, "late")}})
	require.NoError(t, err)
	records := e.slow(tokenB, "POST", "/v1/records", raw)
	file := e.slow(tokenB, "PUT", "/v1/blobs/shared/"+rec2, []byte("late file"))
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

// One device has a few files in the server's memory, whatever it sends, and
// its drafts do not wait for them.
func TestFilesAtOnce(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	e.joinAs(tokenA, e.code(), bothKeys)
	var ends []func() int
	for i := range maxFiles {
		ends = append(ends, e.slow(tokenA, "PUT", fmt.Sprintf("/v1/blobs/shared/%s%d", rec1, i), []byte("a file")))
	}
	time.Sleep(100 * time.Millisecond)
	one := make(chan int, 1)
	go func() {
		st, _ := e.do(tokenA, "PUT", "/v1/blobs/shared/"+rec2, []byte("one more"))
		one <- st
	}()
	select {
	case <-one:
		t.Fatal("it did not wait")
	case <-time.After(200 * time.Millisecond):
	}
	e.put(tokenA, write("shared", rec1, 0, 1, "a draft"))
	for _, end := range ends {
		require.Equal(t, 204, end())
	}
	require.Equal(t, 204, <-one)
}

// A server started on an empty folder must not look like one that took the
// device out: the device would forget its keys. After a reset it does.
func TestEmptyServerTakesNobodyOut(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	status, _ := e.do("a-token-of-the-real-server", "GET", "/v1/changes?since=0", nil)
	require.Equal(t, http.StatusServiceUnavailable, status)
	require.NoError(t, e.store.Reset(context.Background()))
	status, _ = e.do("a-token-of-the-real-server", "GET", "/v1/changes?since=0", nil)
	require.Equal(t, http.StatusUnauthorized, status)
}
