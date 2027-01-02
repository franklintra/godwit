package app

// The settings page of the Godwit account (docs/adr/0078-godwit-account.md):
// what it says, the user's devices, the mail accounts still to connect here,
// and the keys that other devices join with.

import (
	"cmp"
	"context"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// syncPage is the page's state.
type syncPage struct {
	acct    core.SyncAccount
	devices []core.SyncDevice
	loaded  bool
	read    latest

	url, key, name string // the form of a device in no account
	show, busy     bool
	err            error

	invite  *core.SyncInvite // a key just made
	leaving bool             // the dialog that asks is open
	removes core.SyncDevice  // the one it asks about
	asks    bool
}

// loadSync reads the account and its devices, as the page opens and at each
// syncaccount.changed.
func (p *settingsPage) loadSync() {
	f := &p.sync
	var acct core.SyncAccount
	var devices []core.SyncDevice
	f.read.Run(p.a, func(ctx context.Context) (err error) {
		if acct, err = p.a.svc.GetSyncAccount(ctx); err != nil || !acct.On {
			return err
		}
		devices, err = p.a.svc.ListSyncDevices(ctx)
		if err != nil { // the account's own problem says why
			devices, err = nil, nil
			acct, err = p.a.svc.GetSyncAccount(ctx)
		}
		return err
	}, func(err error) {
		if err != nil {
			f.err = err
			return
		}
		if !f.acct.On && acct.On {
			f.url, f.key, f.err = "", "", nil
		}
		if f.acct, f.loaded = acct, true; len(devices) > 0 || !acct.On {
			f.devices = devices
		}
		f.url = cmp.Or(f.url, acct.URL)
	})
}

// act runs one of the page's calls, which its buttons wait for.
func (p *settingsPage) actSync(call func(context.Context) error, then func()) {
	f := &p.sync
	f.busy, f.err = true, nil
	p.a.do(call, func(err error) {
		f.busy, f.err = false, err
		if err == nil && then != nil {
			then()
		}
		p.loadSync()
	})
}

func (p *settingsPage) syncView() {
	pageHeading(pageName("sync"), i18n.T("settings.sync.help"))
	f := &p.sync
	if !f.loaded {
		return
	}
	if !f.acct.On {
		p.syncJoin()
		return
	}
	p.syncCard()
	p.syncDevices()
	if len(f.acct.ToConnect) > 0 {
		p.syncToConnect()
	}
	p.syncAdd()
	p.syncDialogs()
}

// syncJoin is the form of a device that is in no account.
func (p *settingsPage) syncJoin() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	f, a := &p.sync, p.a
	settingsSection("", "", func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(th.Space(4)), style.Gap(th.Space(3))).Children(func() {
			if f.acct.Problem == core.SyncProblemRevoked {
				kit.Alert(kit.ToneWarning, i18n.T("settings.sync.problem.revoked"), nil)
			}
			formRow(i18n.T("settings.sync.address"), func() ui.Element {
				return kit.Input(live.Sig(&f.url), kit.InputOpts{Placeholder: "https://godwit.example.ts.net"}).Element
			}, nil)
			formRow(i18n.T("settings.device.push.key"), func() ui.Element { return secretInput(&f.key, &f.show).Element }, func() {
				kit.Text(i18n.T("settings.sync.key_help"), t.Text.Xs).Style(style.TextColor(t.Muted))
			})
			formRow(i18n.T("settings.sync.name"), func() ui.Element { return kit.Input(live.Sig(&f.name), kit.InputOpts{}).Element }, nil)
			p.syncError()
			ui.Row().Style(style.Gap(th.Space(2)), style.Justify(style.End), style.Align(style.Center)).Children(func() {
				if f.busy {
					kit.Spinner()
				}
				kit.Button(i18n.T("settings.sync.join"), kit.ButtonOpts{Size: kit.SizeSm}).Disabled(live.F(func() bool {
					return f.busy || strings.TrimSpace(f.url) == "" || strings.TrimSpace(f.key) == ""
				})).OnClick(func() {
					live.Sync()
					defer live.Bump()
					url, key, name := strings.TrimSpace(f.url), strings.TrimSpace(f.key), strings.TrimSpace(f.name)
					p.actSync(p.asOwner(func(ctx context.Context) error { _, err := a.svc.JoinSyncAccount(ctx, url, key, name); return err }), nil)
				})
			})
		})
	})
}

