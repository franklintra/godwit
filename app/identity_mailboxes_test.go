package app

import (
	"context"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An identity's mailbox row is named by its local part (ADR 0052).
func TestSidebarMailboxes(t *testing.T) {
	ids := []core.Identity{
		{ID: 1, AccountID: 8, Email: "Contact@example.org", Mailbox: core.MailboxOnly},
		{ID: 2, AccountID: 8, Email: "sales@example.org", Mailbox: core.MailboxAlso},
		{ID: 3, AccountID: 9, Email: "team@x.example", Mailbox: core.MailboxOnly},
		{ID: 4, AccountID: 9, Email: "off@x.example", Mailbox: core.MailboxOff},
	}
	assert.Equal(t, "contact@", mailboxName(ids[0]))

	a := &App{identities: ids}
	assert.Equal(t, []core.Identity{ids[0], ids[1]}, a.mailboxIdentities(8))
	assert.Empty(t, a.mailboxIdentities(10))
	i, ok := a.identity(3)
	assert.True(t, ok)
	assert.Equal(t, ids[2], i)

	id, ok := identityOf(core.IdentityView(12))
	assert.True(t, ok)
	assert.Equal(t, int64(12), id)
	_, ok = identityOf(core.View{Unified: "inbox"})
	assert.False(t, ok)
}

// Under 全部收件箱 an identity's mailbox follows its account's inbox, one
// step in; its mail (Mailbox only) leaves the inbox's count but not the
// unified one, and the row opens its view (ADR 0052).
func TestSidebarMailboxRows(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "bob@example.com")
	ctx := context.Background()
	_, err := h.env.Svc.AddIdentity(ctx, accs[0].ID, core.IdentityInput{Email: "contact@example.com", Mailbox: core.MailboxOnly})
	require.NoError(t, err)
	h.put(accs[0], "INBOX", coretest.Msg("carol@example.com", "contact@example.com", "devis", "x"))
	h.syncNow(accs[0])
	h.waitMail("the mailbox row", func() bool {
		return h.tt.HasText("contact@") && h.app.mail.mailboxUnread != nil && h.app.mail.inboxUnread() == 1
	})
	ts := h.tt.Texts()
	at := func(s string) int {
		i := slices.Index(ts, s)
		require.GreaterOrEqual(t, i, 0, "%s in %q", s, ts)
		return i
	}
	alice, contact, bob := at("alice@example.com"), at("contact@"), at("bob@example.com")
	assert.True(t, alice < contact && contact < bob, "%q", ts)
	assert.Equal(t, "1", ts[contact+1], "the mailbox counts its unread")
	assert.NotEqual(t, "1", ts[alice+1], "its mail left the inbox's count")
	xa, _ := h.tt.Find("alice@example.com")
	xc, _ := h.tt.Find("contact@")
	assert.Greater(t, xc.X, xa.X, "the mailbox is one step in")

	h.click("contact@")
	h.until("the mailbox view", func() bool { return h.app.route.View == core.IdentityView(1) })
	h.waitMail("its mail", func() bool { return len(h.items()) == 1 })
	// An arrow-key stop right after its account's inbox: ↑ opens that inbox.
	// The stops are the last full sidebar build's: wait for one with the mailbox row.
	var stops []core.View
	k := -1
	h.until("the mailbox row a stop", func() bool {
		stops = slices.Clone(h.app.mail.sideStops())
		k = slices.Index(stops, core.IdentityView(1))
		return k > 0
	})
	h.tt.Key(0, ui.KeyLeft)
	h.drain()
	h.tt.Key(0, ui.KeyUp)
	h.until("its account's inbox", func() bool { return h.app.route.View == stops[k-1] })
	assert.Equal(t, accs[0].ID, h.app.mail.viewAccount(stops[k-1]))
	h.tt.Key(0, ui.KeyDown)
	h.until("the mailbox again", func() bool { return h.app.route.View == core.IdentityView(1) })

	// Removed, its mailbox leaves the route and the history.
	require.NoError(t, h.env.Svc.RemoveIdentity(ctx, 1))
	h.waitMail("back to the inbox", func() bool { return h.app.route.View == core.View{Unified: "inbox"} })
	assert.False(t, slices.ContainsFunc(h.app.history, func(r Route) bool { return r.View == core.IdentityView(1) }))
}

// Sent leaves a list's mail that is in the inbox too out of what its
// actions touch, as it leaves it out of its list (ADR 0052).
func TestSentHidesListMail(t *testing.T) {
	role := map[int64]string{1: "inbox", 2: "sent", 3: "all"}
	group := core.MessageSummary{FolderIDs: []int64{1, 2, 3}, ListMail: true}
	assert.True(t, sentHides(group, 2, role))
	assert.False(t, sentHides(group, 1, role), "the inbox shows it")
	archived := core.MessageSummary{FolderIDs: []int64{2, 3}, ListMail: true}
	assert.False(t, sentHides(archived, 2, role), "out of the inbox, Sent lists it")
	own := core.MessageSummary{FolderIDs: []int64{1, 2}}
	assert.False(t, sentHides(own, 2, role))
}
