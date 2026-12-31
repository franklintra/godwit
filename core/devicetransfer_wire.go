package core

// The connection between the two devices of a transfer (ADR 0074): the link
// the QR code holds, the keys made from it, and the messages. Each message
// is a frame, its length in four bytes, big endian, before it:
//
//	sender   {"v":1,"nonce":…}                 a new nonce for each connection
//	receiver {"v":1,"nonce":…,"name":…,"mac":…} proves that it has the key
//	sender   {"v":1,"error":…}                 "" when the proof is good
//	sender   12-byte nonce and AES-256-GCM of the payload
//	receiver {"v":1,"mac":…}                   it has read the payload
//
// Both keys come from the link's key and both nonces, so what one connection
// carried proves nothing on another and opens nothing.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/godwit-email/godwit/core/gateway"
)

const (
	deviceTransferVersion = 1
	deviceKeySize         = 32
	deviceHelloMax        = 4 << 10  // a message that is not the payload
	devicePayloadMax      = 64 << 20 // the payload, sealed
	deviceMaxHosts        = 8
	deviceMaxConns        = 8 // connections the sender talks to at once
	deviceNameMax         = 64
)

// How long the two sides wait for each other. Tests lower them.
var (
	deviceDialTime  = 10 * time.Second       // the receiver looks for the sender, on every host at once
	deviceDialRetry = 300 * time.Millisecond // a host that did not answer is asked again
	deviceHelloTime = 10 * time.Second       // a message
	deviceDataTime  = 60 * time.Second       // the payload
)

var (
	// ErrDeviceTransferCode is a set-up code that is not one, whose key the
	// other device refuses, or that is over: used, expired or taken back.
	ErrDeviceTransferCode = errors.New("the set-up code is wrong or has expired")
	// ErrDeviceTransferUnreachable is a sender that answers on none of the
	// code's addresses.
	ErrDeviceTransferUnreachable = errors.New("the other device cannot be reached on this network")
	// ErrDeviceTransferVersion is a code of a Godwit whose set-up this one
	// does not know.
	ErrDeviceTransferVersion = errors.New("the other device has another version of Godwit")
	// ErrDeviceTransferNetwork is a computer with no private address another
	// device could reach it at.
	ErrDeviceTransferNetwork = errors.New("this computer is on no local network")
)

// What the sender refuses a receiver with.
const (
	deviceRefusedCode    = "code"
	deviceRefusedVersion = "version"
)

// deviceMessage is any message but the payload.
type deviceMessage struct {
	V     int    `json:"v"`
	Nonce []byte `json:"nonce,omitempty"`
	Name  string `json:"name,omitempty"`
	MAC   []byte `json:"mac,omitempty"`
	Error string `json:"error,omitempty"`
}

var tailnet = netip.MustParsePrefix("100.64.0.0/10")

// deviceHostOK is whether a may be in a code: private IPv4 (RFC 1918) or
// Tailscale's, never public. Tests add loopback.
var deviceHostOK = func(a netip.Addr) bool { return a.Is4() && (a.IsPrivate() || tailnet.Contains(a)) }

// deviceHosts are this computer's addresses for a code, the local networks'
// before Tailscale's. Tests give loopback.
var deviceHosts = func() ([]netip.Addr, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var all []netip.Addr
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				if ip, ok := netip.AddrFromSlice(n.IP); ok {
					all = append(all, ip.Unmap())
				}
			}
		}
	}
	return pickDeviceHosts(all), nil
}

// pickDeviceHosts are the addresses of all a code lists: at most
// deviceMaxHosts, two of them kept for Tailscale's when it has any.
func pickDeviceHosts(all []netip.Addr) []netip.Addr {
	var local, tail []netip.Addr
	for _, a := range all {
		switch {
		case !a.Is4():
		case a.IsPrivate():
			local = append(local, a)
		case tailnet.Contains(a):
			tail = append(tail, a)
		}
	}
	tail = tail[:min(len(tail), 2)]
	return append(local[:min(len(local), deviceMaxHosts-len(tail))], tail...)
}

// deviceLink is what a set-up code says.
type deviceLink struct {
	hosts []netip.Addr
	port  int
	key   []byte
}

func (l deviceLink) String() string {
	hosts := make([]string, len(l.hosts))
	for i, h := range l.hosts {
		hosts[i] = h.String()
	}
	return fmt.Sprintf("godwit://setup?v=%d&h=%s&p=%d&k=%s", deviceTransferVersion, strings.Join(hosts, ","), l.port, base64.RawURLEncoding.EncodeToString(l.key))
}

