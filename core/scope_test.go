package core

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The scope is stored as given, and SetSettings cannot lift it.
func TestMCPScopeStored(t *testing.T) {
	e := newSyncEnv(t)
	e.sync(t)
	b := e.second(t)
	require.NoError(t, b.s.SyncNow(bg, b.acc.ID))

	sc, err := e.s.MCPScope(bg)
	require.NoError(t, err)
	assert.Equal(t, MCPScope{}, sc, "unscoped by default")

	stale, err := e.s.GetSettings(bg)
	require.NoError(t, err)

	l, err := e.s.CreateLabel(bg, LabelInput{Name: "Project", Color: "gray", Icon: "folder-3"})
	require.NoError(t, err)
	inbox, archive := b.folderID(t, "INBOX"), b.folderID(t, "Archive")
	want := MCPScope{Scoped: true, Accounts: []MCPScopeAccount{
		{AccountID: e.acc.ID, Whole: true},
		{AccountID: b.acc.ID, FolderIDs: []int64{inbox, archive}, LabelIDs: []int64{l.ID}},
	}}
	require.NoError(t, e.s.SetMCPScope(bg, want))
	got, err := e.s.MCPScope(bg)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	_, err = e.s.SetSettings(bg, stale)
	require.NoError(t, err)
	got, err = e.s.MCPScope(bg)
	require.NoError(t, err)
	assert.Equal(t, want, got, "only SetMCPScope changes it")

	require.NoError(t, e.s.SetMCPScope(bg, MCPScope{}))
	got, err = e.s.MCPScope(bg)
	require.NoError(t, err)
	assert.Equal(t, MCPScope{}, got)
}

// An account row names the whole account or its folders and labels, never
// both, and a folder must be the account's own.
func TestMCPScopeRejectsMismatch(t *testing.T) {
	e := newSyncEnv(t)
	e.sync(t)
	b := e.second(t)
	require.NoError(t, b.s.SyncNow(bg, b.acc.ID))
	for name, sc := range map[string]MCPScope{
		"another account's folder": {Scoped: true, Accounts: []MCPScopeAccount{{AccountID: e.acc.ID, FolderIDs: []int64{b.folderID(t, "INBOX")}}}},
		"whole and folders":        {Scoped: true, Accounts: []MCPScopeAccount{{AccountID: e.acc.ID, Whole: true, FolderIDs: []int64{e.folderID(t, "INBOX")}}}},
		"no such account":          {Scoped: true, Accounts: []MCPScopeAccount{{AccountID: 999, Whole: true}}},
		"no such label":            {Scoped: true, Accounts: []MCPScopeAccount{{AccountID: e.acc.ID, LabelIDs: []int64{999}}}},
	} {
		assert.Error(t, e.s.SetMCPScope(bg, sc), name)
	}
	got, err := e.s.MCPScope(bg)
	require.NoError(t, err)
	assert.Equal(t, MCPScope{}, got, "nothing written")
}

// The mcp role reads what the scope gives and fails closed (ADR 0045): an
// account added later stays out, an account given only in part gives the
// mail of its chosen folders, and with the only
// account listed deleted the mcp role sees nothing, not everything; the
// other callers still read every account.
func TestMCPScopeFailsClosed(t *testing.T) {
	mcp := WithExternalSource(bg, AuditMCP)
	e := newSyncEnv(t)
	e.put(t, "INBOX", eml("a@x", "Bob <bob@example.com>", "alice@example.com", "for alice", "Mon, 05 Oct 2026 09:00:00 +0000", "b"))
	e.sync(t)
	require.NoError(t, e.s.SetMCPScope(bg, MCPScope{Scoped: true, Accounts: []MCPScopeAccount{{AccountID: e.acc.ID, Whole: true}}}))
	b := e.second(t)
	b.put(t, "INBOX", eml("c@x", "Bob <bob@example.com>", "carol@example.com", "for carol", "Mon, 05 Oct 2026 10:00:00 +0000", "b"))
	b.sync(t)
	sees := func(ctx context.Context) (accounts []int64, subjects []string) {
		accs, err := e.s.ListAccounts(ctx)
		require.NoError(t, err)
		for _, a := range accs {
			accounts = append(accounts, a.ID)
		}
		p, err := e.s.ListThreads(ctx, View{Unified: "inbox"}, "", 50)
		require.NoError(t, err)
		for _, it := range p.Items {
			subjects = append(subjects, it.Subject)
		}
		return accounts, subjects
	}

	accs, subjects := sees(mcp)
	assert.Equal(t, []int64{e.acc.ID}, accs, "added later, carol's account stays out")
	assert.Equal(t, []string{"for alice"}, subjects)
	accs, subjects = sees(bg)
	assert.Len(t, accs, 2)
	assert.Len(t, subjects, 2)

	require.NoError(t, e.s.SetMCPScope(bg, MCPScope{Scoped: true, Accounts: []MCPScopeAccount{{AccountID: b.acc.ID, FolderIDs: []int64{b.folderID(t, "INBOX")}}}}))
	accs, subjects = sees(mcp)
	assert.Equal(t, []int64{b.acc.ID}, accs, "given in part, carol's account replaces alice's")
	assert.Equal(t, []string{"for carol"}, subjects)

	require.NoError(t, e.s.SetMCPScope(bg, MCPScope{Scoped: true, Accounts: []MCPScopeAccount{{AccountID: e.acc.ID, Whole: true}}}))
	require.NoError(t, e.s.RemoveAccount(bg, e.acc.ID))
	accs, subjects = sees(mcp)
	assert.Empty(t, accs, "nothing, not everything")
	assert.Empty(t, subjects)
	accs, subjects = sees(bg)
	assert.Equal(t, []int64{b.acc.ID}, accs)
	assert.Equal(t, []string{"for carol"}, subjects)
}

