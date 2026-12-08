package main

import (
	"github.com/egoist/mygo"
	"github.com/godwit-email/godwit/app"
	"github.com/godwit-email/godwit/internal/i18n"
)

// menuCmd is an item of the macOS menu bar that runs an app.MenuCommand on
// the main window. Its key is Apple Mail's where Mail has the command, and
// the window's own where the window has one (⌘R, ⌘[, ⌘K), so both run the
// same thing.
type menuCmd struct {
	cmd   app.MenuCommand
	label func(s app.MenuState) string
	key   string
	// on reports whether the command applies; nil for always. An item that
	// does not apply is disabled, which leaves its key to the window.
	on func(s app.MenuState) bool
}

func label(key string) func(app.MenuState) string {
	return func(app.MenuState) string { return i18n.T(key) }
}

func dots(key string) func(app.MenuState) string {
	return func(app.MenuState) string { return i18n.T(key) + "…" }
}

func can(cmd app.MenuCommand) func(app.MenuState) bool {
	return func(s app.MenuState) bool { return s.Mail && s.Can[cmd] }
}

// menuGroups are the commands of a menu, separators between the groups.
type menuGroups [][]menuCmd

var (
	fileCmds = menuGroups{
		{{cmd: app.MenuNewConvo, label: label("palette.action.new_conversation"), key: "CmdOrCtrl+Alt+N"}},
		{{cmd: app.MenuSave, label: dots("reader.save"), key: "CmdOrCtrl+S", on: func(s app.MenuState) bool { return s.Mail && s.Document }},
			{cmd: app.MenuPrint, label: dots("reader.print"), key: "CmdOrCtrl+P", on: func(s app.MenuState) bool { return s.Mail && s.Document }}},
	}
	viewCmds = menuGroups{
		{{cmd: app.MenuSidebar, key: "Ctrl+Cmd+S", label: func(s app.MenuState) string {
			if s.SidebarHidden {
				return i18n.T("shell.sidebar.expand")
			}
			return i18n.T("shell.sidebar.collapse")
		}}},
	}
	mailboxCmds = menuGroups{
		{{cmd: app.MenuMarkAllRead, label: label("palette.action.mark_all_read")}},
		{{cmd: app.MenuEmptyTrash, label: dots("palette.action.empty_trash")},
			{cmd: app.MenuEmptyJunk, label: dots("palette.action.empty_spam")}},
	}
	messageCmds = menuGroups{
		{{cmd: app.MenuReply, label: label("reader.reply"), key: "CmdOrCtrl+R", on: replies},
			{cmd: app.MenuReplyAll, label: label("reader.reply_all"), key: "CmdOrCtrl+Shift+R", on: replies},
			{cmd: app.MenuForward, label: label("reader.forward"), key: "CmdOrCtrl+Shift+F", on: replies}},
		{{cmd: app.MenuArchive, label: label("mail.action.archive"), key: "Ctrl+Cmd+A", on: can(app.MenuArchive)},
			// ⌘⌫ deletes text in a text input, which the menu would take first.
			{cmd: app.MenuDelete, label: label("mail.action.delete"), key: "CmdOrCtrl+Backspace", on: func(s app.MenuState) bool { return !s.Text && can(app.MenuDelete)(s) }},
			{cmd: app.MenuJunk, label: label("mail.action.junk"), key: "CmdOrCtrl+Shift+J", on: can(app.MenuJunk)},
			{cmd: app.MenuInbox, label: label("mail.action.inbox"), on: can(app.MenuInbox)}},
		{{cmd: app.MenuToggleRead, key: "CmdOrCtrl+Shift+U", on: can(app.MenuToggleRead), label: func(s app.MenuState) string {
			if s.Read || s.Chosen == 0 {
				return i18n.T("mail.action.read")
			}
			return i18n.T("mail.action.unread")
		}},
			{cmd: app.MenuToggleStar, key: "CmdOrCtrl+Shift+L", on: can(app.MenuToggleStar), label: func(s app.MenuState) string {
				if s.Star || s.Chosen == 0 {
					return i18n.T("mail.action.star")
				}
				return i18n.T("mail.action.unstar")
			}}},
	}
	goCmds = menuGroups{
		{{cmd: app.MenuBack, label: label("shell.back"), key: "CmdOrCtrl+[", on: func(s app.MenuState) bool { return s.Ready && s.Back }},
			{cmd: app.MenuForwardNav, label: label("shell.forward"), key: "CmdOrCtrl+]", on: func(s app.MenuState) bool { return s.Ready && s.Forward }}},
		{{cmd: app.MenuGoInbox, label: label("mail.unified.inbox"), key: "CmdOrCtrl+1"},
			{cmd: app.MenuGoStarred, label: label("mail.unified.starred"), key: "CmdOrCtrl+2"},
			{cmd: app.MenuGoDrafts, label: label("mail.folder.drafts"), key: "CmdOrCtrl+3"},
			{cmd: app.MenuGoContacts, label: label("shell.nav.contacts"), key: "CmdOrCtrl+4"}},
		{{cmd: app.MenuSearch, label: dots("mail.search"), key: "CmdOrCtrl+K"}},
	}
)

