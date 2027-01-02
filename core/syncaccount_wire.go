package core

// How a device talks to the account's server (ADR 0078): the key it joins
// with, the seal on all that leaves, and the calls. The server's side is
// internal/syncserver.

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/godwit-email/godwit/backend/conn"
)

// The account's two scopes, each with a key of its own.
const (
	scopeShared  = "shared"  // the accounts' names, signatures and drafts: a program's Godwit has them too
	scopePrivate = "private" // views, labels, settings, senders and servers: the user's own devices
)

// syncKeyPrefix is syncserver.KeyPrefix.
const syncKeyPrefix = "gs1."

// Times of the server's calls. Variables so tests can shorten them.
var (
	syncConnectTimeout = 10 * time.Second
	syncCallTimeout    = 20 * time.Second
	syncClaimTimeout   = 8 * time.Second // what a mail about to leave waits for
	syncFileTimeout    = 10 * time.Minute
	syncBodyTimeout    = 2 * time.Minute // for an answer that has begun
	syncPollWait       = 50 * time.Second
)

// syncSlowest is what the slowest line that still gets through carries in a
// second: what a call sends has its own time, on top of the call's.
const syncSlowest = 32 << 10

// Limits of its answers.
const (
	syncAnswerMax = 32 << 20
	syncFileMax   = 32 << 20
)

// joinKey is what JoinSyncAccount takes: the one-use code, then each scope's
// key when it comes from a device that has them.
type joinKey struct {
	code string
	keys map[string][]byte
}

func (k joinKey) String() string {
	out := syncKeyPrefix + k.code
	for _, scope := range []string{scopeShared, scopePrivate} {
		if key, ok := k.keys[scope]; ok {
			out += "." + base64.RawURLEncoding.EncodeToString(key)
		}
	}
	return out
}

func parseJoinKey(s string) (joinKey, error) {
	rest, ok := strings.CutPrefix(strings.Join(strings.Fields(s), ""), syncKeyPrefix)
	parts := strings.Split(rest, ".")
	if !ok || parts[0] == "" || len(parts) > 3 {
		return joinKey{}, ErrSyncAccountKey
	}
	k := joinKey{code: parts[0], keys: map[string][]byte{}}
	for i, p := range parts[1:] {
		key, err := base64.RawURLEncoding.DecodeString(p)
		if err != nil || len(key) != 32 {
			return joinKey{}, ErrSyncAccountKey
		}
		k.keys[[]string{scopeShared, scopePrivate}[i]] = key
	}
	return k, nil
}

// scopeKey is what a scope's key is used for: sealing, and naming records so
// that their names say nothing.
type scopeKey struct {
	raw  []byte
	aead cipher.AEAD
	ids  []byte
	mark string // tells the server this key from another
}

func newScopeKey(raw []byte) (*scopeKey, error) {
	part := func(what string) []byte {
		k, _ := hkdf.Key(sha256.New, raw, nil, "godwit account 1 "+what, 32)
		return k
	}
	block, err := aes.NewCipher(part("seal"))
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &scopeKey{raw: raw, aead: aead, ids: part("ids"), mark: syncName(part("mark"))}, nil
}

// syncName is sum as an id of the server's: 26 letters and digits.
func syncName(sum []byte) string {
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum))[:26]
}

// id names something for the server: the same on every device that has the key.
func (k *scopeKey) id(parts ...string) string {
	h := hmac.New(sha256.New, k.ids)
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return syncName(h.Sum(nil))
}

// seal encrypts data for one place only: what names the place is bound in, so
// the server cannot pass it off as another record, or as another version.
func (k *scopeKey) seal(data []byte, place ...string) []byte {
	nonce := make([]byte, k.aead.NonceSize(), k.aead.NonceSize()+len(data)+k.aead.Overhead())
	rand.Read(nonce)
	return k.aead.Seal(nonce, nonce, data, sealedFor(place))
}

var errSealed = errors.New("not sealed by this account's devices for this place")

func (k *scopeKey) open(data []byte, place ...string) ([]byte, error) {
	n := k.aead.NonceSize()
	if len(data) < n {
		return nil, errSealed
	}
	out, err := k.aead.Open(nil, data[:n], data[n:], sealedFor(place))
	if err != nil {
		return nil, errSealed
	}
	return out, nil
}

func sealedFor(place []string) []byte {
	b, _ := json.Marshal(append([]string{"godwit account 1"}, place...))
	return b
}

// recordPlace is the place of version v of a record.
func recordPlace(scope, id string, v int64) []string {
	return []string{"record", scope, id, strconv.FormatInt(v, 10)}
}

// wireRecord is a record as the server has it (syncserver.Record).
type wireRecord struct {
	Scope   string `json:"scope"`
	ID      string `json:"id"`
	Version int64  `json:"version"`
	Deleted bool   `json:"deleted,omitempty"`
	Data    []byte `json:"data"`
}

type wireWrite struct {
	wireRecord
	Base  int64    `json:"base"`
	Blobs []string `json:"blobs,omitempty"`
}

type wireResult struct {
	Conflict bool        `json:"conflict"`
	Current  *wireRecord `json:"current"`
	Missing  []string    `json:"missing"`
}

type wireChanges struct {
	Epoch   string       `json:"epoch"`
	Seq     int64        `json:"seq"`
	More    bool         `json:"more"`
	Devices int64        `json:"devices"`
	Now     int64        `json:"now"`
	Fresh   bool         `json:"fresh"` // to waitFor alone: there is something
	Records []wireRecord `json:"records"`
}

// syncServer is the account's server, asked with a device's token.
type syncServer struct {
	url, token string
	client     *http.Client
}

