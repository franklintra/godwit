// Package wittest is a made-up godwit-wit on 127.0.0.1 (the contract of
// docs/ios.md): the models and the context tools that core's and the
// interface's tests, and the simulator's demo, ask instead of the user's own.
package wittest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/godwit-email/godwit/core/internal/testllm"
)

// Models are the models a new Server lists: a default one and a small one.
var Models = []string{"gpt-demo", "gpt-demo-small"}

// Tool is a tool of the server. It takes one text, Arg, and answers it with Answer.
type Tool struct {
	Name, Description, Arg string
	Answer                 func(text string) string
}

// Request is a request the server got.
type Request struct{ Method, Path, Auth string }

// Server is the door. LLM is the model behind it: script its turns there.
type Server struct {
	URL, Key string
	LLM      *testllm.Server

	mcp      *mcp.Server
	mu       sync.Mutex
	sessions http.Handler // mcp's, over HTTP
	requests []Request
	tools    []string
	status   int
	code     string
}

// Start runs a door that takes key and has tools.
func Start(t testing.TB, key string, tools ...Tool) *Server {
	t.Helper()
	s := &Server{Key: key, LLM: testllm.Start(t, "openai-responses"), mcp: mcp.NewServer(&mcp.Implementation{Name: "wit-context", Version: "1"}, nil)}
	s.LLM.SetModels(Models...)
	for _, tl := range tools {
		s.AddTool(tl)
	}
	s.Restart()
	models := http.StripPrefix("/v1", s.LLM.Mux)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, Request{r.Method, r.URL.Path, r.Header.Get("Authorization")})
		status, code, n, sessions := s.status, s.code, len(s.tools), s.sessions
		s.mu.Unlock()
		switch {
		case r.Header.Get("Authorization") != "Bearer "+s.Key:
			fail(w, http.StatusUnauthorized, "unauthorized")
		case status != 0:
			fail(w, status, code)
		case r.URL.Path == "/v1/health":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "models": Models, "tools": n})
		case r.URL.Path == "/mcp":
			sessions.ServeHTTP(w, r)
		case r.URL.Path == "/v1/models" || r.URL.Path == "/v1/responses":
			models.ServeHTTP(w, r)
		default:
			fail(w, http.StatusNotFound, "not_found")
		}
	}))
	t.Cleanup(h.Close)
	s.URL = h.URL
	return s
}

func fail(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("retry-after-ms", "1") // a client that tries again does at once
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

// AddTool offers tl, in place of one of its name.
func (s *Server) AddTool(tl Tool) {
	s.mu.Lock()
	if !slices.Contains(s.tools, tl.Name) {
		s.tools = append(s.tools, tl.Name)
	}
	s.mu.Unlock()
	s.mcp.AddTool(&mcp.Tool{Name: tl.Name, Description: tl.Description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{tl.Arg: map[string]any{"type": "string"}}, "required": []string{tl.Arg}}},
		func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var in map[string]string
			_ = json.Unmarshal(r.Params.Arguments, &in)
			text := "ok"
			if tl.Answer != nil {
				text = tl.Answer(in[tl.Arg])
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
		})
}

// Restart forgets the sessions of the tools' clients, as a server started again does.
func (s *Server) Restart() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s.mcp }, &mcp.StreamableHTTPOptions{JSONResponse: true})
}

// Fail makes every request end with status and the door's error code; 0
// has it answer again.
func (s *Server) Fail(status int, code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status, s.code = status, code
}

// Requests are the requests so far whose path starts with prefix, the oldest first.
func (s *Server) Requests(prefix string) []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(s.requests), func(r Request) bool { return !strings.HasPrefix(r.Path, prefix) })
}
