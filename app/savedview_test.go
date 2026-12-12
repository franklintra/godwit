package app

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

func (h *harness) savedViewNamed(name string) core.SavedView {
	h.t.Helper()
	var out core.SavedView
	h.waitMail("view "+name, func() bool {
		i := slices.IndexFunc(h.app.mail.views, func(b core.SavedView) bool { return b.Name == name })
		if i >= 0 {
			out = h.app.mail.views[i]
		}
		return i >= 0
	})
	return out
}

// groupOf is the group a row with subject is in, "" if it isn't listed.
func (h *harness) groupOf(subject string) string {
	for _, it := range h.items() {
		if it.Subject == subject {
			return it.Group
		}
	}
	return ""
}

// TestViewCreateFromSidebar: the views header's 新建视图 opens the editor, the preview
// follows the conditions, and 创建 shows the view with its mail grouped.
func TestViewCreateFromSidebar(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "needs a reply", "x"))
	h.put(accs[0], "INBOX", coretest.Msg("news@acme.example", "alice@example.com", "newsletter", "y", coretest.Header("List-Id: <l.example>")))
	h.put(accs[0], "INBOX", coretest.Msg("ben@other.example", "alice@example.com", "unrelated", "z"))
	h.syncNow(accs[0])

	h.headerMenu(i18n.T("view.title"), i18n.T("view.new"))
	h.see(i18n.T("view.problem.name"))
	if !h.tt.HasText(i18n.T("view.editor.create")) {
		t.Fatal("no create button")
	}
	h.click(i18n.T("settings.rules.condition.add"))
	h.app.mail.viewEdit.box.Doc.Conditions[0].Field = core.FieldFrom
	live.Bump()
	h.fill(i18n.T("settings.rules.value"), "acme.example")
	h.until("the preview", func() bool {
		h.advance(debounce)
		return h.tt.HasText("newsletter") && !h.tt.HasText("unrelated")
	})

	h.click(i18n.T("view.editor.group.add"))
	h.fill(i18n.T("view.editor.group.name"), "To reply")
	h.app.mail.viewEdit.box.Name = "Acme"
	live.Bump()
	h.click(i18n.T("view.editor.create"))

	b := h.savedViewNamed("Acme")
	h.waitMail("the view's list", func() bool {
		return h.app.mail.viewEdit == nil && h.app.route.View == savedRoute(b.ID) && len(h.items()) == 2
	})
	if got := h.groupOf("needs a reply"); got == "" || got == core.ViewGroupOther {
		t.Fatalf("needs a reply is in %q", got)
	}
	if got := h.groupOf("newsletter"); got != core.ViewGroupOther {
		t.Fatalf("newsletter is in %q", got)
	}
	h.see("To reply")
	h.see(i18n.T("view.other"))
	h.see(i18n.T("view.status.unreplied"))
}

