package main

import (
	"testing"

	"github.com/godwit-email/godwit/app"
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

// Every accelerator is used once across the menus.
func TestMailMenusKeysUnique(t *testing.T) {
	seen := map[string]app.MenuCommand{"CmdOrCtrl+N": "compose", "CmdOrCtrl+Shift+N": "sync"}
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
}
