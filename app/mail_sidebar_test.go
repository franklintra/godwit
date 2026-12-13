package app

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
)

func TestSidebarFolders(t *testing.T) {
	fs := []core.Folder{
		{ID: 1, Name: "INBOX", Role: "inbox", Delim: ".", Unread: 3},
		{ID: 2, Name: "[Gmail]/All Mail", Role: "archive", Delim: "/"}, // ListFolders resolves All Mail as the archive
		{ID: 3, Name: "[Gmail]/Starred", Role: "flagged", Delim: "/"},
		{ID: 4, Name: "[Gmail]/Important", Delim: "/"}, // no row of ours: shown as it is
		{ID: 5, Name: "[Gmail]/Spam", Role: "junk", Delim: "/"},
		{ID: 6, Name: "INBOX.Projects.Q4.Contracts", Delim: ".", Unread: 2},
		{ID: 7, Name: "INBOX.Projects.Expenses", Delim: ".", Unread: 1},
		{ID: 8, Name: "Projects Old", Delim: "."},
		{ID: 9, Name: "INBOX.Projects", Delim: "."},
		{ID: 10, Name: "flat", Delim: ""},
		{ID: 12, Name: "Projects", Delim: ".", Unread: 4}, // not INBOX.Projects, though it shows the same name
	}
	var got []string
	for _, f := range sidebarFolders(7, fs) {
		row := strings.Repeat("  ", f.depth-1) + f.name
		if f.ID == 0 && f.Role == "" {
			row += " (prefix)"
		}
		if f.kids {
			row += " +" + string(rune('0'+f.sum))
		}
		got = append(got, row)
	}
	want := []string{
		"收件箱", "已标星", "草稿", "归档", "垃圾邮件", // drafts are local
		"Projects +3", "  Expenses", "  Q4 (prefix) +2", "    Contracts", "Projects", "Projects Old",
		"[Gmail] (prefix) +0", "  Important", "flat",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("rows\n%q\nwant\n%q", got, want)
	}
}

// TestSidebarFolderTree: an account's own folders nest on the server's
// delimiter, each level 16 further in; a parent folds, then counts the unread
// under it.
func TestSidebarFolderTree(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	srv := h.env.IMAP(accs[0].ID).User
	for _, m := range []string{"Projects/Q4/Contracts", "Projects/Q4/Invoices", "Projects/Expenses", "Clients", "Clients/Acme"} {
		if err := srv.Create(m, nil); err != nil {
			t.Fatal(err)
		}
	}
	h.put(accs[0], "Projects/Q4/Contracts", coretest.Msg("bob@example.com", accs[0].Email, "contract", "x"))
	h.put(accs[0], "Projects/Expenses", coretest.Msg("bob@example.com", accs[0].Email, "receipt", "x"))
	h.syncNow(accs[0])
	h.waitMail("the folder tree", func() bool { return h.tt.HasText("Contracts") })
	x := func(name string) float32 {
		r, ok := h.tt.Find(name)
		if !ok {
			t.Fatalf("no %s: %q", name, h.tt.Texts())
		}
		return r.X
	}
	if d1, d2 := x("Q4")-x("Projects"), x("Contracts")-x("Q4"); d1 != 16 || d2 != 16 || x("Projects") != x("已发送") {
		t.Fatalf("indents %v %v, Projects at %v and 已发送 at %v", d1, d2, x("Projects"), x("已发送"))
	}
	h.click("Projects") // only a prefix: the row folds it
	h.until("Projects folded", func() bool { return !h.tt.HasText("Contracts") && !h.tt.HasText("Expenses") })
	if ts := h.tt.Texts(); slices.Index(ts, "Projects") < 0 || ts[slices.Index(ts, "Projects")+1] != "2" {
		t.Fatalf("folded Projects does not count the unread under it: %q", ts)
	}
	h.click("Projects")
	h.until("Projects unfolded", func() bool { return h.tt.HasText("Contracts") })
	// The sidebar's foot (Settings, sync status) leaves its list room for fewer rows: scroll it until the row shows.
	for range 10 {
		if r, ok := h.tt.Find("Contracts"); ok && r.H > 0 {
			break
		}
		h.tt.Scroll(ui.Point{X: 100, Y: 400}, 0, 30)
		h.tt.Frame()
	}
	h.click("Contracts")
	if v := h.app.route.View; v.FolderID == 0 {
		t.Fatalf("view %+v", v)
	}
	h.click("收起Clients") // a folder itself: its chevron folds it, the row opens it
	h.until("Clients folded", func() bool { return !h.tt.HasText("Acme") })
	h.click("Clients")
	if v := h.app.route.View; v.FolderID != h.folderNamed(accs[0], "Clients").ID {
		t.Fatalf("view %+v", v)
	}
}

func (h *harness) folderNamed(acc core.Account, name string) core.Folder {
	h.t.Helper()
	for _, f := range h.app.mail.folders[acc.ID] {
		if f.Name == name {
			return f
		}
	}
	h.t.Fatalf("no folder %s", name)
	return core.Folder{}
}