// TestViewArchiveAndUndo: archiving takes a conversation out of a group by
// reply status, into 其他, and the toast's undo brings it back.
func TestViewArchiveAndUndo(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "needs a reply", "x"))
	h.syncNow(accs[0])
	id, err := h.env.Svc.SaveView(context.Background(), core.SavedView{Name: "Acme", Icon: "team", Doc: core.SavedViewDoc{Match: core.MatchAll,
		Conditions: []core.RuleCondition{{Field: core.FieldFrom, Op: core.OpContains, Value: "acme"}},
		Groups: []core.ViewGroup{{ID: "r", Name: "To reply", Match: core.MatchAll,
			Conditions: []core.RuleCondition{{Field: core.FieldReply, Op: core.OpIs, Value: core.ViewReplyUnreplied}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	h.savedViewNamed("Acme")
	h.click("Acme")
	h.waitMail("the group", func() bool { return h.groupOf("needs a reply") == "r" })
	if h.app.route.View != savedRoute(id) {
		t.Fatalf("route %+v", h.app.route)
	}

	h.app.mail.batch("archive", h.items())
	live.Bump()
	h.waitMail("it in 其他", func() bool { return h.groupOf("needs a reply") == core.ViewGroupOther })
	f := h.folderOf(accs[0], "archive")
	if n := h.folderOf(accs[0], "archive").Total; n != 1 {
		t.Fatalf("archive %s holds %d", f.Name, n)
	}

	h.click(i18n.T("compose.undo"))
	h.waitMail("it back", func() bool { return h.groupOf("needs a reply") == "r" })
	if n := h.folderOf(accs[0], "inbox").Total; n != 1 {
		t.Fatalf("inbox holds %d", n)
	}
}

// A group's heading counts its conversations as mail comes into the view.
func TestViewGroupHeadingCounts(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "needs a reply", "x"))
	h.syncNow(accs[0])
	if _, err := h.env.Svc.SaveView(context.Background(), core.SavedView{Name: "Acme", Icon: "team", Doc: core.SavedViewDoc{Match: core.MatchAll,
		Conditions: []core.RuleCondition{{Field: core.FieldFrom, Op: core.OpContains, Value: "acme"}},
		Groups: []core.ViewGroup{{ID: "r", Name: "To reply", Match: core.MatchAll,
			Conditions: []core.RuleCondition{{Field: core.FieldReply, Op: core.OpIs, Value: core.ViewReplyUnreplied}}}}}}); err != nil {
		t.Fatal(err)
	}
	h.savedViewNamed("Acme")
	h.click("Acme")
	count := func() string {
		xs := h.tt.Texts()
		if i := slices.Index(xs, "To reply"); i >= 0 && i+1 < len(xs) {
			return xs[i+1]
		}
		return ""
	}
	h.waitMail("the group of one", func() bool { return count() == "1" })
	h.deliverOne(accs[0], coretest.Msg("ben@acme.example", "alice@example.com", "another to answer", "x"))
	h.waitMail("the group of two", func() bool { return count() == "2" })
	i := slices.IndexFunc(h.items(), func(it mailItem) bool { return it.Subject == "another to answer" })
	h.app.mail.batch("archive", h.items()[i:i+1])
	live.Bump()
	h.waitMail("the group of one again, as it is archived", func() bool { return count() == "1" })
}

// TestViewArchiveAdvances: archiving the open conversation in a view moves
// the reader and the list's choice to the next one, and the choice outlasts
// the archive's completion.
func TestViewArchiveAdvances(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	base := h.clock.Now()
	h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "first", "x", at(base, 2)))
	h.put(accs[0], "INBOX", coretest.Msg("ben@acme.example", "alice@example.com", "second", "x", at(base, 1)))
	h.syncNow(accs[0])
	if _, err := h.env.Svc.SaveView(context.Background(), core.SavedView{Name: "Acme", Icon: "team", Doc: core.SavedViewDoc{Match: core.MatchAll,
		Conditions: []core.RuleCondition{{Field: core.FieldFrom, Op: core.OpContains, Value: "acme"}}}}); err != nil {
		t.Fatal(err)
	}
	h.savedViewNamed("Acme")
	h.click("Acme")
	h.waitMail("both", func() bool { return len(h.items()) == 2 })
	var second int64
	for _, it := range h.items() {
		if it.Subject == "second" {
			second = it.ID
		}
	}
	h.click("first")
	h.click("first") // the list has the focus again
	h.tt.Key(0, ui.KeyE)
	if r := h.app.route; r.ThreadID != second {
		t.Fatalf("the reader shows %+v, want thread %d", r, second)
	}
	h.waitMail("first archived", func() bool { return h.folderOf(accs[0], "archive").Total == 1 })
	h.tt.Frame()
	if sel := h.app.mail.ls().sel; sel.Len() != 1 || !sel.Has((mailItem{ID: second, Thread: true}).key()) {
		t.Fatalf("the list's choice holds %d, want thread %d alone", sel.Len(), second)
	}
}

// TestViewToHandleFirstRun: 待处理 is there from the first run, and a reply takes
// a mail out of it as soon as it is queued.
func TestViewToHandleFirstRun(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "needs a reply", "x"))
	h.syncNow(accs[0])
	h.waitMail("待处理", func() bool { return len(h.app.mail.views) == 1 })
	toHandle := h.app.mail.views[0]
	h.click(toHandle.Name)
	h.waitMail("the mail in it", func() bool { return h.groupOf("needs a reply") == "reply" })
	h.waitMail("its count", func() bool { b, _ := h.app.mail.savedView(toHandle.ID); return b.Unread == 1 })
	h.see(i18n.T("view.status.unreplied"))

	it := h.items()[0]
	th, err := h.env.Svc.GetThread(context.Background(), it.ID)
	if err != nil {
		t.Fatal(err)
	}
	d, err := h.env.Svc.NewDraft(context.Background(), accs[0].ID, "reply", th.Messages[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.env.Svc.Send(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	h.waitMail("it gone once queued", func() bool { return len(h.items()) == 0 })
	h.see(i18n.T("view.empty"))
}

// TestViewRefreshNotLostToCached: a refresh that reuses the views must not
// replace one still reading them: its result is dropped, so nothing would.
func TestViewRefreshNotLostToCached(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "needs a reply", "x"))
	h.syncNow(accs[0])
	p := h.app.mail
	h.waitMail("待处理", func() bool { return len(p.views) == 1 })
	h.click(p.views[0].Name)
	h.waitMail("the mail in it", func() bool { return len(h.items()) == 1 })

	p.items, p.viewGroups = nil, nil // what the list looks like just before a change shows
	p.refresh([]events.Event{{Type: events.OutboxChanged}})
	p.refresh([]events.Event{{Type: events.SyncStarted}})
	h.waitMail("the list read again", func() bool { return len(h.items()) == 1 })
}

