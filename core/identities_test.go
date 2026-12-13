package core

import (
	"bytes"
	netmail "net/mail"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIdentities(t *testing.T) {
	e := newSendEnv(t, false)
	acc := e.acc
	a, err := e.s.AddIdentity(bg, acc.ID, IdentityInput{Email: " Acme <contact@acme.example> "})
	require.NoError(t, err)
	assert.Equal(t, Identity{ID: a.ID, AccountID: acc.ID, Name: "Acme", Email: "contact@acme.example", Mailbox: MailboxOff}, a, "the name typed with the address")

	_, err = e.s.AddIdentity(bg, acc.ID, IdentityInput{Name: "Acme", Email: "CONTACT@acme.example"})
	assert.ErrorIs(t, err, ErrIdentityExists, "the address ignores case")
	b, err := e.s.AddIdentity(bg, acc.ID, IdentityInput{Name: "Ann at Acme", Email: "contact@acme.example", ReplyTo: "team@acme.example", IsDefault: true})
	require.NoError(t, err, "another name on the same address")
	assert.Equal(t, "team@acme.example", mail.AddrKey(b.ReplyTo))

	for _, bad := range []IdentityInput{{Email: "nope"}, {Email: "a@b.example", ReplyTo: "nope"}, {Email: "a@b.example", Name: "a\nb"}} {
		_, err := e.s.AddIdentity(bg, acc.ID, bad)
		assert.ErrorIs(t, err, ErrIdentityInvalid, "%+v", bad)
	}
	_, err = e.s.AddIdentity(bg, acc.ID, IdentityInput{Email: "a@b.example", SignatureID: 999})
	assert.ErrorIs(t, err, ErrSignatureNotFound)
	_, err = e.s.AddIdentity(bg, 999, IdentityInput{Email: "a@b.example"})
	assert.ErrorIs(t, err, ErrAccountNotFound)

	// One default per account: the newest takes it.
	on := true
	_, err = e.s.UpdateIdentity(bg, a.ID, IdentityPatch{IsDefault: &on})
	require.NoError(t, err)
	ids, err := e.s.ListIdentities(bg, acc.ID)
	require.NoError(t, err)
	require.Len(t, ids, 2)
	assert.True(t, ids[0].IsDefault)
	assert.False(t, ids[1].IsDefault)

	// A new address keeps the name, unless it comes with one.
	addr := "hello@acme.example"
	a, err = e.s.UpdateIdentity(bg, a.ID, IdentityPatch{Email: &addr})
	require.NoError(t, err)
	assert.Equal(t, "Acme", a.Name)
	assert.Equal(t, "hello@acme.example", a.Email)
	dup := "Ann at Acme <contact@acme.example>"
	_, err = e.s.UpdateIdentity(bg, a.ID, IdentityPatch{Email: &dup})
	assert.ErrorIs(t, err, ErrIdentityExists)

	// Removing it sends its drafts as the account.
	d, err := e.s.NewDraft(bg, acc.ID, "new", 0)
	require.NoError(t, err)
	assert.Equal(t, a.ID, d.IdentityID, "new mail starts from the default")
	require.NoError(t, e.s.RemoveIdentity(bg, a.ID))
	d, err = e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	assert.Zero(t, d.IdentityID)
	assertFrom(t, d.From, "Alice", "alice@example.com")
	assert.ErrorIs(t, e.s.RemoveIdentity(bg, a.ID), ErrIdentityNotFound)
	all, err := e.s.ListIdentities(bg, 0)
	require.NoError(t, err)
	assert.Equal(t, []int64{b.ID}, []int64{all[0].ID})

	// A local archive never sends, so it has none.
	arch, err := e.s.AddLocalArchive(bg, "Old mail")
	require.NoError(t, err)
	_, err = e.s.AddIdentity(bg, arch.ID, IdentityInput{Email: "x@y.example"})
	assert.ErrorIs(t, err, ErrLocalArchive)
}

// addAccount adds another account, on servers of its own.
func (e *sendEnv) addAccount(t *testing.T, email string) Account {
	t.Helper()
	im := testmail.StartIMAP(t)
	smtpAddr, _ := testmail.StartSMTP(t)
	acc, err := e.s.AddAccount(bg, internalInput(t, im.Addr, smtpAddr, email, false))
	require.NoError(t, err)
	return acc
}

func assertFrom(t *testing.T, from, name, addr string) {
	t.Helper()
	a, err := netmail.ParseAddress(from)
	require.NoError(t, err, from)
	assert.Equal(t, name, a.Name)
	assert.Equal(t, addr, a.Address)
}

// An account with its own SMTP login sends with the identity's address as envelope sender.
func TestSendAsIdentitySendUsername(t *testing.T) {
	e := newSendEnv(t, false)
	e.smtp.SetUser("relay")
	e.smtp.SetPassword("relay-pass")
	srv := e.acc.servers()
	srv.SendUsername, srv.SendPassword = new("relay"), "relay-pass"
	_, err := e.s.UpdateAccount(bg, e.acc.ID, AccountPatch{Servers: &srv})
	require.NoError(t, err)
	_, err = e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Acme", Email: "contact@acme.example", IsDefault: true})
	require.NoError(t, err)
	e.smtp.SetSenders("contact@acme.example")

	e.sendNew(t)
	e.sync(t)
	got := e.smtp.Messages()
	require.Len(t, got, 1, e.state(t))
	assert.Equal(t, "contact@acme.example", got[0].From)
}

// A draft sent as an identity has the identity's From, Reply-To and
// signature; the envelope sender stays the account's address.
func TestSendAsIdentity(t *testing.T) {
	e := newSendEnv(t, false)
	sig, err := e.s.CreateSignature(bg, "Acme")
	require.NoError(t, err)
	text := "Acme Inc"
	_, err = e.s.UpdateSignature(bg, sig.ID, SignaturePatch{HTML: &text})
	require.NoError(t, err)
	id, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Acme", Email: "contact@acme.example", ReplyTo: "team@acme.example", SignatureID: sig.ID, IsDefault: true})
	require.NoError(t, err)

	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	assert.Equal(t, id.ID, d.IdentityID)
	assertFrom(t, d.From, "Acme", "contact@acme.example")
	assert.Equal(t, id.ReplyTo, d.ReplyTo)
	_, _, s := mail.SplitDraft(d.HTML)
	assert.Contains(t, s, "Acme Inc")
	assert.NotContains(t, d.HTML, "Godwit", "not the account's signature")

	// The account's own address: its signature, and the identity's Reply-To goes.
	d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, 0, d.Revision)
	require.NoError(t, err)
	assert.Zero(t, d.IdentityID)
	assertFrom(t, d.From, "Alice", "alice@example.com")
	assert.Empty(t, d.ReplyTo)
	_, _, s = mail.SplitDraft(d.HTML)
	assert.Contains(t, s, "Godwit")
	assert.NotContains(t, d.HTML, "Acme Inc")

	// A Reply-To the user typed stays through a switch.
	d.To, d.Subject, d.ReplyTo, d.HTML = []string{"bob@example.com"}, "hello", "me@elsewhere.example", mail.JoinDraft("<p>hi</p>", "", s)
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	_, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, id.ID, d.Revision-1)
	assert.ErrorIs(t, err, ErrStaleDraft)
	d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, id.ID, d.Revision)
	require.NoError(t, err)
	assert.Equal(t, "me@elsewhere.example", d.ReplyTo)
	d.ReplyTo = ""
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)

	// An identity of another account is refused.
	other := e.addAccount(t, "carol@example.com")
	theirs, err := e.s.AddIdentity(bg, other.ID, IdentityInput{Email: "shared@example.com"})
	require.NoError(t, err)
	_, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, theirs.ID, d.Revision)
	assert.ErrorIs(t, err, ErrIdentityNotFound)
	// SetDraftAccount sends as the account's default identity, and back.
	d, err = e.s.SetDraftAccount(bg, d.ID, other.ID, d.Revision)
	require.NoError(t, err)
	assert.Zero(t, d.IdentityID, "carol has no default identity")
	d, err = e.s.SetDraftAccount(bg, d.ID, e.acc.ID, d.Revision)
	require.NoError(t, err)
	assert.Equal(t, id.ID, d.IdentityID)
	assert.Equal(t, "team@acme.example", mail.AddrKey(d.ReplyTo), "the identity's, as the draft had none")
	// Picking another signature keeps the identity and its Reply-To.
	d, err = e.s.SetDraftSignature(bg, d.ID, 0, d.Revision)
	require.NoError(t, err)
	assert.Equal(t, id.ID, d.IdentityID)
	assert.Equal(t, "team@acme.example", mail.AddrKey(d.ReplyTo))
	assert.NotContains(t, d.HTML, "Acme Inc")

	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	got := e.smtp.Messages()
	require.Len(t, got, 1)
	assert.Equal(t, "alice@example.com", got[0].From, "the envelope sender is the account's")
	m, err := netmail.ReadMessage(bytes.NewReader(got[0].Data))
	require.NoError(t, err)
	assertFrom(t, m.Header.Get("From"), "Acme", "contact@acme.example")
	rt, err := m.Header.AddressList("Reply-To")
	require.NoError(t, err)
	assert.Equal(t, "team@acme.example", rt[0].Address)
}

