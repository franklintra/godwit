package app

// A mail of the user's archive that is not on this computer
// (docs/adr/0075-mail-archive.md): read-only, with its attachments and the
// ways to answer it. Nothing of it is stored but the files opened.

import (
	"cmp"
	"context"
	"math"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// archivedPage shows the archived mail the route names.
type archivedPage struct {
	a    *App
	id   int64 // the mail shown or being read, 0 for none
	read latest
	mail *core.ArchivedMail // nil until read
	err  error

	// The body's page (Platform.NewBodyView), as the reader's msgBody has it.
	view    ui.NativeWebView
	close   func(reuse bool)
	height  int // CSS px; -1 until the page reports
	painted bool
	pan     float32

	answering string // the mode of the answer being made, "" for none
}

var _ pageView = (*archivedPage)(nil)

func (a *App) archived() *archivedPage { return a.pages[PageArchived].(*archivedPage) }

// archivedMessage is the message id an archived mail has for its body's page
// and its files' downloads: below 0, where no stored message is.
func archivedMessage(id int64) int64 { return -id }

func (p *archivedPage) Title() (string, string) { return i18n.T("archive.title"), "" }

func (p *archivedPage) Sidebar() { p.a.mail.Sidebar() }

func (p *archivedPage) refresh(dirty []events.Event) {
	if len(dirty) > 0 || p.a.mail.missed { // else the sidebar beside it is as it was
		p.a.mail.refresh(dirty)
	}
	if id := p.a.route.Archived; id != p.id {
		p.leave()
		p.id = id
		p.load()
	}
}

// load reads the mail from the archive.
func (p *archivedPage) load() {
	id, a := p.id, p.a
	p.err = nil
	var m core.ArchivedMail
	p.read.Run(a, func(ctx context.Context) (err error) {
		m, err = a.svc.GetArchivedMail(ctx, id)
		return err
	}, func(err error) {
		if p.err = err; err != nil {
			return
		}
		p.mail = &m
		p.show()
	})
}

// show makes the body's page: the reader's own, given what was just read, so
// the mail looks and is guarded as any other. It may run the event loop.
func (p *archivedPage) show() {
	id, m := p.id, p.mail
	if m.HTML == "" && m.Text == "" {
		return
	}
	v, release, err := p.a.plat.NewBodyView(archivedMessage(id), &core.Message{MessageSummary: core.MessageSummary{ID: archivedMessage(id), Subject: m.Subject},
		HTML: m.HTML, Text: m.Text, RemoteImagesBlocked: m.RemoteImagesBlocked, Truncated: m.Truncated})
	if p.id != id || p.mail != m || p.view != nil || p.a.ctx.Err() != nil {
		if err == nil {
			release(p.a.ctx.Err() == nil)
		}
		return
	}
	if err != nil {
		p.err = err
		return
	}
	p.view, p.close, p.height, p.painted, p.pan = v, release, -1, false, 0
	p.a.after(bodyPaintTimeout, func() { // a page that says nothing shows as it is: it may say why
		if p.view == v && !(p.painted && p.height >= 0) {
			p.painted, p.height = true, max(p.height, archivedBodyMin)
		}
	})
}

// archivedBodyMin is the height of a body whose page reported none.
const archivedBodyMin = 240

// leave forgets the mail: it was only read.
func (p *archivedPage) leave() {
	p.read.Stop()
	if p.close != nil {
		p.close(p.a.ctx.Err() == nil)
	}
	p.id, p.mail, p.err, p.view, p.close = 0, nil, nil, nil, nil
}

// back goes to where the mail was opened from, with the search it was in.
func (p *archivedPage) back() {
	a, id := p.a, p.id
	if len(a.history) == 0 {
		a.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}})
	} else {
		a.back()
	}
	a.backToArchive(id)
}

// archivedView is the page of v, if it is the archived mail's body.
func (a *App) archivedView(v ui.NativeWebView) *archivedPage {
	if p := a.archived(); p.view != nil && p.view == v {
		return p
	}
	return nil
}

// answer makes a draft that answers the mail and opens it.
func (p *archivedPage) answer(mode string) {
	if p.answering != "" || p.mail == nil {
		return
	}
	p.answering = mode
	a, id := p.a, p.id
	var d core.Draft
	a.do(func(ctx context.Context) (err error) {
		d, err = a.svc.AnswerArchived(ctx, id, mode)
		return err
	}, func(err error) {
		p.answering = ""
		if err != nil {
			a.toastErr(err)
			return
		}
		a.plat.OpenCompose(d.ID)
	})
}

// file is attachment i as the download queue knows it.
func (p *archivedPage) file(i int) core.AttachmentInfo {
	f := p.mail.Attachments[i]
	return core.AttachmentInfo{ID: archivedMessage(p.id)<<16 - int64(i), Filename: f.Name, ContentType: f.ContentType, Size: int(min(f.Size, math.MaxInt32))}
}

