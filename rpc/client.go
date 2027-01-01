package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"sync"
)

// StreamBuffer is how many unread events a client stream holds before the
// client cancels it.
const StreamBuffer = 256

var (
	// ErrClosed ends calls and streams when the connection is gone.
	ErrClosed = errors.New("rpc: connection closed")
	// ErrStreamOverflow ends a stream whose reader fell StreamBuffer behind.
	ErrStreamOverflow = errors.New("rpc: stream reader too slow")
	// ErrTooLarge refuses a request over MaxMessage before it is sent, and a
	// result or stream event the server will not queue: either would drop the
	// whole connection.
	ErrTooLarge = errors.New("rpc: too large for one Local API message")
)

// MaxMessage is the largest line a server reads by default (ConnOptions).
const MaxMessage = 16 << 20

// Client is a JSON-RPC client. One read loop handles messages in order, so a
// stream is registered before any of its events are dispatched.
type Client struct {
	// DecodeError maps a wire error back to a Go error; the default returns
	// the *WireError itself.
	DecodeError func(*WireError) error

	conn io.ReadWriteCloser
	wq   chan []byte   // one writer, so a blocked peer never blocks a caller past its ctx
	done chan struct{} // closed when the read loop ends

	mu      sync.Mutex
	closed  bool
	nextID  uint64
	pending map[uint64]*pending
	streams map[uint64]*clientStream
	errs    map[<-chan json.RawMessage]error

	hello Hello // Dial's
}

// Hello is a Server's answer to hello.
type Hello struct {
	Server    string // "godwit/<Version>"
	Role      string
	UIStarted bool // the ui role's: the interface started this backend, which StopUIBackend stops
}

// Hello is what the Server answered to Dial's hello.
func (c *Client) Hello() Hello { return c.hello }

type pending struct {
	ch        chan message // closed if the connection drops
	stream    bool
	drop      func(json.RawMessage) bool // StreamDropping's
	abandoned bool                       // caller gave up on a stream call; cancel the stream on arrival
	s         *clientStream
}

type clientStream struct {
	id   uint64
	ch   chan json.RawMessage
	drop func(json.RawMessage) bool // events that may go when full; nil: none

	// A dropping stream's events wait in q (under Client.mu) and feed moves
	// them to ch: dropping from ch itself would race its reader and reorder.
	q         []json.RawMessage
	kick      chan struct{} // buffered 1: q grew or the stream ended
	ended     bool          // no more events: feed closes ch once q is empty
	gone      chan struct{} // closed by the caller's cancel: feed stops
	cancelled bool
}

// newStream registers stream id; Client.mu is held.
func (c *Client) newStream(id uint64, drop func(json.RawMessage) bool) *clientStream {
	s := &clientStream{id: id, ch: make(chan json.RawMessage, StreamBuffer), drop: drop}
	if drop != nil {
		s.kick, s.gone = make(chan struct{}, 1), make(chan struct{})
		go c.feed(s)
	}
	c.streams[id] = s
	return s
}

// feed hands a dropping stream's queue to its reader in order, and closes
// ch once the stream ended and the queue is empty, or the caller cancelled.
func (c *Client) feed(s *clientStream) {
	defer close(s.ch)
	for {
		c.mu.Lock()
		if len(s.q) == 0 {
			ended := s.ended
			c.mu.Unlock()
			if ended {
				return
			}
			select {
			case <-s.kick:
			case <-s.gone:
				return
			}
			continue
		}
		ev := s.q[0]
		s.q[0] = nil
		s.q = s.q[1:]
		c.mu.Unlock()
		select {
		case s.ch <- ev:
		case <-s.gone:
			return
		}
	}
}

func (s *clientStream) wake() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// NewClient starts reading conn.
func NewClient(conn io.ReadWriteCloser) *Client {
	c := &Client{
		conn:    conn,
		pending: map[uint64]*pending{},
		streams: map[uint64]*clientStream{},
		errs:    map[<-chan json.RawMessage]error{},
		wq:      make(chan []byte, 64),
		done:    make(chan struct{}),
	}
	go c.readLoop()
	go c.writeLoop()
	return c
}

// Done is closed once the connection is gone.
func (c *Client) Done() <-chan struct{} { return c.done }

// Close closes the connection; pending calls and streams end with ErrClosed.
func (c *Client) Close() error { return c.conn.Close() }

// Call invokes method and decodes its result into result (nil discards it;
// a pointer to a slice receives multiple results). Cancelling ctx sends
// $/cancel and returns ctx.Err().
func (c *Client) Call(ctx context.Context, method string, result any, args ...any) error {
	m, _, err := c.request(ctx, method, args, false, nil)
	if err != nil || result == nil {
		return err
	}
	return json.Unmarshal(m.Result, result)
}