// The scope only narrows as data changes (ADR 0045): an account added later
// stays out, and a deleted account, folder or label leaves the scope, which
// stays limited when it empties.
func TestMCPScopeNarrowsOnDelete(t *testing.T) {
	e := newSyncEnv(t)
	e.sync(t)
	l, err := e.s.CreateLabel(bg, LabelInput{Name: "Project", Color: "gray", Icon: "folder-3"})
	require.NoError(t, err)
	inbox := e.folderID(t, "INBOX")
	require.NoError(t, e.s.SetMCPScope(bg, MCPScope{Scoped: true, Accounts: []MCPScopeAccount{
		{AccountID: e.acc.ID, FolderIDs: []int64{inbox, e.folderID(t, "Archive")}, LabelIDs: []int64{l.ID}},
	}}))

	b := e.second(t)
	require.NoError(t, e.im.User.Delete("Archive"))
	e.sync(t)
	require.NoError(t, e.s.DeleteLabel(bg, l.ID))
	got, err := e.s.MCPScope(bg)
	require.NoError(t, err)
	assert.Equal(t, MCPScope{Scoped: true, Accounts: []MCPScopeAccount{{AccountID: e.acc.ID, FolderIDs: []int64{inbox}}}}, got)

	require.NoError(t, e.s.RemoveAccount(bg, e.acc.ID))
	got, err = e.s.MCPScope(bg)
	require.NoError(t, err)
	assert.Equal(t, MCPScope{Scoped: true}, got, "nothing, not everything; %d stays out", b.acc.ID)
}

