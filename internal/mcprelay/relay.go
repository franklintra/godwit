// Package mcprelay is `godwit mcp --relay`: an MCP server on stdio that
// forwards every JSON-RPC message to Godwit's MCP endpoint over HTTP (ADR
// 0062), for clients that speak only stdio. It holds no MCP server of its
// own, so the client sees exactly the tools, schemas and instructions the
// backend serves.
//
// While the endpoint does not answer:
//   - the relay starts Godwit's backend once (Start) and waits for it;
//   - initialize and the list methods answer from the last good replies,
//     kept in CachePath, so a client starting meanwhile still gets the tools;
//   - tools/call returns a tool error saying why, and anything else a
//     JSON-RPC error with the same text;
//   - every request tries the endpoint again, and a poll of /health sends
//     notifications/*/list_changed once it is back.
package mcprelay

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// protocolFallback is the protocol version sent before initialize answered.
const protocolFallback = "2025-06-18"

// cachedMethods answer from the cache while the endpoint is down.
var cachedMethods = map[string]bool{
	"initialize": true, "tools/list": true, "resources/list": true, "resources/templates/list": true, "prompts/list": true,
}

var listChanged = []string{"notifications/tools/list_changed", "notifications/resources/list_changed", "notifications/prompts/list_changed"}

// Relay forwards stdio to URL. Set the fields before Run.
type Relay struct {
	URL   string                 // the MCP endpoint, http://127.0.0.1:47620/mcp
	Token func() (string, error) // the bearer token, read again after a 401
	// Start starts Godwit in the background (nil: never); exited, if not
	// nil, receives once the started process ends, which it does at once
	// when a Godwit runs already.
	Start     func() (exited <-chan struct{}, err error)
	CachePath string        // where the last good list replies are kept ("" keeps none)
	Out       io.Writer     // stdout
	Wait      time.Duration // how long a started Godwit has to answer, 45 s
	Poll      time.Duration // the /health poll while down, 10 s
	// CallTimeout bounds a tools/call, 330 s; ShortTimeout anything else, 10 s.
	CallTimeout, ShortTimeout time.Duration
	// DownText says why the endpoint does not answer (a default if "").
	DownText string

	outMu    sync.Mutex
	mu       sync.Mutex
	token    string
	protocol string
	cache    map[string]json.RawMessage
	degraded bool
	polling  bool
	started  time.Time // the last Start, which is not repeated within Wait
	client   *http.Client
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

func (m message) hasID() bool { return len(m.ID) > 0 && string(m.ID) != "null" }

// errDown is the endpoint not taking the connection, or not answering a
// short request in time.
type errDown struct{ err error }

func (e errDown) Error() string { return e.err.Error() }

func (r *Relay) defaults() {
	if r.Wait <= 0 {
		r.Wait = 45 * time.Second
	}
	if r.Poll <= 0 {
		r.Poll = 10 * time.Second
	}
	if r.CallTimeout <= 0 {
		r.CallTimeout = 330 * time.Second
	}
	if r.ShortTimeout <= 0 {
		r.ShortTimeout = 10 * time.Second
	}
	if r.DownText == "" {
		r.DownText = "Godwit's MCP endpoint at " + r.URL + " does not answer"
	}
	r.client = &http.Client{Transport: &http.Transport{
		Proxy:       nil, // loopback: never through a proxy
		DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
	}}
	r.cache = r.loadCache()
	if r.Token != nil {
		r.token, _ = r.Token() // a missing token: the endpoint answers 401 and the client sees why
	}
}

// Run relays the messages read from in until it ends, then waits a little
// for the requests still under way.
func (r *Relay) Run(ctx context.Context, in io.Reader) error {
	r.defaults()
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 64<<20)
	var wg sync.WaitGroup
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if line[0] == '[' {
			r.write(errorReply(json.RawMessage("null"), -32600, "batches are not supported"))
			continue
		}
		var m message
		if err := json.Unmarshal(line, &m); err != nil {
			r.write(errorReply(json.RawMessage("null"), -32700, "parse error"))
			continue
		}
		raw := append(json.RawMessage(nil), line...)
		if m.Method == "initialize" { // what follows depends on the version it agrees
			r.handle(ctx, m, raw)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.handle(ctx, m, raw)
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	case <-ctx.Done():
	}
	return sc.Err()
}

