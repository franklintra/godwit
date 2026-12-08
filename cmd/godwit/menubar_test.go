package main

import (
	"slices"
	"testing"

	"github.com/egoist/mygo"
	"github.com/godwit-email/godwit/app"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/webui"
)

func findCmd(t *testing.T, groups menuGroups, cmd app.MenuCommand) menuCmd {
	t.Helper()
	for _, g := range groups {
		for _, c := range g {
			if c.cmd == cmd {
				return c
			}
		}
	}
	t.Fatalf("no %s", cmd)
	return menuCmd{}
}

// The window's commands are enabled only while the main window has the
// keys and the App has told its state, so a compose window keeps its own
// keys; ⌘⌫ Delete gives way to a text input.
func TestMailMenusEnabled(t *testing.T) {
	m := &mailMenus{}
	archive := findCmd(t, messageCmds, app.MenuArchive)
	del := findCmd(t, messageCmds, app.MenuDelete)
	inbox := findCmd(t, goCmds, app.MenuGoInbox)
	s := app.MenuState{Ready: true, Mail: true, Chosen: 1, Can: map[app.MenuCommand]bool{app.MenuArchive: true, app.MenuDelete: true}}

	if m.enabled(inbox) {
		t.Fatal("enabled before the App told its state")
	}
	m.update(s, false)
	if m.enabled(archive) || m.enabled(inbox) {
		t.Fatal("enabled while another window has the keys")
	}
	m.focus(true)
	if !m.enabled(archive) || !m.enabled(del) || !m.enabled(inbox) {
		t.Fatal("disabled with the main window focused")
	}
	s.Text = true
	m.update(s, true)
	if m.enabled(del) || !m.enabled(archive) {
		t.Fatal("⌘⌫ Delete enabled in a text input")
	}
	m.update(app.MenuState{}, true) // onboarding
	if m.enabled(inbox) || m.enabled(archive) {
		t.Fatal("enabled before the window shows mail")
	}
}

// Every accelerator is used once across the menus, but ⌘K: Go › Search in
// the main window, Format › Link in a compose window's body, never both
// enabled (TestFormatMenu).
func TestMailMenusKeysUnique(t *testing.T) {
	seen := map[string]app.MenuCommand{"CmdOrCtrl+N": "compose", "CmdOrCtrl+Shift+N": "sync"}
	for _, it := range windowMenu(func() {}) {
		if it.Accelerator != "" {
			seen[it.Accelerator] = app.MenuCommand(it.Label)
		}
	}
	for _, groups := range []menuGroups{fileCmds, viewCmds, mailboxCmds, messageCmds, goCmds} {
		for _, g := range groups {
			for _, c := range g {
				if c.key == "" {
					continue
				}
				if was, dup := seen[c.key]; dup {
					t.Errorf("%s is both %s and %s", c.key, was, c.cmd)
				}
				seen[c.key] = c.cmd
			}
		}
	}
	for _, g := range formatCmds {
		for _, c := range g {
			if c.key == "" {
				continue
			}
			if was, dup := seen[c.key]; dup && !(c.cmd == "link" && was == app.MenuSearch) {
				t.Errorf("%s is both %s and format %s", c.key, was, c.cmd)
			}
			seen[c.key] = app.MenuCommand("format:" + c.cmd)
		}
	}
}

