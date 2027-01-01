package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// paletteKinds are the palette's kind tabs, as core.FindQuery.Kind names
// them: all, then one kind each.
var paletteKinds = []string{"", "mail", "conversation", "contact", "attachment"}

// paletteFew is how many hits of each kind 全部 shows.
const paletteFew = 3

// palette is the ⌘K search panel over any page: Find's hits by kind and the
// app's commands. Only the newest search's answer shows.
type palette struct {
	a     *App
	open  bool
	query string
	kind  int // into paletteKinds

	// asked and askedKind are what the latest search sent; started, that
	// one was sent since the palette opened.
	asked     string
	askedKind int
	started   bool
	finding   latest
	res       core.FindResult
	hl        string // the text res answers
	hf        bool   // res answers filters
	err       error

	filters   []palFilter // the chips, in the order chosen
	filtering bool        // / shows the filter list
	fsel      int         // into filterOpts
	typed     string      // query as the last frame had it, to tell a / typed

	sel    int       // into rows
	picked bool      // the arrows put sel on its row, which asks the archive (palItem.asks)
	hover  int       // the row the pointer is over, -1 for none
	scroll bool      // the arrows moved sel: bring it into view
	rows   []palItem // as last built, which the keys act on

	arch archiveFind // what the user's archive answered (palette_archive.go)

	asking bool // Tab made the box a question to Wit

	m     paletteMenu        // ⌥↵'s
	cards map[int64]*palCard // by message id, loaded as each is chosen
}

// palItem is a row of the palette: what it shows and what choosing it does.
type palItem struct {
	icon, title, sub string
	whoFirst         bool   // sub, who the mail is with, leads the row
	avatar           string // the name its 24 avatar shows, in place of the icon's tile
	bare             bool   // its icon stands alone, 16, without a tile
	meta             string // in place of when, as a contact's mail count
	kbd              string // its key, after the rest
	when             time.Time
	unread           bool
	open             func()
	stay             bool                 // choosing it leaves the palette open
	asks             bool                 // choosing it sends the search to the archive: ↵ does only once the arrows chose it
	hit              *core.ArchiveHit     // an archived mail's, for its preview card
	msg              *core.MessageSummary // a mail's, for its preview card
	acts             func() []palAct      // its ⌥↵ menu; nil for none
}

// palGroup is a heading and its rows; total, when not 0, is how many there
// are in all.
type palGroup struct {
	title string
	total int
	items []palItem
}

// openPalette shows the palette afresh, as ⌘K, ⌘F and the search buttons do.
func (a *App) openPalette() {
	// finding carries on: an answer still on its way from before must not match a new search
	a.palette = palette{a: a, open: true, hover: -1, finding: a.palette.finding, arch: archiveFind{run: a.palette.arch.run}}
	a.palette.arch.run.Stop() // an archive search nobody waits for ends
	a.readArchive()
}

// view builds the palette (closed, it fades out), searching again when the
// query or the kind changed.
func (p *palette) view() {
	var groups []palGroup
	live.Prepare(func() {
		if !p.asking && slashed(p.typed, p.query) {
			p.query, p.filtering, p.fsel = p.typed, true, 0
		}
		p.typed = p.query
		if p.open && !p.asking && (!p.started || p.query != p.asked || p.kind != p.askedKind) {
			p.find()
		}
		p.leaveArchive()
		groups = p.groups()
		p.rows = p.rows[:0]
		for _, g := range groups {
			p.rows = append(p.rows, g.items...)
		}
		p.sel = min(max(p.sel, 0), max(len(p.rows)-1, 0))
		if p.sel < len(p.rows) && !p.chosen(p.sel) { // no one chose to ask the archive: the first other row is the choice
			if i := slices.IndexFunc(p.rows, func(it palItem) bool { return !it.asks }); i >= 0 {
				p.sel = i
			}
		}
		p.m.acts = p.menuActs()
	})
	// The panel is made anew as it opens to ask Wit or to search, its
	// options and hints differing.
	live.On(func() [2]bool { return [2]bool{p.asking, p.filtering} }, func([2]bool) { p.panel(&groups) })
	live.On(func() int64 {
		if p.open && !p.asking && !p.filtering && !p.m.open && p.sel < len(p.rows) { // the menu covers the card
			switch it := p.rows[p.sel]; {
			case it.msg != nil:
				return it.msg.ID
			case it.hit != nil:
				return archivedMessage(it.hit.ID)
			}
		}
		return 0
	}, func(id int64) {
		if id == 0 {
			return
		}
		// Made anew as the hit changes (moved, read) and its avatar and attachments load.
		kit.PalettePreview(func() {
			live.Page(func() {
				if p.sel >= len(p.rows) {
					return
				}
				if it := p.rows[p.sel]; it.msg != nil {
					p.preview(*it.msg)
				} else if it.hit != nil {
					p.archivePreview(*it.hit)
				}
			})
		})
	})
	p.menuFrame()
}