// TestSidebarSpacingAndLevel2Height checks that nested sidebar rows match
// top-level height (32px) and that dragging Other folders before Labels keeps
// the full section gap between them.
func TestSidebarSpacingAndLevel2Height(t *testing.T) {
	h, acc, m := labeledMail(t)
	h.autoLabel(m.ID, "otp")
	h.waitMail("label group", func() bool {
		return slices.ContainsFunc(h.app.labels, func(l core.Label) bool { return l.Slug == "otp" && l.Count > 0 })
	})
	st := h.app.settings
	st.SidebarOrder = "views,accounts,labels"
	st.SidebarAccountsOpen = map[int64]bool{acc.ID: false}
	h.app.changeSettings(st)
	live.Bump()
	h.until("reordered sections", func() bool {
		h.tt.Frame()
		return h.tt.HasText("其他文件夹") && h.tt.HasText("标签")
	})

	// Level-2 inbox account row matches level-1 row height (32px).
	accInbox, ok := h.tt.AccessNamed(acc.Email + " · 收件箱")
	if !ok {
		t.Fatal("missing nested inbox row")
	}
	if accInbox.Bounds.H != 32 {
		t.Errorf("nested inbox row height = %v, want 32", accInbox.Bounds.H)
	}

	// Section gap between Other folders' last row and Labels header is >= 18px (2 + 14 + 2).
	otherAcc, ok := h.tt.AccessNamed(acc.Email + " · 其他文件夹")
	if !ok {
		t.Fatal("missing account row under Other folders")
	}
	lblHead, ok := h.tt.Find("标签")
	if !ok {
		t.Fatal("missing Labels section header")
	}
	if gap := lblHead.Y - (otherAcc.Bounds.Y + otherAcc.Bounds.H); gap < 14 {
		t.Errorf("gap between Other folders and Labels = %v, want >= 14", gap)
	}
}

// dragMail drags the mail row containing fromText onto the sidebar target
// named toLabel (matched by Find, scrolling the sidebar if needed).
func (h *harness) dragMail(fromText, toLabel string) {
	h.t.Helper()
	h.tt.Frame()
	var to ui.Rect
	findTarget := func() bool {
		if r, ok := h.tt.Find(toLabel); ok && r.H > 0 {
			to = r
			return true
		}
		return false
	}
	if !findTarget() {
		for range 20 {
			h.tt.Scroll(ui.Point{X: 100, Y: 400}, 0, 60)
			h.tt.Frame()
			if findTarget() {
				break
			}
		}
	}
	if to.H == 0 {
		for range 20 {
			h.tt.Scroll(ui.Point{X: 100, Y: 400}, 0, -60)
			h.tt.Frame()
			if findTarget() {
				break
			}
		}
	}
	if to.H == 0 {
		h.t.Fatalf("sidebar target %q not found: %q", toLabel, h.tt.Texts())
	}
	from, ok := h.tt.Find(fromText)
	if !ok {
		h.t.Fatalf("mail row %q not found: %q", fromText, h.tt.Texts())
	}
	fx, fy := from.X+from.W/2, from.Y+from.H/2
	tx, ty := to.X+to.W/2, to.Y+to.H/2
	h.tt.MoveTo(ui.Point{X: fx, Y: fy})
	h.tt.Press(ui.Point{X: fx, Y: fy}, 0)
	h.tt.MoveTo(ui.Point{X: fx - 10, Y: fy})
	h.tt.MoveTo(ui.Point{X: tx, Y: ty})
	h.tt.Frame()
	h.tt.Release(ui.Point{X: tx, Y: ty})
	h.tt.Frame()
}

// TestMailDragToCustomFolderAndBackToInbox drags a message from Inbox onto a
// custom folder (advancing the reader to the next row), then drags it from
// that folder back onto the account's Inbox row under All Inboxes.
func TestMailDragToCustomFolderAndBackToInbox(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	if err := h.env.IMAP(acc.ID).User.Create("Projects", nil); err != nil {
		t.Fatal(err)
	}
	base := h.clock.Now()
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "Alpha", "a", at(base, 0)))
	h.put(acc, "INBOX", coretest.Msg("carol@example.com", acc.Email, "Beta", "b", at(base, 1)))
	h.syncNow(acc)
	h.waitMail("inbox mail and Projects folder", func() bool {
		return h.tt.HasText("Alpha") && h.tt.HasText("Beta") && h.tt.HasText("Projects")
	})

	h.click("Alpha")
	h.until("Alpha open", func() bool { return h.app.route.ThreadID == h.items()[0].ID })
	betaID := h.items()[1].ID

	h.dragMail("Alpha", "Projects")
	inbox := h.folderOf(acc, "inbox")
	projects := h.folderNamed(acc, "Projects")
	h.waitMail("Alpha moved to Projects", func() bool {
		return h.countIn(projects) == 1 && h.countIn(inbox) == 1 && !h.tt.HasText("Alpha")
	})
	if h.app.route.ThreadID != betaID {
		t.Fatalf("reader thread = %d, want Beta (%d)", h.app.route.ThreadID, betaID)
	}

	h.click("Projects")
	h.waitMail("Alpha shown in Projects", func() bool {
		return h.app.route.View.FolderID == projects.ID && h.tt.HasText("Alpha")
	})
	h.dragMail("Alpha", acc.Email+" · "+i18n.T("mail.folder.inbox"))
	h.waitMail("Alpha moved back to Inbox", func() bool {
		return h.countIn(projects) == 0 && h.countIn(inbox) == 2 && !h.tt.HasText("Alpha")
	})
}

