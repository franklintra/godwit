package app

import (
	"context"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// setLayout changes the settings the way the settings page does.
func (h *harness) setLayout(f func(*core.Settings)) {
	h.t.Helper()
	st := h.app.settings
	f(&st)
	h.post(func() { h.app.changeSettings(st) })
	h.drain()
	h.tt.Frame()
}

// headerMenu chooses item in the menu of the sidebar section headed header.
func (h *harness) headerMenu(header, item string) {
	h.t.Helper()
	h.until("the header "+header, func() bool { _, ok := h.tt.Find(header); return ok })
	if err := h.tt.RightClick(header); err != nil {
		h.t.Fatal(err)
	}
	if err := h.tt.ChooseMenuItem(item); err != nil {
		h.t.Fatal(err)
	}
	h.drain()
	h.tt.Frame()
}

func (h *harness) top(label string) float32 {
	h.t.Helper()
	h.until("an element "+label, func() bool { _, ok := h.tt.Find(label); return ok })
	r, _ := h.tt.Find(label)
	return r.Y
}

// The sidebar's sections follow Settings.SidebarOrder.
func TestSidebarSectionOrder(t *testing.T) {
	h, _ := mailHarness(t, nil, "alice@example.com")
	views, accounts := i18n.T("view.title"), i18n.T("mail.other_folders")
	if h.top(views) > h.top(accounts) {
		t.Fatalf("by default the views (%v) come before the accounts (%v)", h.top(views), h.top(accounts))
	}
	h.setLayout(func(st *core.Settings) { st.SidebarOrder = "accounts,labels,views" })
	h.until("the accounts first", func() bool { return h.top(accounts) < h.top(views) })
}

// A list row leads with who it is with, or with the subject, as Settings.ListRowOrder says.
func TestListRowOrder(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	h.deliverOne(accs[0], coretest.Msg("bob@example.com", accs[0].Email, "Quarterly numbers", "text"))
	h.waitMail("one thread", func() bool { return len(h.items()) == 1 })
	if h.top("bob@example.com") > h.top("Quarterly numbers") {
		t.Fatal("by default the sender leads the row")
	}
	h.setLayout(func(st *core.Settings) { st.ListRowOrder = core.ListRowSubject })
	h.until("the subject first", func() bool { return h.top("Quarterly numbers") < h.top("bob@example.com") })
}

// The reading column's widest size follows Settings.ReaderWidth.
func TestReaderMaxWidth(t *testing.T) {
	h, _ := mailHarness(t, nil, "alice@example.com")
	normal := h.app.readerMaxWidth()
	if normal != theme.ReaderMaxWidth {
		t.Fatalf("default width %v", normal)
	}
	h.setLayout(func(st *core.Settings) { st.ReaderWidth = core.ReaderWidthWide })
	h.until("a wider column", func() bool { return h.app.readerMaxWidth() > normal })
	wide := h.app.readerMaxWidth()
	h.setLayout(func(st *core.Settings) { st.ReaderWidth = core.ReaderWidthFull })
	h.until("the widest column", func() bool { return h.app.readerMaxWidth() > wide })
}

// The list row and reading width choices are in Settings › General, and choosing one changes the settings.
func TestLayoutSettingsPage(t *testing.T) {
	h, _ := withAccount(t)
	p := h.openSettings("general")
	for _, key := range []string{"settings.list_order", "settings.reader_width"} {
		h.see(i18n.T(key))
	}
	p.st.ReaderWidth = core.ReaderWidthWide
	live.Bump() // as the control does
	h.drain()
	h.tt.Frame()
	if got := h.app.settings.ReaderWidth; got != core.ReaderWidthWide {
		t.Fatalf("reader width %q after choosing it", got)
	}
}

// A sidebar section's header dragged onto another's takes its place; the
// fixed rows above stay.
func TestSidebarSectionDrag(t *testing.T) {
	h, _ := mailHarness(t, nil, "alice@example.com")
	views, accounts := i18n.T("view.title"), i18n.T("mail.other_folders")
	h.top(views)
	from, _ := h.tt.Find(accounts)
	to, _ := h.tt.Find(views)
	x, y := from.X+from.W/2, from.Y+from.H/2
	h.tt.MoveTo(ui.Point{X: x, Y: y})
	h.tt.Press(ui.Point{X: x, Y: y}, 0)
	h.tt.MoveTo(ui.Point{X: x, Y: y - 10})
	h.tt.MoveTo(ui.Point{X: x, Y: to.Y + to.H/2})
	h.tt.Frame()
	h.tt.Release(ui.Point{X: x, Y: to.Y + to.H/2})
	h.until("the accounts first", func() bool { return h.app.settings.SidebarOrder == "accounts,views,labels" })
	h.until("the accounts above the views", func() bool { return h.top(accounts) < h.top(views) })
	if h.top(i18n.T("mail.compose")) > h.top(accounts) || h.top(i18n.T("mail.unified.starred")) > h.top(accounts) {
		t.Fatal("a fixed row moved below the sections")
	}
}

// A section's header menu moves it past the shown section below, skipping
// labels while none is on mail, and back up.
func TestSidebarSectionMenu(t *testing.T) {
	h, _ := mailHarness(t, nil, "alice@example.com")
	views, accounts := i18n.T("view.title"), i18n.T("mail.other_folders")
	h.top(views)
	h.headerMenu(views, i18n.T("mail.section.down"))
	h.until("the views under the accounts", func() bool { return h.app.settings.SidebarOrder == "labels,accounts,views" })
	h.until("the views drawn under", func() bool { return h.top(accounts) < h.top(views) })
	h.headerMenu(views, i18n.T("mail.section.up"))
	h.until("the views back on top", func() bool { return h.app.settings.SidebarOrder == "labels,views,accounts" })
}

// The labels header's 新建标签 opens Settings › Labels with the new label's dialog.
func TestSidebarLabelsMenuNew(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	m := h.deliverOne(accs[0], coretest.Msg("bob@example.com", accs[0].Email, "Invoice", "text"))
	if err := h.env.Svc.SetLabel(context.Background(), []int64{m.ID}, h.labels()[1].ID, true); err != nil {
		t.Fatal(err)
	}
	h.post(h.app.load)
	h.headerMenu(i18n.T("mail.labels"), i18n.T("settings.labels.new"))
	if h.app.route.Settings != "labels" {
		t.Fatalf("route %+v", h.app.route)
	}
	h.see(i18n.T("settings.labels.dialog.new"))
}

// An account's fold in the sidebar is saved in Settings.SidebarAccountsOpen and
// comes back with a fresh page; an account with no saved fold takes the default.
func TestSidebarAccountFoldSaved(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "bob@example.com")
	h.until("the first account open", func() bool { return *h.app.mail.accountOpen(accs[0].ID) })
	if *h.app.mail.accountOpen(accs[1].ID) {
		t.Fatal("the second account starts folded")
	}
	bobFolders := "bob@example.com · " + i18n.T("mail.other_folders")
	h.until("the second account's row", func() bool { _, ok := h.tt.Find(bobFolders); return ok })
	if err := h.tt.Click(bobFolders); err != nil {
		t.Fatal(err)
	}
	// changeSettings saves after it returns: wait for the store, not the window's copy
	h.until("the unfold saved", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.SidebarAccountsOpen[accs[1].ID]
	})
	restarted := newMailPage(h.app)
	if !*restarted.accountOpen(accs[1].ID) || !*restarted.accountOpen(accs[0].ID) {
		t.Fatal("after a restart the accounts the user unfolded and the first are open")
	}
	h.app.accounts = append(h.app.accounts, core.Account{ID: accs[1].ID + 100})
	live.Bump()
	if *newMailPage(h.app).accountOpen(accs[1].ID + 100) {
		t.Fatal("a new account takes the default: folded")
	}
}

