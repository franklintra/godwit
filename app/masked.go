package app

// Masked addresses (docs/adr/0073-masked-addresses.md): one page for the
// SimpleLogin aliases and the Apple relay aliases, by site, and the card a
// mail's own address opens in the reader.

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// appleAliasesURL is where Apple lets the user turn an alias off: it has no API.
const appleAliasesURL = "https://account.apple.com/account/manage/section/privacy"

const maskedIcon = "spy"

// maskedUI is what the interface knows of the masked addresses.
type maskedUI struct {
	sites  []core.MaskedSite
	known  bool // sites were read once
	failed bool // the last read failed: the reader does not ask again by itself
	read   latest
	busy   bool // a change is on its way to SimpleLogin

	// The dialog that renames an address (id) or makes one (id 0): text is
	// the name, or the site.
	dlg  bool
	id   int64
	text string
	err  error
	// What a new address can be and what is chosen: it starts with prefix,
	// which follows the site (auto) until it is typed over, ends with suffix
	// (signed) and forwards to mailbox.
	prefix, auto string
	suffixes     []core.SimpleLoginSuffix // none until SimpleLogin told them
	suffix       string
	domain       string // of the suffix chosen last: a suffix's word changes each time they are asked for
	mailbox      int64
	options      latest
}

// loadMasked reads the masked addresses again; their page follows. Nothing
// reaches SimpleLogin.
func (a *App) loadMasked() {
	var sites []core.MaskedSite
	a.masked.read.Run(a, func(ctx context.Context) (err error) {
		sites, err = a.svc.MaskedSites(ctx)
		return err
	}, func(err error) {
		a.masked.failed = err != nil
		if err != nil {
			a.toastErr(err)
			return
		}
		a.masked.sites, a.masked.known = sites, true
		if p, ok := a.page().(*maskedPage); ok {
			p.sitesRead()
		}
	})
}

// maskedAddress finds address among the sites read.
func (a *App) maskedAddress(address string) (core.MaskedSite, core.MaskedAddress, bool) {
	for _, site := range a.masked.sites {
		for _, m := range site.Addresses {
			if m.Address == address {
				return site, m, true
			}
		}
	}
	return core.MaskedSite{}, core.MaskedAddress{}, false
}

// maskedDo changes something at SimpleLogin with fn, then reads the
// addresses again.
func (a *App) maskedDo(fn func(ctx context.Context) error, done func(err error)) {
	if a.masked.busy {
		return
	}
	a.masked.busy = true
	a.do(fn, func(err error) {
		a.masked.busy = false
		done(err)
		a.loadMasked()
	})
}

// toggleMasked turns the address on or off at SimpleLogin.
func (a *App) toggleMasked(m core.MaskedAddress, on bool) {
	a.maskedDo(func(ctx context.Context) error {
		_, err := a.svc.ToggleSimpleLoginAlias(ctx, m.AliasID, on)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
		}
	})
}

func (a *App) copyMasked(c *ui.Context, address string) {
	c.WriteClipboard(address)
	a.toast(i18n.T("reader.address_copied"))
}

// newMasked opens the dialog that makes an address.
func (a *App) newMasked() {
	m := &a.masked
	m.dlg, m.id, m.text, m.err, m.prefix, m.auto, m.suffixes, m.suffix, m.mailbox = true, 0, "", nil, "", "", nil, "", 0
	for _, mb := range a.sl.state.Mailboxes { // the default comes first
		if mb.Verified {
			m.mailbox = mb.ID
			break
		}
	}
	a.loadSuffixes()
}

