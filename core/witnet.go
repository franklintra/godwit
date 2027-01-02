package core

// How the requests to the user's Wit server travel (ADR 0077): what it
// answers when it refuses, and what becomes of a request that the system
// suspended the app in the middle of.

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/internal/sysproxy"
)

// Variables so tests can shorten them.
var (
	witConnectTimeout = 10 * time.Second // past it the server is out of reach, not slow
	witTimeout        = 35 * time.Second // a check
	witAwayFor        = 4 * time.Second  // how long a server just found out of reach stays so, without another try
	witWatchEvery     = 2 * time.Second  // how often a request under way looks at the clock
	witWakeBudget     = 40 * time.Second // how long a request has to go on once the app does, if the system says nothing
	witRest           = 30 * time.Second // how long a connection without a request is kept
)

// witSuspended is how late a look at the clock is once the app stood still.
const witSuspended = 20 * time.Second

// witKeepAlive has the system end a dead connection in 20 s, where a model that
// thinks in silence keeps its own.
var witKeepAlive = net.KeepAliveConfig{Enable: true, Idle: 5 * time.Second, Interval: 5 * time.Second, Count: 3}

// errWitCut ends a request that did not go on after the app was suspended.
var errWitCut = errors.New("the connection did not survive the app's suspension")

// witDoor is the transport of model and tool requests. Those to the Wit
// server go over a connection of its own; the others over next. No request
// follows a redirect: its callers' clients refuse them.
type witDoor struct {
	base atomic.Pointer[url.URL] // nil for no Wit server

	mu       sync.Mutex
	own      *http.Transport // made on first use, and again once its connections may be dead
	used     time.Time       // when it last was
	away     time.Time       // when the server was last found out of reach
	flights  map[*witFlight]struct{}
	watching bool
	now      func() time.Time // nil is the wall clock; tests stop it
}

// loadWit has the door follow the saved address.
func (s *Service) loadWit(ctx context.Context) {
	r, err := s.witStored(ctx)
	if err != nil {
		slog.Warn("reading the Wit server", "err", err)
		return
	}
	s.wit.door.base.Store(nil)
	if u, err := url.Parse(r.URL); err == nil && u.Host != "" {
		s.wit.door.base.Store(u)
	}
	s.wit.door.back()
}

// openWit readies the Wit server as the engine starts. On a phone it finishes
// what a stop may have cut between the row and the services, as it was set or
// forgotten.
func (s *Service) openWit(ctx context.Context) {
	s.loadWit(ctx)
	if !s.isPhone() {
		return
	}
	s.wit.mu.Lock()
	defer s.wit.mu.Unlock()
	row, err := s.witStored(ctx)
	if err == nil && row.URL == "" {
		var srv *MCPServer
		var have map[string]managedRow
		if srv, err = s.witTools(ctx); err == nil {
			have, err = s.managedServices(ctx)
		}
		if err == nil && (srv != nil || have[witServiceName].by == witManager) {
			err = s.forgetWit(ctx)
		}
	} else if err == nil {
		var w WitServer
		if w, row, err = s.witServer(ctx); err == nil && w.URL != "" {
			err = s.useWit(ctx, w, row.Info)
		}
	}
	if err != nil { // the keychain may be locked: a later start does it
		slog.Warn("Wit server not ready", "err", s.Redact(err.Error()))
	}
}

// isWit reports whether u is on the Wit server.
func (d *witDoor) isWit(u *url.URL) bool {
	b := d.base.Load()
	return b != nil && b.Scheme == u.Scheme && conn.SameOrigin(b, u)
}

func (d *witDoor) back() {
	d.mu.Lock()
	d.away = time.Time{}
	d.mu.Unlock()
}

// clock is the time of day. mu is held.
func (d *witDoor) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now().Round(0) // the wall clock: the monotonic one may stop with the device
}

// witTransport sends requests to the Wit server as the door does, others over next.
type witTransport struct {
	s    *Service
	next http.RoundTripper
}

func (t witTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !t.s.wit.door.isWit(r.URL) {
		return t.next.RoundTrip(r)
	}
	return t.s.witTrip(r)
}

