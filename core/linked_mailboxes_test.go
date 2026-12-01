package core

import (
	"slices"
	"testing"

	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An account is attached to a top-level mail account, one level deep, and
// becomes top-level again when its parent goes (ADR 0054).
func TestAccountParent(t *testing.T) {
	e := newSendEnv(t, false)
	parent := e.acc
	admin := e.addAccount(t, "admin@example.com")
	contact := e.addAccount(t, "contact@example.com")
	other := e.addAccount(t, "other@example.com")
	attach := func(acc Account, to int64) (Account, error) {
		return e.s.UpdateAccount(bg, acc.ID, AccountPatch{ParentID: &to})
	}

	got, err := attach(admin, parent.ID)
	require.NoError(t, err)
	assert.Equal(t, parent.ID, got.ParentID)
	_, err = attach(contact, parent.ID)
	require.NoError(t, err, "a parent has several children")

	_, err = attach(other, other.ID)
	assert.ErrorIs(t, err, ErrAccountParent, "not to itself")
	_, err = attach(other, admin.ID)
	assert.ErrorIs(t, err, ErrAccountParent, "not to an attached account")
	_, err = attach(parent, other.ID)
	assert.ErrorIs(t, err, ErrAccountParent, "an account with children stays top-level")
	_, err = attach(other, 999)
	assert.ErrorIs(t, err, ErrAccountNotFound)
	arch, err := e.s.AddLocalArchive(bg, "Old mail")
	require.NoError(t, err)
	_, err = attach(other, arch.ID)
	assert.ErrorIs(t, err, ErrAccountParent, "not to a local archive")
	_, err = attach(arch, parent.ID)
	assert.ErrorIs(t, err, ErrAccountParent, "a local archive stays on its own")

	// Other changes leave the parent as it is.
	name := "Admin"
	got, err = e.s.UpdateAccount(bg, admin.ID, AccountPatch{Alias: &name})
	require.NoError(t, err)
	assert.Equal(t, parent.ID, got.ParentID)

	got, err = attach(contact, 0)
	require.NoError(t, err)
	assert.Zero(t, got.ParentID, "0 detaches it")

	accs, err := e.s.ListAccounts(bg)
	require.NoError(t, err)
	parents := map[int64]int64{}
	for _, a := range accs {
		parents[a.ID] = a.ParentID
	}
	assert.Equal(t, map[int64]int64{parent.ID: 0, admin.ID: parent.ID, contact.ID: 0, other.ID: 0, arch.ID: 0}, parents)

	require.NoError(t, e.s.RemoveAccount(bg, parent.ID))
	got, err = e.s.account(bg, admin.ID)
	require.NoError(t, err)
	assert.Zero(t, got.ParentID, "its parent removed, it is top-level")
}

func TestIdentityMailboxSetting(t *testing.T) {
	e := newSendEnv(t, false)
	i, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Email: "contact@belcova.fr"})
	require.NoError(t, err)
	assert.Equal(t, MailboxOff, i.Mailbox, "off unless asked")
	_, err = e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Email: "sales@belcova.fr", Mailbox: "sometimes"})
	assert.ErrorIs(t, err, ErrIdentityInvalid)
	only := " Only "
	i, err = e.s.UpdateIdentity(bg, i.ID, IdentityPatch{Mailbox: &only})
	require.NoError(t, err)
	assert.Equal(t, MailboxOnly, i.Mailbox)
	name := "Belcova"
	i, err = e.s.UpdateIdentity(bg, i.ID, IdentityPatch{Name: &name})
	require.NoError(t, err)
	assert.Equal(t, MailboxOnly, i.Mailbox, "another change keeps it")
	ids, err := e.s.ListIdentities(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Equal(t, MailboxOnly, ids[0].Mailbox)
	s, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Email: "sales@belcova.fr", Mailbox: MailboxAlso})
	require.NoError(t, err)
	assert.Equal(t, MailboxAlso, s.Mailbox)
}