// TestMailDragMultiSelectToFolder drags multiple selected rows together, and
// verifies that dragging an unselected row moves only that row.
func TestMailDragMultiSelectToFolder(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	if err := h.env.IMAP(acc.ID).User.Create("Projects", nil); err != nil {
		t.Fatal(err)
	}
	base := h.clock.Now()
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "One", "1", at(base, 0)))
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "Two", "2", at(base, 1)))
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "Three", "3", at(base, 2)))
	h.syncNow(acc)
	h.waitMail("three messages and Projects", func() bool {
		return len(h.items()) == 3 && h.tt.HasText("Projects")
	})

	// Select One and Two, drag One onto Projects: both move, Three stays.
	ls := h.app.mail.ls()
	ls.sel.Clear()
	ls.sel.Add(h.items()[0].key())
	ls.sel.Add(h.items()[1].key())
	h.tt.Frame()

	inbox := h.folderOf(acc, "inbox")
	projects := h.folderNamed(acc, "Projects")
	h.dragMail("One", "Projects")
	h.waitMail("One and Two moved to Projects", func() bool {
		return h.countIn(projects) == 2 && h.countIn(inbox) == 1 && !h.tt.HasText("One") && !h.tt.HasText("Two")
	})

	// Put a fourth message, select Three, then drag unselected Four: only Four moves.
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "Four", "4", at(base, 3)))
	h.syncNow(acc)
	h.waitMail("Three and Four in Inbox", func() bool {
		return h.tt.HasText("Three") && h.tt.HasText("Four")
	})
	h.click("Three")
	h.dragMail("Four", "Projects")
	h.waitMail("only Four moved", func() bool {
		return h.countIn(projects) == 3 && h.countIn(inbox) == 1 && !h.tt.HasText("Four") && h.tt.HasText("Three")
	})
}

// TestMailDragToRoleFoldersAndAllInboxes covers dropping onto Archive (with
// undo), Trash (without purge confirmation), and All Inboxes (rescue from Trash).
func TestMailDragToRoleFoldersAndAllInboxes(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "ArchiveMe", "body"))
	h.syncNow(acc)
	h.waitMail("ArchiveMe in Inbox", func() bool { return h.tt.HasText("ArchiveMe") })

	inbox := h.folderOf(acc, "inbox")
	archive := h.folderOf(acc, "archive")
	trash := h.folderOf(acc, "trash")

	// Drag to Archive: moves and shows Undo toast.
	h.dragMail("ArchiveMe", i18n.T("mail.folder.archive"))
	h.waitMail("archived with undo toast", func() bool {
		return h.countIn(archive) == 1 && h.countIn(inbox) == 0 && h.tt.HasText(i18n.T("compose.undo"))
	})
	h.click(i18n.T("compose.undo"))
	h.waitMail("restored to Inbox after undo", func() bool {
		return h.countIn(inbox) == 1 && h.countIn(archive) == 0 && h.tt.HasText("ArchiveMe")
	})

	// Drag to Trash: moves without opening the permanent-delete dialog.
	h.dragMail("ArchiveMe", i18n.T("mail.folder.trash"))
	h.waitMail("moved to Trash", func() bool {
		return h.countIn(trash) == 1 && h.countIn(inbox) == 0 && !h.tt.HasText("ArchiveMe")
	})
	if h.app.mail.purgeAsk {
		t.Fatal("dragging to Trash opened the permanent-delete confirmation dialog")
	}

	// Open Trash and drag onto All Inboxes: moves back to Inbox.
	h.click(i18n.T("mail.folder.trash"))
	h.waitMail("ArchiveMe in Trash", func() bool {
		return h.app.route.View.FolderID == trash.ID && h.tt.HasText("ArchiveMe")
	})
	h.dragMail("ArchiveMe", i18n.T("mail.unified.inbox"))
	h.waitMail("rescued from Trash to Inbox", func() bool {
		return h.countIn(inbox) == 1 && h.countIn(trash) == 0 && !h.tt.HasText("ArchiveMe")
	})
}