// Format acts only while a compose window's body editor has the keys, so
// its ⌘K and Go › Search's are never enabled at once; every command it
// sends is one the compose page runs.
func TestFormatMenu(t *testing.T) {
	var k composeKeys
	m := &mailMenus{}
	k.on = m.setFormat
	search := findCmd(t, goCmds, app.MenuSearch)
	m.update(app.MenuState{Ready: true, Mail: true}, true)
	if m.formatEnabled() || !m.enabled(search) {
		t.Fatal("main window: Format enabled or Search not")
	}

	m.focus(false) // a compose window takes the keys
	k.focus(3, true)
	if m.formatEnabled() {
		t.Fatal("enabled before the body has the focus")
	}
	k.edit(3, true)
	if !m.formatEnabled() || m.format != 3 || m.enabled(search) {
		t.Fatalf("body focused: format %v on window %d, search %v", m.formatEnabled(), m.format, m.enabled(search))
	}
	k.edit(4, true) // another window's body, not the key window
	k.focus(3, false)
	if m.formatEnabled() {
		t.Fatal("enabled with no compose window key")
	}
	k.focus(4, true)
	if m.format != 4 {
		t.Fatalf("acts on window %d, want 4", m.format)
	}
	k.closed(4)
	if m.formatEnabled() {
		t.Fatal("enabled after its window closed")
	}
	k.focus(3, true)
	m.focus(true) // both said focused: the main window wins
	if m.formatEnabled() {
		t.Fatal("Format and Search both enabled")
	}

	for _, g := range formatCmds {
		for _, c := range g {
			if !slices.Contains(webui.FormatCommands, c.cmd) {
				t.Errorf("format %s is no command of the page", c.cmd)
			}
		}
	}
}

// Window › Main Window (⌘0) shows the main window, as the Dock icon does.
func TestWindowMenuMainWindow(t *testing.T) {
	shown := 0
	var main *mygo.MenuItem
	for _, it := range windowMenu(func() { shown++ }) {
		if it.Accelerator == "CmdOrCtrl+0" {
			main = it
		}
	}
	if main == nil || main.Label != i18n.T("menu.main_window") {
		t.Fatalf("no Main Window ⌘0 in %v", main)
	}
	main.Click(main, nil)
	if shown != 1 {
		t.Fatalf("Main Window showed the window %d times", shown)
	}
}

// Move to lists the folders of the mail chosen after Move to Inbox, offers
// those the App says it can move to, and asks for the menu again only when
// the list changes.
func TestMoveToMenu(t *testing.T) {
	m := &mailMenus{focused: true}
	rebuilt := 0
	folders := []app.MenuFolder{{ID: 1, Label: "Inbox", Depth: 1}, {Label: "Work", Depth: 1}, {ID: 7, Label: "Clients", Depth: 2, On: true}}
	m.update(app.MenuState{Ready: true, Mail: true, Chosen: 1, Folders: folders}, true)
	var moved int64
	item := m.moveItem(func(f int64) { moved = f })
	m.menu, m.rebuild = mygo.NewMenu([]*mygo.MenuItem{{Label: "Message", Submenu: []*mygo.MenuItem{item}}}), func() { rebuilt++ }
	if item.Disabled || len(item.Submenu) != 3 {
		t.Fatalf("Move to disabled %v, %d items", item.Disabled, len(item.Submenu))
	}
	if !item.Submenu[0].Disabled || !item.Submenu[1].Disabled || item.Submenu[2].Disabled || item.Submenu[2].Label != "\u2003Clients" {
		t.Fatalf("items %+v %+v %+v", item.Submenu[0], item.Submenu[1], item.Submenu[2])
	}
	item.Submenu[2].Click(item.Submenu[2], nil)
	if moved != 7 {
		t.Fatalf("moved to %d", moved)
	}

	m.update(app.MenuState{Ready: true, Mail: true}, true) // none chosen: same list, all off
	if rebuilt != 0 || m.moveEnabled() || m.folderOn(2) {
		t.Fatalf("none chosen: rebuilt %d, enabled %v", rebuilt, m.moveEnabled())
	}
	m.update(app.MenuState{Ready: true, Mail: true, Chosen: 1, Folders: folders}, false)
	if rebuilt != 0 || m.moveEnabled() {
		t.Fatal("enabled while another window has the keys")
	}
	m.update(app.MenuState{Ready: true, Mail: true, Chosen: 1, Folders: folders[:1]}, true)
	if rebuilt != 1 {
		t.Fatalf("another account's folders: rebuilt %d times", rebuilt)
	}

	if at := moveAt(messageCmds); at != 8 { // Reply, Reply All, Forward | Archive, Delete, Junk, Inbox
		t.Fatalf("Move to at %d", at)
	}
}
