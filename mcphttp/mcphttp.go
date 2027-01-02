// Package mcphttp serves godwit mcp's tools over stateless streamable HTTP
// from the backend process (ADR 0057), on 127.0.0.1 only:
//
//	GET  /health       {"ok":true,"version":"…"}, the only request without the token
//	POST /mcp          the MCP endpoint (also /godwit/mcp, the address older setups use)
//
// Every other request needs "Authorization: Bearer <token>", the token in
// <dataDir>/mcp-http-token (package mcptoken). A request whose Host or
// Origin is not a loopback name is refused before anything else, so a web
// page cannot reach the endpoint by DNS rebinding.
//
// The tools are mcpserver's, run on an mcp-role connection to the Local
// API, as godwit mcp runs them: the role's allowlist, the access scope, the
// 通过 MCP 发送 setting, audit rows and untrusted markers hold the same.
package mcphttp

import (
	"bytes"
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/mcpserver"
	"github.com/godwit-email/godwit/rpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Paths of the endpoint.
const (
	PathMCP    = "/mcp"
	PathAlias  = "/godwit/mcp"
	PathHealth = "/health"
)

// Options configures Handler and Server.
type Options struct {
	Version string // /health's version and the MCP server's
	// Token is the bearer token now (mcptoken.Watcher.Token); read for each
	// request, so a rotation applies at once.
	Token func() (string, error)
	// Dial connects to the Local API as rpc.RoleMCP, as godwit mcp does. The
	// connection is kept and dialled again once it ends.
	Dial func() (*rpc.Client, error)
	// Peer serves the tools of a program's own Godwit (mcpserver.NewPeer).
	Peer bool
	// Logf logs what fails out of sight (nil: nothing). Lines carry no token
	// and no mail.
	Logf func(format string, args ...any)
}

func (o Options) logf(format string, args ...any) {
	if o.Logf != nil {
		o.Logf(format, args...)
	}
}

// Handler is the endpoint's HTTP handler. Close releases its Local API
// connection.
type Handler struct {
	opts Options
	mcp  http.Handler

	mu  sync.Mutex
	c   *rpc.Client
	srv *mcp.Server
	// names is what each client said it is in initialize, by its User-Agent:
	// its calls come without, as the endpoint keeps no session.
	names map[string]string
}

type serverKey struct{}

// NewHandler is the endpoint for opts.
func NewHandler(opts Options) *Handler {
	h := &Handler{opts: opts}
	h.mcp = mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		s, _ := r.Context().Value(serverKey{}).(*mcp.Server)
		return s
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return h
}

// ServeHTTP checks the Host and Origin, then the token, then routes.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !loopbackRequest(r) {
		http.Error(w, "loopback clients only", http.StatusForbidden)
		return
	}
	if r.URL.Path == PathHealth && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": h.opts.Version})
		return
	}
	if !h.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="godwit"`)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized: send Authorization: Bearer <token> (godwit mcp token)"})
		return
	}
	switch r.URL.Path {
	case PathMCP, PathAlias:
	case PathHealth:
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	default:
		http.NotFound(w, r)
		return
	}
	s, err := h.server()
	if err != nil {
		h.opts.logf("mcp over http: connecting to the Local API: %v", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"jsonrpc": "2.0", "id": nil,
			"error": map[string]any{"code": -32000, "message": "Godwit's Local API is not answering; is it on in Settings › AI apps?"}})
		return
	}
	h.name(r)
	h.mcp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), serverKey{}, s)))
}

// name puts the client's own name on r, for the drafts it writes.
func (h *Handler) name(r *http.Request) {
	agent := r.UserAgent()
	r.Header.Del(mcpserver.ClientHeader)
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(body), r.Body), r.Body}
	var m struct {
		Method string
		Params struct {
			ClientInfo struct{ Name, Title string }
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err == nil && bytes.Contains(body, []byte(`"initialize"`)) && json.Unmarshal(body, &m) == nil && m.Method == "initialize" {
		if len(h.names) >= 64 || h.names == nil {
			h.names = map[string]string{}
		}
		h.names[agent] = cmp.Or(m.Params.ClientInfo.Title, m.Params.ClientInfo.Name)
	}
	product, _, _ := strings.Cut(agent, "/")
	if name := cmp.Or(h.names[agent], product); !strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }) {
		r.Header.Set(mcpserver.ClientHeader, name)
	}
}

// authorized reports whether r carries the current token, compared in
// constant time.
func (h *Handler) authorized(r *http.Request) bool {
	scheme, given, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	tok, err := h.opts.Token()
	if err != nil {
		h.opts.logf("mcp over http: reading the token: %v", err)
		return false
	}
	return tok != "" && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(given)), []byte(tok)) == 1
}

// server is the MCP server on the current Local API connection, dialled
// again when the last one ended (the Local API was turned off and on).
func (h *Handler) server() (*mcp.Server, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.c != nil {
		select {
		case <-h.c.Done():
			h.c.Close()
			h.c, h.srv = nil, nil
		default:
			return h.srv, nil
		}
	}
	c, err := h.opts.Dial()
	if err != nil {
		return nil, err
	}
	h.c, h.srv = c, mcpserver.New(c, h.opts.Version)
	if h.opts.Peer {
		h.srv = mcpserver.NewPeer(c, h.opts.Version)
	}
	return h.srv, nil
}

// Close closes the Local API connection; a later request dials again.
func (h *Handler) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.c != nil {
		h.c.Close()
		h.c, h.srv = nil, nil
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// loopbackRequest reports whether r's Host, and its Origin if it has one,
// name a loopback address: 127.0.0.0/8, ::1 or localhost.
func loopbackRequest(r *http.Request) bool {
	if !LoopbackHost(hostOnly(r.Host)) {
		return false
	}
	origin, ok := r.Header["Origin"]
	if !ok {
		return true
	}
	if len(origin) != 1 {
		return false
	}
	u, err := url.Parse(origin[0])
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && LoopbackHost(u.Hostname())
}

// hostOnly is hostport without its port.
func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return strings.TrimSuffix(strings.TrimPrefix(hostport, "["), "]")
}

// LoopbackHost reports whether host h names a loopback address:
// 127.0.0.0/8, ::1 or localhost.
func LoopbackHost(h string) bool {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// Config is what the listener should do: serve on Port while On and the
// Local API is on.
type Config struct {
	On       bool // Settings.MCPHTTP
	LocalAPI bool // external access to the Local API is on
	Port     int
}

// Server runs the endpoint's listener as Apply says, on Host (127.0.0.1).
type Server struct {
	opts     Options
	host     string
	onStatus func(core.MCPHTTPStatus)
	h        *Handler

	mu     sync.Mutex
	cfg    Config
	http   *serving
	status core.MCPHTTPStatus
	closed bool
}

// NewServer is a stopped Server; onStatus (nil: none) hears each change of
// its status, outside its lock.
func NewServer(opts Options, onStatus func(core.MCPHTTPStatus)) *Server {
	return &Server{opts: opts, host: "127.0.0.1", onStatus: onStatus, h: NewHandler(opts),
		status: core.MCPHTTPStatus{State: core.MCPHTTPOff}}
}

// Status is the listener's status now.
func (s *Server) Status() core.MCPHTTPStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Apply starts, stops or moves the listener as c says and returns the
// status that results. It returns once the port is bound or failed.
func (s *Server) Apply(c Config) core.MCPHTTPStatus {
	s.mu.Lock()
	if s.closed {
		st := s.status
		s.mu.Unlock()
		return st
	}
	if c == s.cfg && (s.http != nil || !c.On || !c.LocalAPI) {
		st := s.status
		s.mu.Unlock()
		return st
	}
	old := s.http
	s.http, s.cfg = nil, c
	var st core.MCPHTTPStatus
	switch {
	case !c.On:
		st = core.MCPHTTPStatus{State: core.MCPHTTPOff, Port: c.Port}
	case !c.LocalAPI:
		st = core.MCPHTTPStatus{State: core.MCPHTTPLocalAPIOff, Port: c.Port}
	}
	s.mu.Unlock()
	if old != nil {
		stop(old)
	}
	if st.State == "" {
		var srv *serving
		srv, st = s.listen(c.Port)
		s.mu.Lock()
		if s.closed || s.cfg != c { // a Close or a newer Apply came meanwhile
			s.mu.Unlock()
			if srv != nil {
				stop(srv)
			}
			return s.Status()
		}
		s.http = srv
		s.mu.Unlock()
	}
	if st.State != core.MCPHTTPListening {
		s.h.Close() // no listener: no Local API connection held for it
	}
	s.setStatus(st)
	return st
}

// listen binds port and serves on it.
func (s *Server) listen(port int) (*serving, core.MCPHTTPStatus) {
	addr := net.JoinHostPort(s.host, strconv.Itoa(port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		state := core.MCPHTTPFailed
		if addrInUse(err) {
			state = core.MCPHTTPPortInUse
		}
		s.opts.logf("mcp over http: listening on %s: %v", addr, err)
		return nil, core.MCPHTTPStatus{State: state, Port: port, Error: err.Error()}
	}
	port = ln.Addr().(*net.TCPAddr).Port // port 0 (tests) picks one
	srv := &serving{srv: &http.Server{Handler: s.h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}, ln: ln}
	go func() {
		if err := srv.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.opts.logf("mcp over http: serving: %v", err)
			s.mu.Lock()
			mine := s.http == srv
			if mine {
				s.http = nil
			}
			s.mu.Unlock()
			if mine {
				s.setStatus(core.MCPHTTPStatus{State: core.MCPHTTPFailed, Port: port, Error: err.Error()})
			}
		}
	}()
	return srv, core.MCPHTTPStatus{State: core.MCPHTTPListening, Port: port, URL: fmt.Sprintf("http://%s%s", net.JoinHostPort(s.host, strconv.Itoa(port)), PathMCP)}
}

func (s *Server) setStatus(st core.MCPHTTPStatus) {
	s.mu.Lock()
	changed := st != s.status
	s.status = st
	s.mu.Unlock()
	if changed && s.onStatus != nil {
		s.onStatus(st)
	}
}

// Close stops the listener and closes the Local API connection; Apply does
// nothing afterwards but report it off.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	old := s.http
	s.http = nil
	s.status = core.MCPHTTPStatus{State: core.MCPHTTPOff}
	s.mu.Unlock()
	if old != nil {
		stop(old)
	}
	s.h.Close()
}

// serving is a listener and the server on it.
type serving struct {
	srv *http.Server
	ln  net.Listener
}

// stop shuts srv down, letting requests under way finish for a moment. It
// closes the listener itself too: Shutdown closes only the listeners Serve
// already tracks, and Serve runs on its own goroutine, so a stop right after
// listen would otherwise leave the port bound until that goroutine starts.
func stop(srv *serving) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if srv.srv.Shutdown(ctx) != nil {
		srv.srv.Close()
	}
	srv.ln.Close() // already closed when Serve tracked it
}

// addrInUse reports whether err is a port another socket holds
// (EADDRINUSE; WSAEADDRINUSE on Windows).
func addrInUse(err error) bool {
	var errno syscall.Errno
	return errors.Is(err, syscall.EADDRINUSE) || errors.As(err, &errno) && errno == 10048
}
