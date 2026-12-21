package app

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
)

// A refresh for events reads only what changed (changes, ADR 0051): the
// folders of the accounts whose mail changed, the rows of the changed
// threads (ThreadRows), the open thread only when it changed. These tests
// hold the App's model after each refresh to what a full reload reads from
// the backend: the folders and their counts, the starred counts, the
// list's rows, the views' badges and the open thread.

// fullModelDiff compares what the App shows with what a full reload
// reads now; "" when they are the same.
func fullModelDiff(h *harness) string {
	ctx := context.Background()
	a, p, svc := h.app, h.app.mail, h.env.Svc
	for _, acc := range a.accounts {
		fs, err := svc.ListFolders(ctx, acc.ID)
		if err != nil {
			return err.Error()
		}
		if !slices.Equal(fs, p.folders[acc.ID]) {
			return fmt.Sprintf("account %d folders %+v, full reload %+v", acc.ID, p.folders[acc.ID], fs)
		}
		n := 0
		for _, f := range fs {
			if f.Role != "junk" && f.Role != "trash" {
				n += f.Unread
			}
		}
		if a.unread[acc.ID] != n {
			return fmt.Sprintf("account %d unread %d, full reload %d", acc.ID, a.unread[acc.ID], n)
		}
	}
	byAcc, total, err := svc.StarredCounts(ctx)
	if err != nil {
		return err.Error()
	}
	nonzero := func(m map[int64]int) map[int64]int {
		return maps.Collect(func(yield func(int64, int) bool) {
			for k, v := range m {
				if v != 0 && !yield(k, v) {
					return
				}
			}
		})
	}
	if !maps.Equal(nonzero(byAcc), nonzero(p.starredUnread)) || total != p.starredUnreadTotal {
		return fmt.Sprintf("starred %v/%d, full reload %v/%d", p.starredUnread, p.starredUnreadTotal, byAcc, total)
	}
	views, err := svc.SavedViews(ctx)
	if err != nil {
		return err.Error()
	}
	for _, v := range views {
		if got, ok := p.savedView(v.ID); !ok || got.Unread != v.Unread {
			return fmt.Sprintf("view %d unread %d (%v), full reload %d", v.ID, got.Unread, ok, v.Unread)
		}
	}
	// The list: every row of the view down to the last one loaded.
	full, _, err := fetchItems(ctx, svc, p.view, true, "", 0, true)
	if err != nil {
		return err.Error()
	}
	if p.cursor != "" && len(p.items) > 0 {
		last := p.items[len(p.items)-1]
		full = slices.DeleteFunc(full, func(it mailItem) bool {
			return it.Date.Unix() < last.Date.Unix() || it.Date.Unix() == last.Date.Unix() && it.ID < last.ID
		})
	}
	if len(full) != len(p.items) {
		return fmt.Sprintf("list %v, full reload %v", rowIDs(p.items), rowIDs(full))
	}
	for i, it := range full {
		got := p.items[i]
		if got.ID != it.ID || got.Subject != it.Subject || got.Snippet != it.Snippet || !got.Date.Equal(it.Date) ||
			got.Count != it.Count || got.Unread != it.Unread || got.Flagged != it.Flagged || got.Who != it.Who ||
			!slices.EqualFunc(got.Labels, it.Labels, func(x, y core.AppliedLabel) bool { return x.LabelID == y.LabelID }) {
			return fmt.Sprintf("row %d: %+v, full reload %+v", i, got, it)
		}
	}
	// The open thread.
	if k := a.route.ThreadID; k != 0 && a.route.Page == PageMail {
		th, err := svc.GetThread(ctx, k)
		if err != nil {
			return err.Error()
		}
		r := p.reader
		if !slices.EqualFunc(r.msgs, th.Messages, func(x, y core.MessageSummary) bool {
			return x.ID == y.ID && slices.Equal(x.Flags, y.Flags) && x.FolderID == y.FolderID
		}) {
			return fmt.Sprintf("thread %d shows %v, full reload %v", k, msgKeys(r.msgs), msgKeys(th.Messages))
		}
	}
	return ""
}