func threadIDs(t *testing.T, p ThreadPage) []int64 {
	t.Helper()
	out := make([]int64, len(p.Items))
	for i, it := range p.Items {
		out[i] = it.ID
	}
	slices.Sort(out)
	return out
}

// An identity shown as a mailbox lists the inbox conversations sent to its
// address (To, Cc) or through its group (List-ID); with Mailbox only, they
// leave the account's inbox and its count, and the unified inbox keeps them
// (ADR 0055).
func TestIdentityMailboxView(t *testing.T) {
	e := newSendEnv(t, false)
	contact, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Email: "contact@belcova.fr", Mailbox: MailboxAlso})
	require.NoError(t, err)
	e.put(t, "INBOX", eml("to@x", "Marie <marie@client.example>", "Belcova <contact@belcova.fr>", "to", e.viewAt(5), "a"))
	e.put(t, "INBOX", eml("cc@x", "Paul <paul@client.example>", "elie@belcova.fr", "cc", e.viewAt(4), "b", "Cc: contact@belcova.fr"))
	e.put(t, "INBOX", eml("list@x", "'Qonto' via Contact <contact@belcova.fr>", "elie@belcova.fr", "list", e.viewAt(3), "c",
		"Reply-To: Qonto <support@qonto.example>", "List-ID: Contact <contact.belcova.fr>"))
	e.put(t, "INBOX", eml("plus@x", "Spam <digest@example.com>", "contact+managers@belcova.fr", "plus", e.viewAt(2), "d"))
	e.put(t, "INBOX", eml("direct@x", "Bob <bob@example.com>", "alice@example.com", "direct", e.viewAt(1), "e"))
	// Marie answers the user alone: the conversation stays the mailbox's.
	e.put(t, "INBOX", eml("to2@x", "Marie <marie@client.example>", "alice@example.com", "Re: to", e.viewAt(0.5), "f", "In-Reply-To: <to@x>", "References: <to@x>"))
	e.sync(t)
	inbox := e.folderID(t, "INBOX")
	group := []int64{e.threadOf(t, "to@x"), e.threadOf(t, "cc@x"), e.threadOf(t, "list@x")}
	slices.Sort(group)
	rest := []int64{e.threadOf(t, "plus@x"), e.threadOf(t, "direct@x")}
	slices.Sort(rest)
	all := slices.Sorted(slices.Values(append(slices.Clone(group), rest...)))

	list := func(v View) []int64 {
		t.Helper()
		p, err := e.s.ListThreads(bg, v, "", 50)
		require.NoError(t, err)
		return threadIDs(t, p)
	}
	hidden := 0
	unread := func() (inboxUnread int, mailbox int) {
		t.Helper()
		fs, err := e.s.ListFolders(bg, e.acc.ID)
		require.NoError(t, err)
		for _, f := range fs {
			if f.ID == inbox {
				inboxUnread, hidden = f.Unread, f.MailboxUnread
			}
		}
		m, err := e.s.MailboxUnread(bg)
		require.NoError(t, err)
		return inboxUnread, m[contact.ID]
	}
	mb := IdentityView(contact.ID)
	assert.Equal(t, group, list(mb), "To, Cc and List-ID; not contact+managers@")
	assert.Equal(t, all, list(View{FolderID: inbox}), "also: the inbox keeps them")
	in, n := unread()
	assert.Equal(t, 6, in)
	assert.Equal(t, 4, n, "the mailbox counts every unread message of its conversations")
	assert.Zero(t, hidden)
	msgs, err := e.s.ListMessages(bg, mb, "", 50)
	require.NoError(t, err)
	assert.Len(t, msgs.Items, 4)

	only := MailboxOnly
	_, err = e.s.UpdateIdentity(bg, contact.ID, IdentityPatch{Mailbox: &only})
	require.NoError(t, err)
	assert.Equal(t, rest, list(View{FolderID: inbox}), "only: they leave the inbox, Marie's answer to the user too")
	assert.Equal(t, all, list(View{Unified: "inbox"}), "the unified inbox keeps them")
	in, n = unread()
	assert.Equal(t, 2, in)
	assert.Equal(t, 4, n)
	assert.Equal(t, 4, hidden, "the inbox tells how much it left out, for the unified count")
	msgs, err = e.s.ListMessages(bg, View{FolderID: inbox}, "", 50)
	require.NoError(t, err)
	assert.Len(t, msgs.Items, 2, "the flat list leaves them out too")

	marked, err := e.s.MarkAllAsRead(bg, mb)
	require.NoError(t, err)
	assert.Equal(t, 4, marked, "全部已读 on the mailbox marks its own mail")
	in, n = unread()
	assert.Equal(t, 2, in)
	assert.Zero(t, n)

	// Archived out of the inbox, a conversation leaves the mailbox too.
	require.NoError(t, e.s.MoveToRole(bg, []int64{e.idOf(t, "list@x")}, "archive"))
	assert.Len(t, list(mb), 2)

	_, err = e.s.ListThreads(bg, IdentityView(999), "", 10)
	assert.ErrorIs(t, err, ErrIdentityNotFound)
}