// syncProblem is what a SyncAccount.Problem means to the user, "" for none.
func syncProblem(problem string) string {
	switch problem {
	case core.SyncProblemUnreachable:
		return i18n.T("settings.sync.problem.unreachable")
	case core.SyncProblemRevoked:
		return i18n.T("settings.sync.problem.revoked")
	case core.SyncProblemFull:
		return i18n.T("settings.sync.problem.full")
	case core.SyncProblemDamaged:
		return i18n.T("settings.sync.problem.damaged")
	case "":
		return ""
	}
	return i18n.T("settings.sync.problem.server")
}

// syncError says why the last button failed, unless the account's own problem
// says it already.
func (p *settingsPage) syncError() {
	if text := humanize(p.sync.err); text != "" && text != syncProblem(p.sync.acct.Problem) {
		kit.Alert(kit.ToneDanger, text, nil)
	}
}

func (p *settingsPage) syncCard() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	f, a := &p.sync, p.a
	settingsSection("", "", func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(th.Space(4)), style.Gap(th.Space(3))).Children(func() {
			if text := syncProblem(f.acct.Problem); text != "" {
				kit.Alert(kit.ToneWarning, text, nil)
			}
			p.syncError()
			ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(1))).Children(func() {
					ui.Text(strings.TrimPrefix(f.acct.URL, "https://")).Style(style.SingleLine(true))
					status := ""
					if !f.acct.LastSync.IsZero() {
						status = i18n.Tf("shell.sync.synced", a.ago(f.acct.LastSync))
					}
					if f.acct.Pending > 0 {
						status = i18n.Tf("settings.sync.pending", f.acct.Pending)
					}
					kit.Text(status, t.Text.Xs).Style(style.TextColor(t.Muted))
				})
				if f.busy {
					kit.Spinner()
				}
				kit.Button(i18n.T("settings.account.sync_now"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Disabled: f.busy}).
					OnClick(func() { defer live.Bump(); p.actSync(a.svc.SyncAccountNow, nil) })
				kit.Button(i18n.T("settings.sync.leave"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm, Tone: kit.ToneDanger, Disabled: f.busy}).
					OnClick(func() { defer live.Bump(); f.leaving = true })
			})
		})
	})
}

func (p *settingsPage) syncDevices() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	f, a := &p.sync, p.a
	var rows []func()
	for _, d := range f.devices {
		rows = append(rows, func() {
			ui.Row().Style(style.Width(style.Fill), style.Padding(th.Space(3), th.Space(4)), style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(1))).Children(func() {
					ui.Text(d.Name).Style(style.SingleLine(true))
					about := i18n.Tf("settings.sync.seen", a.ago(d.LastSeen))
					if d.This {
						about = i18n.T("settings.sync.this")
					}
					if d.Program != "" {
						about = i18n.T("settings.sync.program") + " · " + about
					}
					kit.Text(about, t.Text.Xs).Style(style.TextColor(t.Muted))
				})
				if !d.This {
					kit.Button(i18n.T("settings.sync.remove"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm, Tone: kit.ToneDanger, Disabled: f.busy}).
						OnClick(func() { defer live.Bump(); f.removes, f.asks = d, true })
				}
			})
		})
	}
	if len(rows) > 0 {
		settingsSection(i18n.T("settings.sync.devices"), "", rows...)
	}
}

// syncToConnect are the mail accounts of the other devices. Their passwords
// never come this way.
func (p *settingsPage) syncToConnect() {
	f, a := &p.sync, p.a
	var rows []func()
	for _, m := range f.acct.ToConnect {
		rows = append(rows, func() {
			settingRow(m.Email, m.Name, func() ui.Element {
				rowButton(i18n.T("settings.sync.connect.hide"), kit.Ghost, f.busy).OnClick(func() {
					defer live.Bump()
					p.actSync(func(ctx context.Context) error { return a.svc.ForgetSyncMailAccount(ctx, m.Email) }, nil)
				})
				return ui.Element{}
			})
		})
	}
	settingsSection(i18n.T("settings.sync.connect"), i18n.T("settings.sync.connect.help"), rows...)
}

