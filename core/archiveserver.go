package core

// Where the user's mail archive is, and how it is asked (ADR 0075).

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/core/store"
	"github.com/godwit-email/godwit/internal/sysproxy"
	"github.com/zalando/go-keyring"
)

// Why the archive did not answer, or was not asked.
var (
	ErrArchiveServer      = errors.New("the archive needs an https address and a key")
	ErrArchiveOff         = errors.New("no archive is set")
	ErrArchiveKey         = errors.New("the archive refused the key")
	ErrArchiveUnreachable = errors.New("the archive cannot be reached")
	ErrArchiveTimeout     = errors.New("the archive took too long")
	ErrArchiveUnavailable = errors.New("the archive is not available for now")
	ErrArchiveAnswer      = errors.New("the archive did not answer as an archive does")
	ErrArchiveGone        = errors.New("the archive no longer has this")
	ErrArchiveQuery       = errors.New("a search of the archive needs words or a sender")
)

// errArchiveRefused is the archive's 400: a search it cannot do, else an
// answer no archive gives.
var errArchiveRefused = fmt.Errorf("%w: HTTP 400", ErrArchiveAnswer)

// Limits of the archive's answers. Variables so tests can lower them. The
// archive answers within 25 s (docs/ios.md), so archiveTimeout is above that.
var (
	archiveConnectTimeout       = 10 * time.Second // past it the archive is out of reach, not slow
	archiveTimeout              = 35 * time.Second // a check, a search, a mail, or the start of a file
	archiveFileStall            = 30 * time.Second // a download without a byte
	archiveFileTimeout          = 15 * time.Minute // a whole download
	archivePageBytes      int64 = 2 << 20
	archiveMailBytes      int64 = 32 << 20 // JSON may write each < of a body as six bytes
)

// archiveState is the Service's part of the archive.
type archiveState struct {
	once   sync.Once
	client *http.Client // archiveClient

	mu sync.Mutex
	// files are the attachments of the mail read last, by its id: what
	// ArchivedAttachment names a download by without reading the mail again.
	files map[int64][]ArchivedFile
	// held counts who still needs a file of archivedDir, by its path:
	// trimArchived leaves it.
	held map[string]int
}

// holdArchived keeps the files at paths, there or still to come, from
// trimArchived until release.
func (s *Service) holdArchived(paths []string) (release func()) {
	add := func(n int) {
		s.arch.mu.Lock()
		defer s.arch.mu.Unlock()
		if s.arch.held == nil {
			s.arch.held = map[string]int{}
		}
		for _, p := range paths {
			if s.arch.held[p] += n; s.arch.held[p] == 0 {
				delete(s.arch.held, p)
			}
		}
	}
	add(1)
	return func() { add(-1) }
}

// archiveUser is the keychain entry of the archive's key.
func (s *Service) archiveUser() string { return s.installID + "/archive" }

// archiveURL is the archive's address, "" for none.
func (s *Service) archiveURL(ctx context.Context) (string, error) {
	rows, err := s.db.Query(ctx, "SELECT value FROM settings WHERE key = 'archive_server'")
	if err != nil || len(rows.Values) == 0 {
		return "", err
	}
	var row struct{ URL string }
	if err := json.Unmarshal([]byte(store.Str(rows.Values[0][0])), &row); err != nil {
		return "", fmt.Errorf("archive settings: %w", err)
	}
	return row.URL, nil
}

// archiveServer is the archive with its key, zero for none. One whose key is
// lost is as none: it is useless, and the user types it again.
func (s *Service) archiveServer(ctx context.Context) (ArchiveServer, error) {
	u, err := s.archiveURL(ctx)
	if err != nil || u == "" {
		return ArchiveServer{}, err
	}
	key, err := keychainGet(s.archiveUser())
	if errors.Is(err, keyring.ErrNotFound) {
		return ArchiveServer{}, nil
	}
	if err != nil {
		return ArchiveServer{}, err
	}
	return ArchiveServer{URL: u, Key: key, KeySet: true}, nil
}

// GetArchiveServer is the archive this device knows, zero for none.
func (s *Service) GetArchiveServer(ctx context.Context) (ArchiveServer, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return ArchiveServer{}, err
	}
	defer end()
	a, err := s.archiveServer(ctx)
	a.Key = ""
	return a, err
}

