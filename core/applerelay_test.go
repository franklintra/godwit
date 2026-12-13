package core

import (
	"bytes"
	netmail "net/mail"
	"testing"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	arRelay  = "no-reply_at_shop_example_k3v9q2xw7p_a1b2c3d4@privaterelay.appleid.com"
	arFrom   = `"Shop" <` + arRelay + `>`
	arAlias  = "abcde12345@privaterelay.appleid.com"
	arSigned = "Authentication-Results: mx.receiver.test; dkim=pass header.i=@privaterelay.appleid.com header.s=prv2019; " +
		"spf=pass smtp.mailfrom=privaterelay.appleid.com; dmarc=pass header.from=privaterelay.appleid.com\r\n" +
		"Received: from relay.icloud.com by mx.receiver.test; Mon, 05 Oct 2026 09:00:00 +0000\r\n" +
		// Apple's own results about the sender, below the receiver's: not believed.
		"Authentication-Results: dmarc.icloud.com; dmarc=pass header.from=shop.example\r\n"
)

// appleRelayEnv is a send environment with a relayed mail Apple signed
// (fw@x), the same From with no signature (forged@x) and a plain mail.
func appleRelayEnv(t *testing.T) *sendEnv {
	t.Helper()
	e := newSendEnv(t, false)
	e.put(t, "INBOX", arSigned+eml("fw@x", arFrom, arAlias, "Your tasks", day, "today", "Cc: alice@example.com"))
	e.put(t, "INBOX", "Authentication-Results: mx.receiver.test; spf=pass smtp.mailfrom=attacker.example\r\n"+
		"Received: from attacker.example by mx.receiver.test; Mon, 05 Oct 2026 09:00:00 +0000\r\n"+
		eml("forged@x", `"Shop" <evil_at_attacker_example_k3v9q2xw7p_a1b2c3d4@privaterelay.appleid.com>`, arAlias, "Pay", day, "pay"))
	e.put(t, "INBOX", eml("plain@x", "carol@example.org", "alice@example.com", "Hello", day, "hi"))
	e.sync(t)
	return e
}

func TestAppleRelayForward(t *testing.T) {
	e := appleRelayEnv(t)
	f, err := e.s.GetAppleRelayForward(bg, e.idOf(t, "fw@x"))
	require.NoError(t, err)
	assert.Equal(t, AppleRelayForward{MessageID: e.idOf(t, "fw@x"), AccountID: e.acc.ID, Relay: arRelay, Alias: arAlias,
		SenderName: "Shop", SenderEmail: "no-reply@shop.example", Verified: true}, f)
	f, err = e.s.GetAppleRelayForward(bg, e.idOf(t, "forged@x"))
	require.NoError(t, err)
	assert.False(t, f.Verified, "only Apple's signature makes it Apple's: a From at its domain does not")
	f, err = e.s.GetAppleRelayForward(bg, e.idOf(t, "plain@x"))
	require.NoError(t, err)
	assert.Empty(t, f.Relay)

	msgs, err := e.s.ListMessages(bg, View{FolderID: e.folderID(t, "INBOX")}, "", 50)
	require.NoError(t, err)
	byID := map[int64]MessageSummary{}
	for _, m := range msgs.Items {
		byID[m.ID] = m
	}
	m := byID[e.idOf(t, "fw@x")]
	require.NotNil(t, m.Via)
	assert.Equal(t, SimpleLoginVia{Alias: arAlias, SenderName: "Shop", SenderEmail: "no-reply@shop.example", Relay: RelayApple}, *m.Via)
	assert.Equal(t, "Shop", m.FromName)
	assert.Equal(t, arRelay, mail.AddrKey(m.From), "From stays the relay address")
	assert.Nil(t, byID[e.idOf(t, "forged@x")].Via, "a forged relay From shows as it is")
}

// The backfill records relayed mail synced before the table existed, and
// believes a row once late authentication results show Apple's signature.
func TestAppleRelayBackfill(t *testing.T) {
	e := appleRelayEnv(t)
	fw := e.idOf(t, "fw@x")
	_, err := e.s.db.Execute(bg, "DELETE FROM apple_relay_mail")
	require.NoError(t, err)
	require.NoError(t, e.s.appleRelayBackfill(bg))
	assert.Equal(t, 2, e.count(t, "SELECT count(*) FROM apple_relay_mail"))
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM apple_relay_mail WHERE verified != 0 AND message_id = ?", fw))

	_, err = e.s.db.Execute(bg, "UPDATE apple_relay_mail SET verified = 0")
	require.NoError(t, err)
	require.NoError(t, e.s.appleRelayBackfill(bg))
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM apple_relay_mail WHERE verified != 0"), "decided again from the stored results")
}