// A conversation of an account given in part reads as its mail in the scope
// alone (ADR 0045): the user's reply in Sent, not given, moves neither its date
// nor its place, and leaves it 未回复 to the mcp role, whose views and reply
// dates read so, and whose view of who the user wrote to leaves that reply out.
func TestMCPScopeConversationOfItsMailInScope(t *testing.T) {
	mcp := WithExternalSource(bg, AuditMCP)
	e := newSendEnv(t, false)
	hour := func(h float64) string { return e.viewAt(h / 24) }
	e.put(t, "INBOX", eml("ask@x", "Erin <erin@example.com>", "alice@example.com", "Ask", hour(3), "Can you?"))
	e.put(t, "Sent", eml("re@x", "alice@example.com", "erin@example.com", "Re: Ask", hour(1), "Yes.", "In-Reply-To: <ask@x>"))
	e.put(t, "INBOX", eml("later@x", "Frank <frank@example.com>", "alice@example.com", "Later", hour(2), "Hi."))
	e.sync(t)
	require.NoError(t, e.s.SetMCPScope(bg, MCPScope{Scoped: true, Accounts: []MCPScopeAccount{{AccountID: e.acc.ID, FolderIDs: []int64{e.folderID(t, "INBOX")}}}}))
	ask := e.idOf(t, "ask@x")

	first, err := e.s.ListThreads(mcp, View{Unified: "inbox"}, "", 1)
	require.NoError(t, err)
	require.Len(t, first.Items, 1)
	assert.Equal(t, "Later", first.Items[0].Subject, "ordered by the mail in the scope")
	next, err := e.s.ListThreads(mcp, View{Unified: "inbox"}, first.NextCursor, 1)
	require.NoError(t, err)
	require.Len(t, next.Items, 1)
	assert.Equal(t, "Ask", next.Items[0].Subject)
	msg, err := e.s.GetMessageText(bg, ask)
	require.NoError(t, err)
	assert.Equal(t, msg.Date.Unix(), next.Items[0].LastDate.Unix(), "its date is the newest mail in the scope")
	all, err := e.s.ListThreads(bg, View{Unified: "inbox"}, "", 1)
	require.NoError(t, err)
	assert.Equal(t, "Ask", all.Items[0].Subject, "unscoped, the reply makes it the newest")

	shown := func(ctx context.Context, c RuleCondition) []string {
		id, err := e.s.SaveView(bg, SavedView{Name: c.Field, Icon: "team", Doc: flatDoc(MatchAll, c)})
		require.NoError(t, err)
		got, err := e.s.ViewContents(ctx, id, 50)
		require.NoError(t, err)
		var out []string
		for _, g := range got.Groups {
			for _, r := range g.Items {
				out = append(out, r.Subject)
			}
		}
		return out
	}
	assert.Equal(t, []string{"Later", "Ask"}, shown(mcp, condUnreplied), "the reply not given, Ask waits on the user")
	assert.Equal(t, []string{"Later"}, shown(bg, condUnreplied))
	assert.Empty(t, shown(mcp, cond(FieldWrote, OpIs, RuleYes)), "that the user wrote to Erin is in the reply")
	assert.Equal(t, []string{"Ask"}, shown(bg, cond(FieldWrote, OpIs, RuleYes)))

	thread := e.threadOf(t, "ask@x")
	date := Deadline{Date: e.clock.Now().AddDate(0, 0, 2).Format(time.DateOnly), MessageID: ask, Quote: "Can you?"}
	_, err = e.s.SetThreadDeadline(WithExternalSource(bg, AuditLocalAPI), thread, date)
	assert.ErrorIs(t, err, ErrDeadlineNotWaiting)
	_, err = e.s.SetThreadDeadline(mcp, thread, date)
	assert.NoError(t, err, "to the mcp role, Ask waits on the user")

	// A reply sent from here is as far outside the scope as its copy in Sent.
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "later@x"))
	require.NoError(t, err)
	require.NoError(t, e.s.Send(bg, d.ID))
	assert.Empty(t, shown(bg, condUnreplied))
	assert.Equal(t, []string{"Ask", "Later"}, shown(mcp, condUnreplied), "Ask first, by its reply date")
}

