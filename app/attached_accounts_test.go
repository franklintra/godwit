package app

import (
	"context"
	"slices"
	"testing"

	"github.com/godwit-email/godwit/core"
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
// (ADR 0066).
func TestSidebarAccountTree(t *testing.T) {
	accs := []core.Account{
		{ID: 1, Email: "me@example.com"},
		{ID: 4, Email: "contact@example.com", ParentID: 1},
		{ID: 2, Email: "me@example.org"},
		{ID: 3, Email: "admin@example.com", ParentID: 1},
		{ID: 5, Email: "lost@example.net", ParentID: 99},
		{ID: 6, Email: "chain@example.net", ParentID: 4},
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

// A chain UpdateAccount refuses (A←B←C←D, written by hand) still shows
// every account exactly once (ADR 0066).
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

// Under 全部收件箱 an attached account's inbox follows its parent's, one
// step further in, before the next top-level account (ADR 0066).
func TestSidebarNestsAttachedAccounts(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "shared@example.com", "bob@example.com")
	parent := accs[0].ID
	_, err := h.env.Svc.UpdateAccount(context.Background(), accs[2].ID, core.AccountPatch{ParentID: &parent})
	require.NoError(t, err)
	h.syncNow(accs[0])
	h.waitMail("the attached account under its parent", func() bool {
		ts := h.tt.Texts()
		a, b := slices.Index(ts, "alice@example.com"), slices.Index(ts, "bob@example.com")
		return a >= 0 && b > a && b < slices.Index(ts, "shared@example.com")
	})
	xa, _ := h.tt.Find("alice@example.com")
	xb, _ := h.tt.Find("bob@example.com")
	assert.Greater(t, xb.X, xa.X, "the attached account is one step in")
}

// A folded parent counts its attached accounts' unread once: Gmail's All
// Mail and Starred hold the inbox's mail again, so they add nothing.
func TestChildrenUnreadCountsMailOnce(t *testing.T) {
	p := &mailPage{folders: map[int64][]core.Folder{2: {
		{ID: 1, AccountID: 2, Name: "INBOX", Role: "inbox", Unread: 3},
		{ID: 2, AccountID: 2, Name: "[Gmail]/All Mail", Role: "all", Unread: 5},
		{ID: 3, AccountID: 2, Name: "[Gmail]/Starred", Role: "flagged", Unread: 1},
		{ID: 4, AccountID: 2, Name: "[Gmail]/Spam", Role: "junk", Unread: 7},
		{ID: 5, AccountID: 2, Name: "Work", Unread: 2},
	}}}
	assert.Equal(t, 5, p.childrenUnread([]core.Account{{ID: 2, ParentID: 1}}))
}