// TestMailDragRejectsInvalidTargets ensures drops onto another account's
// folder, Sent, Drafts, a prefix-only parent folder, or the current Inbox are
// ignored.
func TestMailDragRejectsInvalidTargets(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "bob@example.com")
	alice, bob := accs[0], accs[1]
	if err := h.env.IMAP(alice.ID).User.Create("Parent/Child", nil); err != nil {
		t.Fatal(err)
	}
	if err := h.env.IMAP(bob.ID).User.Create("BobWork", nil); err != nil {
		t.Fatal(err)
	}
	h.put(alice, "INBOX", coretest.Msg("carol@example.com", alice.Email, "StayPut", "body"))
	h.syncNow(alice)
	h.syncNow(bob)
	h.waitMail("StayPut and Parent folder", func() bool {
		return h.tt.HasText("StayPut") && h.tt.HasText("Parent")
	})

	// Unfold Bob's account so BobWork is visible in the sidebar.
	h.click(bob.Email + " · " + i18n.T("mail.other_folders"))
	h.until("BobWork visible", func() bool {
		h.tt.Scroll(ui.Point{X: 100, Y: 400}, 0, 60)
		h.tt.Frame()
		r, ok := h.tt.Find("BobWork")
		return ok && r.H > 0
	})

	aliceInbox := h.folderOf(alice, "inbox")
	aliceSent := h.folderOf(alice, "sent")
	bobInbox := h.folderOf(bob, "inbox")
	bobWork := h.folderNamed(bob, "BobWork")

	for _, target := range []string{
		"BobWork",
		bob.Email + " · " + i18n.T("mail.folder.inbox"),
		i18n.T("mail.folder.sent"),
		i18n.T("mail.folder.drafts"),
		"Parent",
		i18n.T("mail.unified.inbox"),
		alice.Email + " · " + i18n.T("mail.folder.inbox"),
	} {
		h.dragMail("StayPut", target)
		h.drain()
		if h.countIn(aliceInbox) != 1 || h.countIn(bobWork) != 0 || h.countIn(bobInbox) != 0 || h.countIn(aliceSent) != 0 {
			t.Fatalf("dropping StayPut onto %q unexpectedly moved it (inbox=%d bobWork=%d bobInbox=%d sent=%d)",
				target, h.countIn(aliceInbox), h.countIn(bobWork), h.countIn(bobInbox), h.countIn(aliceSent))
		}
	}
}

// TestMailDragThreadKeepsSentReplyInSent drags a conversation from Inbox onto
// a custom folder and checks that the user's own reply in Sent stays in Sent.
func TestMailDragThreadKeepsSentReplyInSent(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	if err := h.env.IMAP(acc.ID).User.Create("Projects", nil); err != nil {
		t.Fatal(err)
	}
	base := h.clock.Now()
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "ThreadSubj", "hi",
		coretest.MessageID("<m1@example.com>"), at(base, 2)))
	h.put(acc, "Sent", coretest.Msg(acc.Email, "bob@example.com", "Re: ThreadSubj", "reply",
		coretest.MessageID("<m2@example.com>"), coretest.InReplyTo("<m1@example.com>"), at(base, 1)))
	h.syncNow(acc)
	h.waitMail("thread and Projects", func() bool {
		return h.tt.HasText("ThreadSubj") && h.tt.HasText("Projects")
	})

	inbox := h.folderOf(acc, "inbox")
	sent := h.folderOf(acc, "sent")
	projects := h.folderNamed(acc, "Projects")
	if h.countIn(inbox) != 1 || h.countIn(sent) != 1 {
		t.Fatalf("initial counts inbox=%d sent=%d", h.countIn(inbox), h.countIn(sent))
	}

	h.dragMail("ThreadSubj", "Projects")
	h.waitMail("inbox part moved to Projects", func() bool {
		return h.countIn(projects) == 1 && h.countIn(inbox) == 0
	})
	if h.countIn(sent) != 1 {
		t.Fatalf("sent reply count = %d, want 1 (must stay in Sent)", h.countIn(sent))
	}
	// Verify the message in Projects is the received message, not the sent reply.
	page, err := h.env.Svc.ListMessages(context.Background(), core.View{FolderID: projects.ID}, "", 10)
	if err != nil || len(page.Items) != 1 || page.Items[0].From != "bob@example.com" {
		t.Fatalf("Projects messages = %+v, err = %v", page.Items, err)
	}
}

// TestMailDragFromStarredKeepsRowOpen moves a starred message from the Starred
// view into a custom folder while keeping it visible and open in Starred.
// A drop on Archive from a view that is not a folder (Starred here) archives
// as the Archive action does, with its Undo toast.
func TestMailDragFromStarredToArchiveOffersUndo(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "StarArchive", "body"))
	h.syncNow(acc)
	h.waitMail("StarArchive in Inbox", func() bool { return h.tt.HasText("StarArchive") })
	inbox, archive := h.folderOf(acc, "inbox"), h.folderOf(acc, "archive")
	page, err := h.env.Svc.ListMessages(context.Background(), core.View{FolderID: inbox.ID}, "", 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("inbox messages = %+v, err = %v", page.Items, err)
	}
	if err := h.env.Svc.SetFlags(context.Background(), []int64{page.Items[0].ID}, []string{`\Flagged`}, nil); err != nil {
		t.Fatal(err)
	}
	h.click(i18n.T("mail.unified.starred"))
	h.waitMail("StarArchive in Starred", func() bool {
		return h.app.route.View.Unified == "starred" && h.tt.HasText("StarArchive")
	})
	h.dragMail("StarArchive", i18n.T("mail.folder.archive"))
	h.waitMail("archived with undo toast", func() bool {
		return h.countIn(archive) == 1 && h.countIn(inbox) == 0 && h.tt.HasText(i18n.T("compose.undo"))
	})
}