// CloseIdleConnections has http.Client.CloseIdleConnections reach next.
func (t witTransport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// witHTTP is the door's own transport: direct on the user's Tailscale
// network, which no proxy reaches, else through their proxy as mail goes. One
// that rested is not used again: the system may have closed its connections
// with the app suspended, and a request on a dead one waits for nothing.
func (s *Service) witHTTP() *http.Transport {
	d := &s.wit.door
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.clock()
	if d.own != nil && now.Sub(d.used) > witRest {
		d.drop()
	}
	d.used = now
	if d.own == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.TLSClientConfig = &tls.Config{RootCAs: conn.TLSRoots}
		t.TLSHandshakeTimeout = witConnectTimeout
		t.IdleConnTimeout = witRest
		t.DialContext = (&net.Dialer{Timeout: witConnectTimeout, KeepAliveConfig: witKeepAlive}).DialContext
		t.Proxy = func(r *http.Request) (*url.URL, error) {
			if h := r.URL.Hostname(); onTailnet(h) || sysproxy.OnThisComputer(h) {
				return nil, nil
			}
			return s.Proxy(r.URL), nil
		}
		d.own = t
	}
	return d.own
}

// drop has the next request connect again; those under way go on. mu is held.
func (d *witDoor) drop() {
	if d.own != nil {
		d.own.CloseIdleConnections()
		d.own = nil
	}
}

// witTrip sends r. A server that cannot be connected to is
// ErrWitUnreachable, and stays so a moment: the SDK behind it tries twice
// more, and the user would wait for three timeouts.
func (s *Service) witTrip(r *http.Request) (*http.Response, error) {
	d := &s.wit.door
	d.mu.Lock()
	away := !d.away.IsZero() && time.Since(d.away) < witAwayFor
	d.mu.Unlock()
	if away {
		return nil, ErrWitUnreachable
	}
	var connected atomic.Bool
	ctx, cancel := context.WithCancelCause(r.Context())
	f := d.fly(cancel)
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	res, err := s.witHTTP().RoundTrip(r.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if err != nil {
		d.land(f)
		cut := errors.Is(context.Cause(ctx), errWitCut)
		cancel(nil)
		switch {
		case r.Context().Err() != nil:
			return nil, r.Context().Err()
		case cut:
			return nil, errWitCut
		case connected.Load():
			return nil, err
		}
		d.mu.Lock()
		d.away = time.Now()
		d.mu.Unlock()
		return nil, fmt.Errorf("%w: %w", ErrWitUnreachable, err)
	}
	d.back()
	res.Body = &witBody{ReadCloser: res.Body, d: d, f: f, ctx: ctx, cancel: cancel}
	return res, nil
}

// witFlight is a request under way, its answer's body included.
type witFlight struct {
	cancel context.CancelCauseFunc
	bytes  atomic.Int64 // read so far: what moves is alive
	until  time.Time    // when it must have moved again; zero while the app goes on. Under witDoor.mu
	at     int64        // bytes then
}

// fly has the watch look after a request. iOS suspends an app with its
// connections open, and may close them unseen: a read would then wait for
// ever, and a run stay "running".
func (d *witDoor) fly(cancel context.CancelCauseFunc) *witFlight {
	f := &witFlight{cancel: cancel}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.flights == nil {
		d.flights = map[*witFlight]struct{}{}
	}
	d.flights[f] = struct{}{}
	if !d.watching {
		d.watching = true
		go d.watch(d.clock(), witWatchEvery, witWakeBudget)
	}
	return f
}

func (d *witDoor) land(f *witFlight) {
	d.mu.Lock()
	delete(d.flights, f)
	d.mu.Unlock()
}

// watch runs while a request is under way. Nothing tells the engine that the
// app was suspended, but a look at the clock that comes late does.
func (d *witDoor) watch(last time.Time, every, budget time.Duration) {
	for {
		time.Sleep(every)
		d.mu.Lock()
		now := d.clock()
		if len(d.flights) == 0 {
			d.watching = false
			d.mu.Unlock()
			return
		}
		slept := now.Sub(last) > every+witSuspended
		if slept {
			d.drop()
		}
		for f := range d.flights {
			n := f.bytes.Load()
			switch {
			case slept:
				f.until, f.at = now.Add(budget), n
			case f.until.IsZero():
			case n != f.at:
				f.until = time.Time{}
			case now.After(f.until):
				f.cancel(errWitCut)
			}
		}
		d.mu.Unlock()
		last = now
	}
}

// witBody is an answer being read.
type witBody struct {
	io.ReadCloser
	d      *witDoor
	f      *witFlight
	ctx    context.Context
	cancel context.CancelCauseFunc
}

func (b *witBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.f.bytes.Add(int64(n))
	if err != nil {
		b.d.land(b.f)
		if errors.Is(context.Cause(b.ctx), errWitCut) {
			err = errWitCut
		}
	}
	return n, err
}

func (b *witBody) Close() error {
	b.d.land(b.f)
	err := b.ReadCloser.Close()
	b.cancel(nil)
	return err
}

// witStatusErr is the error of a refusal; nil for 200.
func witStatusErr(status int) error {
	switch status {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized:
		return ErrWitKey
	case http.StatusForbidden:
		return ErrWitModel
	case http.StatusTooManyRequests:
		return ErrWitBusy
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return ErrWitUnavailable
	}
	return fmt.Errorf("%w: HTTP %d", ErrWitAnswer, status)
}

// witErr is err, of the connection to the tools, as one of the Wit server's
// when it is none yet: what the MCP client says of it is not for the user.
func witErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: %w", ErrWitTimeout, err)
	}
	for _, e := range []error{ErrWitKey, ErrWitModel, ErrWitBusy, ErrWitUnavailable, ErrWitUnreachable, ErrKeychainUnavailable} {
		if errors.Is(err, e) {
			return err
		}
	}
	return fmt.Errorf("%w: %w", ErrWitAnswer, err)
}

