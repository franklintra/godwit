package main

import (
	"context"
	"fmt"
	"log/slog"
	"sync"

	"github.com/godwit-email/godwit/app"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/mcptoken"
	"github.com/godwit-email/godwit/mcphttp"
	"github.com/godwit-email/godwit/rpc"
	"github.com/godwit-email/godwit/rpcbind"
)

// backendMCPHTTP is the backend's MCP endpoint over HTTP (ADR 0062): made
// before the Service, whose MCPHTTPStatus reads it, and run once the Local
// API serves, as the settings say.
type backendMCPHTTP struct {
	srv *mcphttp.Server
	// externalAlways: the user's --headless, whose Local API serves external
	// clients whatever Settings.LocalAPI says.
	externalAlways bool

	token func() (string, error) // the token now, its file made at first use

	turn sync.Mutex // keeps follow's turns in order
	mu   sync.Mutex
	svc  *core.Service // set by the first follow, for the status events
}

// newBackendMCPHTTP is dataDir's endpoint, stopped. Its token file is made
// once it listens, if no one made it before.
func newBackendMCPHTTP(dataDir string, externalAlways bool) *backendMCPHTTP {
	b := &backendMCPHTTP{externalAlways: externalAlways}
	var tokenMu sync.Mutex
	var watcher *mcptoken.Watcher
	b.token = func() (string, error) {
		tokenMu.Lock()
		defer tokenMu.Unlock()
		if watcher == nil {
			w, err := mcptoken.NewWatcher(mcptoken.Path(dataDir))
			if err != nil {
				return "", err
			}
			watcher = w
		}
		return watcher.Token()
	}
	opts := mcphttp.Options{
		Version: app.Version,
		Token:   b.token,
		Dial: func() (*rpc.Client, error) {
			return rpc.Dial(dataDir, rpc.RoleMCP, "godwit-mcp-http/"+app.Version, rpcbind.NewCodec())
		},
		Logf: func(format string, args ...any) { slog.Warn(fmt.Sprintf(format, args...)) },
	}
	b.srv = mcphttp.NewServer(opts, func(core.MCPHTTPStatus) {
		b.mu.Lock()
		svc := b.svc
		b.mu.Unlock()
		if svc != nil {
			svc.Publish(events.Event{Type: events.MCPHTTPChanged})
		}
	})
	return b
}

// Status is core.Options.MCPHTTPStatus.
func (b *backendMCPHTTP) Status() core.MCPHTTPStatus { return b.srv.Status() }

// follow starts, moves or stops the listener as svc's settings now say;
// the pump calls it for each settings.changed.
func (b *backendMCPHTTP) follow(ctx context.Context, svc *core.Service) {
	b.mu.Lock()
	b.svc = svc
	b.mu.Unlock()
	b.turn.Lock()
	defer b.turn.Unlock()
	st, err := svc.GetSettings(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("mcp over http: reading the settings", "err", err)
		}
		return
	}
	status := b.srv.Apply(mcphttp.Config{On: st.MCPHTTP, LocalAPI: b.externalAlways || st.LocalAPI, Port: st.MCPHTTPPortOrDefault()})
	if status.State == core.MCPHTTPListening { // the token clients are told to read is there from the start
		if _, err := b.token(); err != nil {
			slog.Warn("mcp over http: making the token", "err", err)
		}
	}
}

// Close stops the listener.
func (b *backendMCPHTTP) Close() { b.srv.Close() }
