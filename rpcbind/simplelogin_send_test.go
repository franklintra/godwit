package rpcbind_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/godwit-email/godwit/core/store"
	"github.com/godwit-email/godwit/rpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An mcp client's direct send from an alias reaches SimpleLogin (its new
// recipients' reverse aliases): audited with the host first, and nothing
// goes to SimpleLogin when the row cannot be written (ADR 0053).
func TestAuditSimpleLoginSend(t *testing.T) {
	e := coretest.New(t, coretest.WithoutAutoSync())
	ctx := t.Context()
	acc := e.AddAccount(t, "alice@example.com")
	sl := simplelogintest.Start(t, "sl-key-0123456789", "alice@example.com")
	shop := sl.AddAlias("shop.cat@sl.example", "Shop", "alice@example.com")
	host := strings.TrimPrefix(sl.URL, "http://")
	_, err := e.Svc.SetSimpleLogin(ctx, core.SimpleLoginSetup{Enabled: true, BaseURL: sl.URL, APIKey: sl.Key})
	require.NoError(t, err)
	_, err = e.Svc.RefreshSimpleLogin(ctx)
	require.NoError(t, err)
	st, err := e.Svc.GetSettings(ctx)
	require.NoError(t, err)
	st.MCPSend = core.MCPSendDirect
	_, err = e.Svc.SetSettings(ctx, st)
	require.NoError(t, err)
	mcp := dial(t, listen(t, e.Svc), rpc.RoleMCP)
	draft := func(to string) core.Draft {
		d, err := e.Svc.NewDraft(ctx, acc.ID, "new", 0)
		require.NoError(t, err)
		d.To, d.Subject = []string{to}, "hi"
		d, err = e.Svc.SaveDraft(ctx, d)
		require.NoError(t, err)
		d, err = e.Svc.SetDraftSimpleLoginAlias(ctx, d.ID, shop, d.Revision)
		require.NoError(t, err)
		return d
	}
	contacts := func() int {
		return len(slices.DeleteFunc(sl.Requests(), func(r string) bool { return !strings.HasPrefix(r, "POST /api/aliases/") }))
	}

	d := draft("bob@example.org")
	require.NoError(t, mcp.Call(ctx, "RequestMCPSend", nil, d.ID, d.Revision))
	assert.Equal(t, 1, contacts())
	assert.Contains(t, auditRows(t, e.DataDir), []any{"local_mcp", "SimpleLoginContacts", d.ID, host})

	d = draft("carol@example.org")
	db, err := store.Open(ctx, filepath.Join(e.DataDir, "godwit.db"))
	require.NoError(t, err)
	_, err = db.Execute(ctx, "DROP TABLE audit_log")
	require.NoError(t, err)
	db.Close()
	assert.Error(t, mcp.Call(ctx, "RequestMCPSend", nil, d.ID, d.Revision))
	assert.Equal(t, 1, contacts(), "no request to SimpleLogin when audit_log fails")
}