// askWit asks w what it has: its models and the number of its tools.
func (s *Service) askWit(ctx context.Context, w WitServer) (models []string, tools int, err error) {
	call := ctx
	ctx, cancel := context.WithTimeout(ctx, witTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.URL+"/v1/health", nil)
	if err != nil {
		return nil, 0, ErrWitServer
	}
	req.Header.Set("Authorization", "Bearer "+w.Key)
	s.wit.door.back() // the user asks: look again
	res, err := s.witTrip(req)
	if err == nil {
		defer res.Body.Close()
		err = witStatusErr(res.StatusCode)
	}
	var raw []byte
	if err == nil {
		raw, err = io.ReadAll(io.LimitReader(res.Body, 1<<20))
	}
	var ne net.Error
	switch {
	case call.Err() != nil:
		return nil, 0, call.Err()
	case errors.Is(err, ErrWitUnreachable), errors.Is(err, ErrWitAnswer):
		return nil, 0, err
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout(), errors.Is(err, errWitCut):
		return nil, 0, fmt.Errorf("%w: %w", ErrWitTimeout, err)
	case err != nil:
		return nil, 0, err
	}
	var health struct {
		OK     bool     `json:"ok"`
		Models []string `json:"models"`
		Tools  int      `json:"tools"`
	}
	if json.Unmarshal(raw, &health) != nil || !health.OK {
		return nil, 0, ErrWitAnswer
	}
	if models = cleanWitModels(health.Models); len(models) == 0 {
		return nil, 0, ErrWitAnswer
	}
	return models, max(health.Tools, 0), nil
}

// witToolTrip is the transport of the phone's tools (mcpHTTP): a refusal is
// its error, so that the user reads why and not what the MCP client made of
// it. Other answers are the MCP protocol's own.
func (s *Service) witToolTrip(r *http.Request) (*http.Response, error) {
	res, err := s.witTrip(r)
	if err != nil {
		return nil, err
	}
	if err := witStatusErr(res.StatusCode); err != nil && !errors.Is(err, ErrWitAnswer) {
		res.Body.Close()
		return nil, err
	}
	return res, nil
}