// parseDeviceLink reads a scanned or opened code. It takes only what String
// writes: another version is ErrDeviceTransferVersion, anything else
// ErrDeviceTransferCode.
func parseDeviceLink(raw string) (deviceLink, error) {
	bad := func(what string) (deviceLink, error) {
		return deviceLink{}, fmt.Errorf("%w: %s", ErrDeviceTransferCode, what)
	} // never the link: it has the key
	raw = strings.TrimSpace(raw)
	if len(raw) > 1024 {
		return bad("too long")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "godwit" || u.Host != "setup" || u.User != nil || u.Path != "" && u.Path != "/" || u.Fragment != "" {
		return bad("not a set-up link")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return bad("query")
	}
	if v := q["v"]; len(v) != 1 {
		return bad("version")
	} else if n, err := strconv.Atoi(v[0]); err != nil || n < 1 {
		return bad("version")
	} else if n != deviceTransferVersion {
		return deviceLink{}, ErrDeviceTransferVersion
	}
	if len(q) != 4 || len(q["h"]) != 1 || len(q["p"]) != 1 || len(q["k"]) != 1 {
		return bad("fields")
	}
	var l deviceLink
	if l.key, err = base64.RawURLEncoding.Strict().DecodeString(q.Get("k")); err != nil || len(l.key) != deviceKeySize {
		return bad("key")
	}
	keychainValues.Add(q.Get("k"))
	if l.port, err = strconv.Atoi(q.Get("p")); err != nil || l.port < 1 || l.port > 65535 {
		return bad("port")
	}
	hosts := strings.Split(q.Get("h"), ",")
	if len(hosts) > deviceMaxHosts {
		return bad("hosts")
	}
	for _, h := range hosts {
		a, err := netip.ParseAddr(h)
		if err != nil || !deviceHostOK(a) {
			return bad("host")
		}
		l.hosts = append(l.hosts, a)
	}
	return l, nil
}

// deviceKeys are one connection's keys.
type deviceKeys struct {
	auth []byte
	seal cipher.AEAD
}

func newDeviceKeys(key, senderNonce, receiverNonce []byte) (deviceKeys, error) {
	salt := append(append([]byte{}, senderNonce...), receiverNonce...)
	auth, err := hkdf.Key(sha256.New, key, salt, "godwit device transfer 1 authentication", 32)
	if err != nil {
		return deviceKeys{}, err
	}
	enc, err := hkdf.Key(sha256.New, key, salt, "godwit device transfer 1 encryption", 32)
	if err != nil {
		return deviceKeys{}, err
	}
	b, err := aes.NewCipher(enc)
	if err != nil {
		return deviceKeys{}, err
	}
	g, err := cipher.NewGCM(b)
	return deviceKeys{auth: auth, seal: g}, err
}

// mac proves the key for step, over what the message says.
func (k deviceKeys) mac(step, text string) []byte {
	h := hmac.New(sha256.New, k.auth)
	h.Write([]byte(step + "\x00" + text))
	return h.Sum(nil)
}

const (
	deviceProof = "proof" // the receiver has the key
	deviceDone  = "done"  // and has read the payload
)

func writeFrame(w io.Writer, b []byte) error {
	head := binary.BigEndian.AppendUint32(make([]byte, 0, 4+min(len(b), deviceHelloMax)), uint32(len(b)))
	if len(b) <= deviceHelloMax { // one packet
		_, err := w.Write(append(head, b...))
		return err
	}
	if _, err := w.Write(head); err != nil {
		return err
	}
	_, err := w.Write(b)
	return err
}

// errFrame is a frame longer than its reader takes.
var errFrame = errors.New("device transfer: frame too long")

// readFrame reads a frame of at most limit bytes. It makes room for what
// came, not for what the length promises.
func readFrame(r io.Reader, limit int) ([]byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(head[:])
	if uint64(n) > uint64(limit) {
		return nil, errFrame
	}
	b, err := io.ReadAll(io.LimitReader(r, int64(n)))
	if err == nil && len(b) != int(n) {
		err = io.ErrUnexpectedEOF
	}
	return b, err
}

func writeMessage(w io.Writer, m deviceMessage) error {
	m.V = deviceTransferVersion
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return writeFrame(w, b)
}

func readMessage(r io.Reader) (deviceMessage, error) {
	var m deviceMessage
	b, err := readFrame(r, deviceHelloMax)
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

func newDeviceNonce() []byte {
	b := make([]byte, 32)
	rand.Read(b)
	return b
}

// cleanDeviceName is a device's name as shown: one line of printable text.
func cleanDeviceName(name string) string {
	r := []rune(strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, name)))
	return strings.TrimSpace(string(r[:min(len(r), deviceNameMax)]))
}

