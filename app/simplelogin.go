package app

import (
	"context"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// simpleLoginUI is the SimpleLogin integration as the interface knows it
// (ADR 0053): its state and aliases as the last load read them, and the
// settings page's form.
type simpleLoginUI struct {
	state   core.SimpleLoginState
	aliases []core.SimpleLoginAlias

	key, baseURL string // the form: a new key ("" keeps the stored one) and the instance
	formSet      bool   // baseURL was filled from state
	busy         bool
	err          error
}

// loadSimpleLogin reads the integration's state and, while it is on, its
// cached aliases (nothing reaches SimpleLogin). ok is false when it could
// not be read, and the last state stays.
func loadSimpleLogin(ctx context.Context, svc Service) (st core.SimpleLoginState, aliases []core.SimpleLoginAlias, ok bool) {
	st, err := svc.SimpleLogin(ctx)
	if err != nil {
		return st, nil, false
	}
	if st.Enabled {
		if aliases, err = svc.ListSimpleLoginAliases(ctx, 0); err != nil {
			return st, nil, false
		}
	}
	return st, aliases, true
}

// setSimpleLoginMailbox sets how the SimpleLogin mailbox shows, from the
// sidebar's menu or the settings page.
func (a *App) setSimpleLoginMailbox(mode string) {
	a.do(func(ctx context.Context) error {
		_, err := a.svc.SetSimpleLoginMailbox(ctx, mode)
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

// simpleLoginRun runs fn for the settings page, then reloads.
func (a *App) simpleLoginRun(fn func(ctx context.Context) error) {
	a.sl.busy, a.sl.err = true, nil
	a.do(fn, func(err error) {
		a.sl.busy, a.sl.err = false, err
		if err == nil {
			a.sl.key = ""
		}
		a.load()
		if a.mail != nil {
			a.mail.reload()
		}
	})
}

// simpleLoginView is the SimpleLogin page of Settings: the key and the
// instance, the switch, how its mailbox shows, the mailboxes and the
// aliases with their switches.
func (p *settingsPage) simpleLoginView() {
	c := ui.Current()
	a := p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	sl := &a.sl
	if !sl.formSet {
		sl.baseURL, sl.formSet = sl.state.BaseURL, true
	}
	on := sl.state.Enabled
	rows := []func(){
		func() {
			kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&on)}, i18n.T("settings.simplelogin.enabled"), i18n.T("settings.simplelogin.enabled.help"), "", nil).OnChange(func() {
				live.Sync()
				defer live.Bump()
				if on != sl.state.Enabled && !sl.busy {
					in := core.SimpleLoginSetup{Enabled: on, BaseURL: sl.baseURL, APIKey: sl.key}
					a.simpleLoginRun(func(ctx context.Context) error { _, err := a.svc.SetSimpleLogin(ctx, in); return err })
				}
			})
		},
		func() {
			settingRow(i18n.T("settings.simplelogin.key"), i18n.T("settings.simplelogin.key.help"), func() ui.Element {
				ph := ""
				if sl.state.KeySet {
					ph = i18n.T("settings.simplelogin.key.kept")
				}
				return kit.Input(live.Sig(&sl.key), kit.InputOpts{Password: true, Placeholder: ph}).Style(s.Width(theme.SettingsControlWidth)).Label(i18n.T("settings.simplelogin.key"))
			})
		},
		func() {
			settingRow(i18n.T("settings.simplelogin.base_url"), i18n.T("settings.simplelogin.base_url.help"), func() ui.Element {
				return kit.Input(live.Sig(&sl.baseURL), kit.InputOpts{Placeholder: "https://app.simplelogin.io"}).Style(s.Width(theme.SettingsControlWidth)).Label(i18n.T("settings.simplelogin.base_url"))
			})
		},
		func() {
			status := i18n.T("settings.simplelogin.never")
			if !sl.state.RefreshedAt.IsZero() {
				status = i18n.Tf("settings.simplelogin.refreshed", sl.state.RefreshedAt.Local().Format("2006-01-02 15:04"))
			}
			if sl.state.LastError != "" {
				status += " · " + sl.state.LastError
			}
			if sl.err != nil {
				status = humanize(sl.err)
			}
			settingRow(i18n.T("settings.simplelogin.status"), status, func() ui.Element {
				ui.Row().Style(s.Gap(th.Space(2)), s.Align(s.Center)).Children(func() {
					rowButton(i18n.T("settings.simplelogin.refresh"), kit.Outline, sl.busy || !sl.state.Enabled).OnClick(func() {
						defer live.Bump()
						a.simpleLoginRun(func(ctx context.Context) error { _, err := a.svc.RefreshSimpleLogin(ctx); return err })
					})
					// a new address needs its key: the stored one stays with its host
					rowButton(i18n.T("settings.simplelogin.save"), kit.Default, live.F(func() bool {
						return sl.busy || sl.key == "" && (sl.baseURL == sl.state.BaseURL || sl.state.KeySet)
					})).OnClick(func() {
						live.Sync()
						defer live.Bump()
						in := core.SimpleLoginSetup{Enabled: sl.state.Enabled || sl.key != "", BaseURL: sl.baseURL, APIKey: sl.key}
						a.simpleLoginRun(func(ctx context.Context) error { _, err := a.svc.SetSimpleLogin(ctx, in); return err })
					})
				})
				return ui.Element{}
			})
		},
	}
	settingsSection("", i18n.T("settings.simplelogin.foot"), rows...)
	if !sl.state.Enabled {
		return
	}
	mode := sl.state.Mailbox
	settingsSection(i18n.T("settings.simplelogin.mailbox"), "", func() {
		settingRow(i18n.T("settings.simplelogin.mailbox.row"), i18n.T("settings.simplelogin.mailbox.help"), func() ui.Element {
			return settingPick(i18n.T("settings.simplelogin.mailbox.row"), &mode, []kit.Option[string]{
				{Value: core.MailboxAlso, Label: i18n.T("settings.simplelogin.mailbox.also")},
				{Value: core.MailboxOnly, Label: i18n.T("settings.simplelogin.mailbox.only")},
				{Value: core.MailboxOff, Label: i18n.T("settings.simplelogin.mailbox.off")},
			}, func() {
				if mode != sl.state.Mailbox {
					sl.state.Mailbox = mode
					a.setSimpleLoginMailbox(mode)
				}
			})
		})
	})
	var mbs []func()
	for _, m := range sl.state.Mailboxes {
		desc := i18n.T("settings.simplelogin.mailbox.no_account")
		if acc, ok := a.accountByID(m.AccountID); ok {
			desc = i18n.Tf("settings.simplelogin.mailbox.account", accountName(acc))
		}
		mbs = append(mbs, func() { settingRow(m.Email, desc, func() ui.Element { return ui.Element{} }) })
	}
	settingsSection(i18n.T("settings.simplelogin.mailboxes"), "", mbs...)
	var rows2 []func()
	for _, al := range sl.aliases {
		var desc []string
		if al.Name != "" {
			desc = append(desc, al.Name)
		}
		if al.Note != "" {
			desc = append(desc, al.Note)
		}
		desc = append(desc, i18n.Tf("settings.simplelogin.alias.counts", fmt.Sprint(al.Forwards), fmt.Sprint(al.Replies)))
		rows2 = append(rows2, func() {
			settingRow(al.Email, strings.Join(desc, " · "), func() ui.Element {
				enabled := al.Enabled
				return kit.Switch(live.Sig(&enabled)).Label(i18n.Tf("settings.simplelogin.alias.switch", al.Email)).OnChange(func() {
					live.Sync()
					defer live.Bump()
					if enabled != al.Enabled && !sl.busy {
						id := al.ID
						a.simpleLoginRun(func(ctx context.Context) error { _, err := a.svc.ToggleSimpleLoginAlias(ctx, id, enabled); return err })
					}
				})
			})
		})
	}
	if len(rows2) == 0 {
		rows2 = append(rows2, func() {
			settingBlock(func() {
				ui.Text(i18n.T("settings.simplelogin.aliases.none")).Style(s.TextColor(t.Muted))
			})
		})
	}
	settingsSection(i18n.T("settings.simplelogin.aliases"), "", rows2...)
}
