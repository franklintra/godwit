package mcprelay

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// out collects what the relay writes, one message a line.
type out struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *out) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *out) messages(t *testing.T) []map[string]any {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	var ms []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(o.buf.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &m), line)
		ms = append(ms, m)
	}
	return ms
}

// byID is the reply to id among ms.
func byID(t *testing.T, ms []map[string]any, id float64) map[string]any {
	t.Helper()
	for _, m := range ms {
		if m["id"] == id {
			return m
		}
	}
	t.Fatalf("no reply to %v in %v", id, ms)
	return nil
}

func methods(ms []map[string]any) []string {
	var out []string
	for _, m := range ms {
		if s, ok := m["method"].(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// fakeEndpoint answers like Godwit's MCP endpoint: tok is the token it takes.
type fakeEndpoint struct {
	tok     atomic.Value // string
	protos  sync.Map     // method -> MCP-Protocol-Version it was sent with
	toolErr string
}

func (f *fakeEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/health" {
		w.Write([]byte(`{"ok":true,"version":"test"}`))
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.tok.Load().(string) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	b, _ := io.ReadAll(r.Body)
	json.Unmarshal(b, &m)
	f.protos.Store(m.Method, r.Header.Get("MCP-Protocol-Version"))
	if len(m.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var result string
	switch m.Method {
	case "initialize":
		result = `{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"godwit","version":"test"}}`
	case "tools/list":
		result = `{"tools":[{"name":"list_accounts","inputSchema":{"type":"object"}}]}`
	case "tools/call":
		result = `{"content":[{"type":"text","text":"no accounts"}]}`
	default:
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(m.ID) + `,"error":{"code":-32601,"message":"method not found"}}`))
		return
	}
	if r.Header.Get("X-SSE") != "" || m.Method == "tools/call" { // the stream form too
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":" + string(m.ID) + ",\"result\":" + result + "}\n\n"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(m.ID) + `,"result":` + result + `}`))
}

func newFake(tok string) *fakeEndpoint {
	f := &fakeEndpoint{}
	f.tok.Store(tok)
	return f
}

const (
	initLine  = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	initdLine = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	listLine  = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	callLine  = `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_accounts","arguments":{}}}`
	pingLine  = `{"jsonrpc":"2.0","id":4,"method":"ping"}`
	otherLine = `{"jsonrpc":"2.0","id":5,"method":"prompts/get","params":{"name":"x"}}`
)

func lines(ls ...string) io.Reader { return strings.NewReader(strings.Join(ls, "\n") + "\n") }

func TestRelayForwards(t *testing.T) {
	f := newFake("tok")
	srv := httptest.NewServer(f)
	defer srv.Close()
	o := &out{}
	cache := filepath.Join(t.TempDir(), "cache.json")
	r := &Relay{URL: srv.URL + "/mcp", Token: func() (string, error) { return "tok", nil }, CachePath: cache, Out: o}
	require.NoError(t, r.Run(t.Context(), lines(initLine, initdLine, listLine, callLine, otherLine, "not json", "[1]")))

	ms := o.messages(t)
	assert.Equal(t, "godwit", byID(t, ms, 1)["result"].(map[string]any)["serverInfo"].(map[string]any)["name"])
	assert.Len(t, byID(t, ms, 2)["result"].(map[string]any)["tools"], 1)
	assert.Equal(t, "no accounts", byID(t, ms, 3)["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"], "from an event stream")
	assert.Equal(t, "method not found", byID(t, ms, 5)["error"].(map[string]any)["message"])
	var errs []string
	for _, m := range ms {
		if m["id"] == nil {
			errs = append(errs, m["error"].(map[string]any)["message"].(string))
		}
	}
	assert.ElementsMatch(t, []string{"parse error", "batches are not supported"}, errs)
	assert.Len(t, ms, 6, "a notification gets no reply")

	p, _ := f.protos.Load("initialize")
	assert.Equal(t, "", p, "initialize goes without a version")
	p, _ = f.protos.Load("tools/list")
	assert.Equal(t, "2025-06-18", p, "then the one it agreed")

	var c map[string]json.RawMessage
	b, err := os.ReadFile(cache)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &c))
	assert.Contains(t, c, "initialize")
	assert.Contains(t, c, "tools/list")
	assert.NotContains(t, c, "tools/call")
}

// deadURL is an endpoint nothing listens on.
func deadURL(t *testing.T) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return "http://127.0.0.1:" + strconv.Itoa(port) + "/mcp", port
}

// While the endpoint is down, initialize and the lists answer from the
// cache, a tool call is a tool error saying why, and the rest an error.
func TestRelayDown(t *testing.T) {
	url, _ := deadURL(t)
	cache := filepath.Join(t.TempDir(), "cache.json")
	require.NoError(t, os.WriteFile(cache, []byte(`{"initialize":{"protocolVersion":"2025-03-26","capabilities":{"tools":{}},"serverInfo":{"name":"godwit","version":"1"}},"tools/list":{"tools":[{"name":"list_accounts"}]}}`), 0o600))
	o := &out{}
	r := &Relay{URL: url, Token: func() (string, error) { return "tok", nil }, CachePath: cache, Out: o, DownText: "Godwit is down", Poll: time.Hour}
	require.NoError(t, r.Run(t.Context(), lines(initLine, listLine, callLine, pingLine, otherLine)))

	ms := o.messages(t)
	init := byID(t, ms, 1)["result"].(map[string]any)
	assert.Equal(t, "2025-06-18", init["protocolVersion"], "the client's version")
	assert.Equal(t, map[string]any{"listChanged": true}, init["capabilities"].(map[string]any)["tools"])
	assert.Equal(t, "list_accounts", byID(t, ms, 2)["result"].(map[string]any)["tools"].([]any)[0].(map[string]any)["name"])
	call := byID(t, ms, 3)["result"].(map[string]any)
	assert.Equal(t, true, call["isError"])
	assert.Equal(t, "Godwit is down", call["content"].([]any)[0].(map[string]any)["text"])
	assert.Equal(t, map[string]any{}, byID(t, ms, 4)["result"])
	assert.Equal(t, "Godwit is down", byID(t, ms, 5)["error"].(map[string]any)["message"])
}