// loadSuffixes asks SimpleLogin what a new address can end with, and keeps
// the domain chosen before: else the first that is not the user's own,
// which would say whose address it is.
func (a *App) loadSuffixes() {
	m := &a.masked
	var o core.SimpleLoginAliasOptions
	m.options.Run(a, func(ctx context.Context) (err error) {
		o, err = a.svc.SimpleLoginAliasOptions(ctx, "")
		return err
	}, func(err error) {
		if err != nil {
			m.err = err
			return
		}
		m.suffixes, m.suffix = o.Suffixes, ""
		if len(o.Suffixes) == 0 {
			return
		}
		i := slices.IndexFunc(o.Suffixes, func(x core.SimpleLoginSuffix) bool { return suffixDomain(x.Suffix) == m.domain })
		if i < 0 {
			i = max(0, slices.IndexFunc(o.Suffixes, func(x core.SimpleLoginSuffix) bool { return !x.Custom }))
		}
		m.suffix = o.Suffixes[i].SignedSuffix
	})
}

// suffixDomain is the domain of an alias suffix, as ".word@domain" or "@domain".
func suffixDomain(suffix string) string { return suffix[strings.LastIndex(suffix, "@")+1:] }

// maskedDialog renames an address or makes one for a site.
func (a *App) maskedDialog() {
	live.On(func() bool { return a.masked.dlg }, func(open bool) {
		if !open {
			return
		}
		c, m := ui.Current(), &a.masked
		title, desc, field, action := i18n.T("masked.rename"), i18n.T("masked.rename.help"), i18n.T("masked.rename"), i18n.T("settings.simplelogin.save")
		if m.id == 0 {
			title, desc, field, action = i18n.T("masked.create.title"), i18n.T("masked.create.help"), i18n.T("masked.create.site"), i18n.T("compose.alias.create")
		}
		submit := func() {
			live.Sync()
			defer live.Bump()
			text := strings.TrimSpace(m.text)
			if text == "" && m.id == 0 {
				return
			}
			id := m.id
			if id == 0 && m.suffix == "" { // the suffixes are on their way, or could not be read
				if m.err != nil {
					m.err = nil
					a.loadSuffixes()
				}
				return
			}
			in := core.MaskedAddressInput{Site: text, Prefix: m.prefix, SignedSuffix: m.suffix, MailboxID: m.mailbox}
			var made core.SimpleLoginAlias
			a.maskedDo(func(ctx context.Context) (err error) {
				if id == 0 {
					made, err = a.svc.CreateMaskedAddress(ctx, in)
				} else {
					_, err = a.svc.RenameSimpleLoginAlias(ctx, id, text)
				}
				return err
			}, func(err error) {
				if m.err = err; err != nil {
					if id == 0 {
						a.loadSuffixes() // a signed suffix lasts some minutes: the next try has a new one
					}
					return
				}
				m.dlg = false
				if id == 0 {
					a.copyMasked(c, made.Email)
				}
			})
		}
		kit.Dialog(live.Sig(&m.dlg), title, kit.DialogOpts{Desc: desc, Close: i18n.T("common.close")}, func() {
			errText := live.F(func() string {
				if m.err != nil {
					return humanize(m.err)
				}
				return ""
			})
			if m.id != 0 {
				kit.Field("", "", errText, func() {
					in := kit.Input(live.Sig(&m.text), kit.InputOpts{Placeholder: field})
					in.Label(field)
					in.OnSubmit(submit)
				})
				return
			}
			a.newMaskedForm(field, errText, submit)
		}, func() {
			kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { defer live.Bump(); m.dlg = false })
			live.On(func() bool { return m.busy || m.id == 0 && m.suffix == "" && m.err == nil }, func(wait bool) { // until its domain can be read
				kit.Button(action, kit.ButtonOpts{Disabled: wait}).OnClick(submit)
			})
		})
	})
}

