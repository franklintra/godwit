package mcphttp_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/mcptoken"
	"github.com/godwit-email/godwit/mcphttp"
	"github.com/godwit-email/godwit/rpc"
	"github.com/godwit-email/godwit/rpcbind"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// endpoint is a Server on e's Local API, as the backend runs it.
type endpoint struct {
	srv       *mcphttp.Server
	tokenPath string
	statuses  chan core.MCPHTTPStatus
}

func newEndpoint(t *testing.T, e *coretest.Env) *endpoint {
	t.Helper()
	dir, err := os.MkdirTemp("", "gw") // Unix socket paths are short
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	ls, err := rpcbind.Listen(dir, e.Svc, "test")
	require.NoError(t, err)
	go ls.Serve(context.Background())
	t.Cleanup(func() { ls.Close() })
	w, err := mcptoken.NewWatcher(mcptoken.Path(dir))
	require.NoError(t, err)
	ep := &endpoint{tokenPath: w.Path(), statuses: make(chan core.MCPHTTPStatus, 16)}
	ep.srv = mcphttp.NewServer(mcphttp.Options{
		Version: "test",
		Token:   w.Token,
		Dial: func() (*rpc.Client, error) {
			return rpc.Dial(dir, rpc.RoleMCP, "godwit-mcp-http/test", rpcbind.NewCodec())
		},
		Logf: t.Logf,
	}, func(st core.MCPHTTPStatus) { ep.statuses <- st })
	t.Cleanup(ep.srv.Close)
	return ep
}

// start listens on a port of the system's choosing and returns the base URL.
func (ep *endpoint) start(t *testing.T) string {
	t.Helper()
	st := ep.srv.Apply(mcphttp.Config{On: true, LocalAPI: true, Port: 0})
	require.Equal(t, core.MCPHTTPListening, st.State, st.Error)
	return "http://127.0.0.1:" + strconv.Itoa(st.Port)
}

func (ep *endpoint) token(t *testing.T) string {
	t.Helper()
	tok, err := mcptoken.Read(ep.tokenPath)
	require.NoError(t, err)
	return tok
}

