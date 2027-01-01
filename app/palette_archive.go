package app

// ⌘K's search of the user's mail archive (docs/adr/0075-mail-archive.md): a
// row under the results, and what it finds as a group of its own. Only that
// row asks the archive, on a click or on ↵ after the arrows chose it.

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// archiveFind is what the archive answered to one search.
type archiveFind struct {
	key   string // the search it is of (archiveKey), "" for none; another one leaves it out
	query core.ArchiveQuery
	run   latest
	hits  []core.ArchiveHit
	next  int
	words bool // the archive could search the words but not their meaning
	err   error
}

// readArchive learns whether an archive is set. Nothing reaches it.
func (a *App) readArchive() {
	var got core.ArchiveServer
	a.do(func(ctx context.Context) (err error) {
		got, err = a.svc.GetArchiveServer(ctx)
		return err
	}, func(err error) {
		if err != nil {
			a.logf("reading the archive's address: %v", err)
		}
		if a.archiveSet == got.KeySet {
			live.Unchanged()
			return
		}
		a.archiveSet = got.KeySet
	})
}

// archiveKey tells the palette's search from another.
func (p *palette) archiveKey() string { return fmt.Sprintf("%q %v", p.query, p.filters) }

// archiveQuery is the palette's search as the archive takes it. without are
// the filters it does not know; ok is false when there is nothing to ask: it
// needs words or a sender.
func (p *palette) archiveQuery() (q core.ArchiveQuery, without []string, ok bool) {
	sf := p.sf()
	q = core.ArchiveQuery{Text: strings.TrimSpace(p.query), Since: spanStart(p.a.clock.Now(), sf.span), HasAttachments: sf.attach}
	if _, addr := sender(sf.from); addr != "" {
		q.From = addr
	} else { // a part of one: words, as the archive's sender is a whole address
		q.Text = strings.TrimSpace(q.Text + " " + strings.TrimSpace(sf.from))
	}
	acc, known := p.a.accountByID(sf.acc)
	if known && acc.Kind != core.KindLocalArchive {
		q.Account = acc.Email
	}
	for _, f := range p.filters {
		if slices.Contains([]string{"unread", "starred", "label"}, f.kind) || f.kind == "account" && q.Account == "" {
			without = append(without, f.label)
		}
	}
	return q, without, q.Text != "" || q.From != ""
}

// searchArchive asks the archive for the search shown, or with more for the
// page after the hits it has.
func (p *palette) searchArchive(more bool) {
	a, f := p.a, &p.arch
	q, _, ok := p.archiveQuery()
	if !ok || f.run.loading && f.key == p.archiveKey() {
		return
	}
	if more && f.key == p.archiveKey() {
		q = f.query // the same days, also past midnight
		q.Offset = f.next
	} else {
		*f = archiveFind{key: p.archiveKey(), query: q, run: f.run}
	}
	f.err = nil
	var page core.ArchivePage
	f.run.Run(a, func(ctx context.Context) (err error) {
		page, err = a.svc.SearchArchive(ctx, q)
		return err
	}, func(err error) {
		if f.err = err; err != nil {
			return
		}
		f.hits, f.next, f.words = append(f.hits, page.Hits...), page.Next, !page.Meaning && q.Text != "" // a sender alone has no meaning to search
	})
}

// leaveArchive ends an archive search that nobody waits for any more, as the
// palette closed or other words were typed: the server runs only two at once.
func (p *palette) leaveArchive() {
	f := &p.arch
	if !f.run.loading || p.open && f.key == p.archiveKey() {
		return
	}
	f.run.Stop()
	if len(f.hits) == 0 { // else what it found stays, and the next page is offered again
		f.key = ""
	}
}

