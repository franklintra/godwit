package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/backend/jmap"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// outboxEntry is an outbox item with its account's name.
type outboxEntry struct {
	core.OutboxItem
	Account string
}

// outboxAction is a button of an outbox item.
type outboxAction struct {
	key string // under outbox.
	o   kit.ButtonOpts
	do  func()
}

// outboxView lists items under title, note ("" for none) above them: the
// outbox's mail not yet sent and filed, or the scheduled mail waiting for its
// time. Each is who it goes to, its subject and its state (mail that may or
// may not have gone out, or failed, waits for the user's decision).
func (p *mailPage) outboxView(title string, items []outboxEntry, note string) {
	c := ui.Current()
	t := theme.Of()
	th, small := ui.Untrack(c.Theme), t.Text.Xs
	now := p.a.clock.Now()
	ui.Text(title).Style(s.FontWeight(500), s.TextColor(t.Muted), s.Padding(th.Space(3), th.Space(4), th.Space(2), th.Space(4)))
	if note != "" {
		kit.Text(note, small).Style(s.TextColor(t.Muted)).Style(s.Padding(0, th.Space(4), th.Space(3), th.Space(4)))
	}
	p.outboxScroll.Track(ui.ScrollView().Style(s.Grow(1)), title).Children(func() {
		if len(items) == 0 {
			listEmpty(kit.EmptyOpts{Icon: "outbox", Title: i18n.T("mail.empty")})
		}
		ui.Column().Style(s.Padding(0, th.Space(2))).Children(func() {
			for _, it := range items {
				ui.Row().Key(it.ID).Style(s.Align(s.Start), s.Gap(th.Space(3)), s.Padding(th.Space(3), th.Space(2)), s.BorderColor(t.Border), s.BorderWidth(0, 0, theme.Hairline, 0)).Children(func() {
					outboxTile(it.OutboxItem, now)
					ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(th.Space(0.5))).Children(func() {
						ui.Text(cmp.Or(recipients(it.To), i18n.T("mail.no_recipient"))).Style(s.FontWeight(500), s.SingleLine(true)) // who it goes to leads, as the design's row
						ui.Text(subjectOf(it.OutboxItem)).Style(s.SingleLine(true))
						status, color := outboxStatus(it.OutboxItem, now), t.Muted
						var server string
						switch {
						case it.State == "failed":
							status, server = failureText(it.OutboxItem)
							color = t.Danger
						case it.State == "send_uncertain" || it.State == "archive_uncertain":
							color = t.WarningText
						}
						if it.State != "failed" && it.LastError != "" {
							status += " · " + it.LastError
						}
						ui.RichText(func() {
							ui.Text(status).Style(s.TextColor(color))
							ui.Text(" · " + it.Account).Style(s.TextColor(t.Muted))
						}).Style(s.FontSize(small))
						if server != "" {
							kit.Text(server, small).Style(s.Font(theme.Mono)).Style(s.FontWeight(500)).Style(s.TextColor(t.Muted))
						}
						if acts := p.outboxActions(it.OutboxItem, now); len(acts) > 0 {
							ui.Row().Style(s.Wrap(true), s.Gap(th.Space(2)), s.Margin(th.Space(1.5), 0, 0, 0)).Children(func() {
								for _, act := range acts {
									o := act.o
									o.Size = kit.SizeSm
									kit.Button(i18n.T("outbox."+act.key), o).OnClick(live.H(act.do))
								}
							})
						}
					})
				})
			}
		})
	})
}

// outboxTile is the 28 tile leading an item, by its state: a failure in the
// danger tint, mail that may have gone out in the warning one, and what waits
// (an undo window, a retry, its time) in the neutral one.
func outboxTile(it core.OutboxItem, now time.Time) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	icon, fill, ink := "time", t.Hover, t.Muted
	switch {
	case it.State == "failed":
		icon, fill, ink = "triangle-alert", t.DangerBg, t.DangerText
	case it.State == "send_uncertain" || it.State == "archive_uncertain":
		icon, fill, ink = "question", t.WarningBg, t.WarningText
	case it.State == "queued" && it.NextAttempt.After(now):
		icon = "refresh-cw"
	}
	kit.Tile(th.Space(7), th.Space(7), kit.ToneCard).Style(s.Background(fill)).Children(func() {
		ui.Icon(icons.Get(icon)).Style(s.Width(theme.Icon), s.Height(theme.Icon)).Style(s.TextColor(ink))
	})
}