// TestViewWhyAndRemove: in a view the reader says the status and why
// the conversation is there, and 移出 takes it out with a toast to undo.
func TestViewWhyAndRemove(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "needs a reply", "x"))
	h.syncNow(accs[0])
	if _, err := h.env.Svc.SaveView(context.Background(), core.SavedView{Name: "Acme", Icon: "team", Doc: core.SavedViewDoc{Match: core.MatchAll,
		Conditions: []core.RuleCondition{{Field: core.FieldFrom, Op: core.OpContains, Value: "acme"}}}}); err != nil {
		t.Fatal(err)
	}
	h.savedViewNamed("Acme")
	h.click("Acme")
	h.waitMail("the row", func() bool { return !h.app.mail.list.loading && len(h.items()) == 1 })
	h.app.mail.open(h.items(), 0)
	live.Bump()
	h.see(i18n.T("view.band.unreplied"))
	h.see("Acme" + "：")

	h.click(i18n.T("view.remove"))
	h.waitMail("it gone", func() bool { return len(h.items()) == 0 })
	h.click(i18n.T("compose.undo"))
	h.waitMail("it back", func() bool { return len(h.items()) == 1 })

	// Held under the pointer past its window, the toast stays but its undo goes.
	h.click(i18n.T("view.remove"))
	h.waitMail("it gone again", func() bool { return len(h.items()) == 0 })
	h.see(i18n.Tf("view.removed", "Acme"))
	h.tt.Advance(theme.MotionBase) // the toast in its place, not still coming in, before the pointer goes over it
	h.tt.Frame()
	title, _ := h.tt.Find(i18n.Tf("view.removed", "Acme"))
	h.tt.MoveTo(ui.Point{X: title.X + 1, Y: title.Y + 1})
	h.advance(viewUndoWindow + time.Second)
	h.tt.Advance(viewUndoWindow + time.Second) // the window's clock, which the toast's timer runs on
	if !h.tt.HasText(i18n.Tf("view.removed", "Acme")) || h.tt.HasText(i18n.T("compose.undo")) {
		t.Fatalf("past its window the toast offers undo: %q", h.tt.Texts())
	}
}