// handle forwards one message and writes what comes back.
func (r *Relay) handle(ctx context.Context, m message, raw []byte) {
	status, replies, err := r.post(ctx, m, raw)
	var down errDown
	if errors.As(err, &down) && r.startGodwit(ctx) {
		status, replies, err = r.post(ctx, m, raw)
	}
	if err == nil && status == http.StatusUnauthorized && r.Token != nil {
		if tok, terr := r.Token(); terr == nil { // rotated since it was read: once
			r.mu.Lock()
			r.token = tok
			r.mu.Unlock()
			status, replies, err = r.post(ctx, m, raw)
		}
	}
	switch {
	case errors.As(err, &down):
		if m.hasID() {
			r.write(r.fallback(m, r.DownText))
		}
		return
	case err != nil:
		if m.hasID() {
			r.write(errorReply(m.ID, -32000, "Godwit's MCP endpoint failed: "+err.Error()))
		}
		return
	case status == http.StatusUnauthorized:
		if m.hasID() {
			r.write(r.fallback(m, "Godwit refused the MCP token; check it with `godwit mcp token`"))
		}
		return
	}
	answered := false
	for _, rep := range replies {
		var rm message
		if json.Unmarshal(rep, &rm) == nil && m.hasID() && rm.Method == "" && bytes.Equal(rm.ID, m.ID) {
			answered = true
			r.answered(m, rm)
		}
		r.write(rep)
	}
	if m.hasID() && !answered {
		r.write(errorReply(m.ID, -32000, fmt.Sprintf("Godwit's MCP endpoint answered HTTP %d with no reply", status)))
	}
}

// post sends one message; it returns the HTTP status and the messages that
// came back.
func (r *Relay) post(ctx context.Context, m message, raw []byte) (int, []json.RawMessage, error) {
	timeout := r.ShortTimeout
	if m.Method == "tools/call" {
		timeout = r.CallTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	r.mu.Lock()
	tok, proto := r.token, r.protocol
	r.mu.Unlock()
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if m.Method != "initialize" {
		req.Header.Set("MCP-Protocol-Version", cmp.Or(proto, protocolFallback))
	}
	resp, err := r.client.Do(req)
	if err != nil {
		var ne net.Error
		if isRefused(err) || m.Method != "tools/call" && errors.As(err, &ne) && ne.Timeout() {
			return 0, nil, errDown{err}
		}
		return 0, nil, err
	}
	defer resp.Body.Close()
	if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return resp.StatusCode, sseMessages(resp.Body), nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return 0, nil, err
	}
	body = bytes.TrimSpace(body)
	if len(body) == 0 || resp.StatusCode == http.StatusUnauthorized {
		return resp.StatusCode, nil, nil
	}
	if body[0] == '[' {
		var list []json.RawMessage
		if json.Unmarshal(body, &list) != nil {
			return resp.StatusCode, nil, nil
		}
		return resp.StatusCode, list, nil
	}
	if !json.Valid(body) || body[0] != '{' {
		return resp.StatusCode, nil, nil
	}
	return resp.StatusCode, []json.RawMessage{body}, nil
}

// answered notes a good reply: the protocol version initialize agreed, a
// list for the cache, and a recovery.
func (r *Relay) answered(m message, reply message) {
	if len(reply.Result) == 0 || reply.Result[0] != '{' {
		return
	}
	if m.Method == "initialize" {
		var res struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(reply.Result, &res) == nil && res.ProtocolVersion != "" {
			r.mu.Lock()
			r.protocol = res.ProtocolVersion
			r.mu.Unlock()
		}
	}
	if cachedMethods[m.Method] && !hasCursor(m.Params) {
		r.remember(m.Method, reply.Result)
	}
	r.recovered()
}

// startGodwit starts Godwit when Start is set and it was not started within
// Wait, then waits for the endpoint's /health; it reports whether the
// endpoint answers now.
func (r *Relay) startGodwit(ctx context.Context) bool {
	if r.Start == nil {
		return false
	}
	r.mu.Lock()
	if !r.started.IsZero() && time.Since(r.started) < r.Wait {
		r.mu.Unlock()
		return false
	}
	r.started = time.Now()
	r.mu.Unlock()
	exited, err := r.Start()
	if err != nil {
		return false
	}
	deadline := time.Now().Add(r.Wait)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for time.Now().Before(deadline) {
		if r.healthy(ctx) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-exited: // a Godwit runs already, without this endpoint: no use waiting
			return r.healthy(ctx)
		case <-tick.C:
		}
	}
	return false
}

// healthURL is URL's /health.
func (r *Relay) healthURL() string {
	u, err := url.Parse(r.URL)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host + "/health"
}

// healthy reports whether the endpoint's /health answers ok.
func (r *Relay) healthy(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.healthURL(), nil)
	if err != nil {
		return false
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var h struct {
		OK bool `json:"ok"`
	}
	return resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&h) == nil && h.OK
}

