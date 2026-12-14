package core

import (
	"context"
	"testing"

	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The reply cache applies the user's groups at each read: a group added as
// an identity after its mail was read once makes that mail wait for the
// user's reply, though the cache had found its list headers already.
func TestGroupAddedAfterReplyCacheRead(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", eml("g@x", "'Marie Durand' via Contact <contact@example.org>", "contact@example.org", "devis", e.viewAt(1), "Pouvez-vous ?",
		"Reply-To: Marie Durand <marie@client.example>", "List-ID: <contact.example.org>", "Precedence: list"))
	e.sync(t)
	assert.Empty(t, e.replyOf(t, "g@x").Kind, "a list's mail, not to the user")
	_, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Acme", Email: "contact@example.org"})
	require.NoError(t, err)
	assert.Equal(t, ReplyStatusUnreplied, e.replyOf(t, "g@x").Kind, "the user's own group")
}

// Mail the user sends as an identity with a Reply-To elsewhere (a
// helpdesk) has no List-ID: it stays theirs. It waits for the other side,
// is read in Sent, and a reply to it keeps the identity.
func TestOwnMailWithReplyToStaysOwn(t *testing.T) {
	e := newSendEnv(t, false)
	alias, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Shop", Email: "alias@shop.example", ReplyTo: "support@helpdesk.example"})
	require.NoError(t, err)
	e.put(t, "Sent", eml("own@x", "Shop <alias@shop.example>", "bob@client.example", "offer", e.viewAt(1), "Here.",
		"Reply-To: support@helpdesk.example"))
	e.sync(t)
	assert.Equal(t, ReplyStatusWaiting, e.replyOf(t, "own@x").Kind)
	page, err := e.s.ListThreads(bg, View{FolderID: e.folderID(t, "Sent")}, "", 10)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Zero(t, page.Items[0].Unread, "the user's own mail is read")
	th, err := e.s.GetThread(bg, page.Items[0].ID)
	require.NoError(t, err)
	assert.False(t, th.Messages[0].ListMail)
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "own@x"))
	require.NoError(t, err)
	assert.Equal(t, alias.ID, d.IdentityID, "a follow-up keeps the identity it was sent as")
}

// Mail through the user's own group (ADR 0052) is judged by its real
// sender, the Reply-To: the group's address in the user's Sent mail (a
// reply keeps it in Cc) does not make every sender known, and the group's
// footer ("To unsubscribe from this group") does not make it mass mail.
func TestGroupMailJudgedBySender(t *testing.T) {
	e := newSendEnv(t, false)
	_, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Acme", Email: "contact@example.org"})
	require.NoError(t, err)
	group := func(mid, from, replyTo, body string) {
		e.put(t, "INBOX", eml(mid, from+" via Contact <contact@example.org>", "contact@example.org", mid, e.viewAt(1), body,
			"Reply-To: "+replyTo, "List-ID: <contact.example.org>"))
	}
	e.put(t, "Sent", eml("mine@x", "Acme <contact@example.org>", "marie@client.example", "Re: devis", e.viewAt(2), "Voici.",
		"Cc: contact@example.org"))
	group("shop@x", "'Shop'", "hello@shop.example", "Our offer.")
	group("new@x", "'Paul'", "paul@client.example", "Pouvez-vous ?\n\nTo unsubscribe from this group and stop receiving emails from it, send an email to contact+unsubscribe@example.org.")
	e.sync(t)
	assert.Empty(t, e.replyOf(t, "shop@x").Kind, "a role's first mail: the group in Sent does not make it known")
	assert.Equal(t, ReplyStatusUnreplied, e.replyOf(t, "new@x").Kind, "a person's first mail, footer and all")

	// A saved view's row of it names its sender, not the user's group.
	got, err := e.s.PreviewView(bg, flatDoc(MatchAll, cond(FieldSubject, OpContains, "new@x")), 0, 50)
	require.NoError(t, err)
	require.Len(t, got.Groups, 1)
	require.Len(t, got.Groups[0].Items, 1)
	assert.NotEqual(t, []string{"contact@example.org"}, got.Groups[0].Items[0].Participants)
}