// An account given as folders and labels (ADR 0045): a message is in the
// scope when it shows in a chosen folder, wherever else it is, or carries a
// chosen label; a conversation is when one of its messages is, and shows and
// counts those only. Drafts: replies to mail in the scope and a program's new
// ones, not the user's own new ones.
func TestMCPScopeFoldersAndLabels(t *testing.T) {
	mcp := WithExternalSource(bg, AuditMCP)
	e := newSyncEnv(t, testmail.Gmail())
	for _, f := range []string{"Work", "Personal"} {
		require.NoError(t, e.im.User.Create(f, nil))
	}
	e.im.AddGmail(eml("a@x", "Bob <bob@example.com>", "alice@example.com", "Plan", "Mon, 05 Oct 2026 09:00:00 +0000", "inbox body"), nil, "INBOX", testmail.GmailAllMail)
	e.im.AddGmail(eml("b@x", "alice@example.com", "Zq7 Sent <zq7@example.com>", "Re: Plan", "Mon, 05 Oct 2026 10:00:00 +0000", "zq7 sent body",
		"In-Reply-To: <a@x>", "References: <a@x>"), []imap.Flag{imap.FlagSeen}, testmail.GmailSent, testmail.GmailAllMail)
	e.im.AddGmail(eml("c@x", "Carol <carol@example.com>", "alice@example.com", "Work item", "Mon, 05 Oct 2026 11:00:00 +0000", "work body"), nil, "Personal", "Work", testmail.GmailAllMail)
	e.im.AddGmail(eml("d@x", "Dan <dan@example.com>", "alice@example.com", "Labeled", "Mon, 05 Oct 2026 12:00:00 +0000", "labeled body"), nil, "Personal", testmail.GmailAllMail)
	e.im.AddGmail(eml("e@x", "Zq7 Private <zq7p@example.com>", "alice@example.com", "Zq7 private", "Mon, 05 Oct 2026 13:00:00 +0000", "zq7 body"), nil, "Personal", testmail.GmailAllMail)
	e.sync(t)
	l, err := e.s.CreateLabel(bg, LabelInput{Name: "Project", Color: "gray", Icon: "folder-3"})
	require.NoError(t, err)
	require.NoError(t, e.s.SetLabel(bg, []int64{e.idOf(t, "d@x")}, l.ID, true))
	inbox, work, personal := e.folderID(t, "INBOX"), e.folderID(t, "Work"), e.folderID(t, "Personal")
	require.NoError(t, e.s.SetMCPScope(bg, MCPScope{Scoped: true, Accounts: []MCPScopeAccount{{AccountID: e.acc.ID, FolderIDs: []int64{inbox, work}, LabelIDs: []int64{l.ID}}}}))
	private := e.idOf(t, "e@x")
	asMissing := func(err, missing error) {
		t.Helper()
		require.Error(t, err)
		assert.Equal(t, strings.ReplaceAll(missing.Error(), "987654", strconv.FormatInt(private, 10)), err.Error())
	}

	accs, err := e.s.ListAccounts(mcp)
	require.NoError(t, err)
	require.Len(t, accs, 1, "an account given in part is listed")
	folders, err := e.s.ListFolders(mcp, e.acc.ID)
	require.NoError(t, err)
	var names []string
	for _, f := range folders {
		names = append(names, f.Name)
	}
	assert.ElementsMatch(t, []string{"INBOX", "Work"}, names, "only the chosen folders")

	plan := e.threadOf(t, "a@x")
	th, err := e.s.GetThread(mcp, plan)
	require.NoError(t, err)
	require.Len(t, th.Messages, 1, "the reply in Sent is not chosen")
	assert.Equal(t, e.idOf(t, "a@x"), th.Messages[0].ID)
	th, err = e.s.GetThread(bg, plan)
	require.NoError(t, err)
	assert.Len(t, th.Messages, 2)

	p, err := e.s.ListThreads(mcp, View{Unified: "inbox"}, "", 50)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	assert.Equal(t, 1, p.Items[0].Count)
	assert.Equal(t, "inbox body", p.Items[0].Snippet)
	assert.Equal(t, []string{"Bob"}, p.Items[0].Participants)

	subjects := func(ctx context.Context, v View) []string {
		p, err := e.s.ListThreads(ctx, v, "", 50)
		require.NoError(t, err)
		var out []string
		for _, it := range p.Items {
			out = append(out, it.Subject)
		}
		return out
	}
	assert.Equal(t, []string{"Labeled"}, subjects(mcp, View{LabelID: l.ID}), "a chosen label reaches mail in a folder not chosen")
	assert.Equal(t, []string{"Work item"}, subjects(mcp, View{FolderID: work}), "in a chosen and an unchosen folder, it is in the scope")
	assert.Empty(t, subjects(mcp, View{FolderID: personal}), "an unchosen folder answers as a missing one")
	assert.Len(t, subjects(bg, View{FolderID: personal}), 3)

	found, err := e.s.Search(mcp, 0, "zq7", 50)
	require.NoError(t, err)
	assert.Empty(t, found)
	_, err = e.s.GetMessageText(mcp, private)
	_, missing := e.s.GetMessageText(mcp, 987654)
	asMissing(err, missing)

	reply, err := e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "a@x"))
	require.NoError(t, err)
	_, err = e.s.NewDraft(bg, e.acc.ID, "reply", private)
	require.NoError(t, err)
	_, err = e.s.NewDraft(bg, e.acc.ID, "new", 0) // the user's own
	require.NoError(t, err)
	program, err := e.s.NewDraft(mcp, e.acc.ID, "new", 0)
	require.NoError(t, err)
	ds, err := e.s.ListDrafts(mcp, e.acc.ID)
	require.NoError(t, err)
	var ids []int64
	for _, d := range ds {
		ids = append(ids, d.ID)
	}
	assert.ElementsMatch(t, []int64{reply.ID, program.ID}, ids)
	all, err := e.s.ListDrafts(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Len(t, all, 4)

	// A draft made to answer mail outside the scope would carry its headers.
	_, err = e.s.SaveDraft(mcp, Draft{AccountID: e.acc.ID, Mode: "reply", SourceMessageID: private, Subject: "x"})
	_, missing = e.s.SaveDraft(mcp, Draft{AccountID: e.acc.ID, Mode: "reply", SourceMessageID: 987654, Subject: "x"})
	asMissing(err, missing)
	all, err = e.s.ListDrafts(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Len(t, all, 4, "nothing written")
}