// TestViewSaveSearch: a search becomes a view with the same results, and a
// time filter hides the button.
func TestViewSaveSearch(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "quarterly report", "x"))
	h.put(accs[0], "INBOX", coretest.Msg("ben@other.example", "alice@example.com", "lunch", "y"))
	h.syncNow(accs[0])
	p := h.app.mail
	h.waitMail("the mail", func() bool { return len(h.items()) == 2 })
	p.searchOpen, p.query = true, "quarterly"
	p.runSearch()
	h.until("results", func() bool { h.drain(); return p.searched && len(p.results) == 1 })
	h.see(i18n.T("view.save_search"))

	p.sf.unread = true
	live.Bump() // the page follows the filters as the chips set them
	h.until("no button with unread", func() bool { return !p.savableSearch() })
	p.sf.unread = false
	p.sf.span = viewlessSpan
	live.Bump()
	h.until("no button with this year", func() bool { return !p.savableSearch() })
	p.sf.span = 3 // the last 30 days
	live.Bump()

	h.click(i18n.T("view.save_search"))
	h.see(i18n.T("view.editor.from_search"))
	h.until("the preview", func() bool {
		h.advance(debounce)
		return h.tt.HasText("quarterly report") && p.viewEdit.prev != nil
	})
	if got := p.viewEdit.box.Doc.Conditions; len(got) != 2 || got[0].Field != core.FieldAny || got[1].Field != core.FieldDate || got[1].Value != "30" {
		t.Fatalf("conditions %+v", got)
	}
	// The preview only shows: its rows have no star to toggle.
	if h.tt.HasText(i18n.T("mail.action.star")) {
		t.Errorf("the preview's row offers a star: %q", h.tt.Texts())
	}
	h.click(i18n.T("view.editor.create"))
	h.waitMail("the view", func() bool { return p.viewEdit == nil && p.savedViewID() != 0 && len(h.items()) == 1 })
}

// TestViewDeletedViewGoesToInbox: deleting the view shown leaves for the inbox.
func TestViewDeletedViewGoesToInbox(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "kept", "x"))
	h.syncNow(accs[0])
	id, err := h.env.Svc.SaveView(context.Background(), core.SavedView{Name: "Acme", Icon: "team", Doc: core.SavedViewDoc{Match: core.MatchAll,
		Conditions: []core.RuleCondition{{Field: core.FieldFrom, Op: core.OpContains, Value: "acme"}}}})
	if err != nil {
		t.Fatal(err)
	}
	h.savedViewNamed("Acme")
	h.click("Acme")
	if err := h.env.Svc.DeleteView(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	h.waitMail("the inbox", func() bool { return h.app.route.View == core.View{Unified: "inbox"} })
	h.waitMail("its mail still there", func() bool { return len(h.items()) == 1 })
}

// TestViewReopenLeavesHourly: an open view rereads with no event, so
// 等待回复 shows on time.
func TestViewRefreshesWithTime(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "kept", "x"))
	h.syncNow(accs[0])
	if _, err := h.env.Svc.SaveView(context.Background(), core.SavedView{Name: "Acme", Icon: "team", Doc: core.SavedViewDoc{Match: core.MatchAll,
		Conditions: []core.RuleCondition{{Field: core.FieldFrom, Op: core.OpContains, Value: "acme"}}}}); err != nil {
		t.Fatal(err)
	}
	h.savedViewNamed("Acme")
	h.click("Acme")
	h.waitMail("the row", func() bool { return !h.app.mail.list.loading && len(h.items()) == 1 })
	// The sync's counts are owed for countsEvery, and their refresh rereads the list.
	h.until("the trailing counts", func() bool { h.advance(countsEvery); return idle(h) && !h.app.countsOwed })
	before := h.app.mail.list.Gen()
	h.advance(time.Minute)
	if h.app.mail.list.Gen() != before {
		t.Fatalf("reread early")
	}
	h.advance(viewRefreshEvery)
	if h.app.mail.list.Gen() == before {
		t.Fatalf("no reread after %v", viewRefreshEvery)
	}
}

