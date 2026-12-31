package rpcbind_test

import (
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/rpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Handing every account over is the interface's alone (ADR 0074), and leaves
// a row; so does each address this computer or another one will sign in to later.
func TestDeviceTransferAudited(t *testing.T) {
	e := coretest.New(t, coretest.WithoutAutoSync())
	ctx := t.Context()
	acc := e.AddAccount(t, "alice@example.com")
	dir := listen(t, e.Svc)
	ui := dial(t, dir, rpc.RoleUI)

	route := core.DeviceRoute{AccountID: acc.ID, Password: "bridge-password",
		Receiving: core.Server{Host: "mail.tail.example", Port: 993, Security: core.SecurityTLS},
		Sending:   core.Server{Host: "smtp.tail.example", Port: 465, Security: core.SecurityTLS}}
	require.NoError(t, ui.Call(ctx, "SetDeviceRoute", nil, route))
	require.NoError(t, ui.Call(ctx, "SetPushRelay", nil, core.PushRelay{URL: "https://push.example/a", Key: "relay-key-0123456789"}))
	var tr core.DeviceTransfer
	if err := ui.Call(ctx, "StartDeviceTransfer", &tr); err != nil { // a machine with no private address
		var we *rpc.WireError
		require.ErrorAs(t, err, &we)
		require.Equal(t, "device_transfer_network", we.Data.Code)
	}
	assert.Equal(t, [][]any{
		{"ui", "SetDeviceRoute", acc.ID, "mail.tail.example,smtp.tail.example"},
		{"ui", "SetPushRelay", nil, "push.example"},
		{"ui", "StartDeviceTransfer", nil, ""},
	}, auditRows(t, e.DataDir))
	require.NoError(t, ui.Call(ctx, "StopDeviceTransfer", nil))

	for _, role := range []string{rpc.RoleFull, rpc.RoleMCP} {
		c := dial(t, dir, role)
		for _, m := range []string{"StartDeviceTransfer", "DeviceTransferStatus", "DeviceRoutes", "PushRelay"} {
			assert.Error(t, c.Call(ctx, m, nil), role+" "+m)
		}
	}
}