// A reply is sent as the identity the mail was sent to, as MailMate and
// Thunderbird do, and leaves every address of the user out of its recipients.
func TestReplyIdentity(t *testing.T) {
	e := newSendEnv(t, false)
	contact, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Acme", Email: "contact@acme.example"})
	require.NoError(t, err)
	sales, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Sales", Email: "sales@acme.example", IsDefault: true})
	require.NoError(t, err)
	e.put(t, "INBOX", eml("to-contact@x", "Bob <bob@example.com>", "Acme <contact@acme.example>, sales@acme.example", "quote", day, "price?", "Cc: dan@example.com, alice@example.com"))
	e.put(t, "INBOX", eml("cc-contact@x", "Bob <bob@example.com>", "carol@example.com", "fyi", day, "fyi", "Cc: CONTACT@acme.example"))
	e.put(t, "INBOX", eml("to-alice@x", "Bob <bob@example.com>", "alice@example.com", "hi", day, "hi"))
	e.put(t, "INBOX", eml("to-list@x", "Bob <bob@example.com>", "list@lists.example", "news", day, "news"))
	e.put(t, "INBOX", eml("mine@x", "Acme <contact@acme.example>", "carol@example.com", "offer", day, "offer"))
	e.sync(t)

	for _, c := range []struct {
		msg, mode string
		want      int64
		to, cc    []string
	}{
		{"to-contact@x", "reply_all", contact.ID, []string{"Bob <bob@example.com>"}, []string{"dan@example.com"}},
		{"cc-contact@x", "reply", contact.ID, []string{"Bob <bob@example.com>"}, nil},
		{"to-alice@x", "reply", 0, []string{"Bob <bob@example.com>"}, nil},
		{"to-list@x", "reply", sales.ID, []string{"Bob <bob@example.com>"}, nil},
		{"mine@x", "reply", contact.ID, []string{"carol@example.com"}, nil},
		{"to-contact@x", "forward", contact.ID, nil, nil},
	} {
		d, err := e.s.NewDraft(bg, e.acc.ID, c.mode, e.idOf(t, c.msg))
		require.NoError(t, err, c.msg)
		assert.Equal(t, c.want, d.IdentityID, c.msg)
		assert.Equal(t, c.to, d.To, c.msg)
		assert.Equal(t, c.cc, d.Cc, c.msg)
	}
}