func rowIDs(items []mailItem) []int64 {
	var out []int64
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func msgKeys(ms []core.MessageSummary) []string {
	var out []string
	for _, m := range ms {
		out = append(out, fmt.Sprint(m.ID, m.Flags, m.FolderID))
	}
	return out
}

// settled reports whether nothing the App reads is in flight or due.
func settled(h *harness) bool {
	p := h.app.mail
	return idle(h) && !p.readerChanges.loading && !p.reader.read.loading && p.reader.next == [2]int64{}
}

// sameAsFull lets the events of a change reach the App, its refreshes
// read and the trailing counts land, then holds the model to a full
// reload.
func sameAsFull(h *harness, step string) {
	h.t.Helper()
	deadline := h.clock.Now().Add(2 * countsEvery)
	for {
		h.waitMail(step+": the refresh read", func() bool { return settled(h) }) // an event may land meanwhile
		d := fullModelDiff(h)
		if d == "" {
			return
		}
		if h.clock.Now().After(deadline) {
			h.t.Fatalf("%s: %s", step, d)
		}
	}
}

// appendMail puts new mail on acc's server and syncs it, as a round finds it.
func appendMail(h *harness, acc core.Account, folder string, raws ...[]byte) {
	h.t.Helper()
	for _, raw := range raws {
		if _, err := h.env.IMAP(acc.ID).User.Append(folder, bytes.NewReader(raw), &imap.AppendOptions{}); err != nil {
			h.t.Fatal(err)
		}
	}
	h.syncNow(acc)
}

// inboxThreads is the threads of acc's inbox, newest first.
func inboxThreads(t *testing.T, h *harness, acc core.Account) []core.ThreadSummary {
	t.Helper()
	page, err := h.env.Svc.ListThreads(context.Background(), core.View{FolderID: h.folderOf(acc, "inbox").ID}, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	return page.Items
}

func messagesOf(t *testing.T, h *harness, thread int64) []core.MessageSummary {
	t.Helper()
	th, err := h.env.Svc.GetThread(context.Background(), thread)
	if err != nil {
		t.Fatal(err)
	}
	return th.Messages
}

// A scripted mix of changes made elsewhere (a sync, another client): new
// mail, a reply, read and star flags, a label, a delete, an archive, mail
// of another account, a round that finds nothing. After each, the App's
// model equals a full reload, and the list was read by changed row only:
// no refresh re-read the list's range.
func TestRefreshChangesEqualFullReload(t *testing.T) {
	h, svc, accs := bootHarness(t, nil, "alice@example.com", "bob@example.com")
	h.until("settled", func() bool { return settled(h) && h.app.mail.viewsKnown })
	sameAsFull(h, "boot")
	ctx := context.Background()
	alice, bob := accs[0], accs[1]
	base := time.Now().Add(-time.Hour)
	ranges := svc.list.calls.Load() - svc.rows.calls.Load()

	var raws [][]byte
	for i := range 3 {
		raws = append(raws, coretest.Msg("carol@example.com", alice.Email, fmt.Sprintf("news %d", i), "body",
			coretest.Date(base.Add(time.Duration(i)*time.Minute)), coretest.MessageID(fmt.Sprintf("news%d@x", i))))
	}
	appendMail(h, alice, "INBOX", raws...)
	sameAsFull(h, "new mail")

	appendMail(h, alice, "INBOX", coretest.Msg("dave@example.com", alice.Email, "Re: news 0", "reply",
		coretest.InReplyTo("news0@x"), coretest.Date(base.Add(10*time.Minute))))
	sameAsFull(h, "a reply")

	ts := inboxThreads(t, h, alice)
	if len(ts) < 3 {
		t.Fatalf("threads %+v", ts)
	}
	m0 := messagesOf(t, h, ts[0].ID)
	if err := h.env.Svc.SetFlags(ctx, []int64{m0[0].ID}, []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	sameAsFull(h, "read elsewhere")

	m1 := messagesOf(t, h, ts[1].ID)
	if err := h.env.Svc.SetFlags(ctx, []int64{m1[0].ID}, []string{`\Flagged`}, nil); err != nil {
		t.Fatal(err)
	}
	sameAsFull(h, "starred elsewhere")

	appendMail(h, bob, "INBOX", coretest.Msg("erin@example.com", bob.Email, "for bob", "body", coretest.Date(base.Add(20*time.Minute))))
	sameAsFull(h, "another account's mail")

	// A message that joins two listed threads merges them into one: the
	// merged-away thread is deleted, and its row must go too.
	appendMail(h, alice, "INBOX",
		coretest.Msg("carol@example.com", alice.Email, "one", "body", coretest.Date(base.Add(30*time.Minute)), coretest.MessageID("one@x")),
		coretest.Msg("dave@example.com", alice.Email, "two", "body", coretest.Date(base.Add(31*time.Minute)), coretest.MessageID("two@x")))
	sameAsFull(h, "two threads")
	before := len(inboxThreads(t, h, alice))
	appendMail(h, alice, "INBOX", coretest.Msg("erin@example.com", alice.Email, "Re: both", "reply",
		coretest.Header("In-Reply-To: <two@x>"), coretest.Header("References: <one@x> <two@x>"), coretest.Date(base.Add(32*time.Minute))))
	if after := len(inboxThreads(t, h, alice)); after != before-1 {
		t.Fatalf("no merge: %d threads, then %d", before, after)
	}
	sameAsFull(h, "a merge")

	// A round that finds nothing re-reads no row.
	rowsBefore := svc.list.calls.Load()
	h.syncNow(alice)
	sameAsFull(h, "an empty round")
	if got := svc.list.calls.Load() - rowsBefore; got != 0 {
		t.Fatalf("an empty round read the list %d times", got)
	}
	if got := svc.list.calls.Load() - svc.rows.calls.Load() - ranges; got != 0 {
		t.Fatalf("%d refreshes re-read the list's range; want the changed rows only", got)
	}
	if svc.rows.calls.Load() == 0 {
		t.Fatal("no refresh read the changed rows")
	}

	l, err := h.env.Svc.CreateLabel(ctx, core.LabelInput{Name: "todo", Color: "green", Icon: "money-dollar-circle"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.env.Svc.SetLabel(ctx, []int64{m1[0].ID}, l.ID, true); err != nil {
		t.Fatal(err)
	}
	sameAsFull(h, "a label")

	if err := h.env.Svc.Delete(ctx, []int64{m0[0].ID}); err != nil {
		t.Fatal(err)
	}
	sameAsFull(h, "a delete")

	if _, err := h.env.Svc.ArchiveThreads(ctx, []int64{ts[2].ID}); err != nil {
		t.Fatal(err)
	}
	sameAsFull(h, "an archive")
}

// The open thread is read again only when a change touched it: mail of
// another thread leaves it as it is; a flag on one of its messages reads
// it again.
func TestRefreshRereadsOpenThreadOnlyWhenChanged(t *testing.T) {
	h, svc, accs := bootHarness(t, nil, "alice@example.com")
	h.until("settled", func() bool { return settled(h) && h.app.mail.viewsKnown })
	alice := accs[0]
	ctx := context.Background()
	ts := inboxThreads(t, h, alice)
	open := ts[0]
	h.app.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}, ThreadID: open.ID})
	// Opening marks the thread read: its event's refresh is due, so fire it
	// (waitMail), or settled waits on it for ever.
	h.waitMail("the thread", func() bool {
		return settled(h) && h.app.mail.reader.key[0] == open.ID && len(h.app.mail.reader.msgs) > 0
	})
	sameAsFull(h, "opened")

	reads := svc.thread.calls.Load()
	appendMail(h, alice, "INBOX", coretest.Msg("carol@example.com", alice.Email, "other", "body"))
	sameAsFull(h, "another thread's mail")
	if got := svc.thread.calls.Load() - reads; got != 0 {
		t.Fatalf("mail of another thread read the open thread %d times", got)
	}

	ms := messagesOf(t, h, open.ID)
	if err := h.env.Svc.SetFlags(ctx, []int64{ms[0].ID}, []string{`\Flagged`}, nil); err != nil {
		t.Fatal(err)
	}
	sameAsFull(h, "a flag in the open thread")
	if got := svc.thread.calls.Load() - reads; got < 1 {
		t.Fatal("a change of the open thread did not read it again")
	}
}

// An open thread that a merge deletes is read again: the merge names it as
// changed, not only the thread it joins.
func TestRefreshMergeRereadsOpenThread(t *testing.T) {
	h, svc, accs := bootHarness(t, nil, "alice@example.com")
	h.until("settled", func() bool { return settled(h) && h.app.mail.viewsKnown })
	alice := accs[0]
	base := time.Now().Add(-time.Hour)
	appendMail(h, alice, "INBOX",
		coretest.Msg("carol@example.com", alice.Email, "one", "body", coretest.Date(base), coretest.MessageID("one@x")),
		coretest.Msg("dave@example.com", alice.Email, "two", "body", coretest.Date(base.Add(time.Minute)), coretest.MessageID("two@x")))
	sameAsFull(h, "two threads")
	var open int64 // the larger id: a merge keeps the smaller
	for _, th := range inboxThreads(t, h, alice) {
		if th.Subject == "one" || th.Subject == "two" {
			open = max(open, th.ID)
		}
	}
	h.app.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}, ThreadID: open})
	h.waitMail("the thread", func() bool {
		return settled(h) && h.app.mail.reader.key[0] == open && len(h.app.mail.reader.msgs) > 0
	})
	sameAsFull(h, "opened")
	reads := svc.thread.calls.Load()
	appendMail(h, alice, "INBOX", coretest.Msg("erin@example.com", alice.Email, "Re: both", "reply",
		coretest.Header("In-Reply-To: <two@x>"), coretest.Header("References: <one@x> <two@x>"), coretest.Date(base.Add(2*time.Minute))))
	if _, err := h.env.Svc.GetThread(context.Background(), open); err == nil {
		t.Fatal("the open thread was not merged away")
	}
	// The merge's events may land after a first settled frame: wait for the
	// reader's read (a full reload cannot read the deleted thread either).
	h.waitMail("a merge: the open thread read again", func() bool { return settled(h) && svc.thread.calls.Load() > reads })
}