// fetch downloads attachment i as kind and dest say, then use takes its file
// in the cache, off the UI thread, and done runs on it.
func (p *archivedPage) fetch(i int, kind downloadKind, dest any, use func(src string) error, done func(err error)) {
	a, id, file := p.a, p.id, p.mail.Attachments[i].ID
	a.download(kind, dest, []core.AttachmentInfo{p.file(i)}, func(ctx context.Context) error {
		src, err := a.svc.ArchivedAttachment(ctx, id, file)
		if err != nil {
			return err
		}
		return use(src)
	}, done)
}

// openFile opens attachment i with its application, or with look in the
// system's preview, from a copy that Close removes (as App.openAttachment).
func (p *archivedPage) openFile(i int, look bool) {
	a, name := p.a, p.file(i).Name()
	var dst string
	dest := any(nil)
	if look {
		dest = "quicklook"
	}
	p.fetch(i, downloadOpen, dest, func(src string) error {
		dir, err := a.tempDir(a.plat.TempDir())
		if err != nil {
			return err
		}
		dst = filepath.Join(dir, name)
		if err := copyFile(src, dst); err != nil || look {
			return err
		}
		return a.plat.OpenPath(dst)
	}, func(err error) {
		if err == nil && look {
			err = a.plat.QuickLook(dst)
		}
		a.toastErr(err)
	})
}

// saveFile copies attachment i where the user chooses.
func (p *archivedPage) saveFile(i int) {
	a, id, name := p.a, p.id, p.file(i).Name()
	var dst string
	a.do(func(context.Context) (err error) {
		dst, err = a.plat.SaveFile(name)
		return err
	}, func(err error) {
		if err != nil || dst == "" || p.id != id || p.mail == nil {
			a.toastErr(err)
			return
		}
		p.fetch(i, downloadSave, dst, func(src string) error { return saveFile(src, dst) }, a.toastErr)
	})
}

func (p *archivedPage) Content() {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	ui.Shortcut(0, ui.KeyEscape, func() {
		if !c.ShortcutRepeated() {
			defer live.Bump()
			p.back()
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyP, func() { p.print() })
	ui.Shortcut(ui.Cmd, ui.KeyR, func() { defer live.Bump(); p.answer("reply") })
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyR, func() { defer live.Bump(); p.answer("reply_all") })
	kit.Panel(panelRadius()).Style(style.Grow(1)).Children(func() {
		live.Page(func() { p.bar() })
		ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(p.a.readerMaxWidth()), style.AlignSelf(style.Center),
				style.Padding(th.Space(4), th.Space(7), th.Space(8)), style.Gap(th.Space(3.5))).Children(func() {
				live.Page(p.head)
				p.body()
			})
		})
	})
}

func (p *archivedPage) print() {
	if p.view != nil && p.painted {
		p.a.plat.Print(archivedMessage(p.id))
	}
}

// bar is the way back and the answers.
func (p *archivedPage) bar() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	ui.Row().Style(style.Align(style.Center), style.Gap(th.Space(1.5)), style.Padding(th.Space(2), th.Space(3)), style.BorderColor(t.Border), style.BorderWidth(0, 0, theme.Hairline, 0)).Children(func() {
		kit.Button(i18n.T("archive.back"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm, Icon: "arrow-left"}).OnClick(live.H(p.back))
		ui.Spacer()
		for _, b := range []struct{ mode, key, icon string }{{"reply", "reader.reply", "reply"}, {"reply_all", "reader.reply_all", "reply-all"}, {"forward", "reader.forward", "forward"}} {
			kit.Button(i18n.T(b.key), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Icon: b.icon, Disabled: p.mail == nil || p.answering != ""}).
				OnClick(func() { defer live.Bump(); p.answer(b.mode) })
		}
	})
}