// Mail from an identity's address is the user's own: a conversation is not
// listed as from it, and a reply to it follows up with its recipients.
func TestIdentityMailIsOwn(t *testing.T) {
	e := newSendEnv(t, false)
	_, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Acme", Email: "contact@acme.example"})
	require.NoError(t, err)
	e.put(t, "INBOX", eml("q@x", "Bob <bob@example.com>", "contact@acme.example", "quote", day, "price?"))
	e.put(t, "INBOX", eml("a@x", "Acme <contact@acme.example>", "bob@example.com", "Re: quote", "Mon, 05 Oct 2026 10:00:00 +0000", "42", "In-Reply-To: <q@x>", "References: <q@x>"))
	e.sync(t)
	page, err := e.s.ListThreads(bg, View{Unified: "inbox"}, "", 10)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, "bob@example.com", mail.AddrKey(page.Items[0].From), "the user's own reply is not the conversation's sender")
}

// 回复状态 counts mail from an identity address as the user's, outside Sent
// too, and the reply cache sees an identity added after it was built.
func TestIdentityReplyIsWaiting(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", eml("q@x", "Bob <bob@example.com>", "contact@acme.example", "quote", day, "price?"))
	e.put(t, "INBOX", eml("a@x", "Acme <contact@acme.example>", "bob@example.com", "Re: quote", "Mon, 05 Oct 2026 10:00:00 +0000", "42", "In-Reply-To: <q@x>", "References: <q@x>"))
	e.sync(t)
	now := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC).Unix()
	kind := func() string {
		st, err := e.s.replyStatuses(bg, now)
		require.NoError(t, err)
		require.LessOrEqual(t, len(st), 1)
		for _, s := range st {
			return s.Kind
		}
		return ""
	}
	assert.NotEqual(t, ReplyStatusWaiting, kind(), "not the user's address yet")
	_, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Acme", Email: "contact@acme.example"})
	require.NoError(t, err)
	assert.Equal(t, ReplyStatusWaiting, kind(), "the newest mail is the user's reply")
}
