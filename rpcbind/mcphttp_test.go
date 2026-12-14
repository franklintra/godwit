package rpcbind_test

import (
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/mcptoken"
	"github.com/godwit-email/godwit/rpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MCP over HTTP (ADR 0057): turning it on opens a way in for MCP clients,
// so a program of the full role doing it is audited, as widening 通过 MCP
// 发送 is; turning it off or moving its port is not. The token is the
// interface's to read and replace, never the mcp role's.
func TestMCPHTTPSettingsAndToken(t *testing.T) {
	e := coretest.New(t, coretest.WithoutAutoSync())
	ctx := t.Context()
	dir := listen(t, e.Svc)
	full, ui, mcp := dial(t, dir, rpc.RoleFull), dial(t, dir, rpc.RoleUI), dial(t, dir, rpc.RoleMCP)

	var st core.Settings
	require.NoError(t, full.Call(ctx, "GetSettings", &st))
	assert.False(t, st.MCPHTTP, "off by default")
	assert.Equal(t, core.DefaultMCPHTTPPort, st.MCPHTTPPort)
	before := len(auditRows(t, e.DataDir))
	st.MCPHTTP = true
	require.NoError(t, full.Call(ctx, "SetSettings", &st, st))
	st.MCPHTTPPort = 47700
	require.NoError(t, full.Call(ctx, "SetSettings", &st, st))
	st.MCPHTTP = false
	require.NoError(t, full.Call(ctx, "SetSettings", &st, st))
	rows := auditRows(t, e.DataDir)
	require.Len(t, rows, before+1)
	assert.Equal(t, []any{"local_api", "SetSettings", nil, ""}, rows[before])

	for _, port := range []int{80, 1023, 65536, -1} {
		st.MCPHTTPPort = port
		assert.Error(t, full.Call(ctx, "SetSettings", &st, st), port)
	}

	var status core.MCPHTTPStatus
	require.NoError(t, full.Call(ctx, "MCPHTTPStatus", &status))
	assert.Equal(t, core.MCPHTTPUnavailable, status.State, "no listener in this process")

	var tok, again, rotated string
	require.NoError(t, ui.Call(ctx, "MCPHTTPToken", &tok))
	require.NoError(t, ui.Call(ctx, "MCPHTTPToken", &again))
	assert.Equal(t, tok, again)
	onDisk, err := mcptoken.Read(mcptoken.Path(e.DataDir))
	require.NoError(t, err)
	assert.Equal(t, tok, onDisk)
	require.NoError(t, ui.Call(ctx, "RotateMCPHTTPToken", &rotated))
	assert.NotEqual(t, tok, rotated)
	onDisk, err = mcptoken.Read(mcptoken.Path(e.DataDir))
	require.NoError(t, err)
	assert.Equal(t, rotated, onDisk)

	for _, c := range []struct {
		client *rpc.Client
		method string
	}{
		{full, "MCPHTTPToken"}, {full, "RotateMCPHTTPToken"},
		{mcp, "MCPHTTPToken"}, {mcp, "RotateMCPHTTPToken"}, {mcp, "MCPHTTPStatus"},
	} {
		var we *rpc.WireError
		require.ErrorAs(t, c.client.Call(ctx, c.method, nil), &we, c.method)
		assert.Contains(t, []int{rpc.CodeForbidden, rpc.CodeMethodNotFound}, we.Code, c.method)
	}
}