// panel is the palette's dialog: the search box and its chips, the kinds,
// and the rows of groups.
func (p *palette) panel(groups *[]palGroup) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	o := kit.PaletteOpts{
		Label: i18n.T("palette.label"), Placeholder: i18n.T("palette.placeholder"), Close: i18n.T("common.close"),
		OnKey: func(k ui.TextKey) bool {
			if !p.key(k) {
				return false
			}
			live.Bump()
			return true
		},
		Chips: func() { p.chips() },
		Hints: []kit.PaletteHint{
			{Label: i18n.T("palette.hint.close"), Key: "Esc"},
			{Label: i18n.T("palette.hint.kind"), Key: "←→"},
			{Label: i18n.T("palette.hint.filter"), Key: "/"},
			{Label: i18n.T("palette.hint.actions"), Key: "⌥↵"},
			{Label: i18n.T("palette.hint.wit"), Key: "Tab", OnClick: live.H(p.toggleAsk)},
		},
	}
	if p.filtering { // ←→, / and ⌥↵ do nothing over the list
		o.Hints = []kit.PaletteHint{
			{Label: i18n.T("palette.hint.close"), Key: "Esc"},
			{Label: i18n.T("palette.hint.select"), Key: "↑↓"},
			{Label: i18n.T("palette.hint.add_filter"), Key: "↵"},
		}
	}
	if p.asking {
		askKey := func(k ui.TextKey) bool {
			if !p.askKey(k) {
				return false
			}
			live.Bump()
			return true
		}
		o.Label, o.Placeholder, o.Send, o.OnSend, o.OnKey, o.Chips = i18n.T("wit.input"), i18n.T("wit.placeholder"), i18n.T("wit.send"), live.H(p.askWit), askKey, nil
		o.Hints = []kit.PaletteHint{
			{Label: i18n.T("compose.send"), Key: "↵"},
			{Label: i18n.T("mail.search"), Key: "Tab", OnClick: live.H(p.toggleAsk)},
		}
	}
	// While the menu shows, its keys run its items and type nothing.
	o.KeysOn = live.F(func() bool { return p.m.open })
	o.Keys = func(mods ui.Modifiers, key ui.Key) bool {
		if !p.menuShortcut(mods, key) {
			return false
		}
		live.Bump()
		return true
	}
	kit.Palette(live.Sig(&p.open), live.Sig(&p.query), o, func() {
		kinds := make([]string, len(paletteKinds))
		for i, k := range paletteKinds {
			kinds[i] = kindLabel(k)
		}
		kit.Tabs(live.SigChoice(&p.kind), kit.TabsOpts{Look: kit.TabsPill}, kit.TabLabels(kinds...))
	}, func() {
		live.On(func() string { return p.rowsKey(*groups) }, func(string) {
			switch {
			case p.filtering:
				p.filterList()
				return
			case p.err != nil:
				kit.Text(humanize(p.err), t.Text.Xs).Style(s.TextColor(t.Danger), s.Padding(th.Space(2)))
				return
			case p.found() == 0 && p.hl != "":
				ui.Column().Style(s.Gap(th.Space(1)), s.Padding(th.Space(6), th.Space(4)), s.Align(s.Center)).Children(func() {
					ui.Text(i18n.Tf("palette.empty.title", p.hl)).Style(s.FontWeight(500))
					kit.Text(i18n.T("palette.empty.desc"), t.Text.Xs).Style(s.TextColor(t.Muted))
				})
			case p.found() == 0 && p.hf:
				kit.Text(i18n.T("mail.search.empty_filtered"), t.Text.Xs).Style(s.TextColor(t.Muted), s.Padding(th.Space(6), th.Space(4)), s.AlignSelf(s.Center))
			}
			p.hover = -1 // the rows are new: the pointer says again which one it is over
			i := 0
			for _, g := range *groups {
				head := g.title
				if g.total > 0 {
					head += " · " + strconv.Itoa(g.total)
				}
				palHead(head)
				for _, it := range g.items {
					row := i
					p.row(i, it).OnHover(func(in bool) {
						switch {
						case in:
							p.hover = row
							if row != p.sel && !p.m.open { // the menu stays on its row
								p.sel, p.picked = row, false // the pointer moved onto a row; keys move it from there
							}
						case p.hover == row:
							p.hover = -1
						default:
							return
						}
						live.Bump()
					})
					i++
				}
			}
			p.scroll = false
		})
	})
}