// newMaskedForm is the dialog's form for a new address: the site, then the
// address, which follows it but can be changed, and where it forwards.
func (a *App) newMaskedForm(site string, errText func() string, submit func()) {
	c, m := ui.Current(), &a.masked
	th := ui.Untrack(c.Theme)
	ui.Column().Style(style.Gap(th.Space(3))).Children(func() {
		in := kit.Input(live.Sig(&m.text), kit.InputOpts{Placeholder: site})
		in.Label(site)
		in.OnChange(func() {
			live.Sync()
			defer live.Bump()
			follows := m.prefix == m.auto
			if m.auto = core.MaskedPrefix(m.text); follows {
				m.prefix = m.auto
			}
		})
		in.OnSubmit(submit)
		kit.Field(i18n.T("masked.create.address"), "", errText, func() {
			ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
				p := kit.Input(live.Sig(&m.prefix), kit.InputOpts{Placeholder: i18n.T("compose.alias.prefix")})
				p.Label(i18n.T("compose.alias.prefix"))
				p.Style(style.Grow(1))
				p.OnSubmit(submit)
				live.On(func() string { return fmt.Sprint(m.suffixes) }, func(string) {
					opts := make([]kit.Option[string], len(m.suffixes))
					for i, x := range m.suffixes {
						opts[i] = kit.Option[string]{Value: x.SignedSuffix, Label: x.Suffix}
					}
					choose := func() {
						live.Sync()
						for _, x := range m.suffixes {
							if x.SignedSuffix == m.suffix {
								m.domain = suffixDomain(x.Suffix)
							}
						}
					}
					kit.SelectWith(kit.SelectOpts{OnChoose: choose}, live.SigChoice(&m.suffix), opts).
						Label(i18n.T("compose.alias.suffix")).Disabled(len(opts) == 0).Style(style.NoShrink(true))
				})
			})
		})
		var boxes []kit.Option[int64]
		for _, mb := range a.sl.state.Mailboxes {
			if mb.Verified {
				boxes = append(boxes, kit.Option[int64]{Value: mb.ID, Label: mb.Email})
			}
		}
		if len(boxes) > 1 {
			kit.Field(i18n.T("masked.create.mailbox"), "", "", func() {
				kit.Select(live.SigChoice(&m.mailbox), boxes).Label(i18n.T("masked.create.mailbox"))
			})
		}
	})
}

func (a *App) renameMasked(m core.MaskedAddress) {
	name := m.Label
	if !strings.Contains(m.Note, name) {
		name = "" // the site's name, not one the user gave
	}
	a.masked.dlg, a.masked.id, a.masked.text, a.masked.err = true, m.AliasID, name, nil
}

// maskedFilters are the page's filters: each keeps the sites with such an address.
var maskedFilters = []struct {
	key string
	in  func(core.MaskedAddress) bool
}{
	{"all", func(core.MaskedAddress) bool { return true }},
	{"never", func(m core.MaskedAddress) bool { return m.Messages == 0 }},
	{"many", func(m core.MaskedAddress) bool { return len(m.Senders) > 1 }},
	{"off", func(m core.MaskedAddress) bool { return !m.Enabled }},
}

// maskedPage lists the sites beside the chosen one's addresses and their mail.
type maskedPage struct {
	a      *App
	query  string
	filter int

	mail   []core.MessageSummary // the mail of mailOf read so far, newest first
	mailOf string                // a site's key
	cursor string
	more   bool
	read   latest
}

var _ pageView = (*maskedPage)(nil)

func newMaskedPage(a *App) *maskedPage { return &maskedPage{a: a} }

// openMasked shows a site (its key, "" the first) on the masked addresses' page.
func (a *App) openMasked(site string) {
	a.navigate(Route{Page: PageMasked, Site: site})
}

func (p *maskedPage) Title() (string, string) { return i18n.T("masked.title"), "" }

func (p *maskedPage) Sidebar() { p.a.mail.Sidebar() }

func (p *maskedPage) refresh(dirty []events.Event) {
	if len(dirty) > 0 || p.a.mail.missed { // else the sidebar beside it is as it was
		p.a.mail.refresh(dirty)
	}
	if p.a.masked.known {
		p.sitesRead() // what is known at once; load brings what changed
	}
	p.load()
}

// load reads the sites, then (sitesRead) the chosen one's mail: as much as
// was read before.
func (p *maskedPage) load() { p.a.loadMasked() }