// Stream invokes a stream method. events closes when the stream ends, the
// caller cancels, ctx ends, or the caller falls StreamBuffer events behind;
// StreamErr then says why. cancel is idempotent and releases the stream.
func (c *Client) Stream(ctx context.Context, method string, args ...any) (events <-chan json.RawMessage, cancel func(), err error) {
	return c.StreamDropping(ctx, method, nil, args...)
}

// StreamDropping is Stream whose reader, once StreamBuffer more behind,
// loses the oldest queued event drop lets go instead, the rest in order; the
// stream overflows only when none of the queued events may go.
func (c *Client) StreamDropping(ctx context.Context, method string, drop func(json.RawMessage) bool, args ...any) (events <-chan json.RawMessage, cancel func(), err error) {
	_, s, err := c.request(ctx, method, args, true, drop)
	if err != nil {
		return nil, nil, err
	}
	var once sync.Once
	release := func() { c.cancelStream(s) }
	stopAF := context.AfterFunc(ctx, func() { once.Do(release) })
	return s.ch, func() { once.Do(func() { stopAF(); release() }) }, nil
}

// StreamErr reports why events closed: nil for a normal end or a cancel by
// the caller. Ask before calling cancel, which forgets it.
func (c *Client) StreamErr(events <-chan json.RawMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.errs[events]
	delete(c.errs, events)
	return err
}

type laneHintKey struct{}

// WithLaneHint makes the calls made with ctx carry hint, a lane name such
// as "ui-background" or "background" that the server knows: a server may
// run the call at that lower priority, never at a higher one than the
// connection's role and the method give. An unknown hint is ignored.
func WithLaneHint(ctx context.Context, hint string) context.Context {
	return context.WithValue(ctx, laneHintKey{}, hint)
}

type programKey struct{}

// WithProgram makes the calls made with ctx say which program they are for, as
// it calls itself: an MCP client's name. The server shows it to the user.
func WithProgram(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, programKey{}, name)
}

func (c *Client) request(ctx context.Context, method string, args []any, stream bool, drop func(json.RawMessage) bool) (message, *clientStream, error) {
	if err := ctx.Err(); err != nil {
		return message{}, nil, err // nothing sent
	}
	if args == nil {
		args = []any{}
	}
	params, err := json.Marshal(args)
	if err != nil {
		return message{}, nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return message{}, nil, ErrClosed
	}
	c.nextID++
	id := c.nextID
	p := &pending{ch: make(chan message, 1), stream: stream, drop: drop}
	c.pending[id] = p
	c.mu.Unlock()
	hint, _ := ctx.Value(laneHintKey{}).(string)
	program, _ := ctx.Value(programKey{}).(string)
	b, _ := json.Marshal(message{JSONRPC: "2.0", ID: json.RawMessage(strconv.FormatUint(id, 10)), Method: method, Params: params, Lane: hint, Program: program})
	if len(b) >= MaxMessage { // the line and its newline must fit
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return message{}, nil, ErrTooLarge
	}
	select {
	case c.wq <- append(b, '\n'):
	case <-ctx.Done():
		err = ctx.Err()
	case <-c.done:
		err = ErrClosed
	}
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return message{}, nil, err
	}
	select {
	case m, ok := <-p.ch:
		if !ok {
			return message{}, nil, ErrClosed
		}
		if m.Error != nil {
			return message{}, nil, c.decode(m.Error)
		}
		if stream && p.s == nil {
			return message{}, nil, errors.New("rpc: " + method + " did not return a stream")
		}
		return m, p.s, nil
	case <-ctx.Done():
		c.mu.Lock()
		var s *clientStream
		if c.pending[id] == p {
			if stream {
				p.abandoned = true
			} else {
				delete(c.pending, id)
			}
		} else {
			s = p.s // the stream arrived just now
		}
		c.mu.Unlock()
		c.notify("$/cancel", id)
		if s != nil {
			c.cancelStream(s)
		}
		return message{}, nil, ctx.Err()
	}
}

func (c *Client) decode(we *WireError) error {
	if c.DecodeError != nil {
		return c.DecodeError(we)
	}
	return we
}

func (c *Client) writeLoop() {
	for {
		select {
		case b := <-c.wq:
			if _, err := c.conn.Write(b); err != nil {
				c.conn.Close()
				return
			}
		case <-c.done:
			return
		}
	}
}

// notify queues a control message best-effort; it never blocks. Only
// $/cancel uses it; stream cancels go through sendStreamCancel.
func (c *Client) notify(method string, params ...any) {
	p, _ := json.Marshal(params)
	b, _ := json.Marshal(message{JSONRPC: "2.0", Method: method, Params: p})
	select {
	case c.wq <- append(b, '\n'):
	default:
	}
}