// rowsKey sums up what the palette's rows show: they are made anew as it
// changes. The choice and its menu follow in the rows made.
func (p *palette) rowsKey(groups []palGroup) string {
	var b strings.Builder
	fmt.Fprint(&b, p.filtering, p.err, p.hl, p.hf, p.fsel, len(p.rows))
	for _, g := range groups {
		fmt.Fprint(&b, "|", g.title, g.total)
		for _, it := range g.items {
			var id int64
			img := false
			if it.msg != nil {
				id = it.msg.ID
				img = p.cards[id] != nil && p.cards[id].avatar != nil
			}
			fmt.Fprint(&b, ";", it.icon, it.title, it.sub, it.whoFirst, it.avatar, it.bare, it.meta, it.kbd, it.when.Unix(), it.unread, id, img, it.acts != nil, it.hit != nil)
		}
	}
	return b.String()
}

// palHead is the heading over a group of the palette's rows.
func palHead(title string) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	kit.Text(title, t.Text.Xs).Style(s.FontWeight(500)).Style(s.TextColor(t.Muted)).Style(s.Padding(th.Space(2), th.Space(2.5), th.Space(1), th.Space(2.5)))
}

// chosen reports whether rows[i] shows as the choice. A row that asks the
// archive is none by being first, only under the pointer or the arrows.
func (p *palette) chosen(i int) bool {
	return i == p.sel && (p.runs(i) || i == p.hover)
}

// runs reports whether ↵ may run rows[i]. The pointer on a row that asks the
// archive is not enough: a row can come under one that rests.
func (p *palette) runs(i int) bool {
	return i < len(p.rows) && (!p.rows[i].asks || p.picked)
}

// row is rows[i], one line: its icon, title, the muted line after it, an
// unread dot and the time; selected, the menu's button and ↵ in its place.
func (p *palette) row(i int, it palItem) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	chosen := live.F(func() bool { return p.chosen(i) })
	r := kit.PaletteRow(chosen).Label(it.title).Style(s.Gap(th.Space(2.5))).OnClick(func() { defer live.Bump(); p.choose(i) })
	// The keys moved the choice here: bring it into sight.
	ui.Watch(live.F(func() bool { return i == p.sel && p.scroll }), func(scroll, _ bool) {
		if scroll {
			r.ScrollIntoView(ui.ScrollIntoViewOptions{})
			p.scroll = false
		}
	})
	r.Children(func() {
		switch {
		case it.avatar != "":
			var img ui.ImageSource // the card's, read under the remote-image setting
			if it.msg != nil && p.cards[it.msg.ID] != nil {
				img = p.cards[it.msg.ID].avatar
			}
			kit.PaletteAvatar(it.avatar, img)
		case it.bare:
			ui.Icon(icons.Get(it.icon)).Style(s.Width(theme.Icon), s.Height(theme.Icon)).Style(s.TextColor(t.Muted))
		default:
			kit.Tile(th.Space(6), th.Space(6), kit.ToneCard).Children(func() {
				ui.Icon(icons.Get(it.icon)).Style(s.Width(theme.IconSm), s.Height(theme.IconSm)).Style(s.TextColor(t.Muted))
			})
		}
		lead, second := it.title, it.sub
		if it.whoFirst { // a mail hit, as the design has it: who it is with, then the subject
			lead, second = it.sub, it.title
		}
		marked(lead, p.hl).Style(s.SingleLine(true), s.Shrink(1))
		if second != "" {
			marked(second, p.hl).Style(s.FontSize(t.Text.Xs), s.TextColor(t.Muted), s.SingleLine(true), s.Shrink(1))
		}
		ui.Spacer()
		if it.unread {
			ui.Box().Style(s.NoShrink(true), s.Radius(th.Space(1)), s.Background(t.Unread)).Style(s.Width(th.Space(2)), s.Height(th.Space(2))).Label(i18n.Tf("mail.row.unread", 1))
		}
		ui.Show(chosen, func() { // what the keys do in place of the time
			if it.acts != nil {
				kit.IconButton("ellipsis", i18n.T("palette.more"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm}).OnClick(live.H(p.openMenu))
			}
			live.Show(func() bool { return p.runs(i) }, func() { kit.Kbd("↵").Style(s.NoShrink(true)) })
		}, func() {
			meta := it.meta
			if meta == "" && !it.when.IsZero() {
				meta = listTime(p.a.clock.Now(), it.when)
			}
			if meta != "" {
				kit.Text(meta, t.Text.Xs).Style(s.TextColor(t.Muted)).Style(s.NoShrink(true))
			}
			if it.kbd != "" {
				kit.Kbd(it.kbd).Style(s.NoShrink(true))
			}
		})
	})
	live.Show(func() bool { return i == p.sel && p.m.open }, func() { p.menuView(r) })
	return r
}