// deviceOffer is a transfer on offer: its listeners, and what it hands over.
type deviceOffer struct {
	s       *Service
	key     []byte
	payload []byte
	count   int // accounts with their credentials, for the audit row
	lns     []net.Listener
	stop    func() bool   // the expiry's
	serve   chan struct{} // one receiver at a time is served
	gone    chan struct{} // closed once every goroutine of it ended
	wg      sync.WaitGroup

	// under s.devices.mu
	over  bool
	tries int // wrong proofs
	conns map[net.Conn]struct{}
}

// listenDevices listens on hosts, all at one port. A host it cannot listen
// on is left out.
func listenDevices(hosts []netip.Addr) (lns []net.Listener, on []netip.Addr, port int, err error) {
	for try := 1; ; try++ {
		lns, on, port = nil, nil, 0
		clash := false // a port free on one address may be taken on another
		for _, h := range hosts {
			ln, lerr := net.Listen("tcp4", netip.AddrPortFrom(h, uint16(port)).String())
			if lerr != nil {
				clash, err = clash || port != 0, lerr
				continue
			}
			lns, on, port = append(lns, ln), append(on, h), ln.Addr().(*net.TCPAddr).Port
		}
		switch {
		case len(lns) == 0:
			return nil, nil, 0, errors.Join(ErrDeviceTransferNetwork, err)
		case !clash, try == 5:
			return lns, on, port, nil
		}
		for _, ln := range lns {
			ln.Close()
		}
	}
}

// run serves the offer until it is over. end is Service.begin's, called once
// nothing of it runs.
func (o *deviceOffer) run(ctx context.Context, end func()) {
	for _, ln := range o.lns {
		o.wg.Go(func() { o.accept(ctx, ln) })
	}
	stop := context.AfterFunc(ctx, func() { o.finish(DeviceTransferState{}) }) // the Service closes
	go func() {
		o.wg.Wait()
		stop()
		close(o.gone)
		end()
	}()
}

