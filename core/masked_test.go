package core

import (
	"sync"
	"testing"

	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAliasSite(t *testing.T) {
	for _, c := range []struct {
		address, note string
		senders       []string
		want          string
	}{
		{"venice.swell520@simplelogin.com", "Used on venice.ai", nil, "venice"},
		{"handelsregister@abcd.example", "Used on www.handelsregister.ai", nil, "handelsregister"},
		{"northdata.duty895@simplelogin.com", "northdata 2", nil, "northdata"},
		{"kagi.com.word767@passinbox.com", "", nil, "kagi"},
		{"data.word772@simplelogin.com", "", []string{"insee.fr", "nbb.be"}, "data"},
		{"q7x2m4p@privaterelay.appleid.com", "", []string{"gmail.com", "airbnb.com"}, "airbnb"},
		{"word_099@simplelogin.com", "", nil, "word_099"},
	} {
		assert.Equal(t, c.want, aliasSite(c.address, c.note, c.senders), c.address)
	}
	assert.Equal(t, "shop", siteOfDomain("Mail.Shop.co.uk"))
	assert.Empty(t, siteOfDomain("gmail.com"))
	assert.Empty(t, siteOfDomain("laposte.net"), "people's addresses, not the site laposte.fr")
	assert.Equal(t, "laposte", siteOfDomain("moncompte.laposte.fr"))
}

func TestMaskedSites(t *testing.T) {
	e, sl, shop := simpleLoginEnv(t)
	sl.AddAlias("shop.dog@sl.example", "", "alice@example.com")
	sl.AddAlias("news.cat@sl.example", "", "alice@example.com")
	e.enableSimpleLogin(t, sl)
	e.put(t, "INBOX", eml("fw@x", slForward, "shop.cat@sl.example", "Your order", day, "shipped",
		"X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: shop.cat@sl.example",
		"X-SimpleLogin-Original-From: Bob <bob@example.org>"))
	e.put(t, "INBOX", eml("forged@x", `"PayPal" <evil@attacker.example>`, "news.cat@sl.example", "Pay", day, "pay",
		"X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: news.cat@sl.example"))
	e.sync(t)

	sites, err := e.s.MaskedSites(bg)
	require.NoError(t, err)
	require.Len(t, sites, 2)
	assert.Equal(t, "shop", sites[0].Key, "the site with mail first")
	assert.Equal(t, "Shop", sites[0].Name)
	require.Len(t, sites[0].Addresses, 2)
	a := sites[0].Addresses[0]
	assert.Equal(t, "Shop 1", a.Label)
	assert.Equal(t, 1, a.Messages)
	assert.Equal(t, []string{"example.org"}, a.Senders)
	assert.Zero(t, sites[1].Messages, "a forged forward is not counted")

	page, err := e.s.MaskedMail(bg, []string{"shop.cat@sl.example", "news.cat@sl.example"}, "", 10)
	require.NoError(t, err)
	require.Len(t, page.Items, 1, "nor listed")
	assert.Equal(t, "Your order", page.Items[0].Subject)

	al, err := e.s.RenameSimpleLoginAlias(bg, shop, " Invoices ")
	require.NoError(t, err)
	assert.Equal(t, "Invoices", al.Note)
	assert.Equal(t, "Shop", al.Name, "the name recipients see stays")
	sites, err = e.s.MaskedSites(bg)
	require.NoError(t, err)
	assert.Equal(t, "Invoices", sites[0].Addresses[0].Label)

	made, err := e.s.CreateMaskedAddress(bg, MaskedAddressInput{Site: "https://www.books.example/account"})
	require.NoError(t, err)
	assert.Equal(t, "books.cat@sl.example", made.Email)
	assert.Equal(t, "Used on www.books.example", made.Note)
	assert.Equal(t, "alice@example.com", made.Mailboxes[0].Email, "the default mailbox")

	made, err = e.s.CreateMaskedAddress(bg, MaskedAddressInput{Site: "books.example", Prefix: " Reading.Club ", SignedSuffix: "@own.example.SIGNED", MailboxID: 2})
	require.NoError(t, err)
	assert.Equal(t, "reading.club@own.example", made.Email, "the prefix and the domain chosen")
	assert.Equal(t, "Used on books.example", made.Note, "still the site's")
	assert.Equal(t, "other@example.com", made.Mailboxes[0].Email)
	_, err = e.s.CreateMaskedAddress(bg, MaskedAddressInput{Site: "books.example", MailboxID: 99})
	assert.ErrorIs(t, err, ErrSimpleLoginMailbox)
}

func TestMaskedPrefix(t *testing.T) {
	for site, want := range map[string]string{"": "", " ": "", "https://www.books.example/account": "books", "Books.example": "books", "My shop": "myshop"} {
		assert.Equal(t, want, MaskedPrefix(site), site)
		got, err := (*Service)(nil).MaskedPrefix(bg, site)
		require.NoError(t, err)
		assert.Equal(t, want, got, "what an interface apart from core is told")
	}
}

// maskedDraft is a masked draft from alice to someone.
func maskedDraft(t *testing.T, e *sendEnv, to string) Draft {
	t.Helper()
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.Subject, d.HTML = "hello", "<p>hi</p>"
	if to != "" {
		d.To = []string{to}
	}
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	d, err = e.s.SetDraftMasked(bg, d.ID, true, d.Revision)
	require.NoError(t, err)
	return d
}

// A masked draft to a new site makes its alias as it is sent, once; the next
// one there leaves from the same alias.
func TestMaskedDraftSend(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	d := maskedDraft(t, e, "help@books.example")
	assert.True(t, d.Masked)
	assert.Zero(t, countRequests(sl, "POST"), "nothing is made before the send")

	require.NoError(t, e.s.Send(bg, d.ID))
	assert.Equal(t, 1, countRequests(sl, "POST /api/v3/alias/custom/new"))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	got := e.smtp.Messages()
	require.Len(t, got, 1)
	choice, err := e.s.MaskFor(bg, e.acc.ID, "sales@books.example", true)
	require.NoError(t, err)
	assert.Equal(t, "books.cat@sl.example", choice.Address)
	assert.Equal(t, "Books", choice.Site)
	assert.Equal(t, []string{simplelogintest.ReverseAlias(choice.AliasID, "help@books.example")}, got[0].To, "never the recipient's own address")

	next := maskedDraft(t, e, "sales@books.example")
	assert.Equal(t, "books.cat@sl.example", next.SimpleLoginAlias, "its alias is known at once")
	require.NoError(t, e.s.Send(bg, next.ID))
	assert.Equal(t, 1, countRequests(sl, "POST /api/v3/alias/custom/new"), "no second alias")
}

// Nothing sends a masked draft from the account's own address.
func TestMaskedDraftNeverLeaks(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	queued := func(id int64) int64 { return int64(e.count(t, "SELECT count(*) FROM outbox WHERE draft_id = ?", id)) }

	d := maskedDraft(t, e, "")
	assert.Error(t, e.s.Send(bg, d.ID), "no recipient to choose an alias by")
	assert.Zero(t, queued(d.ID))

	// A save keeps the mark; a person at a free mail provider gets an alias of their own.
	d.To = []string{"premium.friend@gmail.com"}
	d, err := e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	d, err = e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	require.True(t, d.Masked)
	assert.ErrorIs(t, e.s.Send(bg, d.ID), ErrSimpleLoginRecipient, "SimpleLogin refuses the contact")
	assert.Zero(t, queued(d.ID))

	// Turned off at SimpleLogin's side, it is refused too.
	d = maskedDraft(t, e, "help@books.example")
	_, err = e.s.SetSimpleLogin(bg, SimpleLoginSetup{BaseURL: sl.URL})
	require.NoError(t, err)
	assert.Error(t, e.s.Send(bg, d.ID))
	assert.Zero(t, queued(d.ID))
}

func TestMaskedDraftOff(t *testing.T) {
	e, sl, shop := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	d := maskedDraft(t, e, "help@books.example")
	_, err := e.s.SetDraftMasked(bg, d.ID, false, d.Revision-1)
	assert.ErrorIs(t, err, ErrStaleDraft)
	d, err = e.s.SetDraftMasked(bg, d.ID, false, d.Revision)
	require.NoError(t, err)
	assert.False(t, d.Masked)
	assert.Empty(t, d.SimpleLoginAlias)

	d = maskedDraft(t, e, "help@books.example")
	d, err = e.s.SetDraftSimpleLoginAlias(bg, d.ID, shop, d.Revision)
	require.NoError(t, err)
	assert.False(t, d.Masked, "an alias picked by hand settles it")

	d = maskedDraft(t, e, "help@books.example")
	d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, 0, d.Revision)
	require.NoError(t, err)
	assert.False(t, d.Masked, "so does the account's own address")

	d = maskedDraft(t, e, "help@books.example")
	pin := WithExternalSource(bg, AuditMCP)
	_, err = e.s.SetDraftFrom(pin, d.ID, e.acc.ID, 0, d.Revision)
	assert.ErrorIs(t, err, ErrDraftMasked, "a program cannot show the address the user hid")
	_, err = e.s.SetDraftSimpleLoginAlias(pin, d.ID, 0, d.Revision)
	assert.ErrorIs(t, err, ErrDraftMasked)
	_, err = e.s.RequestMCPSend(pin, d.ID, d.Revision)
	assert.ErrorIs(t, err, ErrDraftMasked)

	// Without SimpleLogin there is nothing to hide behind.
	_, err = e.s.SetSimpleLogin(bg, SimpleLoginSetup{BaseURL: sl.URL})
	require.NoError(t, err)
	_, err = e.s.SetDraftMasked(bg, d.ID, true, d.Revision)
	assert.ErrorIs(t, err, ErrSimpleLoginOff)
}