// key is the search box's: ↑↓ move through every group and wrap, ↵ opens,
// ←→ change the kind while the box is empty, ⌃Tab and ⌃⇧Tab any time; Tab
// asks Wit, ⌘↵ shows every mail hit in the list.
func (p *palette) key(k ui.TextKey) bool {
	if p.m.open && p.menuKey(k) {
		return true
	}
	if p.filtering && p.filterKey(k) {
		return true
	}
	n := len(p.rows)
	switch {
	case k.Mods == 0 && k.Key == ui.KeyBackspace && k.Text() == "" && len(p.filters) > 0:
		p.removeFilter(len(p.filters) - 1)
	case k.Mods == 0 && (k.Key == ui.KeyDown || k.Key == ui.KeyUp):
		if n > 0 {
			if k.Key == ui.KeyUp || p.chosen(p.sel) { // else ↓ goes to the row no one chose yet, where sel is
				p.sel = wrapStep(p.sel, n, k.Key == ui.KeyUp)
			}
			p.picked, p.scroll = p.rows[p.sel].asks, true
		}
	case k.Mods == 0 && k.Key == ui.KeyEnter:
		if p.runs(p.sel) {
			p.choose(p.sel)
		}
	case k.Mods == ui.Alt && k.Key == ui.KeyEnter:
		p.openMenu()
	case k.Mods == 0 && (k.Key == ui.KeyLeft || k.Key == ui.KeyRight) && k.Text() == "":
		p.step(k.Key == ui.KeyRight)
	case k.Mods == 0 && k.Key == ui.KeyTab:
		p.toggleAsk()
	case k.Mods == ui.Cmd && k.Key == ui.KeyEnter:
		p.viewAll()
	case k.Key == ui.KeyTab && (k.Mods == ui.Ctrl || k.Mods == ui.Ctrl|ui.Shift):
		p.step(k.Mods == ui.Ctrl)
	default:
		return false
	}
	return true
}

// wrapStep is the index after i of n, or before it when up, wrapping, as
// ↑↓ move in the palette's lists.
func wrapStep(i, n int, up bool) int {
	if up {
		return (i + n - 1) % n
	}
	return (i + 1) % n
}

// step moves to the next kind tab, or the one before, wrapping.
func (p *palette) step(forth bool) {
	p.kind = wrapStep(p.kind, len(paletteKinds), !forth)
}

// choose opens rows[i] and closes the palette.
func (p *palette) choose(i int) {
	if i < 0 || i >= len(p.rows) {
		return
	}
	it := p.rows[i]
	if !it.stay {
		p.open = false
	}
	it.open()
}

// find asks core for the query's hits of the kind: a few of each in 全部,
// each kind's first page in its own tab.
func (p *palette) find() {
	a := p.a
	p.asked, p.askedKind, p.started, p.sel, p.picked = p.query, p.kind, true, 0, false
	p.m.open = false
	sf := p.sf()
	q := core.FindQuery{SearchQuery: sf.query(a.clock.Now(), sf.acc, p.query), Kind: paletteKinds[p.kind]}
	// shortcut: a kind's tab shows at most core's cap of 200 hits; page it
	// (or link 查看全部 for every kind) once people dig past that.
	q.Limit = 200
	if q.Kind == "" {
		q.Limit = paletteFew
	}
	var res core.FindResult
	p.finding.Run(a, func(ctx context.Context) (err error) {
		res, err = a.svc.Find(ctx, q)
		return err
	}, func(err error) {
		p.res, p.err, p.hl, p.hf = res, err, q.Text, q.Filtered()
		p.m.open, p.m.labeling = false, false // a menu opened on the old rows would act on another hit
	})
}

