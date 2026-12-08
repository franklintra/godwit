package app

import (
	"context"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
)

// The menu bar's Message commands act on the mail chosen in the list as
// its keys do (U, S, E, #), with the focus anywhere; the state it is told
// names the action each toggle takes.
func TestMenuMessageCommands(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	var told MenuState
	h.app.OnMenuState(func(s MenuState) { told = s })
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "first", "x", at(base, 1)))
	h.put(accs[0], "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "second", "x", at(base, 2)))
	h.syncNow(accs[0])
	h.waitMail("two threads", func() bool { return len(h.items()) == 2 })
	h.click("first")
	h.waitMail("first read by the reader", func() bool { return h.items()[0].Unread == 0 })
	h.until("menu told of the open mail", func() bool {
		return told.Mail && told.Reply && told.Document && told.Chosen == 1 && !told.Read && told.Star
	})
	if !told.Can[MenuArchive] || !told.Can[MenuDelete] || !told.Can[MenuJunk] || told.Can[MenuInbox] {
		t.Fatalf("actions in Inbox: %v", told.Can)
	}

	h.app.RunMenuCommand(MenuToggleRead)
	h.waitMail("first unread", func() bool { return h.items()[0].Unread == 1 })
	h.until("menu offers Mark as Read", func() bool { return told.Read })
	h.app.RunMenuCommand(MenuToggleStar)
	h.until("first starred", func() bool {
		page, err := h.env.Svc.ListMessages(context.Background(), core.View{Unified: "starred"}, "", 10)
		return err == nil && len(page.Items) == 1
	})
	h.app.RunMenuCommand(MenuArchive)
	h.waitMail("first archived", func() bool { return len(h.items()) == 1 })
	if n := h.countIn(h.folderOf(accs[0], "archive")); n != 1 {
		t.Fatalf("%d in Archive", n)
	}
}

// Reply, Reply All and Forward draft from the open mail, as ⌘R, ⇧⌘R and the
// title bar's Forward do.
func TestMenuReplyForward(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	m := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Menu Reply Test", "Body contents here", coretest.Header("Cc: carol@example.com")))
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)

	h.app.RunMenuCommand(MenuReplyAll)
	all := h.composeOpened(0)
	if d := h.draft(all); len(d.Cc) == 0 || d.Cc[0] != "carol@example.com" {
		t.Errorf("Reply All drafted cc %q", d.Cc)
	}
	h.app.RunMenuCommand(MenuForward)
	fwd := h.composeOpened(all)
	if d := h.draft(fwd); len(d.To) != 0 {
		t.Errorf("Forward drafted to %q", d.To)
	}
}

// A command nothing takes in its frame is dropped, not kept for a later
// one: Reply with no mail open must not reply to the next mail opened.
func TestMenuCommandDropped(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	h.app.RunMenuCommand(MenuReply)
	h.tt.Frame()
	h.drain()
	m := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Later", "x"))
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)
	for range 5 {
		h.tt.Frame()
		h.drain()
	}
	for _, c := range h.plat.Calls() {
		if len(c) > 12 && c[:12] == "OpenCompose " {
			t.Fatalf("a stale Reply drafted: %v", h.plat.Calls())
		}
	}
}

// With no row chosen (a mail opened from a link), the Message commands act
// on the mail the reader shows, as the title bar's buttons do.
func TestMenuActsOnReader(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	var told MenuState
	h.app.OnMenuState(func(s MenuState) { told = s })
	acc := accs[0]
	m := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Opened From A Link", "x"))
	h.app.mail.ls().sel.Clear()
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)
	h.until("menu told of the reader's mail", func() bool {
		return told.Chosen == 1 && told.Can[MenuArchive] && !told.Read && told.Star
	})
	h.app.RunMenuCommand(MenuArchive)
	h.until("archived", func() bool { return h.countIn(h.folderOf(acc, "archive")) == 1 })
}

// Move to lists the folders of the chosen mail's account as the sidebar
// does, offers those the sidebar's drop rules allow, and moves the mail
// there as a drop would.
func TestMenuMoveTo(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	var told MenuState
	h.app.OnMenuState(func(s MenuState) { told = s })
	if err := h.env.IMAP(acc.ID).User.Create("Projects", nil); err != nil {
		t.Fatal(err)
	}
	h.syncNow(acc)
	h.waitMail("Projects in the sidebar", func() bool { return h.tt.HasText("Projects") })
	m := h.deliverOne(acc, coretest.Msg("bob@example.com", acc.Email, "Move Me", "x"))
	h.openThread(m.ThreadID)
	h.seeBody(m.ID)
	var projects MenuFolder
	h.until("menu lists Projects", func() bool {
		for _, f := range told.Folders {
			if f.Label == "Projects" {
				projects = f
			}
		}
		return projects.ID != 0
	})
	inbox := h.folderOf(acc, "inbox")
	for _, f := range told.Folders {
		if f.ID == inbox.ID && f.On {
			t.Errorf("Inbox offered while the mail is in it: %v", told.Folders)
		}
		if f.Label == i18n.T("mail.folder.sent") || f.Label == i18n.T("mail.folder.drafts") {
			t.Errorf("%s listed: %v", f.Label, told.Folders)
		}
	}
	if !projects.On {
		t.Fatalf("Projects not offered: %v", told.Folders)
	}

	h.app.RunMenuMove(projects.ID)
	h.until("moved to Projects", func() bool {
		return h.countIn(core.Folder{ID: projects.ID}) == 1 && h.countIn(inbox) == 0
	})
}
