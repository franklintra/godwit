package app

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
)

// shortcut is a row of the keyboard shortcuts page: what the keys do (a
// catalog key) and the keys, each as kit.Kbd writes it (⌘ is Ctrl off a Mac).
type shortcut struct {
	label string
	keys  []string
}

// shortcutGroups are the window's keys, by where they act. Each is a key
// the window handles: the list's single keys (mail_list.go), the sidebar's
// arrows (sidebar_keys.go), the reader's (reader.go, where the list's act too), the shell's
// (shell.go, mail_list.go's ⌘F) and the search box's (palette.go). A menu
// cannot show the single keys; on a Mac the menu bar shows the others too.
var shortcutGroups = []struct {
	title string
	rows  []shortcut
}{
	{"settings.shortcuts.list", []shortcut{
		{"mail.action.archive", []string{"E"}},
		{"mail.action.delete", []string{"#", "⌫", "⌦"}},
		{"settings.shortcuts.toggle_read", []string{"U"}},
		{"settings.shortcuts.toggle_star", []string{"S"}},
		{"settings.shortcuts.move", []string{"↑", "↓"}},
		{"settings.shortcuts.extend", []string{"⇧↑", "⇧↓"}},
		{"settings.shortcuts.to_sidebar", []string{"←"}},
	}},
	{"settings.shortcuts.sidebar", []shortcut{
		{"settings.shortcuts.mailbox", []string{"↑", "↓"}},
		{"settings.shortcuts.to_list", []string{"→"}},
	}},
	{"settings.shortcuts.message", []shortcut{
		{"mail.action.archive", []string{"E"}},
		{"mail.action.delete", []string{"#", "⌦"}},
		{"settings.shortcuts.toggle_read", []string{"U"}},
		{"settings.shortcuts.toggle_star", []string{"S"}},
		{"reader.reply", []string{"⌘R"}},
		{"reader.reply_all", []string{"⇧⌘R"}},
		{"reader.save", []string{"⌘S"}},
		{"reader.print", []string{"⌘P"}},
	}},
	{"settings.shortcuts.window", []shortcut{
		{"mail.compose", []string{"⌘N"}},
		{"mail.search", []string{"⌘K", "⌘F"}},
		{"shell.sidebar.collapse", []string{"⌘B"}},
		{"shell.back", []string{"⌘["}},
		{"shell.forward", []string{"⌘]"}},
		{"shell.nav.settings", []string{"⌘,"}},
		{"settings.search", []string{"⌘F"}},
		{"settings.shortcuts.close_settings", []string{"Esc"}},
		{"settings.shortcuts.contacts_sync", []string{"⌘R"}},
	}},
	{"settings.shortcuts.search", []shortcut{
		{"settings.shortcuts.search.move", []string{"↑", "↓"}},
		{"settings.shortcuts.search.open", []string{"↵"}},
		{"settings.shortcuts.search.actions", []string{"⌥↵"}},
		{"settings.shortcuts.search.all", []string{"⌘↵"}},
		{"settings.shortcuts.search.kind", []string{"←", "→", "⌃Tab"}},
		{"settings.shortcuts.search.ask", []string{"Tab"}},
		{"settings.shortcuts.search.close", []string{"Esc"}},
	}},
}

// OpenShortcuts opens the keyboard shortcuts page (Help › Keyboard Shortcuts).
func (a *App) OpenShortcuts() { a.navigate(Route{Page: PageSettings, Settings: "shortcuts"}) }

// shortcutsView is the keyboard shortcuts page: a card of rows per group,
// each the action and its keys.
func (p *settingsPage) shortcutsView() {
	pageHeading(i18n.T("settings.shortcuts"), i18n.T("settings.shortcuts.sub"))
	gap := ui.Untrack(ui.Current().Theme).Space(2)
	for _, g := range shortcutGroups {
		rows := make([]func(), len(g.rows))
		for i, sc := range g.rows {
			rows[i] = func() {
				settingRow(i18n.T(sc.label), "", func() ui.Element {
					return ui.Row().Style(style.NoShrink(true), style.Gap(gap), style.Align(style.Center)).Children(func() {
						for _, k := range sc.keys {
							kit.Kbd(k).Style(style.NoShrink(true))
						}
					})
				})
			}
		}
		settingsSection(i18n.T(g.title), "", rows...)
	}
}