// TestViewFromMailAndAdd: 存为视图 fills in the sender, 添加到视图 adds a
// conversation the conditions miss, and it is listed in the editor to take back.
func TestViewFromMailAndAdd(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("Anna Park <anna@acme.example>", "alice@example.com", "from anna", "x"))
	h.put(accs[0], "INBOX", coretest.Msg("ben@other.example", "alice@example.com", "from ben", "y"))
	h.syncNow(accs[0])
	p := h.app.mail
	h.waitMail("the mail", func() bool { return len(h.items()) == 2 })
	row := func(subject string) mailItem {
		return h.items()[slices.IndexFunc(h.items(), func(it mailItem) bool { return it.Subject == subject })]
	}

	p.viewFromMail(row("from anna"))
	h.see(i18n.T("view.editor.from_mail"))
	if got := p.viewEdit.box; got.Name != "Anna Park" || len(got.Doc.Conditions) != 1 || got.Doc.Conditions[0].Value != "anna@acme.example" {
		t.Fatalf("filled in %+v", got)
	}
	h.click(i18n.T("view.editor.create"))
	b := h.savedViewNamed("Anna Park")
	h.waitMail("its list", func() bool { return p.viewEdit == nil && len(h.items()) == 1 })

	h.click(i18n.T("mail.unified.inbox"))
	h.waitMail("the inbox", func() bool { return len(h.items()) == 2 })
	p.addToView(b, []mailItem{row("from ben")})
	h.see(i18n.Tf("view.added", b.Name))

	h.click(b.Name)
	h.waitMail("both", func() bool { return p.savedViewID() == b.ID && len(h.items()) == 2 })
	if !h.items()[slices.IndexFunc(h.items(), func(it mailItem) bool { return it.Subject == "from ben" })].Manual {
		t.Fatal("from ben is not marked as added by hand")
	}
	b = h.savedViewNamed("Anna Park")
	p.editView(b)
	h.see(i18n.T("view.editor.exceptions"))
	h.see(i18n.T("view.exception.added"))
	h.click(i18n.T("compose.undo"))
	h.waitMail("it listed no more", func() bool { return p.viewEdit != nil && len(p.viewEdit.exceptions) == 0 })
	p.closeViewEditor()
	h.waitMail("one again", func() bool { return len(h.items()) == 1 })
}

// TestViewEditorLeavesToSidebarRoute: the sidebar leaves the editor even for
// the route already showing behind it.
func TestViewEditorLeavesToSidebarRoute(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "needs a reply", "x"))
	h.syncNow(accs[0])
	p := h.app.mail
	h.waitMail("the default view", func() bool { return len(p.views) == 1 })
	b := p.views[0]
	p.editView(b)
	h.see(i18n.T("common.save"))
	clickRow := func(name string) { // the title bar shows the name too
		t.Helper()
		row, ok := h.tt.AccessByRole(ui.RoleButton, name)
		if !ok {
			t.Fatalf("no sidebar row %q", name)
		}
		h.tt.ClickAt(ui.Point{X: row.Bounds.X + row.Bounds.W/2, Y: row.Bounds.Y + row.Bounds.H/2})
	}
	clickRow(b.Name)
	h.waitMail("its list", func() bool { return p.viewEdit == nil && p.savedViewID() == b.ID })

	// The same for the mailbox behind a new view's editor.
	starred, v := i18n.T("mail.unified.starred"), core.View{Unified: "starred"}
	clickRow(starred)
	h.waitMail("the mailbox", func() bool { return h.app.route.View == v })
	p.openViewEditor(newViewEditor(p))
	h.see(i18n.T("view.editor.create"))
	clickRow(starred)
	h.waitMail("the mailbox again", func() bool { return p.viewEdit == nil && h.app.route.View == v })
}