func (o *deviceOffer) accept(ctx context.Context, ln net.Listener) {
	slots := make(chan struct{}, deviceMaxConns)
	for {
		c, err := ln.Accept()
		if err != nil {
			o.s.devices.mu.Lock()
			over := o.over
			o.s.devices.mu.Unlock()
			if over || errors.Is(err, net.ErrClosed) {
				return
			}
			select { // out of files, say
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			c.Close()
			continue
		}
		if !o.track(c) {
			c.Close()
			return
		}
		o.wg.Go(func() {
			defer func() { <-slots }()
			defer o.untrack(c)
			if err := o.talk(ctx, c); err != nil {
				slog.Info("device transfer: connection ended", "err", o.s.Redact(err.Error()))
			}
		})
	}
}

func (o *deviceOffer) track(c net.Conn) bool {
	o.s.devices.mu.Lock()
	defer o.s.devices.mu.Unlock()
	if o.over {
		return false
	}
	o.conns[c] = struct{}{}
	return true
}

func (o *deviceOffer) untrack(c net.Conn) {
	o.s.devices.mu.Lock()
	delete(o.conns, c)
	o.s.devices.mu.Unlock()
	c.Close()
}

// finish ends the offer, once, and leaves st as the state: it stops
// listening, hangs up and forgets the key and the credentials.
func (o *deviceOffer) finish(st DeviceTransferState) {
	d := &o.s.devices
	d.mu.Lock()
	if o.over {
		d.mu.Unlock()
		return
	}
	o.over = true
	o.stop()
	for _, ln := range o.lns {
		ln.Close()
	}
	for c := range o.conns {
		c.Close()
	}
	clear(o.key)
	o.payload = nil
	if d.offer == o {
		d.offer, d.state = nil, st
	}
	d.mu.Unlock()
	o.s.publishDeviceTransfer()
}

// talk is the sender's side of one connection. Nothing of the payload leaves
// before the receiver's proof is checked and the hand-over is audited.
func (o *deviceOffer) talk(ctx context.Context, c net.Conn) error {
	c.SetDeadline(time.Now().Add(deviceHelloTime))
	nonce := newDeviceNonce()
	if err := writeMessage(c, deviceMessage{Nonce: nonce}); err != nil {
		return err
	}
	b, err := readFrame(c, deviceHelloMax)
	if err != nil && !errors.Is(err, errFrame) {
		return nil // it only looked, as a receiver does on the hosts it does not choose
	}
	var m deviceMessage
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	if err == nil && m.V != deviceTransferVersion && m.V != 0 {
		return writeMessage(c, deviceMessage{Error: deviceRefusedVersion})
	}
	d := &o.s.devices
	d.mu.Lock()
	if o.over {
		d.mu.Unlock()
		return nil
	}
	keys, kerr := newDeviceKeys(o.key, nonce, m.Nonce)
	if kerr != nil {
		d.mu.Unlock()
		return kerr
	}
	good := err == nil && len(m.Nonce) == len(nonce) && hmac.Equal(m.MAC, keys.mac(deviceProof, m.Name))
	if !good {
		o.tries++
	}
	tries := o.tries
	d.mu.Unlock()
	if !good {
		werr := writeMessage(c, deviceMessage{Error: deviceRefusedCode})
		if tries >= deviceTransferTries {
			o.finish(DeviceTransferState{Phase: DevicePhaseFailed, Error: DeviceFailedAttempts})
		}
		return werr
	}
	// One at a time: whoever comes second finds the offer over, or, when the
	// first one's connection broke, still there.
	select {
	case o.serve <- struct{}{}:
		defer func() { <-o.serve }()
	case <-ctx.Done():
		return ctx.Err()
	}
	d.mu.Lock()
	payload, over := o.payload, o.over
	d.mu.Unlock()
	if over {
		return nil
	}
	name, host := cleanDeviceName(m.Name), c.RemoteAddr().String()
	if ap, err := netip.ParseAddrPort(host); err == nil {
		host = ap.Addr().Unmap().String()
	}
	// Credentials leave this computer now: the row first (ADR 0003).
	if err := o.s.gateway().Record(ctx, gateway.Entry{Source: AuditUI, Tool: "HandOverDevice", TargetKind: "device", Destinations: []string{host},
		Decision: "allow", Reason: fmt.Sprintf("%d accounts to %q", o.count, name)}); err != nil {
		o.finish(DeviceTransferState{Phase: DevicePhaseFailed, Error: DeviceFailedAudit})
		return err
	}
	c.SetDeadline(time.Now().Add(deviceDataTime))
	if err := writeMessage(c, deviceMessage{}); err != nil {
		return err
	}
	gcm := make([]byte, keys.seal.NonceSize(), keys.seal.NonceSize()+len(payload)+keys.seal.Overhead())
	rand.Read(gcm)
	if err := writeFrame(c, keys.seal.Seal(gcm, gcm, payload, nil)); err != nil {
		return err
	}
	done, err := readMessage(c)
	if err != nil {
		return err
	}
	if !hmac.Equal(done.MAC, keys.mac(deviceDone, "")) {
		return errors.New("device transfer: the receiver did not confirm")
	}
	o.finish(DeviceTransferState{Phase: DevicePhaseTaken, Device: name})
	return nil
}

// reachDevice connects to the first of l's hosts that greets as a sender
// does. It asks them all at once, again and again for deviceDialTime: iOS
// refuses a first connection while it asks the user to allow the local
// network.
func reachDevice(ctx context.Context, l deviceLink) (net.Conn, deviceMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, deviceDialTime)
	defer cancel()
	type answer struct {
		c   net.Conn
		m   deviceMessage
		err error
	}
	answers := make(chan answer, len(l.hosts))
	for _, h := range l.hosts {
		go func() {
			var a answer
			for {
				a.c, a.m, a.err = greetDevice(ctx, netip.AddrPortFrom(h, uint16(l.port)).String())
				if a.err == nil || errors.Is(a.err, ErrDeviceTransferVersion) || errors.Is(a.err, syscall.ECONNREFUSED) {
					break
				}
				select {
				case <-time.After(deviceDialRetry):
					continue
				case <-ctx.Done():
				}
				break
			}
			answers <- a
		}()
	}
	var refused, version bool
	for i := range l.hosts {
		a := <-answers
		if a.err == nil {
			cancel()
			go func() { // another host may have answered too
				for range len(l.hosts) - i - 1 {
					if b := <-answers; b.c != nil {
						b.c.Close()
					}
				}
			}()
			return a.c, a.m, nil
		}
		refused = refused || errors.Is(a.err, syscall.ECONNREFUSED)
		version = version || errors.Is(a.err, ErrDeviceTransferVersion)
	}
	switch {
	case version:
		return nil, deviceMessage{}, ErrDeviceTransferVersion
	case refused: // a computer is there and offers nothing any more
		return nil, deviceMessage{}, fmt.Errorf("%w: nothing is offered there", ErrDeviceTransferCode)
	}
	return nil, deviceMessage{}, ErrDeviceTransferUnreachable
}