// With nothing cached, initialize still answers, so the client starts.
func TestRelayDownNoCache(t *testing.T) {
	url, _ := deadURL(t)
	o := &out{}
	r := &Relay{URL: url, Out: o, Poll: time.Hour}
	require.NoError(t, r.Run(t.Context(), lines(initLine, listLine)))
	ms := o.messages(t)
	init := byID(t, ms, 1)["result"].(map[string]any)
	assert.Equal(t, "godwit", init["serverInfo"].(map[string]any)["name"])
	assert.Contains(t, byID(t, ms, 2)["error"].(map[string]any)["message"], "does not answer")
}

// A 401 reads the token again once: it may have been rotated.
func TestRelayRereadsToken(t *testing.T) {
	f := newFake("new")
	srv := httptest.NewServer(f)
	defer srv.Close()
	var reads atomic.Int32
	o := &out{}
	r := &Relay{URL: srv.URL + "/mcp", Out: o, Token: func() (string, error) {
		if reads.Add(1) == 1 {
			return "old", nil
		}
		return "new", nil
	}}
	require.NoError(t, r.Run(t.Context(), lines(callLine)))
	assert.Equal(t, "no accounts", byID(t, o.messages(t), 3)["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"])

	f.tok.Store("other")
	o2 := &out{}
	r2 := &Relay{URL: srv.URL + "/mcp", Out: o2, Token: func() (string, error) { return "new", nil }}
	require.NoError(t, r2.Run(t.Context(), lines(callLine)))
	res := byID(t, o2.messages(t), 3)["result"].(map[string]any)
	assert.Equal(t, true, res["isError"])
	assert.Contains(t, res["content"].([]any)[0].(map[string]any)["text"], "godwit mcp token")
}

// An endpoint that does not answer gets Godwit started once, and the
// request goes through once it answers.
func TestRelayStartsGodwit(t *testing.T) {
	url, port := deadURL(t)
	var starts atomic.Int32
	var srv *http.Server
	defer func() {
		if srv != nil {
			srv.Close()
		}
	}()
	o := &out{}
	r := &Relay{URL: url, Out: o, Token: func() (string, error) { return "tok", nil }, Wait: 10 * time.Second,
		Start: func() (<-chan struct{}, error) {
			starts.Add(1)
			go func() {
				time.Sleep(300 * time.Millisecond) // the backend takes a moment
				ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
				if err != nil {
					return
				}
				srv = &http.Server{Handler: newFake("tok")}
				srv.Serve(ln)
			}()
			return nil, nil
		}}
	require.NoError(t, r.Run(t.Context(), lines(initLine, listLine)))
	ms := o.messages(t)
	assert.Equal(t, "test", byID(t, ms, 1)["result"].(map[string]any)["serverInfo"].(map[string]any)["version"], "the live reply, not a fallback")
	assert.Len(t, byID(t, ms, 2)["result"].(map[string]any)["tools"], 1)
	assert.Equal(t, int32(1), starts.Load())
}

// A start whose process ends at once (a Godwit runs already, without the
// endpoint) stops the wait: the client hears why without waiting it out.
func TestRelayStartExited(t *testing.T) {
	url, _ := deadURL(t)
	o := &out{}
	r := &Relay{URL: url, Out: o, Wait: time.Minute, Poll: time.Hour, DownText: "down",
		Start: func() (<-chan struct{}, error) {
			c := make(chan struct{})
			close(c)
			return c, nil
		}}
	begin := time.Now()
	require.NoError(t, r.Run(t.Context(), lines(callLine)))
	assert.Less(t, time.Since(begin), 10*time.Second)
	assert.Equal(t, true, byID(t, o.messages(t), 3)["result"].(map[string]any)["isError"])
}

// Once the endpoint is back, the poll tells the client its lists may have
// changed, and requests go through again.
func TestRelayRecovers(t *testing.T) {
	url, port := deadURL(t)
	inR, inW := io.Pipe()
	o := &out{}
	r := &Relay{URL: url, Out: o, Token: func() (string, error) { return "tok", nil }, Poll: 50 * time.Millisecond}
	done := make(chan error, 1)
	go func() { done <- r.Run(context.Background(), inR) }()

	io.WriteString(inW, initLine+"\n")
	require.Eventually(t, func() bool { return len(o.messages(t)) == 1 }, 5*time.Second, 10*time.Millisecond)
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	require.NoError(t, err)
	srv := &http.Server{Handler: newFake("tok")}
	go srv.Serve(ln)
	defer srv.Close()
	require.Eventually(t, func() bool { return len(methods(o.messages(t))) == 3 }, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, listChanged, methods(o.messages(t)))

	io.WriteString(inW, listLine+"\n")
	inW.Close()
	require.NoError(t, <-done)
	assert.Len(t, byID(t, o.messages(t), 2)["result"].(map[string]any)["tools"], 1)
}
