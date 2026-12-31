package app

// The settings page of the user's mail archive (docs/adr/0075-mail-archive.md).

import (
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

// archiveForm is the archive's address and key as typed.
type archiveForm struct {
	saved      string // the address stored, "" for none
	url, key   string
	show, busy bool
	err        error
	read       latest
}

// loadArchive fills the form with what is stored; the key never comes back.
func (p *settingsPage) loadArchive() {
	f := &p.archive
	var got core.ArchiveServer
	f.read.Run(p.a, func(ctx context.Context) (err error) {
		got, err = p.a.svc.GetArchiveServer(ctx)
		return err
	}, func(err error) {
		if f.busy {
			return // it is being saved
		}
		f.saved, f.url, f.key, f.show, f.err = got.URL, got.URL, "", false, err
	})
}

// saveArchive checks and stores the form, or with forget what it had goes.
func (p *settingsPage) saveArchive(forget bool) {
	f, a := &p.archive, p.a
	in := core.ArchiveServer{URL: strings.TrimSpace(f.url), Key: strings.TrimSpace(f.key), KeySet: true}
	if forget {
		in = core.ArchiveServer{}
	}
	f.busy, f.err = true, nil
	a.do(func(ctx context.Context) error { return a.svc.SetArchiveServer(ctx, in) }, func(err error) {
		f.busy, f.err = false, err
		if err != nil {
			return
		}
		a.archiveSet = !forget
		if forget {
			a.toast(i18n.T("settings.archive.removed"))
		} else {
			a.toast(i18n.T("settings.archive.saved"))
		}
		p.loadArchive()
	})
}

func (p *settingsPage) archivePage() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	f := &p.archive
	pageHeading(pageName("archive"), i18n.T("settings.archive.help"))
	settingsSection("", "", func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(th.Space(4)), style.Gap(th.Space(3))).Children(func() {
			formRow(i18n.T("settings.archive.url"), func() ui.Element {
				return kit.Input(live.Sig(&f.url), kit.InputOpts{Placeholder: "https://archive.example.ts.net"}).Element
			}, nil)
			var help func()
			if f.saved != "" {
				help = func() {
					kit.Text(i18n.T("settings.device.push.key_kept"), t.Text.Xs).Style(style.TextColor(t.Muted))
				}
			}
			formRow(i18n.T("settings.device.push.key"), func() ui.Element { return secretInput(&f.key, &f.show).Element }, help)
			if f.err != nil {
				kit.Alert(kit.ToneDanger, humanize(f.err), nil)
			}
			ui.Row().Style(style.Gap(th.Space(2)), style.Justify(style.End), style.Align(style.Center)).Children(func() {
				if f.busy {
					kit.Spinner()
				}
				if f.saved != "" {
					kit.Button(i18n.T("settings.archive.remove"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm, Tone: kit.ToneDanger, Disabled: f.busy}).
						OnClick(func() { defer live.Bump(); p.saveArchive(true) })
				}
				kit.Button(i18n.T("common.save"), kit.ButtonOpts{Size: kit.SizeSm}).Disabled(live.F(func() bool {
					// the saved key serves the saved address alone
					return f.busy || strings.TrimSpace(f.url) == "" || strings.TrimSpace(f.key) == "" && strings.TrimSpace(f.url) != f.saved
				})).OnClick(func() { live.Sync(); defer live.Bump(); p.saveArchive(false) })
			})
		})
	})
}
