package syncserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/stretchr/testify/require"
)

type env struct {
	t     *testing.T
	dir   string
	store *Store
	url   string
	stop  func()
}

func start(t *testing.T, dir string, maxBytes int64) *env {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	store, err := Open(ctx, dir, maxBytes)
	require.NoError(t, err)
	srv := httptest.NewUnstartedServer(NewServer(ctx, store))
	srv.Start()
	stop := sync.OnceFunc(func() { srv.CloseClientConnections(); cancel(); srv.Close(); store.Close() })
	t.Cleanup(stop)
	return &env{t, dir, store, srv.URL, stop}
}

func (e *env) do(token, method, path string, body any) (int, []byte) {
	e.t.Helper()
	var r io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		r = bytes.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		require.NoError(e.t, err)
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.url+path, r)
	require.NoError(e.t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	require.NoError(e.t, err)
	return res.StatusCode, out
}

func (e *env) code(scopes ...string) string {
	if scopes == nil {
		scopes = Scopes
	}
	c, _, err := e.store.Enrol(context.Background(), scopes, len(scopes) == 1)
	require.NoError(e.t, err)
	return c
}

func (e *env) joinAs(token, code string, keys map[string]string) (int, string) {
	st, out := e.do(token, "POST", "/v1/join", joinRequest{Code: code, Name: "sealed", Kind: "mac", Keys: keys})
	return st, string(out)
}

var bothKeys = map[string]string{"shared": "s", "private": "p"}

const (
	tokenA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tokenB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	tokenC = "cccccccccccccccccccccccccccccccc"
	rec1   = "aaaaaaaaaaaaaaaa1"
	rec2   = "aaaaaaaaaaaaaaaa2"
)

func (e *env) put(token string, ws ...Write) []Result {
	e.t.Helper()
	st, out := e.do(token, "POST", "/v1/records", map[string]any{"writes": ws})
	require.Equal(e.t, 200, st, string(out))
	var a struct{ Results []Result }
	require.NoError(e.t, json.Unmarshal(out, &a))
	return a.Results
}

func (e *env) feed(token, query string) Changes {
	e.t.Helper()
	st, out := e.do(token, "GET", "/v1/changes?"+query, nil)
	require.Equal(e.t, 200, st, string(out))
	var c Changes
	require.NoError(e.t, json.Unmarshal(out, &c))
	return c
}

func write(scope, id string, base, version int64, data string, blobs ...string) Write {
	return Write{Record: Record{Scope: scope, ID: id, Version: version, Data: []byte(data)}, Base: base, Blobs: blobs}
}

func TestJoin(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	code := e.code()
	st, out := e.joinAs(tokenA, "nothing", bothKeys)
	require.Equal(t, 403, st, out)
	st, out = e.joinAs(tokenA, code, map[string]string{"shared": "s"})
	require.Equal(t, 409, st, out)
	st, out = e.joinAs(tokenA, code, bothKeys)
	require.Equal(t, 200, st, out)
	st, again := e.joinAs(tokenA, code, bothKeys) // its answer was lost
	require.Equal(t, 200, st)
	require.Equal(t, out, again)
	st, _ = e.joinAs(tokenB, code, bothKeys) // one use
	require.Equal(t, 403, st)
	st, _ = e.joinAs(tokenB, e.code(), map[string]string{"shared": "s", "private": "other"})
	require.Equal(t, 409, st, "another key than the account's")

	late := e.code()
	e.store.now = func() time.Time { return time.Now().Add(EnrolTTL + time.Minute) }
	st, _ = e.joinAs(tokenB, late, bothKeys)
	require.Equal(t, 403, st, "expired")
	e.store.now = time.Now

	// A device invites: another of the user's, or a program with less.
	st, raw := e.do(tokenA, "POST", "/v1/invites", map[string]any{"scopes": []string{"shared"}, "program": true})
	require.Equal(t, 200, st)
	var inv struct{ Code string }
	require.NoError(t, json.Unmarshal(raw, &inv))
	st, out = e.joinAs(tokenB, inv.Code, map[string]string{"shared": "s"})
	require.Equal(t, 200, st, out)
	st, _ = e.do(tokenB, "POST", "/v1/invites", map[string]any{"scopes": []string{"private"}})
	require.Equal(t, 400, st, "more than it has")
	st, _ = e.do(tokenB, "POST", "/v1/invites", map[string]any{"scopes": []string{"shared"}})
	require.Equal(t, 400, st, "a program brings nobody in")
}