// fallback is the reply made here when the endpoint cannot answer m: from
// the cache for initialize and the lists, else an error saying text.
func (r *Relay) fallback(m message, text string) []byte {
	if m.Method == "ping" {
		return mustJSON(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{}})
	}
	if cachedMethods[m.Method] && !hasCursor(m.Params) {
		r.mu.Lock()
		res, ok := r.cache[m.Method]
		r.mu.Unlock()
		if !ok && m.Method == "initialize" {
			res = mustJSON(map[string]any{"capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "godwit", "version": "relay"}})
			ok = true
		}
		if ok {
			if m.Method == "initialize" {
				res = r.degradedInit(res, m.Params)
			}
			r.degrade()
			return mustJSON(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": res})
		}
	}
	if m.Method == "tools/call" {
		r.degrade()
		return mustJSON(map[string]any{"jsonrpc": "2.0", "id": m.ID,
			"result": map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": true}})
	}
	r.degrade()
	return errorReply(m.ID, -32000, text)
}

// degradedInit is a cached initialize result with the client's protocol
// version and list_changed announced, so the client listens for the
// notifications sent once the endpoint is back.
func (r *Relay) degradedInit(res json.RawMessage, params json.RawMessage) json.RawMessage {
	var out map[string]any
	if json.Unmarshal(res, &out) != nil || out == nil {
		out = map[string]any{}
	}
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	if v, _ := out["protocolVersion"].(string); p.ProtocolVersion != "" || v == "" {
		out["protocolVersion"] = cmp.Or(p.ProtocolVersion, protocolFallback)
	}
	r.mu.Lock()
	r.protocol, _ = out["protocolVersion"].(string)
	r.mu.Unlock()
	caps, _ := out["capabilities"].(map[string]any)
	if caps == nil {
		caps = map[string]any{}
	}
	for _, kind := range []string{"tools", "resources", "prompts"} {
		c, present := caps[kind].(map[string]any)
		if !present && kind != "tools" {
			continue
		}
		if c == nil {
			c = map[string]any{}
		}
		c["listChanged"] = true
		caps[kind] = c
	}
	out["capabilities"] = caps
	return mustJSON(out)
}

// degrade marks the endpoint down and starts the /health poll.
func (r *Relay) degrade() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.degraded = true
	if r.polling {
		return
	}
	r.polling = true
	go r.poll()
}

func (r *Relay) poll() {
	for {
		time.Sleep(r.Poll)
		r.mu.Lock()
		down := r.degraded
		if !down {
			r.polling = false
		}
		r.mu.Unlock()
		if !down {
			return
		}
		if r.healthy(context.Background()) {
			r.recovered()
		}
	}
}

// recovered tells the client the lists may have changed, once per outage.
func (r *Relay) recovered() {
	r.mu.Lock()
	was := r.degraded
	r.degraded = false
	r.mu.Unlock()
	if !was {
		return
	}
	for _, method := range listChanged {
		r.write(mustJSON(map[string]any{"jsonrpc": "2.0", "method": method}))
	}
}

func (r *Relay) loadCache() map[string]json.RawMessage {
	c := map[string]json.RawMessage{}
	if r.CachePath == "" {
		return c
	}
	if b, err := os.ReadFile(r.CachePath); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	return c
}

// remember keeps result as method's last good reply, on disk too.
func (r *Relay) remember(method string, result json.RawMessage) {
	r.mu.Lock()
	if bytes.Equal(r.cache[method], result) {
		r.mu.Unlock()
		return
	}
	r.cache[method] = append(json.RawMessage(nil), result...)
	b, err := json.Marshal(r.cache)
	r.mu.Unlock()
	if err != nil || r.CachePath == "" {
		return
	}
	f, err := os.CreateTemp(filepath.Dir(r.CachePath), "."+filepath.Base(r.CachePath)+"-*")
	if err != nil {
		return
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), r.CachePath)
	}
	if err != nil {
		os.Remove(f.Name())
	}
}

// write writes one message as a line on Out, compacted: a newline inside
// it would end the message for the client.
func (r *Relay) write(b []byte) {
	var line bytes.Buffer
	if json.Compact(&line, b) != nil {
		return
	}
	line.WriteByte('\n')
	r.outMu.Lock()
	defer r.outMu.Unlock()
	r.Out.Write(line.Bytes())
}

func errorReply(id json.RawMessage, code int, text string) []byte {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return mustJSON(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": text}})
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func hasCursor(params json.RawMessage) bool {
	var p struct {
		Cursor *string `json:"cursor"`
	}
	return json.Unmarshal(params, &p) == nil && p.Cursor != nil && *p.Cursor != ""
}

// isRefused reports whether err is the endpoint not taking the connection.
func isRefused(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// sseMessages are the JSON-RPC messages of a text/event-stream body.
func sseMessages(body io.Reader) []json.RawMessage {
	var out []json.RawMessage
	var data []string
	flush := func() {
		if len(data) > 0 {
			if m := json.RawMessage(strings.Join(data, "\n")); json.Valid(m) {
				out = append(out, m)
			}
			data = nil
		}
	}
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 64<<10), 64<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			flush()
			continue
		}
		if v, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(v, " "))
		}
	}
	flush()
	return out
}