func TestAppleRelayReply(t *testing.T) {
	e := appleRelayEnv(t)
	fw, forged := e.idOf(t, "fw@x"), e.idOf(t, "forged@x")

	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", forged)
	require.NoError(t, err)
	assert.False(t, d.AppleRelay, "a forged forward is answered as any mail")

	d, err = e.s.NewDraft(bg, e.acc.ID, "forward", fw)
	require.NoError(t, err)
	assert.False(t, d.AppleRelay, "a forward goes to new people: Apple relays none")

	d, err = e.s.NewDraft(bg, e.acc.ID, "reply_all", fw)
	require.NoError(t, err)
	assert.True(t, d.AppleRelay)
	assert.Equal(t, arAlias, d.AppleRelayAlias)
	assertFrom(t, d.From, "Alice", arAlias)
	require.Len(t, d.To, 1)
	assert.Equal(t, arRelay, mail.AddrKey(d.To[0]))
	for _, a := range d.Cc {
		assert.NotEqual(t, arAlias, mail.AddrKey(a), "the alias is the user: not a recipient")
	}
	assert.False(t, d.OpenPGP.Sign)
	assert.Equal(t, OpenPGPEncryptOff, d.OpenPGP.Encrypt)

	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	got := e.smtp.Messages()
	require.Len(t, got, 1)
	assert.Equal(t, "alice@example.com", got[0].From, "it leaves from the address the alias forwards to")
	assert.Equal(t, []string{arRelay}, got[0].To)
	m, err := netmail.ReadMessage(bytes.NewReader(got[0].Data))
	require.NoError(t, err)
	assertFrom(t, m.Header.Get("From"), "Alice", "alice@example.com")
	assert.Empty(t, m.Header.Get("Reply-To"))
}

func TestAppleRelayRefusals(t *testing.T) {
	e := appleRelayEnv(t)
	fw := e.idOf(t, "fw@x")
	queued := func(id int64) int {
		return e.count(t, "SELECT count(*) FROM outbox WHERE draft_id = ?", id)
	}

	// A recipient outside Apple's relay on a reply through an alias.
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", fw)
	require.NoError(t, err)
	d.Cc = []string{"dave@example.org"}
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.True(t, d.AppleRelay, "SaveDraft keeps the binding")
	assert.ErrorIs(t, e.s.Send(bg, d.ID), ErrAppleRelayRecipient)
	assert.Zero(t, queued(d.ID))

	// Signed.
	d, err = e.s.NewDraft(bg, e.acc.ID, "reply", fw)
	require.NoError(t, err)
	_, err = e.s.db.Execute(bg, "UPDATE drafts SET openpgp_sign = 1 WHERE id = ?", d.ID)
	require.NoError(t, err)
	assert.ErrorIs(t, e.s.Send(bg, d.ID), ErrAppleRelayOpenPGP)
	assert.Zero(t, queued(d.ID))

	// Another From ends the binding; the relay address then takes mail
	// only from the account's own address.
	ident, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Acme", Email: "contact@acme.example"})
	require.NoError(t, err)
	d, err = e.s.NewDraft(bg, e.acc.ID, "reply", fw)
	require.NoError(t, err)
	d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, ident.ID, d.Revision)
	require.NoError(t, err)
	assert.False(t, d.AppleRelay)
	assert.ErrorIs(t, e.s.Send(bg, d.ID), ErrAppleRelayAccount)
	assert.Zero(t, queued(d.ID))

	// A relay address the account never received mail from.
	d, err = e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject = []string{"bob_at_elsewhere_example_k3v9q2xw7p_a1b2c3d4@privaterelay.appleid.com"}, "x"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	assert.ErrorIs(t, e.s.Send(bg, d.ID), ErrAppleRelayAccount)
	assert.Zero(t, queued(d.ID))

	// Mail Apple's signature is missing from (a server that writes no
	// Authentication-Results) is answered as any other: unbound, and sent.
	d, err = e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "forged@x"))
	require.NoError(t, err)
	require.False(t, d.AppleRelay)
	require.NoError(t, e.s.Send(bg, d.ID))
	assert.Equal(t, 1, queued(d.ID))

	// A new mail from the account to a known relay address is allowed.
	d, err = e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject = []string{arRelay}, "again"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.NoError(t, e.s.Send(bg, d.ID))
	assert.Equal(t, 1, queued(d.ID))
}