func replies(s app.MenuState) bool { return s.Mail && s.Reply }

// formatCmd is an item of the Format menu: a command of the compose
// toolbar (webui.FormatCommands), with its editor's key where it has one
// (Plate's ⌘B, ⌘I, ⌘U and the editor's ⌘K), so the menu and the key do one
// thing.
type formatCmd struct {
	cmd, label, key string
}

// formatCmds are the Format menu's commands, separators between the groups.
// ⌘K is Go › Search too, which only the main window takes: the two are
// never enabled at once.
var formatCmds = [][]formatCmd{
	{{"bold", "compose.bold", "CmdOrCtrl+B"},
		{"italic", "compose.italic", "CmdOrCtrl+I"},
		{"underline", "compose.underline", "CmdOrCtrl+U"},
		{"strikethrough", "compose.strikethrough", ""}},
	{{"link", "compose.link", "CmdOrCtrl+K"}},
	{{"ul", "compose.list", ""},
		{"ol", "compose.list_ordered", ""},
		{"blockquote", "compose.quote", ""}},
}

func formatID(cmd string) string { return "format:" + cmd }

// composeKeys follows the compose window whose body editor has the keys:
// the key window, once its page said its editor has the focus. The Format
// menu acts on it. Its methods run on the main thread.
type composeKeys struct {
	key     int          // the compose window that is the key window, 0 for none
	editing map[int]bool // the compose windows whose body editor has the focus
	shown   int
	on      func(win int) // told the target, 0 for none
}

func (k *composeKeys) focus(win int, key bool) {
	if key {
		k.key = win
	} else if k.key == win {
		k.key = 0
	}
	k.tell()
}

func (k *composeKeys) edit(win int, on bool) {
	if k.editing == nil {
		k.editing = map[int]bool{}
	}
	if on {
		k.editing[win] = true
	} else {
		delete(k.editing, win)
	}
	k.tell()
}

func (k *composeKeys) closed(win int) {
	delete(k.editing, win)
	k.focus(win, false)
}

// target is the window the Format menu acts on, 0 for none.
func (k *composeKeys) target() int {
	if k.key != 0 && k.editing[k.key] {
		return k.key
	}
	return 0
}

func (k *composeKeys) tell() {
	if t := k.target(); t != k.shown && k.on != nil {
		k.shown = t
		k.on(t)
	}
}

// mailMenus are the menu bar's items that act on the main window.
type mailMenus struct {
	menu    *mygo.Menu
	cmds    []menuCmd
	state   app.MenuState
	focused bool // the main window is the key window
	ready   bool // the App answered: before, nothing acts on the window
	// shown is each item's enabled state and label as the menu has them:
	// refresh sends only changes, each a trip to the main thread.
	shown map[app.MenuCommand]shownItem
	// format is the compose window the Format menu acts on, 0 for none.
	format int
	// formatOn is whether the Format items are enabled, as the menu has it.
	formatOn bool
}

type shownItem struct {
	on    bool
	label string
}