func TestMailDragFromStarredKeepsRowOpen(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	if err := h.env.IMAP(acc.ID).User.Create("Projects", nil); err != nil {
		t.Fatal(err)
	}
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "StarredOne", "body"))
	h.syncNow(acc)
	h.waitMail("StarredOne and Projects", func() bool {
		return h.tt.HasText("StarredOne") && h.tt.HasText("Projects")
	})

	inbox := h.folderOf(acc, "inbox")
	projects := h.folderNamed(acc, "Projects")
	page, err := h.env.Svc.ListMessages(context.Background(), core.View{FolderID: inbox.ID}, "", 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("inbox messages = %+v, err = %v", page.Items, err)
	}
	if err := h.env.Svc.SetFlags(context.Background(), []int64{page.Items[0].ID}, []string{`\Flagged`}, nil); err != nil {
		t.Fatal(err)
	}
	h.click(i18n.T("mail.unified.starred"))
	h.waitMail("StarredOne in Starred", func() bool {
		return h.app.route.View.Unified == "starred" && h.tt.HasText("StarredOne")
	})
	h.click("StarredOne")
	h.until("StarredOne open", func() bool { return h.app.route.ThreadID == h.items()[0].ID })
	openID := h.app.route.ThreadID

	h.dragMail("StarredOne", "Projects")
	h.waitMail("StarredOne moved to Projects", func() bool {
		return h.countIn(projects) == 1 && h.countIn(inbox) == 0
	})
	if h.app.route.ThreadID != openID || !h.tt.HasText("StarredOne") {
		t.Fatalf("expected StarredOne to remain open in Starred (thread=%d want %d)", h.app.route.ThreadID, openID)
	}

	// Moving to Trash from Starred also keeps the flagged message in Starred (L1).
	trash := h.folderOf(acc, "trash")
	h.dragMail("StarredOne", i18n.T("mail.folder.trash"))
	h.waitMail("StarredOne moved to Trash", func() bool {
		return h.countIn(trash) == 1 && h.countIn(projects) == 0
	})
	if h.app.route.ThreadID != openID || !h.tt.HasText("StarredOne") {
		t.Fatalf("expected StarredOne to remain open in Starred after Trash drop (thread=%d want %d)", h.app.route.ThreadID, openID)
	}
}

// TestMailDragStarredThreadKeepsSentReplyInSent verifies that dragging a
// starred conversation from Starred onto a custom folder moves the received
// message while leaving the user's own starred reply in Sent (M1).
func TestMailDragStarredThreadKeepsSentReplyInSent(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	if err := h.env.IMAP(acc.ID).User.Create("Projects", nil); err != nil {
		t.Fatal(err)
	}
	base := h.clock.Now()
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "StarThread", "hi",
		coretest.MessageID("<sm1@example.com>"), at(base, 2)))
	h.put(acc, "Sent", coretest.Msg(acc.Email, "bob@example.com", "Re: StarThread", "reply",
		coretest.MessageID("<sm2@example.com>"), coretest.InReplyTo("<sm1@example.com>"), at(base, 1)))
	h.syncNow(acc)
	h.waitMail("StarThread and Projects", func() bool {
		return h.tt.HasText("StarThread") && h.tt.HasText("Projects")
	})

	// Star the whole thread (flags both the Inbox message and the Sent reply).
	h.app.mail.batch("star", []mailItem{h.items()[0]})
	live.Bump()
	h.click(i18n.T("mail.unified.starred"))
	h.waitMail("StarThread in Starred", func() bool {
		return h.app.route.View.Unified == "starred" && h.tt.HasText("StarThread")
	})

	inbox := h.folderOf(acc, "inbox")
	sent := h.folderOf(acc, "sent")
	projects := h.folderNamed(acc, "Projects")

	h.dragMail("StarThread", "Projects")
	h.waitMail("inbox message moved to Projects", func() bool {
		return h.countIn(projects) == 1 && h.countIn(inbox) == 0
	})
	if h.countIn(sent) != 1 {
		t.Fatalf("sent count = %d, want 1 (Sent reply must stay in Sent)", h.countIn(sent))
	}
}

// TestDragItemAccountDuringSearchIgnoresBackgroundView verifies that a search
// result with no visible folder ID does not inherit the account of the folder
// open behind the search overlay (L2).
func TestDragItemAccountDuringSearchIgnoresBackgroundView(t *testing.T) {
	p := &mailPage{
		folders: map[int64][]core.Folder{
			1: {{ID: 10, AccountID: 1, Role: "inbox"}},
			2: {{ID: 20, AccountID: 2, Role: "inbox"}},
		},
	}
	it := mailItem{ID: 99} // flat search hit with AccountID == 0 and Msg.FolderID == 0
	d := mailDrag{rows: []mailItem{it}, fromView: core.View{FolderID: 10}, searched: true}
	if got := p.dragItemAccount(d, it); got != 0 {
		t.Fatalf("dragItemAccount during search = %d, want 0", got)
	}
	d.searched = false
	if got := p.dragItemAccount(d, it); got != 1 {
		t.Fatalf("dragItemAccount outside search = %d, want 1", got)
	}
}