// archiveGroup is the archive's part of the results: the row that searches
// it, then what it found besides the mail the list shows.
func (p *palette) archiveGroup() palGroup {
	g := palGroup{title: i18n.T("archive.title")}
	_, without, ok := p.archiveQuery()
	if kind := paletteKinds[p.kind]; !p.a.archiveSet || !ok || kind != "" && kind != "mail" {
		return palGroup{}
	}
	f := &p.arch
	search := palItem{icon: "archive", title: i18n.T("palette.archive"), stay: true, asks: true, open: func() { p.searchArchive(false) }}
	if len(without) > 0 {
		search.sub = i18n.Tf("palette.archive.without", strings.Join(without, ", "))
	}
	if f.key != p.archiveKey() {
		g.items = []palItem{search}
		return g
	}
	if f.words && len(f.hits) > 0 {
		g.title = i18n.T("palette.archive.words")
	}
	listed := map[int64]bool{}
	for _, m := range p.res.Mail.Items {
		listed[m.ID] = true
	}
	for i := range f.hits {
		if h := f.hits[i]; h.Local == 0 || !listed[h.Local] {
			g.items = append(g.items, p.archiveItem(h))
		}
	}
	none := len(g.items) == 0
	switch {
	case f.run.loading:
		g.items = append(g.items, palItem{icon: "archive", title: i18n.T("palette.archive.searching"), stay: true, open: func() {}})
	case f.err != nil:
		again := f.next > 0
		g.items = append(g.items, palItem{icon: "triangle-alert", title: humanize(f.err), sub: i18n.T("common.retry"), stay: true, asks: true, open: func() { p.searchArchive(again) }})
	case f.next > 0:
		g.items = append(g.items, palItem{icon: "archive", title: i18n.T("palette.archive.more"), stay: true, asks: true, open: func() { p.searchArchive(true) }})
	case none:
		g.items = append(g.items, palItem{icon: "archive", title: i18n.T("palette.archive.none"), stay: true, open: func() {}})
	}
	return g
}

// archiveItem is a mail the archive found. One this device holds too opens
// as any other here.
func (p *palette) archiveItem(h core.ArchiveHit) palItem {
	who := cmp.Or(h.FromName, displayName(h.From))
	return palItem{icon: "mail", avatar: cmp.Or(who, "?"), title: cmp.Or(h.Subject, i18n.T("mail.no_subject")), sub: who, whoFirst: true, when: h.Date, hit: &h, open: func() {
		if h.Local != 0 {
			p.a.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}, ThreadID: h.LocalThread, MessageID: h.Local})
			return
		}
		p.a.navigate(Route{Page: PageArchived, Archived: h.ID})
	}}
}

// archivePreview is the card of a mail of the archive: who, when, where it
// was, and how it starts.
func (p *palette) archivePreview(h core.ArchiveHit) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	who := cmp.Or(h.FromName, displayName(h.From))
	ui.Row().Style(s.Gap(th.Space(2.5)), s.Align(s.Center)).Children(func() {
		kit.Avatar(cmp.Or(who, "?"))
		ui.Column().Style(s.Shrink(1)).Children(func() {
			ui.Text(who).Style(s.FontWeight(500), s.SingleLine(true))
			if !h.Date.IsZero() {
				kit.Text(senderDate(p.a.clock.Now(), h.Date.Local()), t.Text.Xs).Style(s.TextColor(t.Muted), s.SingleLine(true))
			}
		})
	})
	line := i18n.T("archive.title")
	if h.Account != "" {
		line += " · " + h.Account
	}
	kit.Text(line, t.Text.Xs).Style(s.TextColor(t.Muted), s.SingleLine(true))
	marked(cmp.Or(h.Subject, i18n.T("mail.no_subject")), p.hl).Style(s.FontWeight(500), s.MaxLines(2))
	if h.Snippet != "" {
		marked(h.Snippet, p.hl).Style(s.FontSize(t.Text.Xs), s.TextColor(t.Muted), s.MaxLines(4))
	}
}

// backToArchive shows the palette again as it was left, when mail id was
// opened from what the archive found there.
func (a *App) backToArchive(id int64) {
	p := &a.palette
	if p.a != nil && p.arch.key == p.archiveKey() && slices.ContainsFunc(p.arch.hits, func(h core.ArchiveHit) bool { return h.ID == id }) {
		p.open = true
	}
}