// syncTransport is how the server is reached; tests put theirs in the way.
var syncTransport = func(s *Service) http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: conn.TLSRoots}
	t.DialContext = (&net.Dialer{Timeout: syncConnectTimeout, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = syncConnectTimeout
	// One connection for each call: on a shared one, a phone that slept would
	// have its next calls wait with the dead one.
	t.ForceAttemptHTTP2, t.TLSNextProto = false, map[string]func(string, *tls.Conn) http.RoundTripper{}
	t.Proxy = func(r *http.Request) (*url.URL, error) { // as the archive's (archiveClient)
		if onTailnet(r.URL.Hostname()) {
			return nil, nil
		}
		return s.Proxy(r.URL), nil
	}
	return t
}

func (s *Service) syncServerAt(url, token string) *syncServer {
	s.acct.clientOnce.Do(func() {
		s.acct.client = &http.Client{Transport: syncTransport(s), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	})
	return &syncServer{url: url, token: token, client: s.acct.client}
}

// do asks for path and returns the body of a good answer, which begins within
// timeout.
func (v *syncServer) do(ctx context.Context, timeout time.Duration, method, path string, body []byte, limit int64) ([]byte, error) {
	call := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	late := time.AfterFunc(timeout+time.Duration(len(body)/syncSlowest)*time.Second, cancel)
	defer late.Stop()
	req, err := http.NewRequestWithContext(ctx, method, v.url+path, bytes.NewReader(body))
	if err != nil {
		return nil, ErrSyncAccountAddress
	}
	req.Header.Set("Authorization", "Bearer "+v.token)
	gone := func(err error) error {
		if call.Err() != nil {
			return call.Err()
		}
		v.client.CloseIdleConnections()
		if ue := (*url.Error)(nil); errors.As(err, &ue) {
			err = ue.Err // without the address
		}
		return fmt.Errorf("%w: %w", ErrSyncAccountUnreachable, err)
	}
	res, err := v.client.Do(req)
	if err != nil {
		return nil, gone(err)
	}
	defer res.Body.Close()
	late.Reset(max(timeout, syncBodyTimeout))
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, gone(err)
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("%w: an answer over %d bytes", ErrSyncAccountServer, limit)
	}
	if res.StatusCode/100 == 2 {
		return raw, nil
	}
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &e)
	switch e.Error {
	case "unauthorized":
		return nil, ErrSyncAccountRevoked
	case "bad_code":
		return nil, ErrSyncAccountKey
	case "needs_keys":
		return nil, ErrSyncAccountKeys
	case "full":
		return nil, ErrSyncAccountFull
	case "not_found":
		return nil, errSyncMissing
	case "busy", "unavailable":
		return nil, fmt.Errorf("%w: it is %s", ErrSyncAccountUnreachable, e.Error)
	}
	switch res.StatusCode {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout: // the proxy in front of it
		return nil, fmt.Errorf("%w: HTTP %d", ErrSyncAccountUnreachable, res.StatusCode)
	}
	return nil, fmt.Errorf("%w: HTTP %d", ErrSyncAccountServer, res.StatusCode)
}

var errSyncMissing = errors.New("the account's server does not have this")

func (v *syncServer) json(ctx context.Context, timeout time.Duration, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	raw, err := v.do(ctx, timeout, method, path, body, syncAnswerMax)
	if err != nil || out == nil {
		return err
	}
	if json.Unmarshal(raw, out) != nil {
		return ErrSyncAccountServer
	}
	return nil
}

// health tells an account's server from anything else that answers there.
func (v *syncServer) health(ctx context.Context) error {
	var h struct {
		OK      bool   `json:"ok"`
		Service string `json:"service"`
	}
	err := v.json(ctx, syncCallTimeout, http.MethodGet, "/v1/health", nil, &h)
	if errors.Is(err, errSyncMissing) || errors.Is(err, ErrSyncAccountRevoked) || err == nil && (!h.OK || h.Service != "godwit-sync") {
		return ErrSyncAccountServer
	}
	return err
}

// changes is what changed after since.
func (v *syncServer) changes(ctx context.Context, since int64) (wireChanges, error) {
	var c wireChanges
	err := v.json(ctx, syncCallTimeout, http.MethodGet, "/v1/changes?since="+strconv.FormatInt(since, 10), nil, &c)
	if err == nil && c.Epoch == "" {
		err = ErrSyncAccountServer
	}
	return c, err
}

// wait asks whether the account has something that cfg does not, and waits up
// to syncPollWait for it.
func (v *syncServer) wait(ctx context.Context, cfg *syncConfig) (bool, error) {
	var c wireChanges
	q := "/v1/changes?peek=1&since=" + strconv.FormatInt(cfg.Cursor, 10) + "&devices=" + strconv.FormatInt(cfg.Devices, 10) + "&wait=" + strconv.Itoa(int(syncPollWait/time.Second))
	err := v.json(ctx, syncCallTimeout+syncPollWait, http.MethodGet, q, nil, &c)
	return c.Fresh || c.Epoch != cfg.Epoch, err
}

// wireWritten is what became of writes, and the last change the server has then.
type wireWritten struct {
	Now     int64        `json:"now"`
	Seq     int64        `json:"seq"`
	Results []wireResult `json:"results"`
}

func (v *syncServer) write(ctx context.Context, timeout time.Duration, ws []wireWrite) (out wireWritten, err error) {
	err = v.json(ctx, timeout, http.MethodPost, "/v1/records", map[string]any{"writes": ws}, &out)
	if err == nil && len(out.Results) != len(ws) {
		err = ErrSyncAccountServer
	}
	return out, err
}