// Nested user folder folds in the sidebar are saved in Settings.SidebarFoldersClosed
// and survive a fresh mailPage (as after the 5-minute hidden exit or a restart);
// expanding them again removes them so new or unfolded folders start open.
func TestSidebarFolderFoldSaved(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	for _, name := range []string{"Work", "Work/Clients", "Projects/Q4/Contracts", "Projects/Expenses"} {
		if err := h.env.IMAP(acc.ID).User.Create(name, nil); err != nil {
			t.Fatal(err)
		}
	}
	h.syncNow(acc)
	h.waitMail("nested folders loaded", func() bool {
		return h.tt.HasText("Clients") && h.tt.HasText("Contracts") && h.tt.HasText("Expenses")
	})

	// Fold a real parent folder via its chevron and a nested virtual parent by clicking its row.
	if err := h.tt.Click(i18n.Tf("mail.folder.collapse", "Work")); err != nil {
		t.Fatal(err)
	}
	h.until("Work folded", func() bool { return !h.tt.HasText("Clients") })
	if err := h.tt.Click("Q4"); err != nil {
		t.Fatal(err)
	}
	h.until("Q4 folded", func() bool { return !h.tt.HasText("Contracts") && h.tt.HasText("Expenses") })

	wantClosed := []string{"Projects\x00Q4", "Work"}
	h.until("folder folds saved", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && slices.Equal(st.SidebarFoldersClosed[acc.ID], wantClosed)
	})

	restarted := newMailPage(h.app)
	if *restarted.folderOpenState(acc.ID, "Work") {
		t.Fatal("Work reopened after restart")
	}
	if *restarted.folderOpenState(acc.ID, "Projects\x00Q4") {
		t.Fatal("Projects/Q4 reopened after restart")
	}
	if !*restarted.folderOpenState(acc.ID, "Projects") {
		t.Fatal("unfolded parent Projects should stay open after restart")
	}

	// Expanding both clears them from Settings.SidebarFoldersClosed.
	if err := h.tt.Click(i18n.Tf("mail.folder.expand", "Work")); err != nil {
		t.Fatal(err)
	}
	if err := h.tt.Click("Q4"); err != nil {
		t.Fatal(err)
	}
	h.until("folder folds cleared", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && len(st.SidebarFoldersClosed) == 0
	})
	restarted = newMailPage(h.app)
	if !*restarted.folderOpenState(acc.ID, "Work") || !*restarted.folderOpenState(acc.ID, "Projects\x00Q4") {
		t.Fatal("re-expanded folders should start open after restart")
	}
}

// A select's menu still open as its page is made anew (a background
// update) chooses for the new select: a choice held in a variable of the
// render, not a field, is saved too.
func TestSettingPickMenuAcrossRemake(t *testing.T) {
	h, _ := withAccount(t)
	h.openSettings("general")
	h.click(i18n.T("settings.list_order.sender")) // the select, by the choice it shows
	subject := i18n.T("settings.list_order.subject")
	if !slices.Contains(h.tt.Menu(), subject) {
		t.Fatalf("the menu is not open: %q", h.tt.Menu())
	}
	live.Bump() // the settings page is made anew under the menu
	h.tt.Frame()
	h.click(subject)
	h.until("the order saved", func() bool { return h.app.settings.ListRowOrder == core.ListRowSubject })
}