// TestViewEditorAsksBeforeLosingEdits: leaving with changes asks, whichever
// way the user leaves; leaving with none does not.
func TestViewEditorAsksBeforeLosingEdits(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "needs a reply", "x"))
	h.syncNow(accs[0])
	p := h.app.mail
	h.waitMail("the default view", func() bool { return len(p.views) == 1 })
	b := p.views[0]
	starred, there := i18n.T("mail.unified.starred"), core.View{Unified: "starred"}
	clickRow := func() {
		t.Helper()
		row, ok := h.tt.AccessByRole(ui.RoleButton, starred)
		if !ok {
			t.Fatal("no sidebar row")
		}
		h.tt.ClickAt(ui.Point{X: row.Bounds.X + row.Bounds.W/2, Y: row.Bounds.Y + row.Bounds.H/2})
		h.drain()
		h.tt.Frame()
	}

	p.editView(b)
	h.see(i18n.T("common.save"))
	h.tt.Frame() // drawing the form must not count as a change
	clickRow()
	if p.viewEdit != nil || p.viewLeave != nil || h.app.route.View != there {
		t.Fatalf("no changes, yet edit=%v asked=%v route=%+v", p.viewEdit != nil, p.viewLeave != nil, h.app.route.View)
	}

	p.editView(b)
	h.see(i18n.T("common.save"))
	p.viewEdit.box.Name = "Renamed"
	h.tt.Frame()
	drawn := func(button string) { // a dialog is modal even while it draws nothing
		t.Helper()
		h.see(button)
		for range 6 { // the scrim's fade, in steps with frames: one jump of the clock does not finish it
			h.tt.Advance(theme.MotionBase / 2)
			h.tt.Frame()
		}
		if px := h.tt.Image().RGBAAt(640, 800); px.R > 235 { // the scrim over the white panel
			t.Fatalf("%s is not drawn: %v", button, px)
		}
	}
	clickRow()
	drawn(i18n.T("view.leave.discard"))
	if h.app.route.View != savedRoute(b.ID) {
		t.Fatalf("left while asking: %+v", h.app.route.View)
	}
	h.click(i18n.T("view.leave.keep"))
	if p.viewEdit == nil || p.viewEdit.box.Name != "Renamed" || p.viewLeave != nil {
		t.Fatal("继续编辑 lost the form")
	}

	h.app.back() // not only the sidebar
	live.Bump()
	h.see(i18n.T("view.leave.discard"))
	h.click(i18n.T("view.leave.keep"))

	clickRow()
	h.click(i18n.T("view.leave.discard"))
	if p.viewEdit != nil || h.app.route.View != there {
		t.Fatalf("放弃修改 stayed: edit=%v route=%+v", p.viewEdit != nil, h.app.route.View)
	}

	p.viewDelete = &b
	live.Bump() // the dialog as the 删除 menu item opens it: 删除 may be on the page already
	drawn(i18n.T("common.delete"))
	h.click(i18n.T("common.cancel"))

	// Closing the window asks too, with the close's own dialog.
	p.editView(b)
	h.see(i18n.T("common.save"))
	p.viewEdit.box.Name = "Renamed"
	closed := false
	h.app.BeforeClose(func() { closed = true })
	h.until("the question", func() bool { return h.app.closeAsk })
	if closed {
		t.Fatal("closed without asking")
	}
	h.see(i18n.T("view.leave.desc"))
	h.click(i18n.T("close.unsaved.quit"))
	h.until("closed", func() bool { return closed })
	if p.viewEdit != nil {
		t.Fatal("the editor outlived the close")
	}
}

// TestViewRefreshesAtMidnight: 今天 turns over on time, not up to an hour late.
func TestViewRefreshesAtMidnight(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.put(accs[0], "INBOX", coretest.Msg("anna@acme.example", "alice@example.com", "kept", "x"))
	h.syncNow(accs[0])
	if _, err := h.env.Svc.SaveView(context.Background(), core.SavedView{Name: "Acme", Icon: "team", Doc: core.SavedViewDoc{Match: core.MatchAll,
		Conditions: []core.RuleCondition{{Field: core.FieldFrom, Op: core.OpContains, Value: "acme"}}}}); err != nil {
		t.Fatal(err)
	}
	h.savedViewNamed("Acme")
	h.click("Acme")
	h.waitMail("the row", func() bool { return !h.app.mail.list.loading && len(h.items()) == 1 })
	now := h.clock.Now()
	y, m, d := now.Date()
	for now.Add(viewRefreshEvery).Before(time.Date(y, m, d+1, 0, 0, 0, 0, now.Location())) {
		h.advance(viewRefreshEvery)
		now = h.clock.Now()
	}
	h.waitMail("settled", func() bool { return !h.app.mail.list.loading })
	before := h.app.mail.list.Gen()
	h.advance(time.Date(y, m, d+1, 0, 0, 2, 0, now.Location()).Sub(now))
	if h.app.mail.list.Gen() == before {
		t.Fatal("no reread just after midnight")
	}
}

