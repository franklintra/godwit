package webui

import (
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A reply, reply-all or forward of mail SimpleLogin forwarded opens with
// the alias it came through as From, with no action in the window (ADR
// 0053); the window lists the account's aliases, with when each last sent.
func TestComposeSimpleLoginReplyDefaultsToAlias(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	sl := simplelogintest.Start(t, "sl-key-0123456789", "alice@example.com")
	shop := sl.AddAlias("shop.cat@sl.example", "Shop", "alice@example.com")
	news := sl.AddAlias("news.cat@sl.example", "", "alice@example.com")
	_, err := f.e.Svc.SetSimpleLogin(ctx, core.SimpleLoginSetup{Enabled: true, BaseURL: sl.URL, APIKey: sl.Key})
	require.NoError(t, err)
	f.e.Deliver(t, f.acc.ID, "INBOX", coretest.Msg(`"Bob - bob at example.org" <bob_at_example_org_x@`+simplelogintest.ReverseDomain+`>`,
		"shop.cat@sl.example", "order", "shipped",
		coretest.Header("X-SimpleLogin-Type: Forward"), coretest.Header("X-SimpleLogin-Envelope-To: shop.cat@sl.example")))
	page, err := f.e.Svc.ListMessages(ctx, core.View{Unified: "inbox"}, "", 10)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)

	for i, mode := range []string{"reply", "reply_all", "forward"} {
		d := f.draft(t, mode, page.Items[0].ID)
		f.c.Attach(i+1, d.ID)
		st, err := f.page.Load(f.ctx(i + 1))
		require.NoError(t, err, mode)
		assert.Equal(t, shop, st.Alias, "%s starts from the alias the mail came through", mode)
		require.Len(t, st.Accounts, 1)
		assert.True(t, st.Accounts[0].SimpleLogin)
		var ids []int64
		for _, a := range st.Accounts[0].Aliases {
			ids = append(ids, a.ID)
		}
		assert.ElementsMatch(t, []int64{shop, news}, ids)
	}

	// A new draft starts from the account; the alias it is then sent from
	// counts as used last.
	d := f.draft(t, "new", 0)
	f.c.Attach(9, d.ID)
	st, err := f.page.Load(f.ctx(9))
	require.NoError(t, err)
	assert.Zero(t, st.Alias)
	for _, a := range st.Accounts[0].Aliases {
		assert.Zero(t, a.LastSent, a.Email)
	}
}

// The From menu lists an attached account (ADR 0058) right after its
// parent, with its name, before the next top-level account.
func TestComposeAttachedAccountsFollowParent(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	other := f.e.AddAccount(t, "bob@example.com")
	shared := f.e.AddAccount(t, "shared@example.com")
	parent := f.acc.ID
	_, err := f.e.Svc.UpdateAccount(ctx, shared.ID, core.AccountPatch{ParentID: &parent, Name: ptr("Shared")})
	require.NoError(t, err)
	d := f.draft(t, "new", 0)
	f.c.Attach(1, d.ID)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	var order []int64
	for _, a := range st.Accounts {
		order = append(order, a.ID)
	}
	assert.Equal(t, []int64{f.acc.ID, shared.ID, other.ID}, order)
	assert.Equal(t, "Shared", st.Accounts[1].Name)
	assert.Equal(t, parent, st.Accounts[1].ParentID)
	assert.Zero(t, st.Accounts[0].ParentID)
}