// A list that answers to itself (Mailman's reply_goes_to_list) returns the
// user's own post with the list as Reply-To: still the user's, in Go and in
// SQL, unlike a list that rewrote another sender's From.
func TestOwnPostFromReplyToListStaysOwn(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", eml("post@x", "Alice <alice@example.com>", "dev@lists.example.org", "release", e.viewAt(1), "Shipped.",
		"Reply-To: dev@lists.example.org", "List-ID: Dev <dev.lists.example.org>"))
	e.put(t, "INBOX", eml("via@x", "'Bob' via Dev <alice@example.com>", "dev@lists.example.org", "question", e.viewAt(1), "?",
		"Reply-To: bob@example.net", "List-ID: Dev <dev.lists.example.org>"))
	e.sync(t)
	assert.Equal(t, ReplyStatusWaiting, e.replyOf(t, "post@x").Kind)
	th, err := e.s.GetThread(bg, e.threadOf(t, "post@x"))
	require.NoError(t, err)
	assert.False(t, th.Messages[0].ListMail)
	rewritten := func(mid string) int {
		sql, args := rewrittenSQL("m", []string{"alice@example.com"})
		a := e.count(t, "SELECT count(*) FROM messages m WHERE message_id = ? AND "+sql, append([]any{mid}, args...)...)
		b := e.count(t, "SELECT count(*) FROM messages m WHERE message_id = ? AND "+rewrittenLiteral([]string{"alice@example.com"}), mid)
		assert.Equal(t, a, b, mid)
		return a
	}
	assert.Zero(t, rewritten("post@x"))
	assert.Equal(t, 1, rewritten("via@x"))
}

// Mail in Sent and an inbox is the scanner's to decide (ADR 0052): a list's
// mail through the user's address keeps the verdict its import gave it, and
// the user's own (self Cc, from an identity with a Reply-To elsewhere)
// never goes to the AI judge.
func TestSentAndInboxMailScannedByOwnership(t *testing.T) {
	e := newSendEnv(t, false, testmail.Gmail())
	_, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Acme", Email: "contact@example.org", ReplyTo: "support@helpdesk.example"})
	require.NoError(t, err)
	auth := "Authentication-Results: mx.receiver.test; dmarc=fail (p=reject) header.from=example.org\r\n" +
		"Received: from sender.invalid by mx.receiver.test; Thu, 29 Oct 2026 00:00:00 +0000\r\n"
	e.im.AddGmail(auth+eml("g@x", "'Marie' via Contact <contact@example.org>", "contact@example.org", "devis", e.viewAt(1), "Pouvez-vous ?",
		"Reply-To: Marie <marie@client.example>", "List-ID: <contact.example.org>"),
		nil, "INBOX", testmail.GmailSent, testmail.GmailAllMail)
	e.im.AddGmail(eml("own@x", "Acme <contact@example.org>", "bob@example.com", "offre", e.viewAt(2), "Voici.",
		"Cc: contact@example.org", "Reply-To: support@helpdesk.example"),
		nil, "INBOX", testmail.GmailSent, testmail.GmailAllMail)
	e.sync(t)
	verdict := func(mid string) []any {
		r := e.rows(t, "SELECT security_status, security_reason FROM messages WHERE message_id = ?", mid)
		require.Len(t, r, 1)
		return r[0]
	}
	assert.Equal(t, []any{"warning", "auth_failed"}, verdict("g@x"), "the round's end does not settle a list's mail as the user's")

	enableSecurity(t, e.s)
	var asked []string
	e.s.securityJudge = func(context.Context) (ai.Judge, error) {
		return &mockSecurityJudge{fn: func(state string) float64 { asked = append(asked, state); return 0 }}, nil
	}
	_, err = e.s.RescanSecurity(bg, 0, true)
	require.NoError(t, err)
	_, err = e.s.scanSecurityBatch(bg)
	require.NoError(t, err)
	assert.Empty(t, asked, "the user's own mail is not judged")
}
