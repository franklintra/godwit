package app

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
)

// MenuCommand is a command of the menu bar that acts on what the window
// shows: the open message, the mail chosen in the list, the history. The
// menu bar runs it with RunMenuCommand, which does what the same key or
// button does in the window. A command that does not apply then is dropped.
type MenuCommand string

const (
	MenuReply       MenuCommand = "reply"
	MenuReplyAll    MenuCommand = "reply_all"
	MenuForward     MenuCommand = "forward"
	MenuArchive     MenuCommand = "archive"
	MenuDelete      MenuCommand = "delete"
	MenuJunk        MenuCommand = "junk"
	MenuInbox       MenuCommand = "inbox"
	MenuSnooze      MenuCommand = "snooze"
	MenuToggleRead  MenuCommand = "toggle_read"
	MenuToggleStar  MenuCommand = "toggle_star"
	MenuSave        MenuCommand = "save"
	MenuPrint       MenuCommand = "print"
	MenuBack        MenuCommand = "back"
	MenuForwardNav  MenuCommand = "forward_nav"
	MenuSearch      MenuCommand = "search"
	MenuSidebar     MenuCommand = "sidebar"
	MenuMarkAllRead MenuCommand = "mark_all_read"
	MenuEmptyTrash  MenuCommand = "empty_trash"
	MenuEmptyJunk   MenuCommand = "empty_junk"
	MenuGoInbox     MenuCommand = "go_inbox"
	MenuGoStarred   MenuCommand = "go_starred"
	MenuGoDrafts    MenuCommand = "go_drafts"
	MenuNewConvo    MenuCommand = "new_conversation"
	MenuGoContacts  MenuCommand = "go_contacts"
)

// MenuFolder is a folder of Message › Move to: the folders of the account
// of the mail chosen, in the sidebar's order.
type MenuFolder struct {
	ID    int64 // 0 for a parent only named in its children's paths
	Label string
	Depth int  // 1 at the top, as the sidebar indents it
	On    bool // the mail chosen can move there, by the sidebar's drop rules
}

// MenuState is what the menu bar shows of the window: which commands apply
// now, and the labels that follow the mail chosen. A command that does not
// apply is disabled, which also leaves its key to the window (⌘R syncs the
// address books on the contacts page).
type MenuState struct {
	Ready    bool // the window shows mail, contacts, Wit or settings: past loading and onboarding
	Mail     bool // the mail page shows, past onboarding
	Reply    bool // a message is open that can be answered: reply, reply all, forward
	Document bool // a message is open: save, print
	Chosen   int  // mail chosen in the list, or the open one
	// Can holds the list actions (archive, delete, junk, inbox, snooze,
	// toggle_read, toggle_star) that apply to the mail chosen.
	Can map[MenuCommand]bool
	// Read is true when Mark as Read applies (some of the mail chosen is
	// unread), false for Mark as Unread; Star, when Star applies.
	Read, Star bool
	// Text is true while the focus takes text: ⌘⌫ deletes there.
	Text          bool
	Back, Forward bool
	SidebarHidden bool
	// Folders are where Move to can take the mail chosen: its account's
	// folders, none when it spans several accounts.
	Folders []MenuFolder
}

func (s MenuState) equal(o MenuState) bool {
	return s.Ready == o.Ready && s.Mail == o.Mail && s.Reply == o.Reply && s.Document == o.Document && s.Chosen == o.Chosen &&
		s.Read == o.Read && s.Star == o.Star && s.Text == o.Text && s.Back == o.Back && s.Forward == o.Forward &&
		s.SidebarHidden == o.SidebarHidden && mapsEqual(s.Can, o.Can) && slices.Equal(s.Folders, o.Folders)
}

