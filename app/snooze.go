package app

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// Mail put away until a time (ADR 0076): Snooze… in the menus, the reader's
// bar and under B; the sidebar's Snoozed list; the mark on mail that came back.

// undoSnoozeWindow is how long the toast offers to take a snooze back. The
// engine takes it back at any time.
const undoSnoozeWindow = 10 * time.Second

// snoozeAsk is the choice of a time for rows: the times to offer (open), or
// one of the user's own (pick), at.
type snoozeAsk struct {
	open, pick bool
	at         time.Time
	rows       []mailItem
}

// snoozedShown is whether the list shows the mail put away.
func (p *mailPage) snoozedShown() bool { return p.view == core.SnoozedView && !p.searched }

// cannotSnooze is why rows, of the list or the mail open from it, cannot be
// put away, "" when they can: only mail of an inbox is, so not from a folder
// where the user already put it. In a search a row can be anywhere.
func (p *mailPage) cannotSnooze(rows []mailItem) string {
	if !p.searched && slices.Contains([]string{"archive", "sent", "junk", "trash"}, p.currentFolderRole()) {
		return i18n.T("error.snooze_nothing")
	}
	return p.cannotWait(rows)
}

// cannotWait is why the accounts of rows cannot put mail away, "" when they can.
func (p *mailPage) cannotWait(rows []mailItem) string {
	for _, it := range rows {
		id := it.AccountID
		if id == 0 {
			id = p.accountOf(it.Msg.FolderID)
		}
		if acc, ok := p.a.accountByID(id); ok && (isArchive(acc) || acc.Receiving.Protocol != auth.IMAP) {
			return i18n.T("error.snooze_unsupported")
		}
	}
	return p.cannot(rows, "move")
}

// snoozeTimeName is a proposal as the menus and the dialog word it.
func snoozeTimeName(t core.SnoozeTime) string { return i18n.T("mail.snooze.time." + t.Kind) }

func (a *App) snoozeReadout(at time.Time) string {
	now := a.clock.Now()
	return kit.Readout(i18n.Locale(), at.In(now.Location()), now)
}

// snoozeItems are the times to put rows away until, for a menu.
func (p *mailPage) snoozeItems(m *ui.Menu, rows []mailItem) {
	for _, t := range core.SnoozeTimesAt(p.a.clock.Now()) {
		m.Item(snoozeTimeName(t)).Subtitle(p.a.snoozeReadout(t.At)).OnClick(func() { defer live.Bump(); p.snooze(rows, t.At) })
	}
	m.Separator()
	m.Item(i18n.T("mail.snooze.time.choose")).Icon(menuIcon("calendar")).OnClick(func() { defer live.Bump(); p.pickSnooze(rows) })
}

// snoozeMenu is a row's or the reader's part about putting mail away: until
// when, or for mail that waits another time, and back now.
func (p *mailPage) snoozeMenu(m *ui.Menu, rows []mailItem) {
	if why := p.cannotSnooze(rows); why != "" {
		m.Item(i18n.T("mail.action.snooze")).Icon(menuIcon("snooze")).Disabled(true).Subtitle(why)
		return
	}
	title := i18n.T("mail.action.snooze")
	if p.snoozedShown() {
		title = i18n.T("mail.snooze.retime")
		m.Item(i18n.T("mail.snooze.now")).Icon(menuIcon("inbox")).OnClick(func() { defer live.Bump(); p.unsnooze(rows) })
	}
	m.Submenu(title, func(sm *ui.Menu) { p.snoozeItems(sm, rows) }).Icon(menuIcon("snooze"))
}

// askSnooze opens the choice of a time for rows of the list, as the B key and
// the menu bar do.
func (p *mailPage) askSnooze(rows []mailItem) {
	if len(rows) > 0 {
		p.askTime(rows, p.cannotSnooze(rows))
	}
}

// askSnoozeMessage is askSnooze for a message found elsewhere, in the palette.
func (p *mailPage) askSnoozeMessage(m core.MessageSummary) {
	rows := []mailItem{messageItem(m)}
	p.askTime(rows, p.cannotWait(rows))
}

// askTime opens the choice of a time for rows, or says why not.
func (p *mailPage) askTime(rows []mailItem, why string) {
	if why != "" {
		p.a.toastAs(kit.ToastWarning, why)
		return
	}
	p.snoozing = snoozeAsk{open: true, rows: rows}
}

// pickSnooze opens the calendar and clock for rows, on tomorrow morning.
func (p *mailPage) pickSnooze(rows []mailItem) {
	now := p.a.clock.Now()
	p.snoozing = snoozeAsk{pick: true, rows: rows, at: time.Date(now.Year(), now.Month(), now.Day()+1, 8, 0, 0, 0, now.Location())}
}

// snoozeDialogs are askSnooze's and pickSnooze's.
func (p *mailPage) snoozeDialogs() {
	live.Show(func() bool { return p.snoozing.open }, p.snoozeTimesDialog)
	live.Show(func() bool { return p.snoozing.pick }, p.snoozePickDialog)
}

