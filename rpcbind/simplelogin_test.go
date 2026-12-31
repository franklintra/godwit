package rpcbind_test

import (
	"path/filepath"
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

// Every call of full that reaches SimpleLogin writes an audit row with its
// host before the request, and none goes out when the row cannot be
// written. mcp reads the cached aliases and picks a draft's alias; of its
// methods only a direct RequestMCPSend reaches SimpleLogin
// (TestAuditSimpleLoginSend).
func TestAuditSimpleLogin(t *testing.T) {
	e := coretest.New(t, coretest.WithoutAutoSync())
	ctx := t.Context()
	acc := e.AddAccount(t, "alice@example.com")
	sl := simplelogintest.Start(t, "sl-key-0123456789", "alice@example.com")
	shop := sl.AddAlias("shop.cat@sl.example", "Shop", "alice@example.com")
	host := strings.TrimPrefix(sl.URL, "http://")
	dir := listen(t, e.Svc)
	full, mcp := dial(t, dir, rpc.RoleFull), dial(t, dir, rpc.RoleMCP)

	var st core.SimpleLoginState
	require.NoError(t, full.Call(ctx, "SetSimpleLogin", &st, core.SimpleLoginSetup{Enabled: true, BaseURL: sl.URL, APIKey: sl.Key}))
	assert.True(t, st.Enabled)
	require.NoError(t, full.Call(ctx, "RefreshSimpleLogin", &st))
	var aliases []core.SimpleLoginAlias
	require.NoError(t, mcp.Call(ctx, "ListSimpleLoginAliases", &aliases, acc.ID))
	require.Len(t, aliases, 1)
	assert.Equal(t, "shop.cat@sl.example", aliases[0].Email)
	require.NoError(t, full.Call(ctx, "ToggleSimpleLoginAlias", nil, shop, false))
	require.NoError(t, full.Call(ctx, "ReverseAliasFor", nil, shop, "bob@example.org"))
	require.NoError(t, full.Call(ctx, "CreateSimpleLoginAlias", nil, core.SimpleLoginAliasInput{Random: true}))
	require.NoError(t, full.Call(ctx, "SimpleLoginAliasOptions", nil, ""))
	require.NoError(t, full.Call(ctx, "RenameSimpleLoginAlias", nil, shop, "Invoices"))
	require.NoError(t, full.Call(ctx, "CreateMaskedAddress", nil, core.MaskedAddressInput{Site: "books.example"}))
	var d core.Draft
	require.NoError(t, mcp.Call(ctx, "NewDraft", &d, acc.ID, "new", 0))
	require.NoError(t, mcp.Call(ctx, "SetDraftSimpleLoginAlias", &d, d.ID, shop, d.Revision))
	assert.Equal(t, "shop.cat@sl.example", d.SimpleLoginAlias)

	for _, call := range []struct {
		method string
		args   []any
	}{
		{"SetSimpleLogin", []any{core.SimpleLoginSetup{}}},
		{"RefreshSimpleLogin", nil},
		{"ToggleSimpleLoginAlias", []any{shop, true}},
		{"ReverseAliasFor", []any{shop, "carol@example.org"}},
		{"CreateSimpleLoginAlias", []any{core.SimpleLoginAliasInput{Random: true}}},
		{"SimpleLoginAliasOptions", []any{""}},
		{"RenameSimpleLoginAlias", []any{shop, "x"}},
		{"CreateMaskedAddress", []any{core.MaskedAddressInput{Site: "books.example"}}},
		{"MaskedSites", nil},
		{"MaskedMail", []any{[]string{"shop.cat@sl.example"}, "", 10}},
		{"MaskFor", []any{acc.ID, "help@books.example", true}},
		{"SetDraftMasked", []any{d.ID, true, d.Revision}},
	} {
		var we *rpc.WireError
		if assert.ErrorAs(t, mcp.Call(ctx, call.method, nil, call.args...), &we, call.method) {
			assert.Equal(t, rpc.CodeForbidden, we.Code, call.method)
		}
	}

	assert.Equal(t, [][]any{
		{"local_api", "SetSimpleLogin", nil, host},
		{"local_api", "RefreshSimpleLogin", nil, host},
		{"local_api", "ToggleSimpleLoginAlias", shop, host},
		{"local_api", "ReverseAliasFor", shop, host},
		{"local_api", "CreateSimpleLoginAlias", nil, host},
		{"local_api", "SimpleLoginAliasOptions", nil, host},
		{"local_api", "RenameSimpleLoginAlias", shop, host},
		{"local_api", "CreateMaskedAddress", nil, host},
		{"local_mcp", "NewDraft", nil, ""},
		{"local_mcp", "SetDraftSimpleLoginAlias", d.ID, ""},
	}, auditRows(t, e.DataDir))

	db, err := store.Open(ctx, filepath.Join(e.DataDir, "godwit.db"))
	require.NoError(t, err)
	_, err = db.Execute(ctx, "DROP TABLE audit_log")
	require.NoError(t, err)
	db.Close()
	before := len(sl.Requests())
	assert.Error(t, full.Call(ctx, "RefreshSimpleLogin", nil))
	assert.Error(t, full.Call(ctx, "ReverseAliasFor", nil, shop, "dave@example.org"))
	assert.Len(t, sl.Requests(), before, "no request to SimpleLogin when audit_log fails")
}