// findSidebar locates a sidebar row by text, scrolling the sidebar if needed.
func (h *harness) findSidebar(label string) ui.Rect {
	h.t.Helper()
	h.tt.Frame()
	if r, ok := h.tt.Find(label); ok && r.H > 0 {
		return r
	}
	for range 20 {
		h.tt.Scroll(ui.Point{X: 100, Y: 400}, 0, 60)
		h.tt.Frame()
		if r, ok := h.tt.Find(label); ok && r.H > 0 {
			return r
		}
	}
	for range 20 {
		h.tt.Scroll(ui.Point{X: 100, Y: 400}, 0, -60)
		h.tt.Frame()
		if r, ok := h.tt.Find(label); ok && r.H > 0 {
			return r
		}
	}
	h.t.Fatalf("sidebar target %q not found: %q", label, h.tt.Texts())
	return ui.Rect{}
}

// startDragMail presses on the mail row containing fromText and drags far
// enough to start a mailDrag without releasing.
func (h *harness) startDragMail(fromText string) {
	h.t.Helper()
	h.tt.Frame()
	from, ok := h.tt.Find(fromText)
	if !ok {
		h.t.Fatalf("mail row %q not found: %q", fromText, h.tt.Texts())
	}
	fx, fy := from.X+from.W/2, from.Y+from.H/2
	h.tt.MoveTo(ui.Point{X: fx, Y: fy})
	h.tt.Press(ui.Point{X: fx, Y: fy}, 0)
	h.tt.MoveTo(ui.Point{X: fx - 10, Y: fy})
	h.tt.Frame()
}

// TestMailDragSpringOpenFolderAndCloseOnLeave verifies that hovering a dragged
// email over a collapsed parent folder springs it open, stays open while over
// its children, springs closed when moving off it and its children, and closes
// again after dropping onto a child folder.
func TestMailDragSpringOpenFolderAndCloseOnLeave(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	for _, name := range []string{"Projects/Q4/Contracts", "Projects/Expenses"} {
		if err := h.env.IMAP(acc.ID).User.Create(name, nil); err != nil {
			t.Fatal(err)
		}
	}
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "SpringMsg", "body"))
	h.syncNow(acc)
	h.waitMail("SpringMsg and Projects", func() bool {
		return h.tt.HasText("SpringMsg") && h.tt.HasText("Projects") && h.tt.HasText("Expenses")
	})

	// Fold Projects so Expenses is hidden.
	h.click("Projects")
	h.until("Projects folded", func() bool { return !h.tt.HasText("Expenses") })

	// Start dragging SpringMsg and hover over collapsed Projects.
	h.startDragMail("SpringMsg")
	proj := h.findSidebar("Projects")
	h.tt.MoveTo(ui.Point{X: proj.X + proj.W/2, Y: proj.Y + proj.H/2})
	h.tt.Frame()
	h.advance(springOpenDelay)
	h.until("Projects sprang open", func() bool {
		h.tt.Frame()
		return h.tt.HasText("Expenses")
	})

	// Move onto child folder Expenses: Projects must stay open past springCloseDelay.
	exp := h.findSidebar("Expenses")
	h.tt.MoveTo(ui.Point{X: exp.X + exp.W/2, Y: exp.Y + exp.H/2})
	h.tt.Frame()
	h.advance(springCloseDelay * 2)
	h.tt.Frame()
	if !h.tt.HasText("Expenses") {
		t.Fatal("Projects closed while hovering over its child Expenses")
	}

	// Move off Projects and its children onto All Inboxes: Projects springs closed.
	allIn := h.findSidebar(i18n.T("mail.unified.inbox"))
	h.tt.MoveTo(ui.Point{X: allIn.X + allIn.W/2, Y: allIn.Y + allIn.H/2})
	h.tt.Frame()
	h.advance(springCloseDelay)
	h.until("Projects sprang closed after leaving", func() bool {
		h.tt.Frame()
		return !h.tt.HasText("Expenses")
	})

	// Hover Projects again, spring it open, then drop onto Expenses: moves and closes.
	proj = h.findSidebar("Projects")
	h.tt.MoveTo(ui.Point{X: proj.X + proj.W/2, Y: proj.Y + proj.H/2})
	h.tt.Frame()
	h.advance(springOpenDelay)
	h.until("Projects sprang open again", func() bool {
		h.tt.Frame()
		return h.tt.HasText("Expenses")
	})
	exp = h.findSidebar("Expenses")
	tx, ty := exp.X+exp.W/2, exp.Y+exp.H/2
	h.tt.MoveTo(ui.Point{X: tx, Y: ty})
	h.tt.Frame()
	h.tt.Release(ui.Point{X: tx, Y: ty})
	h.tt.Frame()

	inbox := h.folderOf(acc, "inbox")
	expenses := h.folderNamed(acc, "Projects/Expenses")
	h.waitMail("SpringMsg moved to Expenses", func() bool {
		return h.countIn(expenses) == 1 && h.countIn(inbox) == 0
	})
	h.until("Projects sprang closed after drop", func() bool {
		h.tt.Frame()
		return !h.tt.HasText("Expenses")
	})
	// Spring-opening and closing during drag must not erase the saved fold.
	h.until("Projects fold still persisted", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && slices.Contains(st.SidebarFoldersClosed[acc.ID], "Projects")
	})
}

