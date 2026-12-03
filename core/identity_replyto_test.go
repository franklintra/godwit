package core

import (
	"testing"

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
