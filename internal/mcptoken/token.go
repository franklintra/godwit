// Package mcptoken keeps the bearer token of Godwit's MCP endpoint over HTTP
// (ADR 0062) in <dataDir>/mcp-http-token: 32 random bytes in unpadded
// URL-safe base64, 0600. Unlike the Local API's api-token it survives a
// restart, since HTTP clients keep it in their own configuration.
//
// The backend, `godwit mcp token` and the relay all read the file; whichever
// needs it first creates it. Creation links a finished temporary file into
// place, so two processes racing never see half a token and never replace
// each other's; a rotation renames a new one over it.
package mcptoken

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Name is the token file's name in the data directory.
const Name = "mcp-http-token"

// Path is the token file of dataDir.
func Path(dataDir string) string { return filepath.Join(dataDir, Name) }

// ErrBadToken is a token file holding no usable token.
var ErrBadToken = errors.New("mcptoken: the token file holds no usable token")

// New is a fresh token.
func New() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Read is the token in path; an error wrapping os.ErrNotExist when there is
// none yet.
func Read(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" || strings.ContainsFunc(tok, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return "", fmt.Errorf("%w: %s", ErrBadToken, path)
	}
	return tok, nil
}

// Load is the token in path, created first when there is none. A file
// holding no usable token is replaced.
func Load(path string) (string, error) {
	tok, err := Read(path)
	if err == nil {
		return tok, nil
	}
	if errors.Is(err, ErrBadToken) {
		return Rotate(path)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	tmp, err := writeTemp(path, New())
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp)
	if err := os.Link(tmp, path); err != nil && !errors.Is(err, os.ErrExist) { // ErrExist: another process won
		return "", err
	}
	return Read(path)
}

// Rotate replaces the token in path with a fresh one and returns it.
func Rotate(path string) (string, error) {
	tok := New()
	tmp, err := writeTemp(path, tok)
	if err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return tok, nil
}

// writeTemp writes tok to a new 0600 file beside path and returns its name.
func writeTemp(path, tok string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*") // 0600
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(tok + "\n")
	if serr := f.Sync(); err == nil {
		err = serr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// HeaderJSON is {"Authorization":"Bearer <tok>"}, what Claude Code's
// headersHelper prints.
func HeaderJSON(tok string) string {
	b, _ := json.Marshal(map[string]string{"Authorization": "Bearer " + tok})
	return string(b)
}

// Watcher is the token in a file, read again whenever the file changes, so
// a rotation by another process applies at the next request. A file that
// went away is created again with a new token: the old one never comes back.
type Watcher struct {
	path string

	mu  sync.Mutex
	tok string
	fi  os.FileInfo // the file the token was read from
}

// NewWatcher watches path, creating the token there if there is none.
func NewWatcher(path string) (*Watcher, error) {
	w := &Watcher{path: path}
	if _, err := w.Token(); err != nil {
		return nil, err
	}
	return w, nil
}

// Path is the watched file.
func (w *Watcher) Path() string { return w.path }

// Token is the current token.
func (w *Watcher) Token() (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	fi, err := os.Stat(w.path)
	if err == nil && w.fi != nil && os.SameFile(fi, w.fi) && fi.ModTime().Equal(w.fi.ModTime()) && fi.Size() == w.fi.Size() {
		return w.tok, nil
	}
	tok, lerr := Load(w.path)
	if lerr != nil {
		return "", lerr
	}
	// The look taken before the read: a rotation in between makes the next
	// call read again rather than keep the old token.
	w.tok, w.fi = tok, nil
	if err == nil {
		w.fi = fi
	}
	return tok, nil
}