func (p *maskedPage) sitesRead() {
	if _, ok := p.current(); !ok && len(p.a.masked.sites) > 0 {
		p.a.route.Site = p.a.masked.sites[0].Key
	}
	p.loadMail()
}

const maskedMailPage = 50

func (p *maskedPage) loadMail() {
	site, ok := p.current()
	if !ok {
		p.read.Stop()
		p.mail, p.mailOf, p.cursor = nil, "", ""
		return
	}
	want := 0
	if p.mailOf == site.Key {
		want = len(p.mail)
	}
	addrs := siteAddresses(site)
	var mail []core.MessageSummary
	var cursor string
	p.read.Run(p.a, func(ctx context.Context) error {
		for first := true; first || cursor != "" && len(mail) < want; first = false {
			page, err := p.a.svc.MaskedMail(ctx, addrs, cursor, maskedMailPage)
			if err != nil {
				return err
			}
			mail, cursor = append(mail, page.Items...), page.NextCursor
		}
		return nil
	}, func(err error) {
		if err != nil {
			p.a.toastErr(err)
			return
		}
		p.mail, p.mailOf, p.cursor, p.more = mail, site.Key, cursor, false
	})
}

// loadMore reads the next page of mail and reports whether it started one.
func (p *maskedPage) loadMore() bool {
	site, ok := p.current()
	if !ok || p.more || p.cursor == "" || p.read.loading || p.mailOf != site.Key {
		return false
	}
	p.more = true
	cursor, addrs := p.cursor, siteAddresses(site)
	var page core.MessagePage
	p.read.Also(p.a, func(ctx context.Context) (err error) {
		page, err = p.a.svc.MaskedMail(ctx, addrs, cursor, maskedMailPage)
		return err
	}, func(err error) {
		p.more = false
		if err != nil {
			p.a.toastErr(err)
			p.cursor = ""
			return
		}
		p.mail, p.cursor = append(p.mail, page.Items...), page.NextCursor
	})
	return true
}

func siteAddresses(site core.MaskedSite) []string {
	out := make([]string, 0, len(site.Addresses))
	for _, m := range site.Addresses {
		out = append(out, m.Address)
	}
	return out
}

func (p *maskedPage) current() (core.MaskedSite, bool) { return p.site(p.a.route.Site) }

func (p *maskedPage) site(key string) (core.MaskedSite, bool) {
	i := slices.IndexFunc(p.a.masked.sites, func(s core.MaskedSite) bool { return s.Key == key })
	if i < 0 {
		return core.MaskedSite{}, false
	}
	return p.a.masked.sites[i], true
}

// shown are the sites the filter and the search keep.
func (p *maskedPage) shown() []core.MaskedSite {
	q := strings.ToLower(strings.TrimSpace(p.query))
	var out []core.MaskedSite
	for _, site := range p.a.masked.sites {
		if slices.ContainsFunc(site.Addresses, func(m core.MaskedAddress) bool {
			return maskedFilters[p.filter].in(m) && (q == "" || strings.Contains(site.Key, q) || strings.Contains(m.Address, q) ||
				strings.Contains(strings.ToLower(m.Label), q) || strings.Contains(strings.ToLower(m.Note), q))
		}) {
			out = append(out, site)
		}
	}
	return out
}

func (p *maskedPage) Content() {
	c := ui.Current()
	a, th, r := p.a, ui.Untrack(c.Theme), panelRadius()
	a.listW = a.listWidth()
	kit.Resizer(live.F(func() float32 { return a.listW }), kit.ResizerOpts{Gap: th.Space(2), Label: i18n.T("mail.resize_list"),
		OnMove: func(d float32) {
			a.listW = min(max(a.listW+d, theme.ListMinWidth), theme.ListMaxWidth)
			live.Bump()
		},
		OnEnd: a.saveWidths,
	}, func() {
		kit.Panel(r).Style(style.Grow(1)).Children(p.listView)
	}, func() {
		kit.Panel(r).Style(style.Grow(1)).Children(p.detailView)
	})
}