func TestScopesAndVersions(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	e.joinAs(tokenA, e.code(), bothKeys)
	e.joinAs(tokenB, e.code("shared"), map[string]string{"shared": "s"})
	require.Equal(t, []Result{{}, {}}, e.put(tokenA, write("shared", rec1, 0, 1, "one"), write("private", rec2, 0, 1, "two")))
	c := e.feed(tokenB, "since=0")
	require.Len(t, c.Records, 1)
	require.Equal(t, "one", string(c.Records[0].Data))
	st, _ := e.do(tokenB, "POST", "/v1/records", map[string]any{"writes": []Write{write("private", rec2, 1, 2, "x")}})
	require.Equal(t, 400, st)
	st, _ = e.do(tokenB, "GET", "/v1/blobs/private/"+rec1, nil)
	require.Equal(t, 404, st)

	r := e.put(tokenB, write("shared", rec1, 0, 1, "mine"))
	require.True(t, r[0].Conflict)
	require.Equal(t, "one", string(r[0].Current.Data))
	require.Equal(t, []Result{{}}, e.put(tokenB, write("shared", rec1, 1, 5, "five")))
	require.Equal(t, int64(5), e.feed(tokenA, fmt.Sprintf("since=%d", c.Seq)).Records[0].Version)
	r = e.put(tokenA, write("shared", "bbbbbbbbbbbbbbbb", 3, 4, "x"))
	require.True(t, r[0].Conflict && r[0].Current == nil)
	for _, bad := range []Write{write("shared", rec1, 5, 5, "x"), write("shared", "Mary", 0, 1, "x"), write("shared", rec1, 5, 6, ""), write("none", rec1, 0, 1, "x")} {
		st, _ = e.do(tokenA, "POST", "/v1/records", map[string]any{"writes": []Write{bad}})
		require.Equal(t, 400, st)
	}
}

// Of many devices that write the same version, one is told that it did.
func TestOneWriterWins(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	e.joinAs(tokenA, e.code(), bothKeys)
	e.joinAs(tokenB, e.code(), bothKeys)
	for v := range int64(20) {
		var wg sync.WaitGroup
		var mu sync.Mutex
		won := 0
		for i := range 8 {
			wg.Go(func() {
				r := e.put([]string{tokenA, tokenB}[i%2], write("shared", rec1, v, v+1, fmt.Sprint(i)))
				mu.Lock()
				defer mu.Unlock()
				if !r[0].Conflict {
					won++
				}
			})
		}
		wg.Wait()
		require.Equal(t, 1, won)
	}
}

func TestWaiting(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	e.joinAs(tokenA, e.code(), bothKeys)
	e.joinAs(tokenB, e.code(), bothKeys)
	c := e.feed(tokenA, "since=0")
	type got struct {
		c    Changes
		st   int
		took time.Duration
	}
	ask := func(token string) chan got {
		ch := make(chan got, 1)
		go func() {
			at := time.Now()
			st, out := e.do(token, "GET", fmt.Sprintf("/v1/changes?since=%d&devices=%d&wait=30", c.Seq, c.Devices), nil)
			g := got{st: st, took: time.Since(at)}
			_ = json.Unmarshal(out, &g.c)
			ch <- g
		}()
		time.Sleep(150 * time.Millisecond)
		return ch
	}
	a := ask(tokenA)
	e.put(tokenA, write("shared", rec2, 0, 1, "its own")) // wakes only the other
	select {
	case <-a:
		t.Fatal("woken by its own write")
	case <-time.After(200 * time.Millisecond):
	}
	e.put(tokenB, write("shared", rec1, 0, 1, "hello"))
	g := <-a
	require.Less(t, g.took, 5*time.Second)
	require.Len(t, g.c.Records, 2)

	c = e.feed(tokenA, "since=0")
	b := ask(tokenB)
	st, _ := e.do(tokenA, "DELETE", "/v1/devices/"+deviceID(e, tokenB), nil)
	require.Equal(t, 204, st)
	require.Equal(t, 401, (<-b).st, "a removed device hears it at once")
	st, _ = e.do(tokenB, "GET", "/v1/changes?since=0", nil)
	require.Equal(t, 401, st)
}

func deviceID(e *env, token string) string {
	d, err := e.store.device(context.Background(), token)
	require.NoError(e.t, err)
	return d.ID
}

func TestPages(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	e.joinAs(tokenA, e.code(), bothKeys)
	for i := range 6 {
		for j := range 100 {
			_, err := e.store.write(context.Background(), Device{ID: "x", Scopes: Scopes}, []Write{write("shared", fmt.Sprintf("rrrrrrrrrrrrrrrr%d", i*100+j), 0, 1, "x")})
			require.NoError(t, err)
		}
	}
	seen, since := map[string]bool{}, int64(0)
	for range 10 {
		c := e.feed(tokenA, fmt.Sprintf("since=%d", since))
		for _, r := range c.Records {
			seen[r.ID] = true
		}
		if since = c.Seq; !c.More {
			break
		}
	}
	require.Len(t, seen, 600)
}