// groups are the rows by kind: with nothing typed, 全部 has the recent
// mail, conversations and attachments together, then the commands.
func (p *palette) groups() []palGroup {
	r, kind := p.res, paletteKinds[p.kind]
	mail, convs, contacts, atts := p.mailItems(r.Mail.Items), p.convItems(r.Conversations.Items), p.contactItems(r.Contacts.Items), p.attachmentItems(r.Attachments.Items)
	var out []palGroup
	add := func(g palGroup) {
		if len(g.items) > 0 {
			out = append(out, g)
		}
	}
	if kind == "" && p.hl == "" && !p.hf {
		recent := slices.Concat(mail, convs, atts)
		slices.SortStableFunc(recent, func(a, b palItem) int { return b.when.Compare(a.when) })
		add(palGroup{title: i18n.T("palette.recent"), items: recent})
		add(palGroup{title: i18n.T("palette.actions"), items: p.actions()})
		return out
	}
	total := func(n int) int {
		if p.hl == "" && !p.hf {
			return 0 // a kind's recent hits: no count
		}
		return n
	}
	if (p.hl != "" || p.hf) && r.Mail.Total > len(mail) {
		mail = append(mail, p.viewAllItem(r.Mail.Total))
	}
	add(palGroup{kindLabel("mail"), total(r.Mail.Total), mail})
	add(palGroup{kindLabel("conversation"), total(r.Conversations.Total), convs})
	add(palGroup{kindLabel("contact"), total(r.Contacts.Total), contacts})
	add(palGroup{kindLabel("attachment"), total(r.Attachments.Total), atts})
	add(p.archiveGroup())
	if kind == "" && !p.hf {
		acts := p.actions()
		add(palGroup{i18n.T("palette.actions"), len(acts), acts})
	}
	return out
}

// found is how many rows are not the archive's: what this device answered.
func (p *palette) found() int {
	return len(p.rows) - len(p.archiveGroup().items)
}

func kindLabel(kind string) string { return i18n.T("palette.kind." + cmp.Or(kind, "all")) }

func (p *palette) mailItems(ms []core.MessageSummary) []palItem {
	out := make([]palItem, 0, len(ms))
	mp := p.a.mail
	for _, m := range ms {
		it := messageItem(m)
		sub := mp.resultWho(it) // the folder and account show in the preview, as the design's rows
		thread, id := m.ThreadID, m.ID
		out = append(out, palItem{icon: "mail", avatar: cmp.Or(m.FromName, displayName(m.From)), title: cmp.Or(m.Subject, i18n.T("mail.no_subject")), sub: sub, whoFirst: true, when: m.Date, unread: it.Unread > 0, msg: &m,
			open: func() {
				p.a.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}, ThreadID: thread, MessageID: id})
			}, acts: p.mailActs(m, it.Unread > 0)})
	}
	return out
}

func (p *palette) convItems(cs []core.Conversation) []palItem {
	out := make([]palItem, 0, len(cs))
	for _, cv := range cs {
		id := cv.ID
		open := func() { p.a.navigate(Route{Page: PageWit, ConversationID: id}) }
		out = append(out, palItem{icon: "label-chat-3", title: cmp.Or(cv.Title, i18n.T("ask.new")), when: cv.UpdatedAt,
			open: open, acts: p.convActs(id, open)})
	}
	return out
}

func (p *palette) contactItems(cs []core.Contact) []palItem {
	q := strings.ToLower(strings.TrimSpace(p.hl))
	out := make([]palItem, 0, len(cs))
	for _, ct := range cs {
		addr := ct.Address
		sub := addr
		if q != "" && !strings.Contains(strings.ToLower(addr), q) {
			for _, ea := range ct.Addresses {
				if strings.Contains(strings.ToLower(ea.Address), q) {
					sub = ea.Address
					break
				}
			}
		}
		if ct.Subtitle != "" {
			sub += " · " + ct.Subtitle
		}
		open := func() { p.a.openContact(addr) }
		out = append(out, palItem{icon: "user", avatar: cmp.Or(ct.Name, addr), title: cmp.Or(ct.Name, addr), sub: sub, when: ct.Last, meta: i18n.Tf("palette.contact.mails", ct.Messages),
			open: open, acts: p.contactActs(addr)})
	}
	return out
}

func (p *palette) attachmentItems(as []core.FoundAttachment) []palItem {
	out := make([]palItem, 0, len(as))
	for _, at := range as {
		id := at.MessageID
		open := func() { p.a.OpenMessage(id) }
		out = append(out, palItem{icon: "paperclip", title: at.Filename, sub: displayName(at.From) + " · " + at.Subject, when: at.Date,
			open: open, acts: p.attachmentActs(at.AttachmentInfo, open)})
	}
	return out
}