// maskedCount is how much mail came, or that none did.
func maskedCount(n int) string {
	if n == 0 {
		return i18n.T("masked.none")
	}
	return i18n.Tf("masked.mails", n)
}

func siteSummary(site core.MaskedSite) string {
	n := maskedCount(site.Messages)
	if len(site.Addresses) > 1 {
		n = i18n.Tf("masked.addresses", len(site.Addresses)) + " · " + n
	}
	return n
}

func (p *maskedPage) listView() {
	c := ui.Current()
	a := p.a
	th := ui.Untrack(c.Theme)
	ui.Row().Style(style.Align(style.Center), style.Padding(th.Space(3), th.Space(3), th.Space(2), th.Space(3)), style.Gap(th.Space(2))).Children(func() {
		var box ui.Element
		kit.Input(live.Sig(&p.query), kit.InputOpts{Placeholder: i18n.T("masked.search"), Size: kit.SizeSm, Leading: func() { kit.InputIcon("search") }, Box: &box}).Label(i18n.T("masked.search"))
		box.Style(style.Grow(1))
		live.Show(func() bool { return a.sl.state.Enabled }, func() {
			kit.Button(i18n.T("compose.alias.create"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).OnClick(func() {
				defer live.Bump()
				a.newMasked()
			})
		})
	})
	live.On(func() int { return p.filter }, func(on int) {
		ui.Row().Style(style.Wrap(true), style.Gap(th.Space(1)), style.Padding(0, th.Space(3), th.Space(2), th.Space(3))).Children(func() {
			for i, f := range maskedFilters {
				kit.ToggleChip(i18n.T("masked.filter."+f.key), i == on, kit.ChoiceDefault).OnClick(func() { defer live.Bump(); p.filter = i })
			}
		})
	})
	sites := ui.NewMemoFunc(live.F(p.shown), nil)
	lines := ui.NewMemoFunc(sites.Get, sameKeys(func(s core.MaskedSite) string { return s.Key }))
	sel := ui.NewSignal("")
	ui.Watch(live.F(func() string { return a.route.Site }), func(k, _ string) { sel.Set(k) })
	var l *ui.ListElement[core.MaskedSite, string]
	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		l = kit.List(lines, func(s core.MaskedSite) string { return s.Key }, func(s core.MaskedSite, _ ui.ListRow) {
			k := s.Key
			live.On(func() string { x, _ := p.site(k); return fmt.Sprint(x) }, func(string) {
				if x, ok := p.site(k); ok {
					p.row(x)
				}
			})
		}).Select(sel).Style(style.Grow(1), style.Padding(0, th.Space(2)), style.Gap(theme.Stroke))
		live.On(func() string {
			switch {
			case len(p.shown()) > 0 || !a.masked.known:
				return ""
			case len(a.masked.sites) > 0:
				return "masked.no_match"
			}
			return "masked.empty"
		}, func(msg string) {
			if msg == "" {
				return
			}
			ui.Column().Style(style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Align(style.Center)).Children(func() {
				kit.Empty(kit.EmptyOpts{Icon: maskedIcon, Title: i18n.T(msg)})
			})
		})
	})
	l.OnChange(func() {
		defer live.Bump()
		if k := sel.Peek(); k != "" && k != a.route.Site {
			a.route.Site = k
			p.loadMail()
		}
	})
}

