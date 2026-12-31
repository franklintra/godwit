package app

import (
	"context"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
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
// by site, and a mail's own address opens its card in the reader (ADR 0072).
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

// The dialog that makes an address lets the user choose what it starts with,
// its domain and its mailbox; the start follows the site until typed over.
func TestNewMaskedAddress(t *testing.T) {
	h, _ := mailHarness(t, nil, "alice@example.com")
	sl := simplelogintest.Start(t, "sl-key-0123456789", "alice@example.com", "other@example.com")
	_, err := h.env.Svc.SetSimpleLogin(context.Background(), core.SimpleLoginSetup{Enabled: true, BaseURL: sl.URL, APIKey: sl.Key})
	require.NoError(t, err)
	h.waitMail("SimpleLogin on", func() bool { return h.app.sl.state.Enabled && h.tt.HasText(i18n.T("masked.title")) })
	h.click(i18n.T("masked.title"))
	h.until("the page", func() bool { return h.app.route.Page == PageMasked && h.app.masked.known })
	h.click(i18n.T("compose.alias.create"))
	m := &h.app.masked
	h.until("the suffixes, SimpleLogin's own domain chosen", func() bool { return h.tt.HasText(".cat@sl.example") })

	h.click(i18n.T("masked.create.site"))
	h.typeText("https://www.books.example/account")
	h.until("the address follows the site", func() bool { return m.prefix == "books" })
	h.click(".cat@sl.example")
	require.NoError(t, h.tt.ChooseMenuItem("@own.example"))
	h.until("the user's own domain", func() bool { return m.suffix == "@own.example.SIGNED" })
	h.click("alice@example.com")
	require.NoError(t, h.tt.ChooseMenuItem("other@example.com"))
	h.until("the other mailbox", func() bool { return m.mailbox == 2 })
	h.click(i18n.T("compose.alias.prefix"))
	h.typeText("2")
	h.until("typed over", func() bool { return m.prefix != m.auto })
	want := m.prefix + "@own.example"
	h.tt.Key(0, ui.KeyEnter)
	h.until("made", func() bool { return !m.dlg && !m.busy })
	l, err := h.env.Svc.ListSimpleLoginAliases(context.Background(), 0)
	require.NoError(t, err)
	require.Len(t, l, 1)
	assert.Equal(t, want, l[0].Email)
	assert.Equal(t, "Used on www.books.example", l[0].Note)
	assert.Equal(t, "other@example.com", l[0].Mailboxes[0].Email)

	h.click(i18n.T("compose.alias.create"))
	h.until("the domain chosen last again", func() bool { return m.dlg && m.suffix == "@own.example.SIGNED" })
}
