package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/mcptoken"
	"github.com/godwit-email/godwit/rpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// setMCPHTTP saves MCP over HTTP's settings through c and waits for the
// backend's listener to say state.
func setMCPHTTP(t *testing.T, c *rpc.Client, on bool, port int, state string) core.MCPHTTPStatus {
	t.Helper()
	ctx := context.Background()
	var st core.Settings
	if err := c.Call(ctx, "GetSettings", &st); err != nil {
		t.Fatal(err)
	}
	st.MCPHTTP, st.MCPHTTPPort = on, port
	if err := c.Call(ctx, "SetSettings", &st, st); err != nil {
		t.Fatal(err)
	}
	var got core.MCPHTTPStatus
	deadline := time.Now().Add(10 * time.Second)
	for {
		if err := c.Call(ctx, "MCPHTTPStatus", &got); err != nil {
			t.Fatal(err)
		}
		if got.State == state && (port == 0 || got.Port == port) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("status %+v, want %s on %d", got, state, port)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func listening(port int) bool {
	c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err == nil {
		c.Close()
	}
	return err == nil
}

// The backend serves MCP over HTTP as the settings say: it starts, moves
// to another port and stops with them, without a restart.
func TestBackendFollowsMCPHTTPSettings(t *testing.T) {
	dir := shortDir(t)
	c, _, _ := startHeadless(t, dir)
	p1, p2 := freeTCPPort(t), freeTCPPort(t)

	var st core.MCPHTTPStatus
	if err := c.Call(context.Background(), "MCPHTTPStatus", &st); err != nil || st.State != core.MCPHTTPOff {
		t.Fatalf("MCPHTTPStatus = %+v, %v; want off by default", st, err)
	}
	st = setMCPHTTP(t, c, true, p1, core.MCPHTTPListening)
	if want := "http://127.0.0.1:" + strconv.Itoa(p1) + "/mcp"; st.URL != want {
		t.Errorf("URL %q, want %q", st.URL, want)
	}
	resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(p1) + "/health")
	if err != nil {
		t.Fatal(err)
	}
	var h struct {
		OK      bool
		Version string
	}
	json.NewDecoder(resp.Body).Decode(&h)
	resp.Body.Close()
	if !h.OK || h.Version == "" {
		t.Errorf("/health = %+v", h)
	}
	if _, err := os.Stat(mcptoken.Path(dir)); err != nil {
		t.Errorf("no token file once it listens: %v", err)
	}

	setMCPHTTP(t, c, true, p2, core.MCPHTTPListening)
	if listening(p1) || !listening(p2) {
		t.Errorf("after the move: %d listening %v, %d listening %v", p1, listening(p1), p2, listening(p2))
	}
	setMCPHTTP(t, c, false, p2, core.MCPHTTPOff)
	if listening(p2) {
		t.Error("still listening once off")
	}
}

// godwit mcp token prints the token the backend takes, as it is or as
// Claude Code's headersHelper wants it, and --rotate replaces it.
func TestMCPTokenCommand(t *testing.T) {
	dir := shortDir(t)
	token := func(args ...string) string {
		t.Helper()
		var stdout, stderr syncBuf
		if code := run(context.Background(), append([]string{"mcp", "token", "--data-dir", dir}, args...), nil, &stdout, &stderr); code != 0 {
			t.Fatalf("godwit mcp token %v: exit %d, %s", args, code, stderr.String())
		}
		return strings.TrimSpace(stdout.String())
	}
	tok := token()
	if len(tok) != 43 || token() != tok {
		t.Fatalf("token %q: want one 43-character token, the same each time", tok)
	}
	// Windows has no Unix mode bits; the profile directory's ACL guards the file there.
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(mcptoken.Path(dir)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("token file: %v, %v; want 0600", fi.Mode(), err)
		}
	}
	if got, want := token("--header-json"), `{"Authorization":"Bearer `+tok+`"}`; got != want {
		t.Errorf("--header-json = %s, want %s", got, want)
	}
	rotated := token("--rotate")
	if rotated == tok || token() != rotated {
		t.Errorf("--rotate gave %q (was %q), then %q", rotated, tok, token())
	}

	var stdout, stderr syncBuf
	if code := run(context.Background(), []string{"mcp", "token", "--data-dir", dir + "-missing"}, nil, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "no Godwit data directory") {
		t.Errorf("a missing data directory: exit %d, %q", code, stderr.String())
	}
}

// godwit mcp --relay serves the backend's tools on stdio through MCP over
// HTTP: the same list and calls as godwit mcp.
func TestMCPRelayToBackend(t *testing.T) {
	dir := shortDir(t)
	c, _, _ := startHeadless(t, dir)
	port := freeTCPPort(t)
	setMCPHTTP(t, c, true, port, core.MCPHTTPListening)

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	stderr := &syncBuf{}
	done := make(chan int, 1)
	go func() {
		done <- run(context.Background(), []string{"mcp", "--relay", "--data-dir", dir, "--url", "http://127.0.0.1:" + strconv.Itoa(port) + "/mcp"}, inR, outW, stderr)
		outW.Close()
	}()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).
		Connect(t.Context(), &mcp.IOTransport{Reader: outR, Writer: inW}, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil || len(res.Tools) == 0 {
		t.Fatalf("ListTools = %v, %v", res, err)
	}
	text, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_accounts"})
	if err != nil || text.IsError || text.Content[0].(*mcp.TextContent).Text != "no accounts" {
		t.Fatalf("list_accounts = %+v, %v", text, err)
	}
	cs.Close()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit code %d, stderr %q", code, stderr.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the relay did not exit when stdin closed")
	}

	// it sends the token to --url, so only to this machine
	var errOut syncBuf
	if code := run(context.Background(), []string{"mcp", "--relay", "--data-dir", dir, "--url", "http://example.com:" + strconv.Itoa(port) + "/mcp"}, strings.NewReader(""), io.Discard, &errOut); code != 2 || !strings.Contains(errOut.String(), "must name this machine") {
		t.Errorf("a foreign --url: exit %d, %q", code, errOut.String())
	}
}