// do sends a request with the given headers ("Host" sets the Host).
func do(t *testing.T, method, url, body string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	require.NoError(t, err)
	for k, v := range headers {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`

func mcpHeaders(tok string) map[string]string {
	h := map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
	if tok != "" {
		h["Authorization"] = "Bearer " + tok
	}
	return h
}

func TestHealthNeedsNoToken(t *testing.T) {
	ep := newEndpoint(t, coretest.New(t, coretest.WithoutAutoSync()))
	base := ep.start(t)
	resp, body := do(t, http.MethodGet, base+"/health", "", nil)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	var h map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &h))
	assert.Equal(t, map[string]any{"ok": true, "version": "test"}, h)

	resp, _ = do(t, http.MethodPost, base+"/health", "", nil) // only GET is open
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestBearerToken(t *testing.T) {
	ep := newEndpoint(t, coretest.New(t, coretest.WithoutAutoSync()))
	base := ep.start(t)
	tok := ep.token(t)
	assert.Len(t, tok, 43, "32 bytes in unpadded URL-safe base64")
	for _, c := range []struct {
		name, path string
		headers    map[string]string
		want       int
	}{
		{"none", "/mcp", mcpHeaders(""), http.StatusUnauthorized},
		{"wrong", "/mcp", mcpHeaders(tok[:42] + "x"), http.StatusUnauthorized},
		{"prefix", "/mcp", mcpHeaders(tok[:20]), http.StatusUnauthorized},
		{"basic", "/mcp", map[string]string{"Authorization": "Basic " + tok, "Content-Type": "application/json", "Accept": "application/json, text/event-stream"}, http.StatusUnauthorized},
		{"right", "/mcp", mcpHeaders(tok), http.StatusOK},
		{"scheme case", "/mcp", map[string]string{"Authorization": "bearer " + tok, "Content-Type": "application/json", "Accept": "application/json, text/event-stream"}, http.StatusOK},
		{"alias", "/godwit/mcp", mcpHeaders(tok), http.StatusOK},
		{"other path, no token", "/other", mcpHeaders(""), http.StatusUnauthorized},
		{"other path", "/other", mcpHeaders(tok), http.StatusNotFound},
	} {
		resp, body := do(t, http.MethodPost, base+c.path, initialize, c.headers)
		assert.Equal(t, c.want, resp.StatusCode, "%s: %s", c.name, body)
		if c.want == http.StatusUnauthorized {
			assert.Equal(t, `Bearer realm="godwit"`, resp.Header.Get("WWW-Authenticate"), c.name)
			assert.NotContains(t, body, tok, c.name)
		}
		if c.want == http.StatusOK {
			assert.Contains(t, body, `"serverInfo":{"name":"godwit"`, c.name)
		}
	}
}

// A request naming a host or origin that is not loopback is refused, even
// /health and with the token: a web page reaching 127.0.0.1 by DNS
// rebinding sends its own name.
func TestLoopbackHostAndOrigin(t *testing.T) {
	ep := newEndpoint(t, coretest.New(t, coretest.WithoutAutoSync()))
	base := ep.start(t)
	port := strings.TrimPrefix(base, "http://127.0.0.1:")
	tok := ep.token(t)
	with := func(extra map[string]string) map[string]string {
		h := mcpHeaders(tok)
		for k, v := range extra {
			h[k] = v
		}
		return h
	}
	for _, c := range []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"evil host", with(map[string]string{"Host": "evil.example:" + port}), http.StatusForbidden},
		{"evil host resolving here", with(map[string]string{"Host": "127.0.0.1.nip.io:" + port}), http.StatusForbidden},
		{"evil origin", with(map[string]string{"Origin": "http://evil.example"}), http.StatusForbidden},
		{"null origin", with(map[string]string{"Origin": "null"}), http.StatusForbidden},
		{"localhost host", with(map[string]string{"Host": "localhost:" + port}), http.StatusOK},
		{"ipv6 host", with(map[string]string{"Host": "[::1]:" + port}), http.StatusOK},
		{"loopback origin", with(map[string]string{"Origin": "http://localhost:3000"}), http.StatusOK},
	} {
		resp, body := do(t, http.MethodPost, base+"/mcp", initialize, c.headers)
		assert.Equal(t, c.want, resp.StatusCode, "%s: %s", c.name, body)
	}
	resp, _ := do(t, http.MethodGet, base+"/health", "", map[string]string{"Host": "evil.example"})
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
}

// bearer adds the token to every request, as a client's configured header.
type bearer struct {
	tok string
	rt  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return b.rt.RoundTrip(r)
}

func connect(t *testing.T, url, tok string) *mcp.ClientSession {
	t.Helper()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(),
		&mcp.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: bearer{tok, http.DefaultTransport}}}, nil)
	require.NoError(t, err)
	t.Cleanup(func() { cs.Close() })
	return cs
}

func text(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	require.Len(t, res.Content, 1)
	return res.Content[0].(*mcp.TextContent).Text
}

// The tools over HTTP are godwit mcp's, on an mcp-role connection: the
// same list, the same calls, the user's 通过 MCP 发送 and the mcp audit
// source.
func TestToolsOverHTTP(t *testing.T) {
	e := coretest.New(t, coretest.WithoutAutoSync())
	ctx := t.Context()
	ep := newEndpoint(t, e)
	base := ep.start(t)
	cs := connect(t, base+"/mcp", ep.token(t))

	tools, err := cs.ListTools(ctx, nil)
	require.NoError(t, err)
	names := make([]string, len(tools.Tools))
	for i, tl := range tools.Tools {
		names[i] = tl.Name
	}
	assert.Contains(t, names, "send_draft")
	assert.Contains(t, names, "list_accounts")
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_accounts"})
	require.NoError(t, err)
	assert.Equal(t, "no accounts", text(t, res))

	acc := e.AddAccount(t, "alice@example.com")
	st, err := e.Svc.GetSettings(ctx)
	require.NoError(t, err)
	st.MCPSend = core.MCPSendOff
	_, err = e.Svc.SetSettings(ctx, st)
	require.NoError(t, err)
	alias := connect(t, base+"/godwit/mcp", ep.token(t)) // a new connection, as each stateless request is
	res, err = alias.CallTool(ctx, &mcp.CallToolParams{Name: "create_draft", Arguments: map[string]any{"to": []string{"bob@example.com"}, "subject": "hi", "body": "hello"}})
	require.NoError(t, err)
	require.False(t, res.IsError, text(t, res))
	drafts, err := e.Svc.ListDrafts(ctx, acc.ID)
	require.NoError(t, err)
	require.Len(t, drafts, 1)
	res, err = alias.CallTool(ctx, &mcp.CallToolParams{Name: "send_draft", Arguments: map[string]any{"draft_id": drafts[0].ID, "revision": drafts[0].Revision}})
	require.NoError(t, err)
	assert.True(t, res.IsError)
	assert.Contains(t, text(t, res), "sending through MCP is off")
	out, err := e.Svc.ListOutbox(ctx, acc.ID)
	require.NoError(t, err)
	assert.Empty(t, out)
}

// A rotated token applies from the next request: the old one is refused.
func TestTokenRotation(t *testing.T) {
	ep := newEndpoint(t, coretest.New(t, coretest.WithoutAutoSync()))
	base := ep.start(t)
	old := ep.token(t)
	tok, err := mcptoken.Rotate(ep.tokenPath)
	require.NoError(t, err)
	require.NotEqual(t, old, tok)
	resp, _ := do(t, http.MethodPost, base+"/mcp", initialize, mcpHeaders(old))
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	resp, _ = do(t, http.MethodPost, base+"/mcp", initialize, mcpHeaders(tok))
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	require.NoError(t, os.Remove(ep.tokenPath)) // gone: a new one, never the old
	resp, _ = do(t, http.MethodPost, base+"/mcp", initialize, mcpHeaders(tok))
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	resp, _ = do(t, http.MethodPost, base+"/mcp", initialize, mcpHeaders(ep.token(t)))
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func reachable(port int) bool {
	c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err == nil {
		c.Close()
	}
	return err == nil
}

// Apply starts, moves and stops the listener, says why it does not listen,
// and binds again once a busy port is free.
func TestApplyRestartsListener(t *testing.T) {
	ep := newEndpoint(t, coretest.New(t, coretest.WithoutAutoSync()))
	p1, p2 := freePort(t), freePort(t)

	st := ep.srv.Apply(mcphttp.Config{On: true, LocalAPI: true, Port: p1})
	require.Equal(t, core.MCPHTTPListening, st.State)
	assert.Equal(t, "http://127.0.0.1:"+strconv.Itoa(p1)+"/mcp", st.URL)
	assert.True(t, reachable(p1))
	assert.Equal(t, st, <-ep.statuses)
	assert.Equal(t, st, ep.srv.Status())

	assert.Equal(t, st, ep.srv.Apply(mcphttp.Config{On: true, LocalAPI: true, Port: p1}), "unchanged: nothing to do")
	assert.Empty(t, ep.statuses)

	st = ep.srv.Apply(mcphttp.Config{On: true, LocalAPI: true, Port: p2})
	require.Equal(t, core.MCPHTTPListening, st.State)
	assert.Equal(t, p2, st.Port)
	assert.False(t, reachable(p1), "the old port is closed")
	assert.True(t, reachable(p2))
	<-ep.statuses

	st = ep.srv.Apply(mcphttp.Config{On: true, LocalAPI: false, Port: p2})
	assert.Equal(t, core.MCPHTTPLocalAPIOff, st.State)
	assert.False(t, reachable(p2))
	<-ep.statuses

	busy, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p1))
	require.NoError(t, err)
	st = ep.srv.Apply(mcphttp.Config{On: true, LocalAPI: true, Port: p1})
	assert.Equal(t, core.MCPHTTPPortInUse, st.State)
	assert.Equal(t, p1, st.Port)
	<-ep.statuses
	busy.Close()
	st = ep.srv.Apply(mcphttp.Config{On: true, LocalAPI: true, Port: p1}) // the same settings again: it tries again
	assert.Equal(t, core.MCPHTTPListening, st.State)
	<-ep.statuses

	st = ep.srv.Apply(mcphttp.Config{On: false, LocalAPI: true, Port: p1})
	assert.Equal(t, core.MCPHTTPOff, st.State)
	assert.False(t, reachable(p1))
	<-ep.statuses

	ep.srv.Apply(mcphttp.Config{On: true, LocalAPI: true, Port: p1})
	ep.srv.Close()
	assert.False(t, reachable(p1), "Close stops it")
	assert.Equal(t, core.MCPHTTPOff, ep.srv.Apply(mcphttp.Config{On: true, LocalAPI: true, Port: p2}).State, "after Close Apply only reports")
	assert.False(t, reachable(p2))
}

// A draft written over HTTP is by who the client said it is in initialize,
// though the endpoint keeps no session, and never by who a header says.
func TestDraftIsByItsClient(t *testing.T) {
	e := coretest.New(t, coretest.WithoutAutoSync())
	acc := e.AddAccount(t, "alice@example.com")
	ep := newEndpoint(t, e)
	base := ep.start(t)
	write := func(agent string) string {
		h := mcpHeaders(ep.token(t))
		h["User-Agent"], h["X-Godwit-Client"] = agent, "Eve"
		if agent == "node" {
			_, body := do(t, http.MethodPost, base+"/mcp", strings.Replace(initialize, `"name":"t"`, `"name":"claude-code","title":"Claude Code"`, 1), h)
			require.Contains(t, body, "serverInfo")
		}
		_, body := do(t, http.MethodPost, base+"/mcp", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"create_draft","arguments":{"to":["bob@example.com"],"subject":"`+agent+`","body":"x"}}}`, h)
		require.Contains(t, body, "draft", body)
		l, err := e.Svc.ListDrafts(t.Context(), acc.ID)
		require.NoError(t, err)
		for _, d := range l {
			if d.Subject == agent {
				return d.Program
			}
		}
		t.Fatal("no draft")
		return ""
	}
	assert.Equal(t, "Claude Code", write("node"))
	assert.Equal(t, "my-script", write("my-script/2.1 (linux)"), "else what its requests say")
}