func mapsEqual(a, b map[MenuCommand]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// menuBar is the App's side of the menu bar.
type menuBar struct {
	c       *ui.Context // the main window's, for its focus
	told    bool        // onState has the state shown
	onState func(MenuState)
	// rows caches the sidebar's folder rows of an account, which Move to
	// lists at every change, until its folders change.
	rows struct {
		acc  int64
		fs   []core.Folder
		lang string // the role folders' names are in it
		rows []sideFolder
	}
}

// OnMenuState sets f to be told the menu state whenever it changes, on the
// UI thread, and tells it the current one at the next change (Bump).
func (a *App) OnMenuState(f func(MenuState)) {
	a.menu.onState, a.menu.told = f, false
	live.Bump()
}

// watchMenu tells the menu bar the state as the window changes: every Bump,
// and the list's choice, which a click changes without one.
func (a *App) watchMenu(c *ui.Context) {
	a.menu.c = c
	ui.WatchFunc(func() MenuState {
		live.Rev()
		ls := a.mail.ls()
		ls.key.Get()
		ls.sel.Keys()
		if a.menu.onState == nil {
			return MenuState{}
		}
		return a.menuState()
	}, func(s, _ MenuState) {
		if a.menu.onState != nil {
			a.menu.told = true
			a.menu.onState(s)
		}
	}, func(x, y MenuState) bool { return a.menu.told && x.equal(y) })
}

// menuState is what the menu bar shows of the window now.
func (a *App) menuState() MenuState {
	ready := a.loaded && a.route.Page != PageOnboarding
	s := MenuState{
		Ready:         ready,
		Mail:          ready && a.route.Page == PageMail,
		Text:          a.menu.c != nil && a.menu.c.FocusTakesText(),
		Back:          len(a.history) > 0 || a.route.Page == PageSettings,
		Forward:       len(a.ahead) > 0,
		SidebarHidden: a.sidebarHidden,
	}
	if ready && !a.palette.open && a.route.Page == PageArchived {
		s.Reply = a.archived().mail != nil
	}
	if !s.Mail || a.palette.open { // the menu's commands act on the window, not under the palette
		return s
	}
	p := a.mail
	if _, ok := p.menuReader(); ok {
		s.Reply, s.Document = true, true
	}
	p.menuListState(&s, p.menuTargets())
	return s
}

// menuReader is the reader the Message commands act on: the one open, past
// a switch (as the title bar's buttons and ⌘R, ⌘S, ⌘P).
func (p *mailPage) menuReader() (*reader, bool) {
	r, ok := p.openReader()
	return r, ok && p.reader.prev == nil
}

// menuTargets are the mail the menu's Message commands act on: the list's
// as its keys or, with none chosen (a mail opened from a link), the
// reader's, as the title bar's buttons.
func (p *mailPage) menuTargets() []mailItem {
	on := p.chosen(p.shown())
	if r, ok := p.menuReader(); ok && len(on) == 0 {
		on = r.menuItems()
	}
	return on
}

// RunMenuMove moves the mail chosen to folder, as dropping it on the
// folder in the sidebar does (on the UI thread).
func (a *App) RunMenuMove(folder int64) {
	defer live.Bump()
	if s := a.menuState(); s.Mail {
		a.mail.menuMove(a.mail.menuTargets(), folder)
	}
}

// RunMenuCommand runs cmd as the menu bar chose it, on the UI thread.
func (a *App) RunMenuCommand(cmd MenuCommand) {
	defer live.Bump()
	switch cmd { // commands that need no state
	case MenuSidebar:
		a.ToggleSidebar()
		return
	case MenuMarkAllRead:
		(&palette{a: a}).paletteMarkAllRead()
		return
	case MenuEmptyTrash:
		(&palette{a: a}).paletteEmptyTrash()
		return
	case MenuEmptyJunk:
		(&palette{a: a}).paletteEmptySpam()
		return
	case MenuGoInbox:
		a.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}})
		return
	case MenuGoStarred:
		a.navigate(Route{Page: PageMail, View: core.View{Unified: "starred"}})
		return
	case MenuGoDrafts:
		a.navigate(Route{Page: PageMail, View: allDrafts})
		return
	case MenuNewConvo:
		a.NewConversation()
		return
	case MenuGoContacts:
		a.navigate(Route{Page: PageContacts})
		return
	}
	s := a.menuState() // as now: the menu may show a state a moment old
	switch cmd {
	case MenuBack:
		if s.Ready {
			a.back()
		}
	case MenuForwardNav:
		if s.Ready {
			a.forward()
		}
	case MenuSearch:
		if s.Ready {
			a.openPalette()
		}
	case MenuReply, MenuReplyAll, MenuForward, MenuSave, MenuPrint:
		if p := a.archived(); p.mail != nil && s.Reply {
			if cmd != MenuSave && cmd != MenuPrint {
				p.answer(string(cmd))
			}
			return
		}
		r, ok := a.mail.menuReader()
		if !s.Reply || !ok {
			return
		}
		switch cmd {
		case MenuSave:
			r.saveMail()
		case MenuPrint:
			r.printMail()
		default:
			r.draft(string(cmd))
		}
	default: // the list's actions
		if !s.Can[cmd] || cmd == MenuDelete && s.Text { // ⌘⌫ there was the text's, before the menu knew
			return
		}
		p := a.mail
		p.doAct(string(cmd), p.menuTargets())
	}
}

