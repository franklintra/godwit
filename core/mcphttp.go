package core

import (
	"context"

	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/mcptoken"
)

// MCP over HTTP (ADR 0062): the backend serves godwit mcp's tools on
// 127.0.0.1 to clients that send the bearer token in
// <DataDir>/mcp-http-token. Settings.MCPHTTP and MCPHTTPPort choose it; the
// listener itself is the backend process's (package mcphttp), which reports
// through Options.MCPHTTPStatus.

// DefaultMCPHTTPPort is the port of Settings.MCPHTTPPort 0, and
// MinMCPHTTPPort the lowest one it takes (no privileged ports).
const (
	DefaultMCPHTTPPort = 47620
	MinMCPHTTPPort     = 1024
)

// MCPHTTPStatus states.
const (
	MCPHTTPOff         = "off"           // Settings.MCPHTTP is off
	MCPHTTPLocalAPIOff = "local_api_off" // on, but the Local API (允许外部应用和脚本接入) is off
	MCPHTTPListening   = "listening"     // serving on Port
	MCPHTTPPortInUse   = "port_in_use"   // another program holds Port
	MCPHTTPFailed      = "failed"        // listening failed otherwise (Error)
	MCPHTTPUnavailable = "unavailable"   // this process serves no MCP over HTTP
)

// MCPHTTPStatus is the MCP endpoint over HTTP as the backend runs it.
type MCPHTTPStatus struct {
	State string
	Port  int    // the port it listens on, or tried to
	URL   string // the endpoint while Listening, e.g. http://127.0.0.1:47620/mcp
	Error string `json:",omitempty"` // why it failed; no secret
}

// MCPHTTPPortOrDefault is st's port for MCP over HTTP.
func (st Settings) MCPHTTPPortOrDefault() int {
	if st.MCPHTTPPort == 0 {
		return DefaultMCPHTTPPort
	}
	return st.MCPHTTPPort
}

// MCPHTTPStatus is the MCP endpoint over HTTP as the backend runs it now.
func (s *Service) MCPHTTPStatus(ctx context.Context) (MCPHTTPStatus, error) {
	if s.opts.MCPHTTPStatus == nil {
		return MCPHTTPStatus{State: MCPHTTPUnavailable}, nil
	}
	return s.opts.MCPHTTPStatus(), nil
}

// MCPHTTPToken is the bearer token MCP clients over HTTP send, created
// first if there is none, for the interface's 复制令牌. Programs read the
// file (godwit mcp token).
func (s *Service) MCPHTTPToken(ctx context.Context) (string, error) {
	return mcptoken.Load(mcptoken.Path(s.opts.DataDir))
}

// RotateMCPHTTPToken replaces the bearer token with a new one: clients that
// hold the old one are refused from their next request.
func (s *Service) RotateMCPHTTPToken(ctx context.Context) (string, error) {
	tok, err := mcptoken.Rotate(mcptoken.Path(s.opts.DataDir))
	if err != nil {
		return "", err
	}
	s.bus.Publish(events.Event{Type: events.MCPHTTPChanged})
	return tok, nil
}
