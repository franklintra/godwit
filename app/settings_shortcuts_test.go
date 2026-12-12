package app

import (
	"testing"

	"github.com/godwit-email/godwit/internal/i18n"
)

// Help › Keyboard Shortcuts opens a settings page that lists the keys a
// menu cannot show: the list's single keys and the search box's.
func TestShortcutsPage(t *testing.T) {
	h, _ := withAccount(t)
	h.resize(1440, 3000) // every group in view
	h.app.OpenShortcuts()
	h.drain()
	h.tt.Frame()
	if p := h.app.pages[PageSettings].(*settingsPage); p == nil {
		t.Fatal("no settings page")
	} else if sec, _ := p.section(); sec != "shortcuts" {
		t.Fatalf("opened %q", sec)
	}
	for _, s := range []string{i18n.T("settings.shortcuts.sub"), i18n.T("settings.shortcuts.list"), i18n.T("mail.action.archive"), "E", "#", "U", "S", i18n.T("settings.shortcuts.search.ask")} {
		h.see(s)
	}
}