// asOwner is call once the system has checked that the computer's user is
// there, as for a set-up code (deviceDialog.allow): a key opens all that the
// account holds, and a device that joins shares what it has.
func (p *settingsPage) asOwner(call func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		ok, err := p.a.plat.Authenticate(i18n.T("settings.sync.auth"))
		if err != nil || !ok {
			return err
		}
		return call(ctx)
	}
}

// makeSyncKey makes a key for another computer or a program to join with.
func (p *settingsPage) makeSyncKey(program bool) {
	f := &p.sync
	var inv *core.SyncInvite // nil when the user gave up
	f.invite = nil
	p.actSync(p.asOwner(func(ctx context.Context) error {
		i, err := p.a.svc.InviteSyncDevice(ctx, program)
		if err == nil {
			inv = &i
		}
		return err
	}), func() { f.invite = inv })
}

func (p *settingsPage) syncAdd() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	f, a := &p.sync, p.a
	invite := func(program bool) func() { return func() { defer live.Bump(); p.makeSyncKey(program) } }
	rows := []func(){
		func() {
			settingRow(pageName("devices"), i18n.T("settings.sync.add.phone"), func() ui.Element {
				rowButton(i18n.T("settings.device.button"), kit.Outline, p.device.open).OnClick(live.H(p.device.show))
				return ui.Element{}
			})
		},
		func() {
			settingRow(i18n.T("settings.sync.add.computer"), i18n.T("settings.sync.key_help"), func() ui.Element {
				rowButton(i18n.T("settings.sync.add.make"), kit.Outline, f.busy).OnClick(invite(false))
				return ui.Element{}
			})
		},
		func() {
			settingRow(i18n.T("settings.sync.add.program"), i18n.T("settings.sync.add.program.help"), func() ui.Element {
				rowButton(i18n.T("settings.sync.add.make"), kit.Outline, f.busy).OnClick(invite(true))
				return ui.Element{}
			})
		},
	}
	if inv := f.invite; inv != nil && a.clock.Now().Before(inv.ExpiresAt) {
		rows = append(rows, func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(th.Space(4)), style.Gap(th.Space(3))).Children(func() {
				for _, v := range []struct{ name, text string }{{i18n.T("settings.sync.address"), inv.URL}, {i18n.T("settings.device.push.key"), inv.Key}} {
					ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
						ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(1))).Children(func() {
							kit.Text(v.name, t.Text.Xs).Style(style.TextColor(t.Muted))
							ui.Text(v.text).Style(style.SingleLine(true), style.Font(theme.Mono))
						})
						c := ui.Current()
						kit.IconButton("copy", i18n.T("settings.sync.copy")+" · "+v.name, kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).
							OnClick(func() { c.WriteClipboard(v.text); a.toast(i18n.T("settings.sync.copied")); live.Bump() })
					})
				}
				kit.Text(i18n.Tf("settings.sync.add.once", i18n.FormatTime(inv.ExpiresAt.In(a.clock.Now().Location()))), t.Text.Xs).Style(style.TextColor(t.Muted))
			})
		})
	}
	settingsSection(i18n.T("settings.sync.add"), "", rows...)
}

func (p *settingsPage) syncDialogs() {
	f, a := &p.sync, p.a
	ask := func(open *bool, title, desc, yes string, do func()) {
		if !*open {
			return
		}
		kit.Dialog(live.Sig(open), title, kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: desc, Close: i18n.T("common.close")}, nil, func() {
			kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { defer live.Bump(); *open = false })
			kit.Button(yes, kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}).OnClick(func() { defer live.Bump(); *open = false; do() })
		})
	}
	ask(&f.leaving, i18n.T("settings.sync.leave"), i18n.T("settings.sync.leave.help"), i18n.T("settings.sync.leave"), func() {
		p.actSync(a.svc.LeaveSyncAccount, func() { f.devices, f.invite = nil, nil })
	})
	d := f.removes
	ask(&f.asks, i18n.T("settings.sync.remove"), i18n.Tf("settings.sync.remove.help", d.Name), i18n.T("settings.sync.remove"), func() {
		p.actSync(func(ctx context.Context) error { return a.svc.RemoveSyncDevice(ctx, d.ID) }, nil)
	})
}
