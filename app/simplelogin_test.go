package app

import (
	"context"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSimpleLoginViewOf(t *testing.T) {
	acc, alias, ok := simpleLoginOf(core.SimpleLoginView(7, "Shop.Cat@sl.example"))
	assert.True(t, ok)
	assert.Equal(t, int64(7), acc)
	assert.Equal(t, "shop.cat@sl.example", alias)
	_, _, ok = simpleLoginOf(core.View{Unified: "inbox"})
	assert.False(t, ok)
	assert.Equal(t, "SimpleLogin", simpleLoginName(core.SimpleLoginBox{AccountID: 7}))
	assert.Equal(t, "shop.cat@", simpleLoginName(core.SimpleLoginBox{AccountID: 7, Alias: "shop.cat@sl.example"}))
	assert.Equal(t, "Shop", simpleLoginName(core.SimpleLoginBox{AccountID: 7, Alias: "shop.cat@sl.example", Name: "Shop"}))
}

// The mail SimpleLogin forwarded shows under its account's inbox as a
// SimpleLogin row; open, its aliases follow (ADR 0056).
func TestSidebarSimpleLogin(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	sl := simplelogintest.Start(t, "sl-key-0123456789", "alice@example.com")
	sl.AddAlias("shop.cat@sl.example", "", "alice@example.com")
	_, err := h.env.Svc.SetSimpleLogin(context.Background(), core.SimpleLoginSetup{Enabled: true, BaseURL: sl.URL, APIKey: sl.Key})
	require.NoError(t, err)
	h.put(accs[0], "INBOX", coretest.Msg(`"Bob - bob at example.org" <bob_at_example_org_x@`+simplelogintest.ReverseDomain+`>`, "shop.cat@sl.example", "order", "x",
		coretest.Header("X-SimpleLogin-Type: Forward"), coretest.Header("X-SimpleLogin-Envelope-To: shop.cat@sl.example")))
	h.syncNow(accs[0])
	h.waitMail("the SimpleLogin row", func() bool { return h.tt.HasText("SimpleLogin") })
	h.click("SimpleLogin")
	v := core.SimpleLoginView(accs[0].ID, "")
	h.until("its view", func() bool { return h.app.route.View == v })
	h.waitMail("its mail and alias row", func() bool { return len(h.items()) == 1 && h.tt.HasText("shop.cat@") })
}