// menuListState records in s on, the mail the list's actions act on.
func (p *mailPage) menuListState(s *MenuState, on []mailItem) {
	s.Chosen = len(on)
	if len(on) == 0 {
		return
	}
	s.Read = slices.ContainsFunc(on, func(r mailItem) bool { return r.Unread > 0 })
	s.Star = slices.ContainsFunc(on, func(r mailItem) bool { return r.Flagged < r.Count })
	role := p.currentFolderRole()
	s.Can = map[MenuCommand]bool{}
	for _, cmd := range []MenuCommand{MenuArchive, MenuDelete, MenuJunk, MenuInbox} {
		if string(cmd) != role { // never the folder shown as target, as the row menu
			s.Can[cmd] = p.cannot(on, string(cmd)) == ""
		}
	}
	s.Can[MenuSnooze] = p.cannotSnooze(on) == ""
	read, star := "unread", "unstar"
	if s.Read {
		read = "read"
	}
	if s.Star {
		star = "star"
	}
	s.Can[MenuToggleRead] = p.cannot(on, read) == ""
	s.Can[MenuToggleStar] = p.cannot(on, star) == ""
	s.Folders = p.menuFolders(p.menuDrag(on))
}

// menuDrag is on as if dragged from the list, for the sidebar's drop rules.
func (p *mailPage) menuDrag(on []mailItem) mailDrag {
	return mailDrag{rows: on, fromView: p.view, searched: p.searched, saved: p.savedViewID() != 0 && !p.searched}
}

// menuFolders are the folders Move to lists for d: its account's, as the
// sidebar shows them, less those no mail can move to (Sent, Drafts,
// Starred); nil when d spans several accounts.
func (p *mailPage) menuFolders(d mailDrag) []MenuFolder {
	var acc int64
	for _, it := range d.rows {
		a := p.dragItemAccount(d, it)
		if a == 0 || acc != 0 && a != acc {
			return nil
		}
		acc = a
	}
	if acc == 0 {
		return nil
	}
	c := &p.a.menu.rows
	if fs, lang := p.folders[acc], i18n.Language(); c.acc != acc || c.lang != lang || len(c.fs) != len(fs) || len(fs) > 0 && &c.fs[0] != &fs[0] {
		c.acc, c.fs, c.lang, c.rows = acc, fs, lang, sidebarFolders(acc, fs)
	}
	var out []MenuFolder
	for _, f := range c.rows {
		if f.ID == 0 && f.Role != "" || f.ID != 0 && !folderDroppable(f.Folder) {
			continue // a role row with no folder (Starred, local Drafts), or one no mail moves to
		}
		out = append(out, MenuFolder{ID: f.ID, Label: f.name, Depth: f.depth, On: f.ID != 0 && p.canDropOnFolder(d, f.Folder)})
	}
	return out
}

// menuMove moves on to folder, as a drop on it does.
func (p *mailPage) menuMove(on []mailItem, folder int64) {
	f, ok := p.folder(folder)
	if d := p.menuDrag(on); ok && p.canDropOnFolder(d, f) {
		p.dropOnFolder(d, f)
	}
}

// menuItems are the reader's items for the menu, a thread's with the
// unread and starred counts its labels read (Mark as Read, Star) and its
// account (Move to), when all its messages are in one.
func (r *reader) menuItems() []mailItem {
	items := r.items()
	if len(items) == 1 && items[0].Thread {
		for i, m := range r.msgs {
			if acc := r.p.accountOf(m.FolderID); i == 0 {
				items[0].AccountID = acc
			} else if acc != items[0].AccountID {
				items[0].AccountID = 0
			}
			if !slices.Contains(m.Flags, `\Seen`) {
				items[0].Unread++
			}
			if slices.Contains(m.Flags, `\Flagged`) {
				items[0].Flagged++
			}
		}
	}
	return items
}