// row is a site: its name and when it last wrote, then how many addresses
// and how much mail.
func (p *maskedPage) row(site core.MaskedSite) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Gap(th.Space(2.5)), style.Align(style.Center), style.Padding(th.Space(2.5), th.Space(2))).Children(func() {
		ui.Box().Style(style.NoShrink(true)).Children(func() {
			kit.Avatar(site.Name)
			if site.Unread > 0 { // the mail list's corner dot
				ui.Box().Style(style.Position(style.Absolute), style.Left(-th.Space(1.25)), style.Top(-th.Space(1.25)), style.Radius(th.Space(1.5)), style.Background(t.Unread), style.BorderWidth(th.Space(0.5)), style.BorderColor(t.Background)).
					Style(style.Width(th.Space(3)), style.Height(th.Space(3))).Label(i18n.Tf("mail.row.unread", site.Unread))
			}
		})
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(0.5))).Children(func() {
			ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
				ui.Text(site.Name).Style(style.FontWeight(500), style.SingleLine(true), style.Shrink(1))
				if !slices.ContainsFunc(site.Addresses, func(m core.MaskedAddress) bool { return m.Enabled }) {
					kit.Badge(i18n.T("masked.filter.off"))
				}
				ui.Spacer()
				if !site.Last.IsZero() {
					kit.Text(listTime(p.a.clock.Now(), site.Last), t.Text.Xs).Style(style.TextColor(t.Muted), style.SingleLine(true), style.NoShrink(true))
				}
			})
			kit.Text(siteSummary(site), t.Text.Xs).Style(style.TextColor(t.Muted), style.SingleLine(true))
		})
	})
}

// maskedLine is a line of the detail: the head, an address, or a mail.
type maskedLine struct {
	address string
	mail    int64
}

func (p *maskedPage) detailLines() []maskedLine {
	site, ok := p.current()
	if !ok {
		return nil
	}
	out := []maskedLine{{}}
	for _, m := range site.Addresses {
		out = append(out, maskedLine{address: m.Address})
	}
	if p.mailOf == site.Key {
		for _, m := range p.mail {
			out = append(out, maskedLine{mail: m.ID})
		}
	}
	return out
}

func (p *maskedPage) detailView() {
	c := ui.Current()
	a := p.a
	th := ui.Untrack(c.Theme)
	column := func() ui.Element {
		return ui.Column().Style(style.Width(style.Fill), style.MaxWidth(theme.ReaderWideMaxWidth), style.AlignSelf(style.Center), style.Padding(0, th.Space(7)))
	}
	at := func(id int64) (core.MessageSummary, bool) {
		for _, m := range p.mail {
			if m.ID == id {
				return m, true
			}
		}
		return core.MessageSummary{}, false
	}
	key := func(l maskedLine) maskedLine { return l }
	lines := ui.NewMemoFunc(live.F(p.detailLines), sameKeys(key))
	scroll := ui.NewScrollState()
	live.On(func() string { return a.route.Site }, func(string) {
		l := kit.List(lines, key, func(l maskedLine, _ ui.ListRow) {
			live.On(func() string { // made anew as what it shows changes
				switch {
				case l.mail != 0:
					m, _ := at(l.mail)
					return fmt.Sprint(m)
				case l.address != "":
					_, m, _ := a.maskedAddress(l.address)
					return fmt.Sprint(m, a.masked.busy)
				}
				site, _ := p.current()
				return fmt.Sprint(site)
			}, func(string) {
				switch {
				case l.mail != 0:
					if m, ok := at(l.mail); ok {
						_, addr := senderOf(m)
						column().Children(func() { a.contacts().mailRow(core.Contact{Name: m.FromName, Address: addr}, m) })
					}
				case l.address != "":
					if _, m, ok := a.maskedAddress(l.address); ok {
						column().Children(func() { p.addressRow(m) })
					}
				default:
					if site, ok := p.current(); ok {
						column().Children(func() { p.head(site) })
					}
				}
			})
		}).Style(style.Grow(1), style.Padding(th.Space(5), 0), style.Gap(th.Space(2)))
		l.TrackScroll(scroll)
		near := func() {
			if _, last := l.Visible(); last >= len(p.detailLines())-5 && p.loadMore() {
				live.Bump()
			}
		}
		ui.Watch(func() int { scroll.Y(); _, last := l.Visible(); return last }, func(int, int) { near() })
		afterLayout(func() int { return len(p.mail) }, near)
	})
}

