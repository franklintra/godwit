package app

import (
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/stretchr/testify/assert"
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

// An identity's mailbox row is named by its local part, and the unified
// inbox counts the mail of only mailboxes back (ADR 0055).
func TestSidebarMailboxes(t *testing.T) {
	ids := []core.Identity{
		{ID: 1, AccountID: 8, Email: "Contact@belcova.example", Mailbox: core.MailboxOnly},
		{ID: 2, AccountID: 8, Email: "sales@belcova.example", Mailbox: core.MailboxAlso},
		{ID: 3, AccountID: 9, Email: "team@x.example", Mailbox: core.MailboxOnly},
		{ID: 4, AccountID: 9, Email: "off@x.example", Mailbox: core.MailboxOff},
	}
	unread := map[int64]int{1: 3, 2: 5, 3: 7}
	assert.Equal(t, 10, onlyMailboxUnread(ids, unread, 0))
	assert.Equal(t, 3, onlyMailboxUnread(ids, unread, 8))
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