// items makes groups' items, each running its command through run.
func (m *mailMenus) items(groups menuGroups, run func(app.MenuCommand)) []*mygo.MenuItem {
	var out []*mygo.MenuItem
	for i, g := range groups {
		if i > 0 {
			out = append(out, mygo.Separator())
		}
		for _, c := range g {
			m.cmds = append(m.cmds, c)
			cmd, on, l := c.cmd, m.enabled(c), c.label(m.state)
			if m.shown == nil {
				m.shown = map[app.MenuCommand]shownItem{}
			}
			m.shown[cmd] = shownItem{on, l}
			out = append(out, &mygo.MenuItem{ID: string(cmd), Label: l, Accelerator: c.key, Disabled: !on,
				Click: func(*mygo.MenuItem, *mygo.Window) { run(cmd) }})
		}
	}
	return out
}

// enabled reports whether c's item is enabled: only while the main window
// has the keys, so a compose window's own keys (⇧⌘L, ⌘K) reach its page.
func (m *mailMenus) enabled(c menuCmd) bool {
	if !m.ready || !m.focused {
		return false
	}
	if c.on == nil {
		return m.state.Ready
	}
	return c.on(m.state)
}

// formatEnabled reports whether the Format items are enabled: only while a
// compose window's body editor has the keys, never with the main window's
// (⌘K is Search there).
func (m *mailMenus) formatEnabled() bool { return m.format != 0 && !m.focused }

// formatItems makes the Format menu, each item running its command on the
// target window through run.
func (m *mailMenus) formatItems(run func(win int, cmd string)) []*mygo.MenuItem {
	var out []*mygo.MenuItem
	on := m.formatEnabled()
	m.formatOn = on
	for i, g := range formatCmds {
		if i > 0 {
			out = append(out, mygo.Separator())
		}
		for _, c := range g {
			cmd := c.cmd
			out = append(out, &mygo.MenuItem{ID: formatID(cmd), Label: i18n.T(c.label), Accelerator: c.key, Disabled: !on,
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if m.formatEnabled() {
						run(m.format, cmd)
					}
				}})
		}
	}
	return out
}

// setFormat makes win the compose window the Format menu acts on, 0 none.
func (m *mailMenus) setFormat(win int) {
	m.format = win
	m.refresh()
}

// update shows s, and whether the main window is the key window, in the
// menu bar's items.
func (m *mailMenus) update(s app.MenuState, focused bool) {
	m.state, m.focused, m.ready = s, focused, true
	m.refresh()
}

func (m *mailMenus) focus(focused bool) {
	m.focused = focused
	m.refresh()
}

func (m *mailMenus) refresh() {
	if m.menu == nil {
		return
	}
	set := func(id string, now, was bool) {
		if now != was {
			if it := m.menu.ItemByID(id); it != nil {
				it.SetEnabled(now)
			}
		}
	}
	if on := m.formatEnabled(); on != m.formatOn {
		for _, g := range formatCmds {
			for _, c := range g {
				set(formatID(c.cmd), on, m.formatOn)
			}
		}
		m.formatOn = on
	}
	for _, c := range m.cmds {
		now, was := shownItem{m.enabled(c), c.label(m.state)}, m.shown[c.cmd]
		if now == was {
			continue
		}
		it := m.menu.ItemByID(string(c.cmd))
		if it == nil {
			continue
		}
		if now.on != was.on {
			it.SetEnabled(now.on)
		}
		if now.label != was.label {
			it.SetLabel(now.label)
		}
		m.shown[c.cmd] = now
	}
}

// windowMenu is the macOS Window menu: MyGo's role keeps the list of open
// windows that AppKit adds, and Main Window (⌘0, Mail's Message Viewer)
// brings the main window back after ⌘W hid it, or to the front of a compose
// window, as a click on the Dock icon does.
func windowMenu(showMain func()) []*mygo.MenuItem {
	return []*mygo.MenuItem{
		{Role: mygo.RoleMinimize},
		{Role: mygo.RoleZoom},
		mygo.Separator(),
		{Label: i18n.T("menu.main_window"), Accelerator: "CmdOrCtrl+0", Click: func(*mygo.MenuItem, *mygo.Window) { showMain() }},
		mygo.Separator(),
		{Role: mygo.RoleFront},
	}
}