func (p *maskedPage) head(site core.MaskedSite) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Column().Style(style.Gap(th.Space(3)), style.Padding(0, 0, th.Space(2), 0)).Children(func() {
		ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Center)).Children(func() {
			kit.AvatarSized(site.Name, th.Space(10))
			ui.Column().Style(style.Gap(th.Space(0.5)), style.Shrink(1)).Children(func() {
				kit.Text(site.Name, t.Text.Xl).Style(style.FontWeight(600), style.SingleLine(true))
				kit.Text(siteSummary(site), t.Text.Xs).Style(style.TextColor(t.Muted))
			})
		})
		for _, m := range site.Addresses {
			if n := len(m.Senders); n > 1 {
				kit.Alert(kit.ToneWarning, i18n.Tf("masked.many.help", m.Label, strconv.Itoa(n), strings.Join(m.Senders[:min(n, 5)], ", ")), nil)
			}
		}
	})
}

// addressRow is one address with what the user can do with it.
func (p *maskedPage) addressRow(m core.MaskedAddress) {
	c := ui.Current()
	a := p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center), style.Padding(th.Space(1), 0)).Children(func() {
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0)).Children(func() {
			name := ui.Text(m.Label).Style(style.FontWeight(500), style.SingleLine(true))
			if !m.Enabled {
				name.Style(style.TextColor(t.Muted))
			}
			kit.Text(m.Address, t.Text.Xs).Style(style.TextColor(t.Muted), style.SingleLine(true))
		})
		kit.Text(maskedCount(m.Messages), t.Text.Xs).Style(style.TextColor(t.Muted), style.NoShrink(true))
		a.maskedButtons(m)
		if m.AliasID == 0 {
			kit.Button(i18n.T("masked.apple"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).OnClick(func() { defer live.Bump(); a.openLink(appleAliasesURL) })
			return
		}
		a.maskedSwitch(m)
	})
}