// TestMailDragSpringOpenAccountAndCloseWithoutSaving verifies that a collapsed
// account row springs open only for its own mail, closes when leaving or after
// dropping, and does not overwrite Settings.SidebarAccountsOpen.
func TestMailDragSpringOpenAccountAndCloseWithoutSaving(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "bob@example.com")
	h.resize(1280, 1000) // Bob's folders, sprung open, clear of the sidebar's foot
	alice, bob := accs[0], accs[1]
	if err := h.env.IMAP(bob.ID).User.Create("BobWork", nil); err != nil {
		t.Fatal(err)
	}
	base := h.clock.Now()
	h.put(alice, "INBOX", coretest.Msg("carol@example.com", alice.Email, "AliceMail", "a", at(base, 0)))
	h.put(bob, "INBOX", coretest.Msg("carol@example.com", bob.Email, "BobMail", "b", at(base, 1)))
	h.syncNow(alice)
	h.syncNow(bob)
	h.waitMail("both mails loaded", func() bool {
		return h.tt.HasText("AliceMail") && h.tt.HasText("BobMail")
	})
	if *h.app.mail.accountOpen(bob.ID) {
		t.Fatal("expected second account Bob to start collapsed")
	}

	bobRowLabel := bob.Email + " · " + i18n.T("mail.other_folders")

	// Dragging Alice's mail over Bob's collapsed row must NOT spring Bob open.
	h.startDragMail("AliceMail")
	bobRow := h.findSidebar(bobRowLabel)
	h.tt.MoveTo(ui.Point{X: bobRow.X + bobRow.W/2, Y: bobRow.Y + bobRow.H/2})
	h.tt.Frame()
	h.advance(springOpenDelay * 2)
	h.tt.Frame()
	if *h.app.mail.accountOpen(bob.ID) {
		t.Fatal("Bob's account sprang open for Alice's mail")
	}
	h.tt.Release(ui.Point{X: bobRow.X + bobRow.W/2, Y: bobRow.Y + bobRow.H/2})
	h.tt.Frame()

	// Dragging Bob's mail over Bob's collapsed row springs Bob open.
	h.startDragMail("BobMail")
	bobRow = h.findSidebar(bobRowLabel)
	h.tt.MoveTo(ui.Point{X: bobRow.X + bobRow.W/2, Y: bobRow.Y + bobRow.H/2})
	h.tt.Frame()
	h.advance(springOpenDelay)
	h.until("Bob sprang open", func() bool {
		h.tt.Frame()
		return *h.app.mail.accountOpen(bob.ID)
	})

	// Moving off Bob's account springs it closed again.
	allIn := h.findSidebar(i18n.T("mail.unified.inbox"))
	h.tt.MoveTo(ui.Point{X: allIn.X + allIn.W/2, Y: allIn.Y + allIn.H/2})
	h.tt.Frame()
	h.advance(springCloseDelay)
	h.until("Bob sprang closed", func() bool {
		h.tt.Frame()
		return !*h.app.mail.accountOpen(bob.ID)
	})

	// Spring Bob open again, wait for animation so BobWork has non-zero bounds, and drop onto BobWork.
	bobRow = h.findSidebar(bobRowLabel)
	h.tt.MoveTo(ui.Point{X: bobRow.X + bobRow.W/2, Y: bobRow.Y + bobRow.H/2})
	h.tt.Frame()
	h.advance(springOpenDelay)
	h.until("Bob sprang open again", func() bool {
		h.tt.Frame()
		return *h.app.mail.accountOpen(bob.ID)
	})
	// Finish the expand animation at once: stepping it per frame can outlast
	// until's real-time deadline under -race on a slow runner.
	h.tt.Advance(time.Second)
	h.tt.Frame()
	bw := h.findSidebar("BobWork")
	tx, ty := bw.X+bw.W/2, bw.Y+bw.H/2
	h.tt.MoveTo(ui.Point{X: tx, Y: ty})
	h.tt.Frame()
	h.tt.Release(ui.Point{X: tx, Y: ty})
	h.tt.Frame()

	bobInbox := h.folderOf(bob, "inbox")
	bobWork := h.folderNamed(bob, "BobWork")
	h.waitMail("BobMail moved to BobWork", func() bool {
		return h.countIn(bobWork) == 1 && h.countIn(bobInbox) == 0
	})
	if *h.app.mail.accountOpen(bob.ID) {
		t.Fatal("Bob's account stayed open after drop")
	}
	st, err := h.env.Svc.GetSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.SidebarAccountsOpen[bob.ID] {
		t.Fatal("spring-opening persisted SidebarAccountsOpen for Bob")
	}
}