// SetArchiveServer checks and saves the archive; one with no URL forgets it.
// Without a Key it keeps the saved one, for the saved address only: a key
// never goes to another. The archive is asked first, and nothing is saved
// when it does not answer or refuses: ErrArchiveServer (the address or the
// key as typed), ErrArchiveUnreachable, ErrArchiveTimeout, ErrArchiveKey,
// ErrArchiveUnavailable or ErrArchiveAnswer (something else answers there).
func (s *Service) SetArchiveServer(ctx context.Context, a ArchiveServer) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	if strings.TrimSpace(a.URL) == "" && strings.TrimSpace(a.Key) == "" {
		return s.forgetArchive(ctx)
	}
	if strings.TrimSpace(a.Key) == "" {
		cur, err := s.archiveServer(ctx)
		if err != nil {
			return err
		}
		if u, err := cleanArchiveURL(a.URL); err != nil || u != cur.URL {
			return ErrArchiveServer
		}
		a.Key = cur.Key
	}
	if a, err = cleanArchiveServer(a); err != nil {
		return err
	}
	keychainValues.Add(a.Key) // for Redact, before it is sent
	if err := s.auditAPI(ctx, "SetArchiveServer", 0, a.URL); err != nil {
		return err
	}
	var health struct {
		OK bool `json:"ok"`
	}
	if err := s.archiveJSON(ctx, a, "/v1/health", nil, archiveTimeout, archivePageBytes, &health); err != nil {
		if errors.Is(err, ErrArchiveGone) {
			return ErrArchiveAnswer // a server, not an archive
		}
		return err
	}
	if !health.OK {
		return ErrArchiveAnswer
	}
	return s.saveArchiveServer(ctx, a)
}

// cleanArchiveURL is raw as the archive's address: https, or http to this
// computer (a test's), with a host and maybe a path, nothing more.
func cleanArchiveURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		u.Scheme != "https" && (u.Scheme != "http" || !sysproxy.OnThisComputer(u.Hostname())) {
		return "", ErrArchiveServer
	}
	u.Host = strings.ToLower(u.Host)
	return u.String(), nil
}

func cleanArchiveServer(a ArchiveServer) (ArchiveServer, error) {
	u, err := cleanArchiveURL(a.URL)
	key := strings.TrimSpace(a.Key)
	if err != nil || key == "" || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return ArchiveServer{}, ErrArchiveServer
	}
	return ArchiveServer{URL: u, Key: key, KeySet: true}, nil
}

