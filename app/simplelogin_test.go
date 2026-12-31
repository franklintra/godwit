package app

import (
	"context"
	"slices"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/godwit-email/godwit/internal/i18n"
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

// Every masked address is behind one row of the sidebar; its page lists them
// by site, and a mail's own address opens its card in the reader (ADR 0073).
func TestMaskedAddressesPage(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	sl := simplelogintest.Start(t, "sl-key-0123456789", "alice@example.com")
	shop := sl.AddAlias("shop.cat@sl.example", "", "alice@example.com")
	sl.AddAlias("news.cat@sl.example", "", "alice@example.com")
	_, err := h.env.Svc.SetSimpleLogin(context.Background(), core.SimpleLoginSetup{Enabled: true, BaseURL: sl.URL, APIKey: sl.Key})
	require.NoError(t, err)
	h.put(accs[0], "INBOX", coretest.Msg(`"Bob - bob at example.org" <bob_at_example_org_x@`+simplelogintest.ReverseDomain+`>`, "shop.cat@sl.example", "order", "x",
		coretest.Header("X-SimpleLogin-Type: Forward"), coretest.Header("X-SimpleLogin-Envelope-To: shop.cat@sl.example")))
	h.syncNow(accs[0])
	title := i18n.T("masked.title")
	h.waitMail("the one row", func() bool { return h.tt.HasText(title) && !h.tt.HasText("SimpleLogin") })

	h.click(title)
	h.until("the page, on the site with mail", func() bool { return h.app.route.Page == PageMasked && h.app.route.Site == "shop" })
	p := h.app.pages[PageMasked].(*maskedPage)
	h.until("both sites and the mail", func() bool {
		return h.tt.HasText("Shop") && h.tt.HasText("News") && h.tt.HasText("shop.cat@sl.example") && len(p.mail) == 1 && h.tt.HasText("order")
	})
	h.click(i18n.T("masked.filter.never"))
	h.until("only the unused one", func() bool { s := p.shown(); return len(s) == 1 && s[0].Key == "news" })

	site, address, ok := h.app.maskedAddress("shop.cat@sl.example")
	require.True(t, ok)
	assert.Equal(t, "Shop", site.Name)
	h.app.toggleMasked(address, false)
	h.until("it is off at SimpleLogin", func() bool {
		_, m, _ := h.app.maskedAddress("shop.cat@sl.example")
		return !m.Enabled && !h.app.masked.busy
	})
	l, err := h.env.Svc.ListSimpleLoginAliases(context.Background(), 0)
	require.NoError(t, err)
	assert.False(t, l[slices.IndexFunc(l, func(a core.SimpleLoginAlias) bool { return a.ID == shop })].Enabled)

	h.app.OpenMessage(p.mail[0].ID)
	received := i18n.Tf("masked.received", "Shop")
	h.until("the reader names the address", func() bool { return h.app.route.Page == PageMail && h.tt.HasText(received) })
	h.click(received)
	h.until("its card", func() bool {
		return h.tt.HasText(i18n.T("masked.off")) && h.tt.HasText(i18n.Tf("masked.see_site", "Shop"))
	})
}