// Mail a Google Group sends through the user's identity address is the
// sender's, not the user's (ADR 0055): it lists its sender, counts as
// unread and waiting for a reply, and Gmail's Sent label on it does not
// put it in Sent.
func TestGroupMailIsNotOwn(t *testing.T) {
	e := newSendEnv(t, false, testmail.Gmail())
	_, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Belcova", Email: "contact@belcova.fr"})
	require.NoError(t, err)
	e.im.AddGmail(eml("g@x", "'Marie Durand' via Contact <contact@belcova.fr>", "contact@belcova.fr", "devis", e.viewAt(1), "Pouvez-vous ?",
		"Reply-To: Marie Durand <marie@client.example>", "List-ID: <contact.belcova.fr>",
		"List-Unsubscribe: <mailto:googlegroups-manage+1+unsubscribe@googlegroups.com>", "Precedence: list"),
		nil, "INBOX", testmail.GmailSent, testmail.GmailAllMail)
	e.im.AddGmail(eml("mine@x", "Belcova <contact@belcova.fr>", "bob@example.com", "offre", e.viewAt(2), "Voici."),
		nil, testmail.GmailSent, testmail.GmailAllMail)
	e.sync(t)

	page, err := e.s.ListThreads(bg, View{Unified: "inbox"}, "", 10)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, "contact@belcova.fr", mail.AddrKey(page.Items[0].From), "its sender shows again")
	assert.Equal(t, "'Marie Durand' via Contact", displayName(page.Items[0].From))
	assert.Equal(t, 1, page.Items[0].Unread, "Sent does not make it read")

	th, err := e.s.GetThread(bg, page.Items[0].ID)
	require.NoError(t, err)
	assert.NotContains(t, th.Messages[0].Flags, `\Seen`)

	sent := e.folderID(t, testmail.GmailSent)
	sp, err := e.s.ListThreads(bg, View{FolderID: sent}, "", 10)
	require.NoError(t, err)
	require.Len(t, sp.Items, 1, "Sent lists the user's own mail only")
	assert.Equal(t, e.threadOf(t, "mine@x"), sp.Items[0].ID)
	sm, err := e.s.ListMessages(bg, View{FolderID: sent}, "", 10)
	require.NoError(t, err)
	assert.Len(t, sm.Items, 1)

	st := e.replyOf(t, "g@x")
	assert.Equal(t, ReplyStatusUnreplied, st.Kind, "the group's mail waits for the user's reply")
	assert.Equal(t, ReplyStatusWaiting, e.replyOf(t, "mine@x").Kind, "the user's own mail waits for the other side")

	// Sent counts what it lists: the user's own unread mail, not the group's.
	fs, err := e.s.ListFolders(bg, e.acc.ID)
	require.NoError(t, err)
	for _, f := range fs {
		if f.ID == sent {
			assert.Equal(t, 1, f.Unread, "Sent's count leaves the group's mail out")
		}
	}

	// The scanner looks at the group's mail, not at the user's own in Sent
	// (securityEligible is one parenthesized condition).
	notEligible := func(mid string) int {
		return e.count(t, "SELECT count(*) FROM messages WHERE message_id = ? AND NOT "+securityEligible, mid)
	}
	assert.Equal(t, 0, notEligible("g@x"))
	assert.Equal(t, 1, notEligible("mine@x"))
	// Mail an older scanner left neutral unscanned is queued again, once per
	// set of the user's addresses.
	_, err = e.s.db.Execute(bg, "UPDATE messages SET security_status = 'neutral', security_reason = 'unverified', security_scanned_at = 1")
	require.NoError(t, err)
	require.NoError(t, e.s.requeueListMail(bg))
	scanned := func(mid string) int {
		return e.count(t, "SELECT count(*) FROM messages WHERE message_id = ? AND security_scanned_at > 0", mid)
	}
	assert.Zero(t, scanned("g@x"), "queued again")
	assert.Equal(t, 1, scanned("mine@x"), "the user's own mail stays")
	_, err = e.s.db.Execute(bg, "UPDATE messages SET security_scanned_at = 1")
	require.NoError(t, err)
	require.NoError(t, e.s.requeueListMail(bg))
	assert.Equal(t, 1, scanned("g@x"), "once")

	// Archived, it stays the sender's: Sent and All Mail are its folders now.
	require.NoError(t, e.s.MoveToRole(bg, []int64{e.idOf(t, "g@x")}, "archive"))
	all, err := e.s.ListThreads(bg, View{FolderID: e.folderID(t, testmail.GmailAllMail)}, "", 10)
	require.NoError(t, err)
	for _, it := range all.Items {
		if it.ID == e.threadOf(t, "g@x") {
			assert.Equal(t, "contact@belcova.fr", mail.AddrKey(it.From))
		}
	}
}

