package app

// The part of 「iPhone 和 iPad」 for the user's Wit server
// (docs/adr/0077-wit-on-the-phone.md): this computer only hands it over.

import (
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

// witServerForm is the server's address and key as typed.
type witServerForm struct {
	saved      core.WitServer // as stored, without its key; zero for none
	url, key   string
	show, busy bool
	ok         bool // it just answered
	err        error
	read       latest
}

// loadWitServer fills the form with what is stored; the key never comes back.
func (p *settingsPage) loadWitServer() {
	f := &p.witServer
	var got core.WitServer
	f.read.Run(p.a, func(ctx context.Context) (err error) {
		got, err = p.a.svc.GetWitServer(ctx)
		return err
	}, func(err error) {
		if f.busy {
			return // it is being saved
		}
		f.keep(got)
		f.ok, f.err = false, err
	})
}

func (f *witServerForm) keep(w core.WitServer) { f.saved, f.url, f.key, f.show = w, w.URL, "", false }

// askWitServer runs call, which asks the server, then shows what is stored.
func (p *settingsPage) askWitServer(call func(ctx context.Context) error) {
	f, a := &p.witServer, p.a
	f.busy, f.ok, f.err = true, false, nil
	var got core.WitServer
	a.do(func(ctx context.Context) (err error) {
		if err = call(ctx); err == nil {
			got, err = a.svc.GetWitServer(ctx)
		}
		return err
	}, func(err error) {
		f.busy, f.err = false, err
		if err == nil { // else what was typed stays, to correct it
			f.keep(got)
			f.ok = got.KeySet
		}
	})
}

// saveWitServer checks and stores the form.
func (p *settingsPage) saveWitServer() {
	in := core.WitServer{URL: strings.TrimSpace(p.witServer.url), Key: strings.TrimSpace(p.witServer.key)}
	p.askWitServer(func(ctx context.Context) error { return p.a.svc.SetWitServer(ctx, in) })
}

func (p *settingsPage) witServerSection() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	f := &p.witServer
	set := f.saved.URL != ""
	note := i18n.T("settings.device.wit.help")
	if set {
		note = i18n.T("settings.device.wit.gets")
	}
	settingsSection(i18n.T("settings.device.wit"), note, func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(th.Space(4)), style.Gap(th.Space(3))).Children(func() {
			formRow(i18n.T("settings.device.push.url"), func() ui.Element {
				return kit.Input(live.Sig(&f.url), kit.InputOpts{Placeholder: "https://wit.example.ts.net"}).Element
			}, nil)
			var help func()
			if set {
				help = func() {
					kit.Text(i18n.T("settings.device.push.key_kept"), t.Text.Xs).Style(style.TextColor(t.Muted))
				}
			}
			formRow(i18n.T("settings.device.push.key"), func() ui.Element { return secretInput(&f.key, &f.show).Element }, help)
			if f.err != nil {
				kit.Alert(kit.ToneDanger, humanize(f.err), nil)
			}
			if set {
				ui.Column().Style(style.Gap(th.Space(1))).Children(func() {
					kit.Text(i18n.Tf("settings.device.wit.models", strings.Join(f.saved.Models, ", ")), t.Text.Xs).Style(style.TextColor(t.Muted))
					kit.Text(i18n.Tf("settings.device.wit.tools", strconv.Itoa(f.saved.Tools)), t.Text.Xs).Style(style.TextColor(t.Muted))
				})
			}
			ui.Row().Style(style.Gap(th.Space(2)), style.Justify(style.End), style.Align(style.Center)).Children(func() {
				if f.busy {
					kit.Spinner()
				}
				if f.ok {
					kit.StatusDot(kit.OK)
					kit.Text(i18n.T("settings.device.wit.ok"), t.Text.Xs).Style(style.TextColor(t.Muted), style.Grow(1))
				}
				if set {
					kit.Button(i18n.T("settings.device.push.remove"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm, Tone: kit.ToneDanger, Disabled: f.busy}).OnClick(func() {
						defer live.Bump()
						p.askWitServer(func(ctx context.Context) error { return p.a.svc.SetWitServer(ctx, core.WitServer{}) })
					})
					kit.Button(i18n.T("settings.device.wit.check"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Disabled: f.busy}).OnClick(func() {
						defer live.Bump()
						p.askWitServer(func(ctx context.Context) error { _, err := p.a.svc.CheckWitServer(ctx); return err })
					})
				}
				kit.Button(i18n.T("common.save"), kit.ButtonOpts{Size: kit.SizeSm}).Disabled(live.F(func() bool {
					// the saved key serves the saved address alone
					url, key := strings.TrimSpace(f.url), strings.TrimSpace(f.key)
					return f.busy || url == "" || key == "" && (url != f.saved.URL || !set)
				})).OnClick(func() { live.Sync(); defer live.Bump(); p.saveWitServer() })
			})
		})
	})
}
