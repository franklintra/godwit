//go:build ios

// Command godwit-ios is Godwit's engine as a C archive, linked into the iPhone
// and iPad app (ios/). The app is an interface like the desktop one: it speaks
// the Local API under the ui role, over calls in its own process instead of
// a socket. Go needs cgo to link for iOS, so this package is the one
// exception to ADR 0001; no other build compiles it.
package main

/*
#include <stdlib.h>
#include <stdint.h>

// Bytes from the engine: whole lines of JSON-RPC, valid during the call only.
typedef void (*godwit_out)(const char *data, int64_t len);
// The keychain. get returns 0 and a malloc'd secret, 1 when there is none,
// else an OSStatus; set and delete return 0, 1 or an OSStatus.
typedef int32_t (*godwit_key_get)(const char *service, const char *user, char **secret);
typedef int32_t (*godwit_key_set)(const char *service, const char *user, const char *secret);
typedef int32_t (*godwit_key_delete)(const char *service, const char *user);

static void call_out(godwit_out f, const char *d, int64_t n) { f(d, n); }
static int32_t call_get(godwit_key_get f, const char *s, const char *u, char **o) { return f(s, u, o); }
static int32_t call_set(godwit_key_set f, const char *s, const char *u, const char *v) { return f(s, u, v); }
static int32_t call_delete(godwit_key_delete f, const char *s, const char *u) { return f(s, u); }
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"unsafe"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/rpc"
	"github.com/godwit-email/godwit/rpcbind"
)

func main() {}

type engine struct {
	svc  *core.Service
	srv  *rpc.Server
	conn net.Conn // the interface's end
	log  io.Closer
}

var (
	mu      sync.Mutex
	running *engine
)

// startResult is what GodwitStart answers, as JSON.
type startResult struct {
	Token string `json:"token,omitempty"`
	Error string `json:"error,omitempty"`
}

// GodwitStart opens the data directory and starts the engine. It answers JSON
// ({"token"} or {"error"}), which the caller frees with GodwitFree. It blocks
// while the database migrates: call it off the main thread.
//
//export GodwitStart
func GodwitStart(dataDir, language, version *C.char, out C.godwit_out, get C.godwit_key_get, set C.godwit_key_set, del C.godwit_key_delete) *C.char {
	mu.Lock()
	defer mu.Unlock()
	var r startResult
	if e, err := start(C.GoString(dataDir), C.GoString(language), C.GoString(version), out, keychain{get, set, del}); err != nil {
		r.Error = err.Error()
	} else {
		r.Token = e.srv.UIToken()
	}
	b, _ := json.Marshal(r)
	return C.CString(string(b))
}

func start(dataDir, language, version string, out C.godwit_out, kr core.Keyring) (*engine, error) {
	if running != nil {
		return nil, errors.New("the engine is running already")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	i18n.SetLanguage(language)
	if err := registerTypes(); err != nil {
		return nil, err
	}
	opts := core.Options{
		DataDir:        dataDir,
		AutoSync:       true,
		SystemLanguage: language,
		AppVersion:     version,
		Keyring:        kr,
	}
	e := &engine{}
	logFile, logErr := core.OpenLogFile(dataDir)
	if logErr == nil {
		e.log = logFile
		opts.RecentLog = func() string { return core.ReadLogTail(dataDir, core.RecentLogMax) }
	}
	svc, err := core.New(context.Background(), opts)
	if err != nil {
		if e.log != nil {
			e.log.Close()
		}
		return nil, err
	}
	e.svc = svc
	if logErr == nil {
		slog.SetDefault(slog.New(slog.NewTextHandler(logFile, &slog.HandlerOptions{
			ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
				if a.Key == slog.TimeKey || a.Key == slog.LevelKey {
					return a
				}
				return slog.String(a.Key, svc.Redact(a.Value.String()))
			},
		})))
	}
	srv, err := rpcbind.Local(svc, version)
	if err != nil {
		svc.Close()
		return nil, err
	}
	e.srv = srv
	ui, server := net.Pipe()
	e.conn = ui
	go srv.ServeLocal(server)
	go func() {
		buf := make([]byte, 256<<10)
		for {
			n, err := ui.Read(buf)
			if n > 0 {
				C.call_out(out, (*C.char)(unsafe.Pointer(&buf[0])), C.int64_t(n))
			}
			if err != nil {
				C.call_out(out, nil, 0) // the connection ended
				return
			}
		}
	}()
	running = e
	return e, nil
}

// GodwitSend writes bytes of JSON-RPC, lines ended by \n, to the engine; 0 on
// success. It may block while the engine reads: call it off the main thread,
// from one thread at a time.
//
//export GodwitSend
func GodwitSend(data *C.char, n C.int64_t) C.int32_t {
	mu.Lock()
	e := running
	mu.Unlock()
	if e == nil {
		return 1
	}
	if _, err := e.conn.Write(unsafe.Slice((*byte)(unsafe.Pointer(data)), int(n))); err != nil {
		return 2
	}
	return 0
}

// GodwitStop closes the engine and returns once the database is closed.
//
//export GodwitStop
func GodwitStop() {
	mu.Lock()
	defer mu.Unlock()
	e := running
	if e == nil {
		return
	}
	running = nil
	e.conn.Close()
	e.srv.Close()
	e.svc.Close()
	if e.log != nil {
		slog.SetDefault(slog.New(slog.DiscardHandler))
		e.log.Close()
	}
}

//export GodwitFree
func GodwitFree(p *C.char) { C.free(unsafe.Pointer(p)) }

// keychain is the app's keychain, whose items only its own process reaches.
type keychain struct {
	get C.godwit_key_get
	set C.godwit_key_set
	del C.godwit_key_delete
}

func keyErr(st C.int32_t) error {
	switch st {
	case 0:
		return nil
	case 1:
		return core.ErrSecretNotFound
	}
	return fmt.Errorf("keychain: OSStatus %d", int32(st))
}

func (k keychain) Get(service, user string) (string, error) {
	s, u := C.CString(service), C.CString(user)
	defer C.free(unsafe.Pointer(s))
	defer C.free(unsafe.Pointer(u))
	var out *C.char
	if err := keyErr(C.call_get(k.get, s, u, &out)); err != nil {
		return "", err
	}
	defer C.free(unsafe.Pointer(out))
	return C.GoString(out), nil
}

func (k keychain) Set(service, user, secret string) error {
	s, u, v := C.CString(service), C.CString(user), C.CString(secret)
	defer C.free(unsafe.Pointer(s))
	defer C.free(unsafe.Pointer(u))
	defer C.free(unsafe.Pointer(v))
	return keyErr(C.call_set(k.set, s, u, v))
}

func (k keychain) Delete(service, user string) error {
	s, u := C.CString(service), C.CString(user)
	defer C.free(unsafe.Pointer(s))
	defer C.free(unsafe.Pointer(u))
	return keyErr(C.call_delete(k.del, s, u))
}