// outboxActions are what can be done with it: a queued item with its draft
// can be taken back (a scheduled one also edited) and a retrying one retried
// now; a failed one edited (with its draft), sent again or discarded; one
// that may have gone out confirmed, sent again or discarded.
func (p *mailPage) outboxActions(it core.OutboxItem, now time.Time) []outboxAction {
	var acts []outboxAction
	add := func(key string, v kit.Variant, do func()) {
		acts = append(acts, outboxAction{key, kit.ButtonOpts{Variant: v}, do})
	}
	resolve := func(action string, then func()) func() { return func() { p.resolve(it.ID, action, then) } }
	discard := func() {
		acts = append(acts, outboxAction{"discard", kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}, resolve("discard", nil)})
	}
	switch it.State {
	case "queued":
		if it.NextAttempt.After(now) {
			add("retry_now", kit.Outline, resolve("retry_now", nil))
		}
		if it.DraftID != 0 && isScheduled(it) {
			add("edit", kit.Outline, func() { p.cancel(it.ID, func() { p.a.plat.OpenCompose(it.DraftID) }) })
		}
		if it.DraftID != 0 || it.Invitation {
			add("cancel", kit.Outline, func() { p.cancel(it.ID, nil) })
		}
	case "failed":
		if it.DraftID != 0 {
			add("edit", kit.Outline, resolve("edit", func() { p.a.plat.OpenCompose(it.DraftID) }))
		}
		add("resend", kit.Outline, resolve("resend", nil))
		discard()
	case "send_uncertain", "archive_uncertain":
		add("confirm_sent", kit.Outline, resolve("confirm_sent", nil))
		if it.State == "send_uncertain" { // archive_uncertain was accepted: sending again delivers it twice
			add("resend", kit.Outline, resolve("resend", nil))
		}
		discard()
	}
	return acts
}

// outboxStatus names its state as of now: a queued item is in its undo
// window, scheduled or retrying until its time comes.
func outboxStatus(it core.OutboxItem, now time.Time) string {
	switch {
	case it.State == "queued" && it.NextAttempt.After(now):
		return i18n.Tf("outbox.state.retrying", i18n.FormatTime(it.NextAttempt.In(now.Location())))
	case isScheduled(it) && it.SendAt.After(now):
		at := it.SendAt.In(now.Location())
		return i18n.Tf("outbox.state.scheduled", i18n.FormatDate(at, now)+" "+i18n.FormatTime(at))
	case inUndoWindow(it, now):
		return i18n.T("outbox.state.undo")
	}
	return i18n.T("outbox.state." + it.State)
}

// inUndoWindow: it is queued, untried, with its draft (or an invitation's
// answer, which has none), not scheduled, and not due yet.
func inUndoWindow(it core.OutboxItem, now time.Time) bool {
	return it.State == "queued" && (it.DraftID != 0 || it.Invitation) && it.Attempts == 0 && it.SendAt.IsZero() && it.SendAfter.After(now)
}

// isScheduled: Send later queued it, and it has not started sending; it is
// listed in Scheduled, not the outbox, until then.
func isScheduled(it core.OutboxItem) bool { return it.State == "queued" && !it.SendAt.IsZero() }

func subjectOf(it core.OutboxItem) string {
	return cmp.Or(it.Subject, i18n.T("mail.no_subject"))
}

// failureText says why a failed item failed, in the user's language, and
// the server's own words ("" for none). Without a Failure it is LastError.
func failureText(it core.OutboxItem) (why, server string) {
	f := it.Failure
	switch {
	case f == nil:
		return it.LastError, ""
	case f.Reason == "expired":
		return i18n.T("outbox.failure.expired"), ""
	case f.Reason == core.OutboxUnconfirmed: // another of the user's devices may have sent it
		return i18n.T("outbox.failure.unconfirmed"), ""
	case f.Message == jmap.ReasonNoSubmission: // JMAP's sign-in may not send: the user can fix that
		return i18n.T("outbox.failure.jmap_no_submission"), ""
	case f.Enhanced == "5.3.4" || f.Enhanced == "5.2.3" || f.Code == 552 && f.Stage == "DATA":
		why = i18n.T("outbox.failure.too_large")
	case f.Stage == "RCPT" && f.Recipient != "":
		why = i18n.Tf("outbox.failure.recipient", f.Recipient)
	case f.Stage == "MAIL":
		why = i18n.T("outbox.failure.sender")
	default:
		why = i18n.T("outbox.failure.rejected")
	}
	if f.Code != 0 {
		code := strconv.Itoa(f.Code)
		if f.Enhanced != "" {
			code += " " + f.Enhanced
		}
		why = i18n.Tf("outbox.failure.code", why, code)
	}
	return why, f.Message
}