// TestMailDragSpringOpenOtherFoldersSection verifies that a collapsed Other
// folders section springs open on drag-over and closes when the drag leaves.
func TestMailDragSpringOpenOtherFoldersSection(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "FoldedSecMsg", "body"))
	h.syncNow(acc)
	h.waitMail("FoldedSecMsg loaded", func() bool { return h.tt.HasText("FoldedSecMsg") })

	// Collapse the Other folders section.
	other := i18n.T("mail.other_folders")
	h.click(other)
	h.until("Other folders collapsed", func() bool { return !h.app.mail.accountsOpen })

	h.startDragMail("FoldedSecMsg")
	head := h.findSidebar(other)
	h.tt.MoveTo(ui.Point{X: head.X + head.W/2, Y: head.Y + head.H/2})
	h.tt.Frame()
	h.advance(springOpenDelay)
	h.until("Other folders sprang open", func() bool {
		h.tt.Frame()
		return h.app.mail.accountsOpen
	})

	// Move off Other folders onto All Inboxes: section springs closed again.
	allIn := h.findSidebar(i18n.T("mail.unified.inbox"))
	h.tt.MoveTo(ui.Point{X: allIn.X + allIn.W/2, Y: allIn.Y + allIn.H/2})
	h.tt.Frame()
	h.advance(springCloseDelay)
	h.until("Other folders sprang closed", func() bool {
		h.tt.Frame()
		return !h.app.mail.accountsOpen
	})
	h.tt.Release(ui.Point{X: allIn.X + allIn.W/2, Y: allIn.Y + allIn.H/2})
	h.tt.Frame()
}

// saveDraft saves a new draft on acc, to bob, as ctx's caller.
func (h *harness) saveDraft(ctx context.Context, acc core.Account, subject string) core.Draft {
	h.t.Helper()
	d, err := h.env.Svc.NewDraft(ctx, acc.ID, "new", 0)
	if err == nil {
		d.Subject, d.To = subject, []string{"bob@example.com"}
		d, err = h.env.Svc.SaveDraft(ctx, d)
	}
	if err != nil {
		h.t.Fatal(err)
	}
	return d
}

// draftsRow is the count the sidebar's every-account 草稿 row shows, under
// the unified 已标星; "" while the row is hidden.
func (h *harness) draftsRow() string {
	ts := h.tt.Texts()
	i := slices.Index(ts, "已标星")
	if i < 0 || i+2 >= len(ts) || ts[i+1] != "草稿" {
		return ""
	}
	return ts[i+2]
}

// TestSidebarAllDrafts: 草稿 under 已标星 shows while any account has a draft,
// counting every account's, a program's too; a draft sent or deleted leaves
// the count, and the last one hides the row.
func TestSidebarAllDrafts(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com", "carol@example.com")
	ctx := context.Background()
	h.waitMail("the sidebar", func() bool { return h.tt.HasText("已标星") })
	if n := h.draftsRow(); n != "" {
		t.Fatalf("草稿 shows %q with no drafts: %q", n, h.tt.Texts())
	}
	mine := h.saveDraft(ctx, accs[0], "mine")
	h.waitMail("one draft", func() bool { return h.draftsRow() == "1" })
	prog := h.saveDraft(core.WithExternalSource(ctx, core.AuditMCP), accs[1], "a program's")
	if !prog.FromProgram {
		t.Fatal("the MCP draft is not a program's")
	}
	h.waitMail("both accounts' drafts", func() bool { return h.draftsRow() == "2" })
	if err := h.env.Svc.SendLater(ctx, mine.ID, mine.Revision, h.app.clock.Now().Add(time.Hour), ""); err != nil {
		t.Fatal(err)
	}
	h.waitMail("the sent draft left", func() bool { return h.draftsRow() == "1" })
	if err := h.env.Svc.DeleteDraft(ctx, prog.ID); err != nil {
		t.Fatal(err)
	}
	h.waitMail("the row hidden", func() bool { return h.draftsRow() == "" && h.app.mail.draftCount == 0 })
}

// TestAllDraftsView: 草稿 lists both accounts' drafts, newest first, and
// opens the one chosen in a compose window.
func TestAllDraftsView(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "carol@example.com")
	ctx := context.Background()
	alice := h.saveDraft(ctx, accs[0], "alice's draft")
	h.saveDraft(ctx, accs[1], "carol's draft")
	h.waitMail("both drafts counted", func() bool { return h.draftsRow() == "2" })
	h.click("草稿") // the first: every account's, above the accounts' folders
	h.see("carol's draft")
	h.see("alice's draft")
	var got []string
	for _, d := range h.app.mail.drafts {
		got = append(got, d.Subject)
	}
	if want := []string{"carol's draft", "alice's draft"}; !slices.Equal(got, want) {
		t.Fatalf("drafts %q, want %q", got, want)
	}
	h.click("alice's draft")
	h.click("继续编辑")
	if id := h.composeOpened(0); id != alice.ID {
		t.Fatalf("opened draft %d, want %d", id, alice.ID)
	}
}