func (p *mailPage) snoozeTimesDialog() {
	q := &p.snoozing
	if !q.open {
		return
	}
	th := ui.Untrack(ui.Current().Theme)
	rows := q.rows
	kit.Dialog(live.Sig(&q.open), i18n.T("mail.snooze.title"),
		kit.DialogOpts{Size: kit.DialogSm, Desc: i18n.T("mail.snooze.note"), Close: i18n.T("common.close")}, func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(1.5))).Children(func() {
				for _, t := range core.SnoozeTimesAt(p.a.clock.Now()) {
					kit.Button(snoozeTimeName(t)+" · "+p.a.snoozeReadout(t.At), kit.ButtonOpts{Variant: kit.Outline}).Style(style.Width(style.Fill)).
						OnClick(func() { defer live.Bump(); q.open = false; p.snooze(rows, t.At) })
				}
				kit.Button(i18n.T("mail.snooze.time.choose"), kit.ButtonOpts{Variant: kit.Outline, Icon: "calendar"}).Style(style.Width(style.Fill)).
					OnClick(func() { defer live.Bump(); p.pickSnooze(rows) })
			})
		}, nil)
}

func (p *mailPage) snoozePickDialog() {
	q := &p.snoozing
	if !q.pick {
		return
	}
	a, rows := p.a, q.rows
	kit.DateTimeDialog(live.Sig(&q.pick), live.Sig(&q.at), kit.DateTimeDialogOpts{
		DateTimeOpts: kit.DateTimeOpts{
			Min: a.clock.Now(), Date: i18n.T("compose.send_later.date"), Time: i18n.T("compose.send_later.time"),
			PrevMonth: i18n.T("common.previous_month"), NextMonth: i18n.T("common.next_month"), Locale: i18n.Locale(),
		},
		Title: i18n.T("mail.snooze.title"), Note: i18n.T("mail.snooze.note"),
		Confirm: i18n.T("mail.snooze.confirm"), Cancel: i18n.T("common.cancel"), Close: i18n.T("common.close"),
		Readout: a.snoozeReadout,
		Check: func(at time.Time) string {
			if !at.After(a.clock.Now()) {
				return i18n.T("compose.send_later.past")
			}
			return ""
		},
	}, func() { live.Sync(); p.snooze(rows, q.at) })
}

// snoozeThreads are the conversations of rows, once each.
func snoozeThreads(rows []mailItem) []int64 {
	ids := threadsOf(rows)
	slices.Sort(ids)
	return slices.DeleteFunc(slices.Compact(ids), func(id int64) bool { return id == 0 })
}

// snooze puts the conversations of rows away until a time, with a toast that
// says when they come back and takes it back.
func (p *mailPage) snooze(rows []mailItem, until time.Time) {
	threads := snoozeThreads(rows)
	if len(threads) == 0 {
		return
	}
	a := p.a
	leaves := p.leavesView("snooze")
	if leaves {
		p.ls().deselect(rows)
	}
	var undo core.SnoozeUndo
	p.changeSnooze(rows, leaves, func(ctx context.Context) (err error) {
		undo, err = a.svc.Snooze(ctx, threads, until)
		return err
	}, func() {
		a.addToast(ui.Toast{ID: fmt.Sprintf("snooze-%d", a.clock.Now().UnixNano()), Title: i18n.Tf("mail.snooze.done", a.snoozeReadout(until)),
			Action: i18n.T("compose.undo"), Timeout: undoSnoozeWindow, OnAction: func() {
				defer live.Bump()
				a.writes.Chain("snooze", func(ctx context.Context) error { return a.svc.UndoSnooze(ctx, undo) }, a.toastErr)
			}}, a.clock.Now().Add(undoSnoozeWindow))
	})
}

// unsnooze brings the conversations of rows back now.
func (p *mailPage) unsnooze(rows []mailItem) {
	threads := snoozeThreads(rows)
	if len(threads) == 0 {
		return
	}
	p.ls().deselect(rows)
	p.changeSnooze(rows, p.snoozedShown(), func(ctx context.Context) error {
		_, err := p.a.svc.Unsnooze(ctx, threads)
		return err
	}, func() {})
}

// changeSnooze runs write, the rows out of the list at once when they leave it.
func (p *mailPage) changeSnooze(rows []mailItem, leaves bool, write func(context.Context) error, done func()) {
	seq, gen := p.activeSeq(), p.leavingGen
	var keys []string
	if leaves {
		keys = p.markLeaving(rows)
		p.advance(rows)
	}
	p.a.writes.Chain("snooze", write, func(err error) {
		if p.leavingGen == gen {
			p.finishLeaving(keys, err == nil, seq)
		}
		if err != nil {
			p.a.toastErr(err)
			return
		}
		done()
	})
}

// waitTime is when a mail put away comes back, as a row says it: the time
// today, the day and the time within the week, else the date.
func waitTime(now, t time.Time) string {
	t = t.In(now.Location())
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()) }
	switch today := day(now); {
	case day(t).Equal(today):
		return i18n.FormatTime(t)
	case t.Before(today.AddDate(0, 0, 7)):
		return i18n.T("mail.weekday."+strconv.Itoa(int(t.Weekday()))) + " " + i18n.FormatTime(t)
	}
	return i18n.FormatDate(t, now)
}

// snoozeMark is the mark of a row whose mail came back, or is in part away.
func (p *mailPage) snoozeMark(it mailItem) {
	now := p.a.clock.Now()
	label := ""
	switch {
	case !it.Returned.IsZero():
		label = i18n.Tf("mail.snooze.returned", p.a.snoozeReadout(it.Returned))
	case !it.SnoozedUntil.IsZero() && !p.snoozedShown():
		label = i18n.Tf("mail.snooze.done", waitTime(now, it.SnoozedUntil))
	default:
		return
	}
	t := theme.Of()
	ink := t.Muted
	if !it.Returned.IsZero() {
		ink = t.Attention
	}
	ui.Icon(icons.Get("snooze")).Style(style.Width(theme.IconXs), style.Height(theme.IconXs)).Style(style.NoShrink(true), style.TextColor(ink)).Label(label)
}