// head is everything above the body.
func (p *archivedPage) head() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	if p.err != nil {
		kit.Alert(kit.ToneDanger, humanize(p.err), func() {
			kit.Button(i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneDanger}).Style(style.NoShrink(true)).OnClick(func() {
				defer live.Bump()
				id := p.id
				p.leave()
				p.id = id
				p.load()
			})
		})
	}
	m := p.mail
	if m == nil {
		if p.err == nil {
			ui.Row().Style(style.Justify(style.Center), style.Padding(th.Space(12))).Children(func() { kit.Spinner() })
		}
		return
	}
	muted := func(text string) ui.Element {
		return kit.Text(text, t.Text.Xs).Style(style.TextColor(t.Muted))
	}
	kit.Text(cmp.Or(m.Subject, i18n.T("mail.no_subject")), t.Text.Xl).Style(style.FontWeight(600)).Selectable()
	ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
		ui.Icon(icons.Get("archive")).Style(style.Width(theme.IconSm), style.Height(theme.IconSm), style.NoShrink(true), style.TextColor(t.Muted))
		muted(i18n.T("archive.note")).Style(style.Shrink(1))
	})
	who := cmp.Or(m.FromName, displayName(m.From), "?")
	ui.Row().Style(style.Gap(th.Space(2.5)), style.Align(style.Start)).Children(func() {
		kit.Avatar(who)
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(0.5))).Children(func() {
			ui.Row().Style(style.Wrap(true), style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
				ui.Text(who).Style(style.FontWeight(500)).Selectable()
				if m.From != "" && m.From != who {
					muted("<" + m.From + ">").Selectable()
				}
			})
			for _, l := range []struct {
				key  string
				list []string
			}{{"reader.to", m.To}, {"reader.cc", m.Cc}} {
				if len(l.list) > 0 {
					muted(i18n.Tf(l.key, strings.Join(l.list, ", "))).Style(style.MaxLines(4)).Selectable()
				}
			}
		})
		if !m.Date.IsZero() {
			muted(senderDate(p.a.clock.Now(), m.Date.Local())).Style(style.NoShrink(true), style.Margin(th.Space(0.5), 0, 0, 0))
		}
	})
	if n := len(m.Attachments); n > 0 {
		ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(th.Space(1.5))).Label(i18n.Plural("reader.attachments.count", n)).Children(func() {
			for i := range m.Attachments {
				p.pill(i)
			}
		})
	}
	if m.RemoteImagesBlocked > 0 {
		muted(i18n.Plural("reader.images_not_loaded", m.RemoteImagesBlocked))
	}
	if m.Truncated {
		muted(i18n.T("reader.truncated"))
	}
}

// pill is an attachment: a click opens it, Space previews it, and its
// buttons save it or stop its download.
func (p *archivedPage) pill(i int) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	a, att := p.a, p.file(i)
	name := att.Name()
	chip := kit.Block(ui.Row(), kit.ToneOutline).Style(style.MaxWidth(theme.AttachmentWidth), style.Align(style.Center), style.Padding(0, th.Space(0.5), 0, 0))
	chip.ContextMenu(func(m *ui.Menu) {
		m.Item(i18n.T("link.open")).OnClick(func() { defer live.Bump(); p.openFile(i, false) })
		m.Item(i18n.T("palette.act_preview")).OnClick(func() { defer live.Bump(); p.openFile(i, true) })
		m.Separator()
		m.Item(i18n.T("reader.save_as")).OnClick(func() { defer live.Bump(); p.saveFile(i) })
	})
	chip.Children(func() {
		file := kit.Pressable(kit.PressableOpts{Bare: true, OnClick: func() { defer live.Bump(); p.openFile(i, false) }}).Label(name).
			Style(style.Shrink(1), style.Height(th.Space(8)), style.Padding(0, th.Space(2)), style.Gap(th.Space(2)), style.Align(style.Center), style.Radius(t.Radius.Md))
		file.OnShortcut(0, ui.KeySpace, func() { defer live.Bump(); p.openFile(i, true) })
		file.Children(func() {
			if img := a.typeIcon(iconExt(name)); img != nil {
				ui.Image(func() ui.ImageSource { return img }).Fit(ui.Contain).Style(style.Width(th.Space(5)), style.Height(th.Space(5)), style.NoShrink(true))
			} else {
				ui.Icon(icons.Get("file-text")).Style(style.Width(theme.IconSm), style.Height(theme.IconSm), style.NoShrink(true), style.TextColor(t.Muted))
			}
			ui.Text(name).Style(style.SingleLine(true), style.Shrink(1))
			kit.Text(byteSize(att.Size), t.Text.Xs).Style(style.TextColor(t.Muted), style.NoShrink(true))
		})
		if a.downloadState(att.ID) != downloadNone {
			kit.Spinner().Style(style.Width(theme.IconSm), style.Height(theme.IconSm)).Label(i18n.Tf("reader.attachments.downloading", name))
			kit.IconButton("x", i18n.Tf("reader.attachments.cancel_download", name), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).
				OnClick(func() { defer live.Bump(); a.cancelDownload(att.ID) })
			return
		}
		kit.IconButton("download", i18n.T("reader.save_as")+" "+name, kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).
			OnClick(func() { defer live.Bump(); p.saveFile(i) })
	})
}

// body is the mail's page, unseen until it has painted at its height.
func (p *archivedPage) body() {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	type state struct {
		view  ui.NativeWebView
		shown bool
	}
	live.On(func() state { return state{p.view, p.painted && p.height >= 0} }, func(st state) {
		if st.view == nil {
			return
		}
		wv := kit.PreparingWebView
		if st.shown {
			wv = kit.WebView
		}
		e := wv(st.view).Style(style.Height(live.F(func() float32 { return max(float32(p.height), th.Space(6)) })))
		e.OnScroll(func(ev ui.ScrollEvent) bool { return p.a.panView(st.view, &p.pan, ev) })
		if goos != "linux" { // as the reader's messageBody
			e.Style(style.Radius(t.Radius.Xl), style.Overflow(style.Clip))
		}
	})
}