// sendStreamCancel never drops the message: if the queue is full it waits in
// the background until there is room or the connection closes.
func (c *Client) sendStreamCancel(sid uint64) {
	p, _ := json.Marshal([]uint64{sid})
	b, _ := json.Marshal(message{JSONRPC: "2.0", Method: "$/stream.cancel", Params: p})
	b = append(b, '\n')
	select {
	case c.wq <- b:
	default:
		go func() {
			select {
			case c.wq <- b:
			case <-c.done:
			}
		}()
	}
}

// cancelStream ends s locally and tells the server, once.
func (c *Client) cancelStream(s *clientStream) {
	c.mu.Lock()
	live := c.streams[s.id] == s
	if live {
		delete(c.streams, s.id)
		if s.drop == nil {
			close(s.ch)
		}
	}
	if s.drop != nil && !s.cancelled { // feed closes ch, even once ended with a queue left
		s.cancelled = true
		close(s.gone)
	}
	delete(c.errs, s.ch)
	c.mu.Unlock()
	if live {
		c.sendStreamCancel(s.id)
	}
}

// endLocked closes a stream with err (nil = normal end). Caller holds c.mu.
func (c *Client) endLocked(s *clientStream, err error) {
	delete(c.streams, s.id)
	if err != nil {
		c.errs[s.ch] = err
	}
	if s.drop == nil {
		close(s.ch)
		return
	}
	s.ended = true // feed delivers what is queued, then closes ch
	s.wake()
}

func (c *Client) readLoop() {
	r := bufio.NewReader(c.conn)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			break
		}
		var m message
		if json.Unmarshal(line, &m) != nil {
			continue
		}
		if m.Method != "" {
			c.handleNotification(m)
		} else if id, ok := parseID(m.ID); ok {
			c.handleResponse(id, m)
		}
	}
	c.conn.Close()
	close(c.done)
	c.mu.Lock()
	c.closed = true
	for id, p := range c.pending {
		delete(c.pending, id)
		close(p.ch)
	}
	for _, s := range c.streams {
		c.endLocked(s, ErrClosed)
	}
	c.mu.Unlock()
}

func (c *Client) handleResponse(id uint64, m message) {
	c.mu.Lock()
	p := c.pending[id]
	delete(c.pending, id)
	var sid uint64
	if p != nil && p.stream && m.Error == nil {
		var r struct {
			Stream uint64 `json:"stream"`
		}
		if json.Unmarshal(m.Result, &r) == nil && r.Stream > 0 {
			sid = r.Stream
			if !p.abandoned {
				p.s = c.newStream(sid, p.drop)
			}
		}
	}
	c.mu.Unlock()
	if p == nil {
		return
	}
	if p.abandoned {
		if sid > 0 {
			c.sendStreamCancel(sid)
		}
		return
	}
	p.ch <- m
}

// pushLocked queues ev on s. A dropping stream's queue, once StreamBuffer
// long, makes room by losing its oldest event s.drop lets go; the rest keep
// their order. With none to drop the stream overflows.
func (c *Client) pushLocked(s *clientStream, ev json.RawMessage) bool {
	if s.drop == nil {
		select {
		case s.ch <- ev:
			return true
		default:
			return false
		}
	}
	if len(s.q) >= StreamBuffer {
		i := slices.IndexFunc(s.q, s.drop)
		if i < 0 {
			return false
		}
		s.q = slices.Delete(s.q, i, i+1)
	}
	s.q = append(s.q, ev)
	s.wake()
	return true
}

func (c *Client) handleNotification(m message) {
	var params []json.RawMessage
	var sid uint64
	if json.Unmarshal(m.Params, &params) != nil || len(params) < 1 || json.Unmarshal(params[0], &sid) != nil {
		return
	}
	c.mu.Lock()
	s := c.streams[sid]
	if s == nil {
		c.mu.Unlock()
		return
	}
	overflow := false
	switch m.Method {
	case "$/stream":
		if len(params) == 2 && !c.pushLocked(s, params[1]) {
			c.endLocked(s, ErrStreamOverflow)
			overflow = true
		}
	case "$/stream.end":
		var err error
		if len(params) == 2 {
			var we WireError
			if json.Unmarshal(params[1], &we) == nil {
				err = c.decode(&we)
			} else {
				err = errors.New("rpc: stream ended with an undecodable error")
			}
		}
		c.endLocked(s, err)
	}
	c.mu.Unlock()
	if overflow {
		c.sendStreamCancel(sid)
	}
}