// actions are the app's commands whose names hold the query.
func (p *palette) actions() []palItem {
	a := p.a
	all := []palItem{
		{icon: "square-pen", title: i18n.T("palette.action.compose"), open: a.Compose},
		{icon: "sparkles", title: i18n.T("palette.action.new_conversation"), open: a.NewConversation},
		{icon: "file-pen", title: i18n.T("palette.action.drafts"), open: func() { a.navigate(Route{Page: PageMail, View: a.mail.firstDrafts()}) }},
		{icon: "check", title: i18n.T("palette.action.mark_all_read"), open: p.paletteMarkAllRead},
		{icon: "trash-2", title: i18n.T("palette.action.empty_trash"), open: p.paletteEmptyTrash},
		{icon: "spam", title: i18n.T("palette.action.empty_spam"), open: p.paletteEmptySpam},
		{icon: "tag", title: i18n.T("palette.action.labels"), open: func() { a.navigate(Route{Page: PageSettings, Settings: "labels"}) }},
		{icon: "plus", title: i18n.T("palette.action.add_account"), open: a.openAddAccount},
		{icon: "settings", title: i18n.T("palette.action.settings"), open: a.OpenSettings},
	}
	q := []rune(strings.TrimSpace(p.query))
	return slices.DeleteFunc(all, func(it palItem) bool {
		for i := range it.title {
			if matchAt(it.title[i:], q) > 0 {
				return false
			}
		}
		return len(q) > 0
	})
}

func (p *palette) paletteEmptyTrash() {
	a := p.a
	acc := a.mail.viewAccount(a.route.View)
	f := a.mail.roleFolder(acc, "trash")
	if f.ID == 0 {
		return
	}
	if why := a.unsupported(f.AccountID, backend.FeaturePurge); why != "" {
		a.toastAs(kit.ToastWarning, why)
		return
	}
	if f.Total == 0 {
		a.toast(i18n.T("mail.folder_empty"))
		return
	}
	a.navigate(Route{Page: PageMail, View: core.View{FolderID: f.ID}})
	a.mail.confirmEmptyFolder(f.ID, "trash", f.AccountID)
}

func (p *palette) paletteEmptySpam() {
	a := p.a
	acc := a.mail.viewAccount(a.route.View)
	f := a.mail.roleFolder(acc, "junk")
	if f.ID == 0 {
		return
	}
	if why := a.unsupported(f.AccountID, backend.FeaturePurge); why != "" {
		a.toastAs(kit.ToastWarning, why)
		return
	}
	if f.Total == 0 {
		a.toast(i18n.T("mail.folder_empty"))
		return
	}
	a.navigate(Route{Page: PageMail, View: core.View{FolderID: f.ID}})
	a.mail.confirmEmptyFolder(f.ID, "junk", f.AccountID)
}

func (p *palette) paletteMarkAllRead() {
	a := p.a
	v := a.route.View
	if a.route.Page != PageMail {
		v = core.View{Unified: "inbox"}
		a.navigate(Route{Page: PageMail, View: v})
	}
	a.mail.markViewAsRead(v)
}

// firstDrafts is the first account's drafts, the local drafts where it has
// no folder for them.
func (p *mailPage) firstDrafts() core.View {
	if len(p.a.accounts) == 0 {
		return core.View{Unified: "inbox"}
	}
	acc := p.a.accounts[0].ID
	for _, f := range p.folders[acc] {
		if f.Role == "drafts" {
			return core.View{FolderID: f.ID}
		}
	}
	return localDrafts(acc)
}

// mailFrom lists the synced mail from addr in every account: the list's
// search, filtered by sender.
func (p *mailPage) mailFrom(addr string) {
	p.searchFor("", searchFilters{from: addr, fromExact: true, accSet: true})
}

// searchFor shows the mail page and opens the list's search afresh on query
// and filters sf, in the view left there unless it draws no search (Drafts,
// the Outbox, none yet), where it is the unified inbox.
func (p *mailPage) searchFor(query string, sf searchFilters) {
	v := p.view
	if _, drafts := draftsOf(p.folders, v); drafts || v.Unified == "outbox" || v.Unified == "scheduled" || v == (core.View{}) {
		v = core.View{Unified: "inbox"}
	}
	p.a.navigate(Route{Page: PageMail, View: v})
	p.closeSearch()
	p.searchOpen, p.query, p.sf = true, query, sf
	p.runSearch()
}