// fromSelf is mail.FromSelf on a set of addresses, and tells a list's mail
// through the user's address apart.
func TestFromSelf(t *testing.T) {
	keys := map[string]bool{"alice@example.com": true, "contact@belcova.fr": true}
	for _, c := range []struct {
		from, replyTo  string
		own, rewritten bool
	}{
		{"Alice <alice@example.com>", "", true, false},
		{"Belcova <contact@belcova.fr>", "alice@example.com", true, false},
		{"'Qonto' via Contact <contact@belcova.fr>", "Qonto <support@qonto.example>", false, true},
		{"Bob <bob@example.com>", "", false, false},
		{"Bob <bob@example.com>", "alice@example.com", false, false},
	} {
		own, rewritten := fromSelf(keys, c.from, c.replyTo)
		assert.Equal(t, c.own, own, c.from)
		assert.Equal(t, c.rewritten, rewritten, c.from)
		assert.Equal(t, c.own, mail.FromSelf(c.from, c.replyTo, "alice@example.com", "contact@belcova.fr"), c.from)
	}
	assert.Equal(t, "contact.belcova.fr", listKey("Contact <CONTACT@belcova.fr>"))
	assert.Empty(t, listKey("nope"))
}

// A reply sent as an identity shown as a mailbox keeps its group in Cc, so
// its other members see the answer; switching the identity moves it (ADR
// 0055).
func TestReplyKeepsGroupInCc(t *testing.T) {
	e := newSendEnv(t, false)
	contact, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Belcova", Email: "contact@belcova.fr", Mailbox: MailboxOnly})
	require.NoError(t, err)
	sales, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Email: "sales@belcova.fr"})
	require.NoError(t, err)
	e.put(t, "INBOX", eml("g@x", "'Marie' via Contact <contact@belcova.fr>", "contact@belcova.fr", "devis", day, "?",
		"Reply-To: Marie <marie@client.example>", "List-ID: <contact.belcova.fr>"))
	e.put(t, "INBOX", eml("cc@x", "Paul <paul@client.example>", "elie@belcova.fr", "fyi", day, "fyi", "Cc: contact@belcova.fr, dan@example.com"))
	e.put(t, "INBOX", eml("to@x", "Paul <paul@client.example>", "contact@belcova.fr, sales@belcova.fr", "both", day, "?"))
	e.sync(t)

	for _, c := range []struct {
		msg, mode string
		to, cc    []string
	}{
		{"g@x", "reply", []string{"Marie <marie@client.example>"}, []string{"contact@belcova.fr"}},
		{"g@x", "reply_all", []string{"Marie <marie@client.example>"}, []string{"contact@belcova.fr"}},
		{"cc@x", "reply", []string{"Paul <paul@client.example>"}, []string{"contact@belcova.fr"}},
		{"cc@x", "reply_all", []string{"Paul <paul@client.example>"}, []string{"elie@belcova.fr", "dan@example.com", "contact@belcova.fr"}},
		{"g@x", "forward", nil, nil},
	} {
		d, err := e.s.NewDraft(bg, e.acc.ID, c.mode, e.idOf(t, c.msg))
		require.NoError(t, err, c.msg)
		assert.Equal(t, contact.ID, d.IdentityID, c.msg)
		assert.Equal(t, c.to, d.To, "%s %s", c.msg, c.mode)
		assert.Equal(t, c.cc, d.Cc, "%s %s", c.msg, c.mode)
	}

	// Sent as the account or another identity, the group leaves Cc; back, it returns.
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply_all", e.idOf(t, "cc@x"))
	require.NoError(t, err)
	d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, sales.ID, d.Revision)
	require.NoError(t, err)
	assert.Equal(t, []string{"elie@belcova.fr", "dan@example.com"}, d.Cc)
	d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, contact.ID, d.Revision)
	require.NoError(t, err)
	assert.Equal(t, []string{"elie@belcova.fr", "dan@example.com", "contact@belcova.fr"}, d.Cc)
	d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, 0, d.Revision)
	require.NoError(t, err)
	assert.Equal(t, []string{"elie@belcova.fr", "dan@example.com"}, d.Cc)

	// New mail gets no Cc from the switch.
	n, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	n, err = e.s.SetDraftFrom(bg, n.ID, e.acc.ID, contact.ID, n.Revision)
	require.NoError(t, err)
	assert.Empty(t, n.Cc)

	// With Mailbox off, a reply drops the user's addresses as before.
	off := MailboxOff
	_, err = e.s.UpdateIdentity(bg, contact.ID, IdentityPatch{Mailbox: &off})
	require.NoError(t, err)
	d, err = e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "g@x"))
	require.NoError(t, err)
	assert.Empty(t, d.Cc)
}

