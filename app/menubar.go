package app

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
)

// MenuCommand is a command of the menu bar that acts on what the window
// shows: the open message, the mail chosen in the list, the history. The
// menu bar runs it with RunMenuCommand; the next frame gives it to the
// place that handles the same key in the window, so the menu and the key
// do one thing. A command nothing takes in that frame is dropped.
type MenuCommand string

const (
	MenuReply       MenuCommand = "reply"
	MenuReplyAll    MenuCommand = "reply_all"
	MenuForward     MenuCommand = "forward"
	MenuArchive     MenuCommand = "archive"
	MenuDelete      MenuCommand = "delete"
	MenuJunk        MenuCommand = "junk"
	MenuInbox       MenuCommand = "inbox"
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
	// Can holds the list actions (archive, delete, junk, inbox,
	// toggle_read, toggle_star) that apply to the mail chosen.
	Can map[MenuCommand]bool
	// Read is true when Mark as Read applies (some of the mail chosen is
	// unread), false for Mark as Unread; Star, when Star applies.
	Read, Star bool
	// Text is true while the focus takes text: ⌘⌫ deletes there.
	Text          bool
	Back, Forward bool
	SidebarHidden bool
}

func (s MenuState) equal(o MenuState) bool {
	return s.Ready == o.Ready && s.Mail == o.Mail && s.Reply == o.Reply && s.Document == o.Document && s.Chosen == o.Chosen &&
		s.Read == o.Read && s.Star == o.Star && s.Text == o.Text && s.Back == o.Back && s.Forward == o.Forward &&
		s.SidebarHidden == o.SidebarHidden && mapsEqual(s.Can, o.Can)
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
	pending MenuCommand // run by the menu, for the next frame
	frame   MenuCommand // this frame's, until a handler takes it
	state   MenuState   // as this frame builds it
	shown   MenuState   // as last told
	told    bool
	onState func(MenuState)
}

// OnMenuState sets f to be told the menu state whenever it changes, on the
// UI thread, and tells it the current one at the next frame.
func (a *App) OnMenuState(f func(MenuState)) {
	a.menu.onState, a.menu.told = f, false
}

// RunMenuCommand runs cmd as the menu bar chose it (on the UI thread): the
// window's next frame handles it.
func (a *App) RunMenuCommand(cmd MenuCommand) {
	switch cmd { // commands that need no frame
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
	a.menu.pending = cmd
}

// menuFrameStart moves the command the menu ran into this frame.
func (a *App) menuFrameStart(c *ui.Context) {
	a.menu.frame, a.menu.pending = a.menu.pending, ""
	ready := a.loaded && a.route.Page != PageOnboarding
	a.menu.state = MenuState{
		Ready:         ready,
		Mail:          ready && a.route.Page == PageMail,
		Text:          c.FocusTakesText(),
		Back:          len(a.history) > 0 || a.route.Page == PageSettings,
		Forward:       len(a.ahead) > 0,
		SidebarHidden: a.sidebarHidden,
	}
}

// menuCmd reports whether the menu ran cmd for this frame, and takes it.
func (a *App) menuCmd(cmd MenuCommand) bool {
	if a.menu.frame != cmd || cmd == "" {
		return false
	}
	a.menu.frame = ""
	return true
}

// menuFrameEnd drops a command nothing took and tells a changed state.
func (a *App) menuFrameEnd() {
	a.menu.frame = ""
	if a.menu.onState == nil || (a.menu.told && a.menu.state.equal(a.menu.shown)) {
		return
	}
	a.menu.shown, a.menu.told = a.menu.state, true
	a.menu.onState(a.menu.state)
}

// menuListState records on, the mail the list's actions act on, for the menu.
func (p *mailPage) menuListState(on []mailItem) {
	if p.a.palette.open { // the menu's commands act on the window, not under the palette
		return
	}
	s := &p.a.menu.state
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
	read, star := "unread", "unstar"
	if s.Read {
		read = "read"
	}
	if s.Star {
		star = "star"
	}
	s.Can[MenuToggleRead] = p.cannot(on, read) == ""
	s.Can[MenuToggleStar] = p.cannot(on, star) == ""
}

// menuItems are the reader's items for the menu, a thread's with the
// unread and starred counts its labels read (Mark as Read, Star).
func (r *reader) menuItems() []mailItem {
	items := r.items()
	if len(items) == 1 && items[0].Thread {
		for _, m := range r.msgs {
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