func TestAppleRelayMailbox(t *testing.T) {
	e := appleRelayEnv(t)
	inbox := e.folderID(t, "INBOX")
	fw, forged, plain := e.threadOf(t, "fw@x"), e.threadOf(t, "forged@x"), e.threadOf(t, "plain@x")
	list := func(v View) []int64 {
		t.Helper()
		p, err := e.s.ListThreads(bg, v, "", 50)
		require.NoError(t, err)
		return threadIDs(t, p)
	}
	unread := func() (in, hidden int) {
		t.Helper()
		fs, err := e.s.ListFolders(bg, e.acc.ID)
		require.NoError(t, err)
		for _, f := range fs {
			if f.ID == inbox {
				return f.Unread, f.MailboxUnread
			}
		}
		return 0, 0
	}

	st, err := e.s.AppleRelay(bg)
	require.NoError(t, err)
	assert.Equal(t, MailboxAlso, st.Mailbox, "the default")
	boxes, err := e.s.AppleRelayMailboxes(bg)
	require.NoError(t, err)
	assert.Equal(t, []AppleRelayBox{{AccountID: e.acc.ID, Unread: 1}, {AccountID: e.acc.ID, Alias: arAlias, Unread: 1}}, boxes)
	assert.Equal(t, []int64{fw}, list(AppleRelayView(e.acc.ID, "")), "the forged one is not Apple's")
	assert.Equal(t, []int64{fw}, list(AppleRelayView(e.acc.ID, arAlias)))
	assert.Empty(t, list(AppleRelayView(e.acc.ID, "other@icloud.com")))
	assert.ElementsMatch(t, []int64{fw, forged, plain}, list(View{FolderID: inbox}))

	_, err = e.s.SetAppleRelayMailbox(bg, MailboxOnly)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{forged, plain}, list(View{FolderID: inbox}), "only: it leaves the inbox")
	assert.ElementsMatch(t, []int64{fw, forged, plain}, list(View{Unified: "inbox"}), "the unified inbox keeps it")
	in, hidden := unread()
	assert.Equal(t, 2, in)
	assert.Equal(t, 1, hidden)

	_, err = e.s.SetAppleRelayMailbox(bg, MailboxOff)
	require.NoError(t, err)
	boxes, err = e.s.AppleRelayMailboxes(bg)
	require.NoError(t, err)
	assert.Empty(t, boxes)
	assert.Empty(t, list(AppleRelayView(e.acc.ID, "")))
	_, err = e.s.SetAppleRelayMailbox(bg, "sometimes")
	assert.Error(t, err)
}

// A reply through an alias leaves from the account's own address even when
// the account has a default identity, which replyIdentity picks for mail
// sent to an address that is no identity's.
func TestAppleRelayReplyDefaultIdentity(t *testing.T) {
	e := appleRelayEnv(t)
	ident, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Acme", Email: "contact@acme.example",
		ReplyTo: "help@acme.example", IsDefault: true, Mailbox: MailboxAlso})
	require.NoError(t, err)
	plain, err := e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "forged@x"))
	require.NoError(t, err)
	require.Equal(t, ident.ID, plain.IdentityID, "the fixture: mail to the alias is otherwise answered as the default identity")

	// Mail Apple forwarded names the alias alone, not the account's address.
	e.put(t, "INBOX", arSigned+eml("fw2@x", arFrom, arAlias, "Your order", day, "shipped"))
	e.sync(t)
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "fw2@x"))
	require.NoError(t, err)
	assert.True(t, d.AppleRelay)
	assert.Zero(t, d.IdentityID)
	assert.Empty(t, d.ReplyTo)
	assert.Empty(t, d.Cc, "the identity's group stays out")
	require.NoError(t, e.s.Send(bg, d.ID))
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM outbox WHERE draft_id = ?", d.ID))
}