// A copy of a masked draft (a conflict with another mail app, a draft opened
// from the server) hides the address too, and the two are never written apart.
func TestMaskedDraftCopies(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	d := maskedDraft(t, e, "help@books.example")
	c, err := e.s.copyDraft(bg, d)
	require.NoError(t, err)
	assert.True(t, c.Masked)
	raw, _, err := e.s.serverDraftRaw(bg, d, "token")
	require.NoError(t, err)
	back, _, err := e.s.parseServerDraft(bg, e.acc.ID, raw)
	require.NoError(t, err)
	assert.True(t, back.Masked)
	require.NoError(t, e.s.Send(bg, c.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	require.Len(t, e.smtp.Messages(), 1)
	assert.NotContains(t, e.smtp.Messages()[0].To, "help@books.example")

	// The mark cannot be stored: the sender does not change either.
	_, err = e.s.db.Execute(bg, "CREATE TRIGGER no_mark BEFORE INSERT ON masked_drafts BEGIN SELECT RAISE(ABORT, 'no'); END")
	require.NoError(t, err)
	_, err = e.s.SetDraftMasked(bg, d.ID, true, d.Revision)
	require.Error(t, err)
	d, err = e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	assert.True(t, d.Masked)
}

// The alias follows the first recipient until the send, and two sends to a
// new site at once make one.
func TestMaskedDraftFollowsRecipient(t *testing.T) {
	e, sl, shop := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	d := maskedDraft(t, e, "a@shop.example")
	require.Equal(t, "shop.cat@sl.example", d.SimpleLoginAlias)
	d.To = []string{"help@books.example"}
	d, err := e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.NoError(t, e.s.Send(bg, d.ID))
	d, err = e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	assert.Equal(t, "books.cat@sl.example", d.SimpleLoginAlias, "not the shop's")
	_ = shop

	made := countRequests(sl, "POST /api/v3/alias/custom/new")
	var wg sync.WaitGroup
	for range 4 {
		d := maskedDraft(t, e, "help@news.example")
		wg.Go(func() { assert.NoError(t, e.s.Send(bg, d.ID)) })
	}
	wg.Wait()
	assert.Equal(t, made+1, countRequests(sl, "POST /api/v3/alias/custom/new"))

	d = maskedDraft(t, e, "help@tools.example")
	d.Cc = []string{"not an address"}
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	assert.Error(t, e.s.Send(bg, d.ID))
	assert.Equal(t, made+1, countRequests(sl, "POST /api/v3/alias/custom/new"), "a refused send makes none")
}

// Turning the switch off gives back the sender it replaced.
func TestMaskedDraftRestoresSender(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	i, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Sales", Email: "sales@example.com"})
	require.NoError(t, err)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, i.ID, d.Revision)
	require.NoError(t, err)
	d, err = e.s.SetDraftMasked(bg, d.ID, true, d.Revision)
	require.NoError(t, err)
	assert.Zero(t, d.IdentityID)
	c, err := e.s.copyDraft(bg, d)
	require.NoError(t, err)
	for _, d := range []Draft{d, c} {
		d, err = e.s.SetDraftMasked(bg, d.ID, false, d.Revision)
		require.NoError(t, err)
		assert.Equal(t, i.ID, d.IdentityID)
	}
}

func TestMaskForSameNameOtherSite(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	_, err := e.s.CreateMaskedAddress(bg, MaskedAddressInput{Site: "delta.com"})
	require.NoError(t, err)
	c, err := e.s.MaskFor(bg, e.acc.ID, "info@mail.delta.com", true)
	require.NoError(t, err)
	assert.NotZero(t, c.AliasID)
	c, err = e.s.MaskFor(bg, e.acc.ID, "info@delta.nl", true)
	require.NoError(t, err)
	assert.Zero(t, c.AliasID, "another company")

	e.put(t, "INBOX", eml("forged@x", `"Bob" <evil@attacker.example>`, "delta.cat@sl.example", "Hi", day, "x",
		"X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: delta.cat@sl.example", "X-SimpleLogin-Original-From: Bob <bob@bank.example>"))
	e.sync(t)
	c, err = e.s.MaskFor(bg, e.acc.ID, "bob@bank.example", true)
	require.NoError(t, err)
	assert.Zero(t, c.AliasID, "a forged forward chooses nothing")
}

func TestRenamedNote(t *testing.T) {
	assert.Equal(t, "Invoices\nUsed on tools.example", renamedNote("Used on tools.example", "Invoices"))
	assert.Equal(t, "New\nuser: bob\nplan: pro", renamedNote("Old\r\nuser: bob\r\nplan: pro", " New "))
	assert.Equal(t, "Used on tools.example", renamedNote("Old\nUsed on tools.example", ""))
	assert.Equal(t, "tools", aliasSite("random102@sl.example", "Invoices\nUsed on tools.example", nil))
	assert.Equal(t, "Invoices", noteName("Used on tools.example\nInvoices"))
}

// An alias turned off since it was chosen is not sent from: its replies
// would be lost. Nor does another company of the same name get it.
func TestMaskedDraftAliasOff(t *testing.T) {
	e, sl, shop := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	d := maskedDraft(t, e, "a@shop.example")
	require.Equal(t, "shop.cat@sl.example", d.SimpleLoginAlias)
	_, err := e.s.ToggleSimpleLoginAlias(bg, shop, false)
	require.NoError(t, err)
	made := countRequests(sl, "POST /api/v3/alias/custom/new")
	require.NoError(t, e.s.Send(bg, d.ID))
	assert.Equal(t, made+1, countRequests(sl, "POST /api/v3/alias/custom/new"), "a new one")

	delta := sl.AddAlias("delta.cat@sl.example", "", "alice@example.com")
	_, err = e.s.RefreshSimpleLogin(bg)
	require.NoError(t, err)
	_, err = e.s.ReverseAliasFor(bg, delta, "info@delta.nl")
	require.NoError(t, err)
	c, err := e.s.MaskFor(bg, e.acc.ID, "hello@delta.nl", true)
	require.NoError(t, err)
	assert.Equal(t, delta, c.AliasID)
	c, err = e.s.MaskFor(bg, e.acc.ID, "info@delta.com", true)
	require.NoError(t, err)
	assert.Zero(t, c.AliasID)

	// A person SimpleLogin refuses as a contact gets one alias, not one a try.
	made = countRequests(sl, "POST /api/v3/alias/custom/new")
	for range 2 {
		d := maskedDraft(t, e, "premium.friend@gmail.com")
		assert.ErrorIs(t, e.s.Send(bg, d.ID), ErrSimpleLoginRecipient)
	}
	assert.Equal(t, made+1, countRequests(sl, "POST /api/v3/alias/custom/new"))
}

func TestMaskedUnreadLeavesBin(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	e.put(t, "INBOX", eml("fw@x", slForward, "shop.cat@sl.example", "Your order", day, "shipped",
		"X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: shop.cat@sl.example"))
	e.sync(t)
	sites, err := e.s.MaskedSites(bg)
	require.NoError(t, err)
	assert.Equal(t, 1, sites[0].Unread)
	_, err = e.s.db.Execute(bg, "UPDATE folders SET role = 'trash' WHERE role = 'inbox'")
	require.NoError(t, err)
	sites, err = e.s.MaskedSites(bg)
	require.NoError(t, err)
	assert.Zero(t, sites[0].Unread)
	assert.Equal(t, 1, sites[0].Messages)
}