// TestViewDeadlineCondition: 回复日期 starts at 有, shows its day count, says
// each choice, and a count out of range keeps the view from saving.
func TestViewDeadlineCondition(t *testing.T) {
	h, _ := mailHarness(t, nil, "alice@example.com")
	p := h.app.mail
	e := newViewEditor(p)
	cd := core.RuleCondition{Field: core.FieldDeadline}
	e.fieldChanged(&cd, core.FieldFrom)
	if cd.Op != core.OpIs || cd.Value != core.RuleYes {
		t.Fatalf("new 回复日期 condition: %+v", cd)
	}
	e.box.Name = "本周要回"
	e.box.Doc.Match = core.MatchAll
	e.box.Doc.Conditions = []core.RuleCondition{{Field: core.FieldDeadline, Op: core.OpIs, Value: "7"}}
	p.openViewEditor(e)
	h.see(i18n.T("settings.rules.field.deadline"))
	h.see(i18n.T("view.deadline.days"))
	if got := e.docProblem(); got != "" {
		t.Fatalf("problem with 7 days: %q", got)
	}
	e.box.Doc.Conditions[0].Value = "0"
	if got := e.docProblem(); got != i18n.Tf("view.problem.days", core.MaxViewDateDays) {
		t.Fatalf("problem with 0 days: %q", got)
	}
	seen := map[string]bool{}
	for _, v := range []string{core.RuleYes, core.RuleNo, core.ViewDeadlineOverdue, "7"} {
		s := h.app.viewCondText(core.RuleCondition{Field: core.FieldDeadline, Op: core.OpIs, Value: v})
		if s == "" || seen[s] || slices.Contains([]byte(s), '.') { // a key, not text
			t.Fatalf("condition text for %q: %q", v, s)
		}
		seen[s] = true
	}
}

// Switching a reply condition between 未回复 and 等待几天 sets its value to
// match, so the view saves either way.
func TestViewReplyConditionSwitchesValue(t *testing.T) {
	h, _ := mailHarness(t, nil, "alice@example.com")
	p := h.app.mail
	e := newViewEditor(p)
	e.box.Name = "待处理"
	e.box.Doc.Conditions = []core.RuleCondition{{Field: core.FieldReply, Op: core.OpIs, Value: core.ViewReplyUnreplied}}
	p.openViewEditor(e)
	unreplied, waiting := i18n.T("view.field.reply.unreplied"), i18n.T("view.field.reply.waiting")
	h.click(unreplied) // the select, by the choice it shows
	h.click(waiting)
	h.until("waiting 3 days", func() bool { cd := e.box.Doc.Conditions[0]; return cd.Op == core.OpOlderThan && cd.Value == "3" })
	h.click(waiting)
	h.click(unreplied)
	h.until("unreplied again", func() bool {
		cd := e.box.Doc.Conditions[0]
		return cd.Op == core.OpIs && cd.Value == core.ViewReplyUnreplied
	})
}