// greetDevice connects to addr, directly and never through a proxy, and
// reads the sender's first message.
func greetDevice(ctx context.Context, addr string) (net.Conn, deviceMessage, error) {
	c, err := new(net.Dialer).DialContext(ctx, "tcp4", addr)
	if err != nil {
		return nil, deviceMessage{}, err
	}
	if t, ok := ctx.Deadline(); ok {
		c.SetDeadline(t)
	}
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Unix(1, 0)) })
	m, err := readMessage(c)
	switch {
	case err != nil:
	case m.V != deviceTransferVersion && m.V > 0:
		err = ErrDeviceTransferVersion
	case m.V != deviceTransferVersion || len(m.Nonce) != 32:
		err = errors.New("device transfer: not a sender")
	case !stop(): // cancelled as it answered
		err = context.Canceled
	}
	if err != nil {
		stop()
		c.Close()
		return nil, deviceMessage{}, err
	}
	return c, m, nil
}

// takeDevice is the receiver's side: it proves the key as name and returns
// the payload, opened.
func takeDevice(ctx context.Context, l deviceLink, name string) ([]byte, error) {
	c, hello, err := reachDevice(ctx, l)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	lost := func(err error) error { // the connection broke, or the offer ended meanwhile
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %w", ErrDeviceTransferUnreachable, err)
	}
	nonce := newDeviceNonce()
	keys, err := newDeviceKeys(l.key, hello.Nonce, nonce)
	if err != nil {
		return nil, err
	}
	c.SetDeadline(time.Now().Add(deviceDataTime))
	if err := writeMessage(c, deviceMessage{Nonce: nonce, Name: name, MAC: keys.mac(deviceProof, name)}); err != nil {
		return nil, lost(err)
	}
	m, err := readMessage(c)
	switch {
	case errors.Is(err, io.EOF) && ctx.Err() == nil: // it hung up: the offer is over
		return nil, ErrDeviceTransferCode
	case err != nil:
		return nil, lost(err)
	case m.Error == deviceRefusedVersion:
		return nil, ErrDeviceTransferVersion
	case m.Error != "":
		return nil, ErrDeviceTransferCode
	}
	sealed, err := readFrame(c, devicePayloadMax)
	if errors.Is(err, errFrame) {
		return nil, fmt.Errorf("%w: %w", ErrDeviceTransferCode, err)
	}
	if err != nil {
		return nil, lost(err)
	}
	n := keys.seal.NonceSize()
	if len(sealed) < n {
		return nil, ErrDeviceTransferCode
	}
	payload, err := keys.seal.Open(sealed[n:n], sealed[:n], sealed[n:], nil)
	if err != nil { // not the device whose code this is
		return nil, fmt.Errorf("%w: the payload does not open", ErrDeviceTransferCode)
	}
	// Best effort: without it the sender stays on offer until it expires.
	if err := writeMessage(c, deviceMessage{MAC: keys.mac(deviceDone, "")}); err != nil {
		slog.Info("device transfer: the sender was not told", "err", err)
	}
	return payload, nil
}

// SetDeviceHostsForTest has an offer listen on, and a receiver accept, the
// loopback address until t ends. Tests only: a test machine may have no
// private one.
func SetDeviceHostsForTest(t interface{ Cleanup(func()) }) {
	hosts, ok := deviceHosts, deviceHostOK
	local := netip.AddrFrom4([4]byte{127, 0, 0, 1})
	deviceHosts = func() ([]netip.Addr, error) { return []netip.Addr{local}, nil }
	deviceHostOK = func(a netip.Addr) bool { return a == local || ok(a) }
	t.Cleanup(func() { deviceHosts, deviceHostOK = hosts, ok })
}