// A generation the journal no longer holds (Reset) reads everything
// again, as before the journal: the list's whole range, every folder.
func TestRefreshResetReadsEverything(t *testing.T) {
	h, svc, accs := bootHarness(t, nil, "alice@example.com", "bob@example.com")
	h.until("settled", func() bool { return settled(h) && h.app.mail.viewsKnown })
	sameAsFull(h, "boot")
	alice := accs[0]
	h.app.mail.listSince, h.app.loadSince, h.app.mail.readerSince = 1, 1, 1 // below the journal's first generation
	ranges, folders := svc.list.calls.Load()-svc.rows.calls.Load(), svc.folders.calls.Load()
	ms := messagesOf(t, h, inboxThreads(t, h, alice)[0].ID)
	if err := h.env.Svc.SetFlags(context.Background(), []int64{ms[0].ID}, []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	sameAsFull(h, "after a Reset")
	if got := svc.list.calls.Load() - svc.rows.calls.Load() - ranges; got < 1 {
		t.Fatal("a Reset did not read the list's range")
	}
	if got := svc.folders.calls.Load() - folders; got < 2 {
		t.Fatalf("a Reset read %d accounts' folders, want both", got)
	}
	if h.app.mail.listSince <= 1 || h.app.loadSince <= 1 {
		t.Fatalf("generations %d, %d after the Reset", h.app.mail.listSince, h.app.loadSince)
	}
}

// A refresh for one account's mail reads that account's folders only.
func TestRefreshReadsChangedAccountFolders(t *testing.T) {
	h, svc, accs := bootHarness(t, nil, "alice@example.com", "bob@example.com")
	h.until("settled", func() bool { return settled(h) && h.app.mail.viewsKnown })
	h.advance(countsEvery) // the counts are due at the next mail change
	before := svc.folders.calls.Load()
	ms := messagesOf(t, h, inboxThreads(t, h, accs[1])[0].ID)
	if err := h.env.Svc.SetFlags(context.Background(), []int64{ms[0].ID}, []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	sameAsFull(h, "bob's mail read")
	if got := svc.folders.calls.Load() - before; got < 1 || got > 2 {
		t.Fatalf("one account's change read %d folder lists, want that account's (load and list at most)", got)
	}
}

// Marking a mail read here shows it at once in the counts and the row,
// before any read: the refresh after the write reads the real ones.
func TestMarkReadPatchesCountsAtOnce(t *testing.T) {
	h, _, accs := bootHarness(t, nil, "alice@example.com")
	h.until("settled", func() bool { return settled(h) && h.app.mail.viewsKnown })
	alice := accs[0]
	p := h.app.mail
	inbox := h.folderOf(alice, "inbox")
	ms := messagesOf(t, h, inboxThreads(t, h, alice)[0].ID)
	if slices.Contains(ms[0].Flags, `\Seen`) {
		t.Fatal("the mail is read already")
	}
	f, _ := p.folder(inbox.ID)
	before, rowBefore := f.Unread, p.items[0].Unread
	p.patchRead(ms[:1])
	f, _ = p.folder(inbox.ID)
	if f.Unread != before-1 || p.items[0].Unread != rowBefore-1 || h.app.unread[alice.ID] != before-1 || h.app.inboxUnread != before-1 {
		t.Fatalf("after the patch: folder %d (was %d), row %d (was %d), account %d, inbox %d",
			f.Unread, before, p.items[0].Unread, rowBefore, h.app.unread[alice.ID], h.app.inboxUnread)
	}
	if err := h.env.Svc.SetFlags(context.Background(), []int64{ms[0].ID}, []string{`\Seen`}, nil); err != nil {
		t.Fatal(err)
	}
	sameAsFull(h, "the write landed")
}

// mergeRows keeps the list a full read of its range would give: random
// lists, random changed ids, rows that come, go, or move within, into or
// out of the loaded range.
func TestMergeRowsMatchesFullRead(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for round := range 500 {
		// The view's rows before and after the change, by id.
		before, after := map[int64]int64{}, map[int64]int64{} // id -> date
		for id := int64(1); id <= 40; id++ {
			if r.IntN(3) > 0 {
				before[id] = 1_700_000_000 + r.Int64N(20)*60 // ties on purpose
			}
		}
		var changed []int64
		maps.Copy(after, before)
		for id := int64(1); id <= 45; id++ {
			if r.IntN(4) != 0 {
				continue
			}
			changed = append(changed, id)
			switch r.IntN(3) {
			case 0:
				delete(after, id)
			default:
				after[id] = 1_700_000_000 + r.Int64N(20)*60
			}
		}
		sorted := func(m map[int64]int64) []mailItem {
			var out []mailItem
			for id, d := range m {
				out = append(out, mailItem{ID: id, Thread: true, Date: time.Unix(d, 0)})
			}
			slices.SortFunc(out, func(a, b mailItem) int {
				if a.Date.Unix() != b.Date.Unix() {
					return int(b.Date.Unix() - a.Date.Unix())
				}
				return int(b.ID - a.ID)
			})
			return out
		}
		all := sorted(before)
		loaded := len(all)
		bounded := r.IntN(2) == 0 && loaded > 0
		if bounded {
			loaded = 1 + r.IntN(len(all))
		}
		old := all[:loaded]
		var rows []mailItem
		for _, it := range sorted(after) {
			if slices.Contains(changed, it.ID) {
				rows = append(rows, it)
			}
		}
		got := mergeRows(old, rows, changed, bounded)
		want := sorted(after)
		if bounded && len(old) > 0 {
			last := old[len(old)-1]
			want = slices.DeleteFunc(want, func(it mailItem) bool {
				return it.Date.Unix() < last.Date.Unix() || it.Date.Unix() == last.Date.Unix() && it.ID < last.ID
			})
		}
		if !slices.Equal(rowIDs(got), rowIDs(want)) {
			t.Fatalf("round %d (bounded %v, %d loaded): got %v, want %v", round, bounded, loaded, rowIDs(got), rowIDs(want))
		}
	}
}