// maskedButtons rename (SimpleLogin's only) and copy an address.
func (a *App) maskedButtons(m core.MaskedAddress) {
	c := ui.Current()
	if m.AliasID != 0 {
		kit.IconButton("square-pen", i18n.T("masked.rename"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).OnClick(func() { defer live.Bump(); a.renameMasked(m) })
	}
	kit.IconButton("copy", i18n.T("reader.copy_address"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).OnClick(func() { defer live.Bump(); a.copyMasked(c, m.Address) })
}

func (a *App) maskedSwitch(m core.MaskedAddress) {
	on := m.Enabled
	kit.Switch(live.Sig(&on)).Label(i18n.Tf("settings.simplelogin.alias.switch", m.Address)).OnChange(func() {
		live.Sync()
		defer live.Bump()
		if on != m.Enabled {
			a.toggleMasked(m, on)
		}
	})
}

// maskedBadge names the masked address mail m came to, beside its sender,
// and opens its card.
func (r *reader) maskedBadge(m core.MessageSummary) {
	a, address := r.p.a, m.Via.Alias
	if !a.masked.known && !a.masked.failed && !a.masked.read.loading {
		a.loadMasked()
	}
	live.On(func() string { _, x, _ := a.maskedAddress(address); return cmp.Or(x.Label, address) }, func(label string) {
		badge := kit.BadgeButton(i18n.Tf("masked.received", label), kit.BadgeOpts{Icon: maskedIcon})
		badge.OnClick(func() {
			defer live.Bump()
			r.maskedOpen, r.maskedID = !(r.maskedOpen && r.maskedID == m.ID), m.ID
			if r.maskedOpen {
				a.loadMasked()
			}
		})
		live.On(func() bool { return r.maskedOpen && r.maskedID == m.ID }, func(open bool) {
			if open {
				kit.PopoverPanel(badge, live.Sig(&r.maskedOpen), kit.Below(style.Start), func(ui.Element) {
					live.On(func() string {
						s, x, _ := a.maskedAddress(address)
						return fmt.Sprint(s.Key, len(s.Addresses), x, a.masked.busy)
					}, func(string) {
						if site, x, ok := a.maskedAddress(address); ok {
							r.maskedCard(site, x)
						} else {
							kit.Spinner()
						}
					})
				})
			}
		})
	})
}

// maskedCard is what the reader says of an address: who writes to it, how
// much, and the ways to rename, copy and turn it off.
func (r *reader) maskedCard(site core.MaskedSite, m core.MaskedAddress) {
	c := ui.Current()
	a := r.p.a
	t, th := theme.Of(), ui.Untrack(c.Theme)
	fact := func(name, value string) {
		ui.Row().Style(style.Gap(th.Space(3)), style.Align(style.Start)).Children(func() {
			kit.Text(name, t.Text.Xs).Style(style.TextColor(t.Muted), style.Width(theme.DetailsLabel), style.NoShrink(true))
			kit.Text(value, t.Text.Xs).Style(style.Shrink(1))
		})
	}
	ui.Column().Style(style.Width(theme.DetailsWidth), style.Gap(th.Space(3))).Label(m.Address).Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(th.Space(1))).Children(func() {
			ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0)).Children(func() {
				ui.Text(m.Label).Style(style.FontWeight(500), style.SingleLine(true))
				kit.Text(m.Address, t.Text.Xs).Style(style.TextColor(t.Muted), style.SingleLine(true))
			})
			a.maskedButtons(m)
		})
		ui.Column().Style(style.Gap(th.Space(1.5))).Children(func() {
			got := maskedCount(m.Messages)
			if !m.Last.IsZero() {
				got += " · " + listTime(a.clock.Now(), m.Last)
			}
			fact(i18n.T("contacts.stat.received"), got)
			if n := len(m.Senders); n > 0 {
				who := strings.Join(m.Senders[:min(n, 3)], ", ")
				if n > 3 {
					who += " +" + strconv.Itoa(n-3)
				}
				fact(i18n.T("masked.who"), who)
			}
		})
		if m.AliasID != 0 {
			title, help := i18n.T("masked.on"), i18n.T("masked.on.help")
			if !m.Enabled {
				title, help = i18n.T("masked.off"), i18n.T("masked.off.help")
			}
			ui.Row().Style(style.Align(style.Center), style.Gap(th.Space(3))).Children(func() {
				ui.Column().Style(style.Grow(1), style.Shrink(1)).Children(func() {
					ui.Text(title).Style(style.FontWeight(500))
					kit.Text(help, t.Text.Xs).Style(style.TextColor(t.Muted))
				})
				a.maskedSwitch(m)
			})
		} else {
			kit.Button(i18n.T("masked.apple"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).OnClick(func() { defer live.Bump(); a.openLink(appleAliasesURL) })
		}
		kit.Button(i18n.Tf("masked.see_site", site.Name), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).OnClick(func() {
			defer live.Bump()
			r.maskedOpen = false
			a.openMasked(site.Key)
		})
	})
}

// maskedUnread is the unread mail of the masked addresses, as their page counts it.
func (a *App) maskedUnread() int {
	n := 0
	for _, site := range a.masked.sites {
		n += site.Unread
	}
	return n
}

// maskedNav is the sidebar's one row for the masked addresses, with their
// unread mail; none while the user has none.
func (p *mailPage) maskedNav() {
	if !p.a.sl.state.Enabled && len(p.a.masked.sites) == 0 {
		return
	}
	t := theme.Of()
	on := p.a.route.Page == PageMasked
	item := kit.SidebarItem(kit.SidebarItemOpts{Selected: on, OnClick: func() {
		defer live.Bump()
		if p.a.route.Page != PageMasked {
			p.a.openMasked("")
		}
	}})
	item.Children(func() {
		kit.SidebarIcon(item, maskedIcon, on)
		ui.Text(i18n.T("masked.title")).Style(style.SingleLine(true), style.Grow(1), style.Shrink(1))
		if n := p.a.maskedUnread(); n > 0 {
			kit.Text(strconv.Itoa(n), t.Text.Xs).Style(style.TextColor(t.Muted))
		}
	})
}
