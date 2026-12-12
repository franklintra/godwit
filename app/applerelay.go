package app

// Apple's private relay (docs/adr/0058-apple-private-relay.md): the
// mailbox rows under each account's inbox, the settings section, and the
// view helpers, as SimpleLogin's (ADR 0053).

import (
	"cmp"
	"context"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// setAppleRelayMailbox sets how the Apple relay mailbox shows, from the
// sidebar's menu or the settings page.
func (a *App) setAppleRelayMailbox(mode string) {
	a.appleRelay.Mailbox = mode
	a.do(func(ctx context.Context) error {
		_, err := a.svc.SetAppleRelayMailbox(ctx, mode)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
		}
		a.load()
		if a.mail != nil {
			a.mail.reload()
		}
	})
}

// appleRelayOf returns the account and alias ("" all) whose Apple relay
// mailbox v lists (core.AppleRelayView).
func appleRelayOf(v core.View) (int64, string, bool) {
	rest, ok := strings.CutPrefix(v.Unified, "applerelay:")
	if !ok || v.FolderID != 0 || v.LabelID != 0 {
		return 0, "", false
	}
	acc, alias, _ := strings.Cut(rest, ":")
	n, err := strconv.ParseInt(acc, 10, 64)
	return n, alias, err == nil
}

// appleRelayBox is the sidebar row of account's Apple relay mailbox (alias
// "" the whole).
func (p *mailPage) appleRelayBox(account int64, alias string) (core.AppleRelayBox, bool) {
	for _, b := range p.appleRelay {
		if b.AccountID == account && b.Alias == alias {
			return b, true
		}
	}
	return core.AppleRelayBox{}, false
}

// appleRelayName is how the sidebar names a row of the Apple relay
// mailbox: "Apple relay" for the whole, an alias by its local part.
func appleRelayName(b core.AppleRelayBox) string {
	if b.Alias == "" {
		return i18n.T("mail.applerelay.name")
	}
	local, _, _ := strings.Cut(b.Alias, "@")
	return local + "@"
}

// appleRelayRows are the account's Apple relay mailbox under its inbox:
// one row for all of it, and while it or one of its aliases is shown, a row
// per alias that has mail there, one step further in.
func (p *mailPage) appleRelayRows(acc core.Account, indent float32) {
	whole, ok := p.appleRelayBox(acc.ID, "")
	if !ok {
		return
	}
	p.appleRelayRow(acc, whole, indent)
	if a, _, ok := appleRelayOf(p.view); !ok || a != acc.ID {
		return
	}
	for _, b := range p.appleRelay {
		if b.AccountID == acc.ID && b.Alias != "" {
			p.appleRelayRow(acc, b, indent+4)
		}
	}
}

// appleRelayModes are the Apple relay mailbox's modes, as menus list them.
var appleRelayModes = []struct{ mode, key string }{
	{core.MailboxAlso, "settings.simplelogin.mailbox.also"},
	{core.MailboxOnly, "settings.simplelogin.mailbox.only"},
	{core.MailboxOff, "settings.simplelogin.mailbox.off"},
}

// appleRelayRow is a row of the Apple relay mailbox, with its unread count.
func (p *mailPage) appleRelayRow(acc core.Account, b core.AppleRelayBox, indent float32) {
	t := theme.Of()
	v := core.AppleRelayView(acc.ID, b.Alias)
	on := p.viewShown(v)
	icon, label := "shield", i18n.Tf("mail.applerelay.label", accountName(acc))
	if b.Alias != "" {
		icon, label = "at", i18n.Tf("mail.mailbox.label", b.Alias)
	}
	item := kit.SidebarItem(kit.SidebarItemOpts{
		Selected: on, Covered: p.viewEdit != nil, Muted: !on, Indent: indent,
		OnClick: func() { defer live.Bump(); p.a.navigate(Route{Page: PageMail, View: v}) },
	}).Label(label)
	p.sideStop(item, v)
	item.Children(func() {
		kit.SidebarIcon(item, icon, on)
		ui.Text(appleRelayName(b)).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1)).Role(ui.RoleNone)
		if b.Unread > 0 {
			kit.Text(strconv.Itoa(b.Unread), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
	})
	item.ContextMenu(func(m *ui.Menu) {
		m.Item(i18n.T("mail.mark_all_read")).Disabled(b.Unread == 0).OnClick(func() {
			defer live.Bump()
			p.markViewAsRead(v)
		})
		if b.Alias == "" {
			m.Separator()
			for _, mode := range appleRelayModes {
				m.Item(i18n.T(mode.key)).Checked(p.a.appleRelay.Mailbox == mode.mode).OnClick(func() {
					defer live.Bump()
					p.a.setAppleRelayMailbox(mode.mode)
				})
			}
		}
		m.Separator()
		p.accountItems(m, acc, 0)
	})
}

// appleRelayView is the settings section of Apple's relay: how its mailbox
// shows. Apple has no API, so there is nothing to set up.
func (p *settingsPage) appleRelayView() {
	a := p.a
	mode := cmp.Or(a.appleRelay.Mailbox, core.MailboxAlso)
	settingsSection(i18n.T("settings.applerelay"), i18n.T("settings.applerelay.foot"), func() {
		settingRow(i18n.T("settings.simplelogin.mailbox.row"), i18n.T("settings.applerelay.mailbox.help"), func() ui.Element {
			opts := make([]kit.Option[string], 0, len(appleRelayModes))
			for _, m := range appleRelayModes {
				opts = append(opts, kit.Option[string]{Value: m.mode, Label: i18n.T(m.key)})
			}
			return settingPick(i18n.T("settings.simplelogin.mailbox.row"), &mode, opts, func() {
				if mode != cmp.Or(a.appleRelay.Mailbox, core.MailboxAlso) {
					a.setAppleRelayMailbox(mode)
				}
			})
		})
	})
}
