package app

import (
	"context"
	"slices"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func accountIDs(accs []core.Account) []int64 {
	out := make([]int64, len(accs))
	for i, a := range accs {
		out[i] = a.ID
	}
	return out
}

// Attached accounts nest one level under their parent, in the accounts'
// order; one whose parent is gone or is itself attached shows at the top
// (ADR 0054).
func TestSidebarAccountTree(t *testing.T) {
	accs := []core.Account{
		{ID: 1, Email: "franklin@velari.example"},
		{ID: 4, Email: "contact@velari.example", ParentID: 1},
		{ID: 2, Email: "me@belcova.example"},
		{ID: 3, Email: "admin@velari.example", ParentID: 1},
		{ID: 5, Email: "lost@example.com", ParentID: 99},
		{ID: 6, Email: "chain@example.com", ParentID: 4},
		{ID: 7, Email: "Old mail", Kind: core.KindLocalArchive},
	}
	assert.Equal(t, []int64{1, 2, 5, 6, 7}, accountIDs(topAccounts(accs)))
	assert.Equal(t, []int64{4, 3}, accountIDs(childAccounts(accs, 1)))
	assert.Empty(t, childAccounts(accs, 4), "an attached account nests nothing")
	assert.Empty(t, childAccounts(accs, 2))

	label := func(opts []kit.Option[int64]) []int64 {
		out := make([]int64, len(opts))
		for i, o := range opts {
			out[i] = o.Value
		}
		return out
	}
	assert.Equal(t, []int64{0, 1}, label(parentOptions(accs, accs[2])), "none or another top-level mail account")
	assert.Equal(t, []int64{0, 1, 2}, label(parentOptions(accs, accs[3])), "an attached one may move to another")
	assert.Equal(t, []int64{0, 1}, label(parentOptions(accs, accs[1])), "one with children (a stored chain) can only keep its parent or leave")
	assert.Equal(t, []int64{0}, label(parentOptions(accs, accs[0])), "a parent stays top-level")
}

// An identity's mailbox row is named by its local part (ADR 0055).
func TestSidebarMailboxes(t *testing.T) {
	ids := []core.Identity{
		{ID: 1, AccountID: 8, Email: "Contact@belcova.example", Mailbox: core.MailboxOnly},
		{ID: 2, AccountID: 8, Email: "sales@belcova.example", Mailbox: core.MailboxAlso},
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

// Under 全部收件箱 an attached account's inbox follows its parent's and an
// identity's mailbox follows its account's inbox; the mailbox row opens its
// view, and its mail (Mailbox only) leaves the parent's count but not the
// unified one (ADR 0054, 0055).
func TestSidebarNestsAccountsAndMailboxes(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "shared@example.com", "bob@example.com")
	ctx := context.Background()
	parent := accs[0].ID
	_, err := h.env.Svc.UpdateAccount(ctx, accs[1].ID, core.AccountPatch{ParentID: &parent})
	require.NoError(t, err)
	_, err = h.env.Svc.AddIdentity(ctx, parent, core.IdentityInput{Email: "contact@example.com", Mailbox: core.MailboxOnly})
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
	alice, contact, shared, bob := at("alice@example.com"), at("contact@"), at("shared@example.com"), at("bob@example.com")
	assert.True(t, alice < contact && contact < shared && shared < bob, "%q", ts)
	assert.Equal(t, "1", ts[contact+1], "the mailbox counts its unread")
	assert.NotEqual(t, "1", ts[alice+1], "its mail left the inbox's count")
	xa, _ := h.tt.Find("alice@example.com")
	xs, _ := h.tt.Find("shared@example.com")
	assert.Greater(t, xs.X, xa.X, "the attached account is one step in")

	h.click("contact@")
	h.until("the mailbox view", func() bool { return h.app.route.View == core.IdentityView(1) })
	h.waitMail("its mail", func() bool { return len(h.items()) == 1 })

	// Removed, its mailbox leaves the route and the history.
	require.NoError(t, h.env.Svc.RemoveIdentity(ctx, 1))
	h.waitMail("back to the inbox", func() bool { return h.app.route.View == core.View{Unified: "inbox"} })
	assert.False(t, slices.ContainsFunc(h.app.history, func(r Route) bool { return r.View == core.IdentityView(1) }))
}

// A chain UpdateAccount refuses (A←B←C←D, written by hand) still shows
// every account exactly once (ADR 0054).
func TestSidebarAccountChainShowsOnce(t *testing.T) {
	accs := []core.Account{{ID: 1}, {ID: 2, ParentID: 1}, {ID: 3, ParentID: 2}, {ID: 4, ParentID: 3}}
	seen := map[int64]int{}
	for _, top := range topAccounts(accs) {
		seen[top.ID]++
		for _, c := range childAccounts(accs, top.ID) {
			seen[c.ID]++
		}
	}
	assert.Equal(t, map[int64]int{1: 1, 2: 1, 3: 1, 4: 1}, seen)
}

// Sent leaves a list's mail that is in the inbox too out of what its
// actions touch, as it leaves it out of its list (ADR 0055).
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