// TestViewGroupDragReorder: dragging a conversation group's grip handle
// reorders Doc.Groups cleanly.
func TestViewGroupDragReorder(t *testing.T) {
	h, _ := mailHarness(t, nil, "alice@example.com")
	p := h.app.mail
	e := newViewEditor(p)
	e.box.Name = "待处理"
	e.box.Doc.Conditions = []core.RuleCondition{{Field: core.FieldReply, Op: core.OpIs, Value: core.ViewReplyUnreplied}}
	e.box.Doc.Groups = []core.ViewGroup{
		{ID: "g1", Name: "等我回复", Match: core.MatchAll, Conditions: []core.RuleCondition{{Field: core.FieldStarred, Op: core.OpIs, Value: core.RuleYes}}},
		{ID: "g2", Name: "等对方回复", Match: core.MatchAll, Conditions: []core.RuleCondition{{Field: core.FieldWrote, Op: core.OpIs, Value: core.RuleYes}}},
	}
	p.openViewEditor(e)
	h.see(i18n.T("view.starred.yes"))
	h.see(i18n.T("view.wrote.yes"))
	in1, ok0 := h.tt.Find(i18n.T("view.editor.group.name"))
	c1, ok1 := h.tt.Find(i18n.T("view.starred.yes"))
	c2, ok2 := h.tt.Find(i18n.T("view.wrote.yes"))
	if !ok0 || !ok1 || !ok2 {
		t.Fatalf("group elements not found: ok0=%v ok1=%v ok2=%v", ok0, ok1, ok2)
	}
	// Grip sits directly left of the first group's name input; drag it down onto the second group card.
	sx, sy := in1.X-18, in1.Y+in1.H/2
	dx, dy := sx, sy+(c2.Y-c1.Y)
	h.tt.MoveTo(ui.Point{X: sx, Y: sy})
	h.tt.Press(ui.Point{X: sx, Y: sy}, 0)
	h.tt.MoveTo(ui.Point{X: sx, Y: (sy + dy) / 2})
	h.tt.MoveTo(ui.Point{X: dx, Y: dy})
	h.tt.Release(ui.Point{X: dx, Y: dy})
	h.tt.Frame()
	if got := e.box.Doc.Groups; len(got) != 2 || got[0].ID != "g2" || got[1].ID != "g1" {
		t.Fatalf("after drag reorder: %+v", got)
	}
}

// TestViewFolderConditionOffersGmailLabels: a folder condition offers every
// folder of the account, Gmail's labels among them, not only the roles; the
// view's preview, its condition text and 所有账户's names follow (#921).
func TestViewFolderConditionOffersGmailLabels(t *testing.T) {
	h, accs := mailHarness(t, []coretest.Option{coretest.WithGmail()}, "alice@gmail.com")
	if err := h.env.IMAP(accs[0].ID).User.Create("Clients/Acme", nil); err != nil {
		t.Fatal(err)
	}
	h.put(accs[0], "Clients/Acme", coretest.Msg("anna@acme.example", "alice@gmail.com", "acme invoice", "x"))
	h.put(accs[0], "INBOX", coretest.Msg("ben@other.example", "alice@gmail.com", "unrelated", "y"))
	h.syncNow(accs[0])
	p := h.app.mail
	h.waitMail("the label's folder", func() bool {
		return slices.ContainsFunc(p.folders[accs[0].ID], func(f core.Folder) bool { return f.Name == "Clients/Acme" })
	})
	label := h.folderNamed(accs[0], "Clients/Acme")
	id := strconv.FormatInt(label.ID, 10)

	offered := func(account int64) map[string]string {
		out := map[string]string{}
		for _, o := range folderOptions(h.app, p.folders, account) {
			out[o.Value] = o.Label
		}
		return out
	}
	if got := offered(accs[0].ID); got[id] != "Clients/Acme" || got["inbox"] == "" {
		t.Fatalf("the account's folder options: %v", got)
	}
	if got := offered(0)[id]; got != "Clients/Acme · "+accountName(accs[0]) {
		t.Fatalf("every account's option for the label: %q", got)
	}
	cd := core.RuleCondition{Field: core.FieldFolder, Op: core.OpIs, Value: id}
	if got := h.app.viewCondText(cd); !strings.Contains(got, "Clients/Acme") {
		t.Fatalf("condition text: %q", got)
	}

	e := newViewEditor(p)
	e.box.Name = "Acme"
	e.box.Doc.Account = accs[0].ID
	e.box.Doc.Conditions = []core.RuleCondition{cd}
	p.openViewEditor(e)
	h.see("Clients/Acme")
	h.until("the preview", func() bool {
		h.advance(debounce)
		return h.tt.HasText("acme invoice") && !h.tt.HasText("unrelated")
	})
	if got := e.docProblem(); got != "" {
		t.Fatalf("problem: %q", got)
	}
}