// A list's mail through the user's address is answered from the address it
// was sent to, else from the identity whose group it came through; From
// counts only for the user's own mail (ADR 0055).
func TestReplyIdentityOfListMail(t *testing.T) {
	e := newSendEnv(t, false)
	contact, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Belcova", Email: "contact@belcova.fr", Mailbox: MailboxOnly})
	require.NoError(t, err)
	sales, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Email: "sales@belcova.fr"})
	require.NoError(t, err)
	e.put(t, "INBOX", eml("to-sales@x", "'Paul' via Contact <contact@belcova.fr>", "sales@belcova.fr", "prix", day, "?",
		"Reply-To: Paul <paul@client.example>", "Cc: contact@belcova.fr", "List-ID: <contact.belcova.fr>"))
	e.put(t, "INBOX", eml("list@x", "'Qonto' via Contact <contact@belcova.fr>", "elie@belcova.fr", "facture", day, "?",
		"Reply-To: Qonto <support@qonto.example>", "List-ID: Contact <contact.belcova.fr>"))
	e.sync(t)

	d, err := e.s.NewDraft(bg, e.acc.ID, "reply_all", e.idOf(t, "to-sales@x"))
	require.NoError(t, err)
	assert.Equal(t, sales.ID, d.IdentityID, "the address it was sent to, not the group's rewritten From")
	assert.Equal(t, []string{"Paul <paul@client.example>"}, d.To)
	assert.Empty(t, d.Cc, "sales@ shows no mailbox: the user's addresses leave as before")

	d, err = e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "list@x"))
	require.NoError(t, err)
	assert.Equal(t, contact.ID, d.IdentityID, "the group it came through")
	assert.Equal(t, []string{"Qonto <support@qonto.example>"}, d.To)
	assert.Equal(t, []string{"contact@belcova.fr"}, d.Cc)
}