// resolve decides item id; then, if set, runs after it succeeded.
func (p *mailPage) resolve(id int64, action string, then func()) {
	a := p.a
	a.writes.Chain(fmt.Sprintf("outbox:%d", id), func(ctx context.Context) error { return a.svc.ResolveOutbox(ctx, id, action) }, func(err error) {
		if err != nil {
			a.toastErr(err)
		} else if then != nil {
			then()
		}
		p.reload()
	})
}

// cancel takes queued item id back to the drafts; then, if set, runs after it succeeded.
func (p *mailPage) cancel(id int64, then func()) {
	a := p.a
	a.writes.Chain(fmt.Sprintf("outbox:%d", id), func(ctx context.Context) error { return a.svc.CancelOutbox(ctx, id) }, func(err error) {
		a.toastUndoErr(err)
		if err == nil && then != nil {
			then()
		}
		p.reload()
	})
}

func undoToastID(id int64) string { return fmt.Sprint("undo-send:", id) }

// offerUndo lists every account's outbox after it changed: a message in its
// undo window gets a toast to take it back, once per item, until its time
// comes; the toast of an item that left the window (sending began, or it
// was taken back) closes, and an item no longer listed is forgotten. Only
// the newest listing counts.
func (a *App) offerUndo() {
	var queued []outboxEntry
	listed := map[int64]bool{}
	a.undoList.Run(a, func(ctx context.Context) error {
		accs, err := a.svc.ListAccounts(ctx)
		if err != nil {
			return err
		}
		for _, acc := range accs {
			items, err := a.svc.ListOutbox(ctx, acc.ID)
			if err != nil {
				return err
			}
			for _, it := range items {
				listed[it.ID] = true
				if it.State == "queued" {
					queued = append(queued, outboxEntry{it, cmp.Or(acc.Alias, acc.Email)})
				}
			}
		}
		return nil
	}, func(err error) {
		if err != nil {
			a.logf("listing the outbox for undo send: %v", err)
			return
		}
		now, open := a.clock.Now(), map[int64]bool{}
		for _, e := range queued {
			if !inUndoWindow(e.OutboxItem, now) {
				continue
			}
			open[e.ID] = true
			if _, seen := a.undoToasts[e.ID]; seen {
				continue
			}
			a.undoToasts[e.ID] = true
			window := min(e.SendAfter.Sub(now), core.UndoSendWindow) // the window, should the clocks disagree
			a.addToast(ui.Toast{ID: undoToastID(e.ID), Title: i18n.T("outbox.undo.sending"),
				Description: subjectOf(e.OutboxItem) + " · " + e.Account, Action: i18n.T("outbox.undo"),
				OnAction: func() { defer live.Bump(); a.undoSend(e) }, Timeout: window}, now.Add(window))
		}
		for id, showing := range a.undoToasts {
			if showing && !open[id] {
				a.undoToasts[id] = false
				a.closeToasts = append(a.closeToasts, undoToastID(id))
			}
			if !listed[id] { // out of the outbox for good: item ids are never reused
				delete(a.undoToasts, id)
			}
		}
	})
}

// undoSend takes e back and opens its draft again; an invitation's answer has
// none, and its card asks again.
func (a *App) undoSend(e outboxEntry) {
	a.writes.Chain(fmt.Sprintf("outbox:%d", e.ID), func(ctx context.Context) error { return a.svc.CancelOutbox(ctx, e.ID) }, func(err error) {
		if err == nil && e.DraftID != 0 {
			a.plat.OpenCompose(e.DraftID)
		}
		a.toastUndoErr(err)
	})
}

// OpenDraft opens draft id in a compose window, unless it is in the outbox,
// read-only: then it says so. A draft it cannot read opens, to say why there.
func (a *App) OpenDraft(id int64) {
	defer live.Bump() // called from the platform, outside the view's handlers
	inOutbox := false
	a.do(func(ctx context.Context) error {
		d, err := a.svc.GetDraft(ctx, id)
		if err != nil {
			return err
		}
		items, err := a.svc.ListOutbox(ctx, d.AccountID)
		inOutbox = slices.ContainsFunc(items, func(it core.OutboxItem) bool { return it.DraftID == id })
		return err
	}, func(err error) {
		if inOutbox && err == nil {
			a.toast(i18n.T("mail.draft.in_outbox"))
			return
		}
		a.plat.OpenCompose(id)
	})
}

// toastUndoErr says why a take-back failed: sending began, mostly.
func (a *App) toastUndoErr(err error) {
	switch {
	case errors.Is(err, core.ErrInvalidState):
		a.toastAs(kit.ToastWarning, i18n.T("outbox.undo.too_late"))
	case err != nil:
		a.toastErr(err)
	}
}