func TestFiles(t *testing.T) {
	e := start(t, t.TempDir(), 3<<20)
	e.joinAs(tokenA, e.code(), bothKeys)
	r := e.put(tokenA, write("shared", rec1, 0, 1, "draft", rec2))
	require.Equal(t, []string{rec2}, r[0].Missing)
	require.Empty(t, e.feed(tokenA, "since=0").Records, "no record without its files")
	file := bytes.Repeat([]byte("f"), 1<<20)
	for range 2 {
		st, _ := e.do(tokenA, "PUT", "/v1/blobs/shared/"+rec2, file)
		require.Equal(t, 204, st)
	}
	require.Equal(t, []Result{{}}, e.put(tokenA, write("shared", rec1, 0, 1, "draft", rec2)))
	st, out := e.do(tokenA, "GET", "/v1/blobs/shared/"+rec2, nil)
	require.Equal(t, 200, st)
	require.Equal(t, file, out)
	st, _ = e.do(tokenA, "PUT", "/v1/blobs/shared/"+rec1, bytes.Repeat([]byte("g"), 3<<20))
	require.Equal(t, 507, st, "no room")
	st, _ = e.do(tokenA, "PUT", "/v1/blobs/shared/"+rec1, make([]byte, maxBlob+1))
	require.Equal(t, 413, st)

	sweep := func(after time.Duration) {
		e.store.now = func() time.Time { return time.Now().Add(after) }
		require.NoError(t, e.store.sweep(context.Background()))
		e.store.now = time.Now
	}
	sweep(blobGrace * 2)
	st, _ = e.do(tokenA, "GET", "/v1/blobs/shared/"+rec2, nil)
	require.Equal(t, 200, st, "a draft names it")
	w := write("shared", rec1, 1, 2, "gone")
	w.Deleted = true
	require.Equal(t, []Result{{}}, e.put(tokenA, w))
	sweep(0)
	st, _ = e.do(tokenA, "GET", "/v1/blobs/shared/"+rec2, nil)
	require.Equal(t, 200, st, "it may be on its way into another")
	sweep(blobGrace * 2)
	st, _ = e.do(tokenA, "GET", "/v1/blobs/shared/"+rec2, nil)
	require.Equal(t, 404, st)
}

// A copy restored is another database to the devices, whatever its seq is.
func TestBackup(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	e.joinAs(tokenA, e.code(), bothKeys)
	e.put(tokenA, write("shared", rec1, 0, 1, "one"))
	file := filepath.Join(t.TempDir(), "copy.db")
	require.NoError(t, e.store.Backup(context.Background(), file))
	require.Error(t, e.store.Backup(context.Background(), file), "never over another")
	st, err := os.Stat(file)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), st.Mode().Perm())
	epoch := e.feed(tokenA, "since=0").Epoch
	e.stop()

	dir := t.TempDir()
	require.NoError(t, os.Rename(file, filepath.Join(dir, "sync.db")))
	f := start(t, dir, 1<<30)
	c := f.feed(tokenA, "since=0")
	require.Len(t, c.Records, 1)
	require.NotEqual(t, epoch, c.Epoch)
	require.NotEmpty(t, c.Epoch)
}

func TestLimits(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	e.joinAs(tokenA, e.code(), bothKeys)
	busy := false
	for range strangerBurst + 5 {
		st, _ := e.do(tokenC, "GET", "/v1/devices", nil)
		busy = busy || st == 429
	}
	require.True(t, busy, "strangers are slowed down")
	st, _ := e.do(tokenA, "GET", "/v1/devices", nil)
	require.Equal(t, 200, st, "the user's devices are not")
	st, _ = e.do("", "GET", "/v1/changes?since=0", nil)
	require.Contains(t, []int{401, 429}, st)
}

// What was granted survives a power cut, and room is given back.
func TestDatabaseModes(t *testing.T) {
	e := start(t, t.TempDir(), 1<<30)
	for pragma, want := range map[string]any{"synchronous": int64(2), "journal_mode": "wal", "auto_vacuum": int64(2)} {
		rows, err := e.store.db.Query(context.Background(), "PRAGMA "+pragma)
		require.NoError(t, err)
		require.Equal(t, want, rows.Values[0][0], pragma)
	}
}

// Nothing in the log or the database says whose account it is or what is in it.
func TestNothingReadable(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)
	dir := t.TempDir()
	e := start(t, dir, 1<<30)
	e.joinAs(tokenA, e.code(), bothKeys)
	e.put(tokenA, write("shared", rec1, 0, 1, "sealed"))
	e.do(tokenA, "PUT", "/v1/blobs/shared/"+rec2, []byte("sealed"))
	e.do(tokenA, "GET", "/v1/blobs/shared/"+rec2, nil)
	require.Contains(t, log.String(), "GET /v1/blobs/{scope}/{id}")
	for _, secret := range []string{tokenA, rec1, rec2, deviceID(e, tokenA)} {
		require.NotContains(t, log.String(), secret)
	}
	e.stop()
	db, err := sqlite.Open(context.Background(), filepath.Join(dir, "sync.db"), sqlite.OpenOptions{})
	require.NoError(t, err)
	defer db.Close()
	rows, err := db.Query(context.Background(), "SELECT token FROM devices")
	require.NoError(t, err)
	require.False(t, strings.Contains(fmt.Sprint(rows.Values), tokenA), "tokens are hashed")
}