// A From switch takes out only the Cc it put in: one the user typed stays,
// and switching to another identity of the same address with no mailbox
// takes the group out (ADR 0055).
func TestGroupCcProvenance(t *testing.T) {
	e := newSendEnv(t, false)
	contact, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Belcova", Email: "contact@belcova.fr", Mailbox: MailboxAlso})
	require.NoError(t, err)
	quiet, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Franklin", Email: "contact@belcova.fr"})
	require.NoError(t, err)
	e.put(t, "INBOX", eml("direct@x", "Paul <paul@client.example>", "alice@example.com", "hi", day, "hi"))
	e.put(t, "INBOX", eml("g@x", "'Marie' via Contact <contact@belcova.fr>", "contact@belcova.fr", "devis", day, "?",
		"Reply-To: Marie <marie@client.example>", "List-ID: <contact.belcova.fr>"))
	e.sync(t)

	// Typed by the user: it stays through the switches.
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "direct@x"))
	require.NoError(t, err)
	require.Zero(t, d.IdentityID)
	d.Cc = []string{"contact@belcova.fr"}
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, contact.ID, d.Revision)
	require.NoError(t, err)
	assert.Equal(t, []string{"contact@belcova.fr"}, d.Cc)
	d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, 0, d.Revision)
	require.NoError(t, err)
	assert.Equal(t, []string{"contact@belcova.fr"}, d.Cc, "the user's Cc stays")

	// Added for the mailbox: an identity of the same address without one takes it out.
	d, err = e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "g@x"))
	require.NoError(t, err)
	require.Equal(t, contact.ID, d.IdentityID)
	require.Equal(t, []string{"contact@belcova.fr"}, d.Cc)
	d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, quiet.ID, d.Revision)
	require.NoError(t, err)
	assert.Empty(t, d.Cc)
	d, err = e.s.SetDraftFrom(bg, d.ID, e.acc.ID, contact.ID, d.Revision)
	require.NoError(t, err)
	assert.Equal(t, []string{"contact@belcova.fr"}, d.Cc)
}

// A mailbox takes an address only as a whole recipient: not inside another
// one's display name, and an address with & as encoding/json stores it.
func TestMailboxMatchIsExact(t *testing.T) {
	e := newSendEnv(t, false)
	contact, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Email: "contact@belcova.fr", Mailbox: MailboxAlso})
	require.NoError(t, err)
	amp, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Email: "r&d@belcova.fr", Mailbox: MailboxAlso})
	require.NoError(t, err)
	e.put(t, "INBOX", eml("trap@x", "Bob <bob@example.com>", `"Accounts <contact@belcova.fr>" <billing@other.example>`, "trap", day, "x"))
	e.put(t, "INBOX", eml("amp@x", "Bob <bob@example.com>", "R&D <r&d@belcova.fr>", "amp", day, "x"))
	e.put(t, "INBOX", eml("ampbare@x", "Bob <bob@example.com>", "r&d@belcova.fr", "amp bare", day, "x"))
	e.sync(t)
	list := func(id int64) int {
		p, err := e.s.ListThreads(bg, IdentityView(id), "", 10)
		require.NoError(t, err)
		return len(p.Items)
	}
	assert.Zero(t, list(contact.ID), "an address in a display name is not a recipient")
	assert.Equal(t, 2, list(amp.ID))
	n, err := e.s.MailboxUnread(bg)
	require.NoError(t, err)
	assert.Equal(t, map[int64]int{contact.ID: 0, amp.ID: 2}, n, "the counts match as the lists do")
}