// saveArchiveServer stores a, not asking it: a device being set up may be
// out of its reach.
func (s *Service) saveArchiveServer(ctx context.Context, a ArchiveServer) error {
	a, err := cleanArchiveServer(a)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(struct{ URL string }{a.URL})
	s.devices.routeMu.Lock()
	defer s.devices.routeMu.Unlock()
	if err := s.writeSecret(s.archiveUser(), a.Key, false, func() error {
		return s.exec(ctx, sqlite.Statement{SQL: `INSERT INTO settings(key, value) VALUES ('archive_server', ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, Args: []any{string(b)}})
	}); err != nil {
		return err
	}
	s.hearAccount() // the user's other devices get it too (ADR 0078)
	return s.dropArchived()
}

func (s *Service) forgetArchive(ctx context.Context) error {
	s.devices.routeMu.Lock()
	defer s.devices.routeMu.Unlock()
	if err := s.exec(ctx, sqlite.Statement{SQL: "DELETE FROM settings WHERE key = 'archive_server'"}); err != nil {
		return err
	}
	err := errors.Join(deleteSecret(s.archiveUser()), s.dropArchived())
	if err == nil {
		s.hearAccount()
	}
	return err
}

// dropArchived deletes what was downloaded from the archive: another one
// gives the same ids to other mail.
func (s *Service) dropArchived() error {
	s.arch.mu.Lock()
	s.arch.files = nil
	s.arch.mu.Unlock()
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	return store.RemoveAll(s.archivedDir())
}

// archiveClient asks the archive. No redirect is followed: the key stays
// with the address the user gave. An archive on the user's Tailscale network
// is asked direct, as no proxy reaches it; any other goes as mail does
// (Service.Proxy).
func (s *Service) archiveClient() *http.Client {
	s.arch.once.Do(func() {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.TLSClientConfig = &tls.Config{RootCAs: conn.TLSRoots}
		t.DialContext = (&net.Dialer{Timeout: archiveConnectTimeout, KeepAlive: 30 * time.Second}).DialContext
		t.TLSHandshakeTimeout = archiveConnectTimeout
		t.ResponseHeaderTimeout = archiveTimeout
		t.Proxy = func(r *http.Request) (*url.URL, error) {
			if onTailnet(r.URL.Hostname()) {
				return nil, nil
			}
			return s.Proxy(r.URL), nil
		}
		s.arch.client = &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	})
	return s.arch.client
}

// archiveGet asks a for path. The caller closes the body of a 200; any other
// answer is an error. No error holds the query: it is what the user typed.
func (s *Service) archiveGet(ctx context.Context, a ArchiveServer, path string, q url.Values) (*http.Response, error) {
	u := a.URL + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, u, nil)
	if err != nil {
		return nil, ErrArchiveServer
	}
	req.Header.Set("Authorization", "Bearer "+a.Key)
	res, err := s.archiveClient().Do(req)
	if err != nil {
		err = archiveNetErr(err, connected.Load())
		if errors.Is(err, ErrArchiveTimeout) { // the connection may be a dead one, from before the device slept
			s.archiveClient().CloseIdleConnections()
		}
		return nil, err
	}
	if res.StatusCode == http.StatusOK {
		return res, nil
	}
	res.Body.Close()
	switch res.StatusCode {
	case http.StatusBadRequest:
		return nil, errArchiveRefused
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, ErrArchiveKey
	case http.StatusNotFound:
		return nil, ErrArchiveGone
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return nil, ErrArchiveUnavailable
	}
	return nil, fmt.Errorf("%w: HTTP %d", ErrArchiveAnswer, res.StatusCode)
}

// archiveNetErr is a failed request's error without its URL, which holds
// what the user searches. An archive that was reached and then kept the user
// waiting is ErrArchiveTimeout, one that was not is ErrArchiveUnreachable.
func archiveNetErr(err error, connected bool) error {
	if ue := (*url.Error)(nil); errors.As(err, &ue) {
		err = ue.Err
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	var ne net.Error
	if connected && (errors.Is(err, conn.ErrStalled) || errors.As(err, &ne) && ne.Timeout()) {
		return fmt.Errorf("%w: %w", ErrArchiveTimeout, err)
	}
	return fmt.Errorf("%w: %w", ErrArchiveUnreachable, err)
}

// archiveJSON reads path's answer, of at most limit bytes, into out.
func (s *Service) archiveJSON(ctx context.Context, a ArchiveServer, path string, q url.Values, timeout time.Duration, limit int64, out any) error {
	call := ctx
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := s.archiveGet(ctx, a, path, q)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	switch {
	case call.Err() != nil:
		return call.Err()
	case err != nil:
		return archiveNetErr(err, true)
	case int64(len(raw)) > limit:
		return fmt.Errorf("%w: over %d bytes", ErrArchiveAnswer, limit)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return ErrArchiveAnswer // its text could quote the mail
	}
	return nil
}

// archivedDir holds the files downloaded from the archive, each in a
// directory of its own under its own name. They are part of the attachment
// cache: evict counts them, and a start removes them (cleanOrphans).
func (s *Service) archivedDir() string { return filepath.Join(s.dataDir, "cache", "archive") }

// trimArchived removes the files of the archive used longest ago until they
// take at most limit bytes, and returns what they take. The one used last
// stays: it was just asked for. So do those held (holdArchived). s.cacheMu is
// held.
func (s *Service) trimArchived(limit int64) int64 {
	type file struct {
		path string
		size int64
		used time.Time
	}
	var files []file
	var total int64
	_ = filepath.WalkDir(s.archivedDir(), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".tmp-") { // a download under way
			return nil
		}
		if st, err := d.Info(); err == nil {
			files, total = append(files, file{p, st.Size(), st.ModTime()}), total+st.Size()
		}
		return nil
	})
	slices.SortFunc(files, func(a, b file) int { return a.used.Compare(b.used) })
	s.arch.mu.Lock()
	defer s.arch.mu.Unlock()
	for i, f := range files {
		if total <= limit || i == len(files)-1 {
			break
		}
		if s.arch.held[f.path] > 0 {
			continue
		}
		if store.RemoveAll(filepath.Dir(f.path)) == nil {
			total -= f.size
		}
	}
	return total
}
