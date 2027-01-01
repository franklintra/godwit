package app

import (
	"cmp"
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// inviteState is a message's calendar invitation (ADR 0079): read once its
// body has painted, as the first read fetches the calendar part.
type inviteState struct {
	v       *core.Invitation
	err     error
	done    bool   // read: with v nil there is none
	sending string // the answer on its way to the engine
	note    string // a word for the organizer
	noting  bool   // its field shows
	guests  bool   // the list of guests shows
	read    latest
}

// inviteAsk is an answer to message id that waits for the user's look at the
// address it goes to (Invitation.Warning).
type inviteAsk struct {
	id     int64
	answer string
}

// loadInvitation reads message id's invitation, when it has a calendar part.
func (r *reader) loadInvitation(id int64) {
	a, b := r.p.a, r.bodies[id]
	if b == nil || !b.msg.Invitation {
		return
	}
	st := &b.invite
	var v *core.Invitation
	st.read.Run(a, func(ctx context.Context) (err error) {
		v, err = a.svc.GetInvitation(ctx, id, i18n.Locale())
		return err
	}, func(err error) {
		if err != nil && st.v != nil {
			return // what shows is still true
		}
		st.v, st.err, st.done = v, err, err == nil
	})
}

// reloadInvitations reads the open invitations again after the outbox
// changed: an answer left, was taken back, or failed.
func (r *reader) reloadInvitations() {
	for id, b := range r.bodies {
		if b.invite.v != nil {
			r.loadInvitation(id)
		}
	}
}

// answerInvitation sends the user's answer, or asks first when the mail does
// not show that it comes from the organizer. The outbox's toast takes it back.
func (r *reader) answerInvitation(id int64, answer string, sure bool) {
	a, b := r.p.a, r.bodies[id]
	if b == nil || b.invite.v == nil || b.invite.sending != "" {
		return
	}
	st := &b.invite
	if st.v.Warning != "" && !sure {
		r.inviteAsk, r.inviteDlg = inviteAsk{id, answer}, true
		return
	}
	st.sending = answer
	note, organizer := st.note, ""
	if sure {
		organizer = st.v.Organizer.Email
	}
	var got core.InvitationAnswer
	a.do(func(ctx context.Context) (err error) {
		got, err = a.svc.AnswerInvitation(ctx, id, answer, note, organizer)
		return err
	}, func(err error) {
		st.sending = ""
		if err != nil {
			a.toastErr(err)
			return
		}
		st.v.Status, st.v.Answer, st.v.Changed = got.Status, &got, false
		st.note, st.noting = "", false
	})
}

// inviteAsked is whether the dialog of an answer that needs a look shows.
func (r *reader) inviteAsked() bool {
	b := r.bodies[r.inviteAsk.id]
	return r.inviteDlg && b != nil && b.invite.v != nil
}

func (r *reader) inviteDialog() {
	ask, v := r.inviteAsk, r.bodies[r.inviteAsk.id].invite.v
	opts := kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: i18n.Tf("invite.confirm_body", v.Organizer.Email), Close: i18n.T("common.close")}
	kit.Dialog(live.Sig(&r.inviteDlg), i18n.T("invite.confirm_title"), opts, func() {
		kit.Alert(kit.ToneWarning, inviteWarning(v), nil)
	}, func() {
		kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).AutoFocus().OnClick(func() {
			defer live.Bump()
			r.inviteDlg = false
		})
		kit.Button(i18n.T("invite.confirm_send"), kit.ButtonOpts{}).OnClick(func() {
			defer live.Bump()
			r.inviteDlg = false
			r.answerInvitation(ask.id, ask.answer, true)
		})
	})
}

// addToCalendar opens the invitation's file in the system's calendar app.
func (r *reader) addToCalendar(id int64) {
	a := r.p.a
	a.do(func(ctx context.Context) error {
		path, err := a.svc.InvitationFile(ctx, id)
		if err != nil {
			return err
		}
		return a.plat.OpenPath(path)
	}, a.toastErr)
}

// inviteWhen is the event's time in now's zone, and in the sender's when its
// clock reads otherwise, "" when it does not.
func inviteWhen(start, end time.Time, allDay bool, zone string, offset int, now time.Time) (when, there string) {
	if allDay { // days, whatever the zone
		start, end = start.UTC(), end.UTC().AddDate(0, 0, -1)
		if end.After(start) {
			return i18n.DateRange(start, end, "yMMMMEEEEd"), ""
		}
		return i18n.DateRange(start, start, "yMMMMEEEEd") + ", " + i18n.T("invite.all_day"), ""
	}
	start, end = start.In(now.Location()), end.In(now.Location())
	when = i18n.DateRange(start, end, "yMMMMEEEEdjm")
	if _, here := start.Zone(); here == offset || zone == "" && offset == 0 { // UTC is no place: how a program writes a time
		return when, ""
	}
	at := time.FixedZone("", offset)
	name := "UTC" + start.In(at).Format("-07:00")
	if zone != "" {
		name = strings.ReplaceAll(zone[strings.LastIndexByte(zone, '/')+1:], "_", " ")
	}
	skeleton := "jm"
	if start.In(at).YearDay() != start.YearDay() {
		skeleton = "MMMMEEEEdjm"
	}
	return when, i18n.DateRange(start.In(at), end.In(at), skeleton) + " (" + name + ")"
}

func inviteWarning(v *core.Invitation) string {
	switch v.Warning {
	case core.InvitationJunk:
		return i18n.T("invite.warn_junk")
	case core.InvitationAuth:
		return i18n.T("invite.warn_auth")
	case core.InvitationOrganizer:
		return i18n.Tf("invite.warn_organizer", v.Organizer.Email)
	}
	return ""
}

// inviteNews is what the card says before the event's own lines, with its
// tone: the event is off, this mail is old, someone answered.
func inviteNews(v *core.Invitation) (string, kit.Tone) {
	if v.Method == "REPLY" || v.Method == "COUNTER" {
		if len(v.Attendees) == 0 {
			return "", kit.ToneCard
		}
		who := cmp.Or(v.Attendees[0].Name, v.Attendees[0].Email)
		switch {
		case v.Method == "COUNTER":
			return i18n.Tf("invite.by_counter", who), kit.ToneInfo
		case v.Status == gomail.InviteAccepted:
			return i18n.Tf("invite.by_accepted", who), kit.ToneSuccess
		case v.Status == gomail.InviteTentative:
			return i18n.Tf("invite.by_tentative", who), kit.ToneWarning
		case v.Status == gomail.InviteDeclined:
			return i18n.Tf("invite.by_declined", who), kit.ToneDanger
		}
		return "", kit.ToneCard
	}
	switch {
	case v.Cancelled:
		return i18n.T("invite.cancelled"), kit.ToneDanger
	case v.Outdated:
		return i18n.T("invite.outdated"), kit.ToneInfo
	case v.Changed:
		return i18n.T("invite.changed"), kit.ToneWarning
	case v.Answer != nil && (v.Answer.State == "failed" || v.Answer.State == "uncertain"):
		return i18n.T("invite.answer_failed"), kit.ToneDanger
	}
	return "", kit.ToneCard
}

func toneInk(t theme.Tokens, tone kit.Tone) style.Color {
	switch tone {
	case kit.ToneDanger:
		return t.DangerText
	case kit.ToneWarning:
		return t.WarningText
	case kit.ToneSuccess:
		return t.SuccessText
	}
	return t.InfoText
}

// guestStatus is what a answered: for the user, what he did here, which the
// mail does not know.
func guestStatus(v *core.Invitation, a gomail.Invitee) string {
	if v.Mine != "" && a.Email == v.Mine {
		return v.Status
	}
	return a.Status
}

// guestCounts is how many people answered what, rooms aside: "4 invités · 2
// oui · 2 sans réponse".
func guestCounts(v *core.Invitation) string {
	n := map[string]int{}
	people := v.More
	for _, a := range v.Attendees {
		if !a.Resource {
			people++
			n[guestStatus(v, a)]++
		}
	}
	if people == 0 {
		return ""
	}
	parts := []string{i18n.Plural("invite.guests", people)}
	for _, c := range [][2]string{{gomail.InviteAccepted, "accepted"}, {gomail.InviteTentative, "tentative"}, {gomail.InviteDeclined, "declined"}, {gomail.InviteNeedsAction, "waiting"}} {
		if k := n[c[0]]; k > 0 && !(c[1] == "waiting" && k == people) {
			parts = append(parts, i18n.Tf("invite.count_"+c[1], k))
		}
	}
	return strings.Join(parts, " · ")
}

// invitation is the card of message id's invitation, above its attachments:
// the day as a calendar's leaf, what, when, where and who, and the answer.
func (r *reader) invitation(id int64, b *msgBody) {
	if !b.msg.Invitation {
		return
	}
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	st := &b.invite
	if st.done && st.v == nil { // a calendar file with no event in it: it stays an attachment
		return
	}
	if st.err != nil {
		if st.read.loading {
			return
		}
		kit.Alert(kit.ToneInfo, i18n.T("invite.failed"), func() {
			kit.Button(i18n.T("common.retry"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm}).Style(style.NoShrink(true)).OnClick(func() { defer live.Bump(); r.loadInvitation(id) })
		})
		return
	}
	card := ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(3.5)), style.Align(style.Start), style.Padding(th.Space(3.5)), style.Radius(t.Radius.Xl), style.Overflow(style.Clip),
		style.Background(t.GlassBg), style.BorderWidth(theme.Hairline), style.BorderColor(t.GlassBorder))
	kit.Elevate(card, theme.ShadowXs)
	if st.v == nil { // its place, so that the mail under it does not jump
		card.Children(func() {
			kit.Skeleton(th.Space(12), th.Space(13))
			ui.Column().Style(style.Gap(th.Space(2.5)), style.Grow(1)).Children(func() {
				kit.Skeleton(th.Space(44), th.Space(4))
				kit.Skeleton(th.Space(64), th.Space(3.5))
				kit.Skeleton(th.Space(56), th.Space(3.5))
				kit.Skeleton(th.Space(72), th.Space(7))
			})
		})
		return
	}
	v, now := st.v, r.p.a.clock.Now()
	card.Children(func() {
		dayLeaf(v, now)
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.MinWidth(0), style.Gap(th.Space(1.5))).Children(func() {
			if news, tone := inviteNews(v); news != "" {
				kit.Text(news, t.Text.Xs).Style(style.FontWeight(500), style.TextColor(toneInk(t, tone)))
			}
			title := ui.Text(cmp.Or(v.Summary, i18n.T("invite.untitled"))).Style(style.FontWeight(600), style.FontSize(t.Text.Base))
			if v.Cancelled {
				title.Style(style.TextColor(t.Muted), style.Strikethrough(true))
			}
			when, there := inviteWhen(v.Start, v.End, v.AllDay, v.Zone, v.ZoneOffset, now)
			ui.Text(when)
			if there != "" {
				kit.Text(there, t.Text.Xs).Style(style.TextColor(t.Muted))
			}
			if v.ZoneUnknown {
				kit.Text(i18n.T("invite.zone_unknown"), t.Text.Xs).Style(style.TextColor(t.WarningText))
			}
			if v.Recurrence != "" {
				inviteLine("repeat", func() { inviteText(v.Recurrence) })
			}
			if v.Location != "" {
				inviteLine("map-pin", func() { inviteText(v.Location) })
			}
			if v.Link != "" && !v.Cancelled {
				inviteLine("video", func() {
					kit.Button(i18n.T("invite.join"), kit.ButtonOpts{Variant: kit.Link, Size: kit.SizeXs}).OnClick(live.H(func() { r.p.a.openLink(v.Link) }))
					kit.Text(v.LinkHost, t.Text.Xs).Style(style.TextColor(t.Muted), style.SingleLine(true), style.Shrink(1))
				})
			}
			r.inviteGuests(st)
			if v.Comment != "" {
				ui.Text("« " + v.Comment + " »").Style(style.TextColor(t.Muted))
			}
			for i, o := range v.Others {
				if i == 3 {
					kit.Text(i18n.Plural("invite.more_events", len(v.Others)-i), t.Text.Xs).Style(style.TextColor(t.Muted))
					break
				}
				at, _ := inviteWhen(o.Start, o.End, o.AllDay, "", 0, now)
				ui.Column().Style(style.Padding(th.Space(1), 0, 0, 0)).Children(func() {
					ui.Text(o.Summary).Style(style.FontWeight(500))
					kit.Text(at, t.Text.Xs).Style(style.TextColor(t.Muted))
				})
			}
			r.inviteAnswers(id, st, now)
		})
	})
}

// dayLeaf is the day the event starts on, as a leaf of a calendar.
func dayLeaf(v *core.Invitation, now time.Time) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	day := v.Start.In(now.Location())
	if v.AllDay {
		day = v.Start.UTC()
	}
	ui.Column().Style(style.Width(th.Space(12)), style.NoShrink(true), style.Radius(t.Radius.Lg), style.Overflow(style.Clip), style.Align(style.Center),
		style.Background(t.Background), style.BorderWidth(theme.Hairline), style.BorderColor(t.Border)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Justify(style.Center), style.Padding(th.Space(0.5), 0), style.Background(t.DangerBg)).Children(func() {
			kit.Text(strings.ToUpper(strings.Trim(i18n.DateRange(day, day, "MMM"), ".")), t.Text.Xs).Style(style.FontWeight(600), style.TextColor(t.DangerText), style.SingleLine(true))
		})
		kit.Text(strconv.Itoa(day.Day()), t.Text.Xl).Style(style.FontWeight(600), style.Padding(th.Space(0.5), 0, th.Space(1)))
	})
}

func inviteLine(icon string, body func()) ui.Element {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	return ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center), style.MinHeight(th.Space(6))).Children(func() {
		ui.Icon(icons.Get(icon)).Style(style.Width(theme.IconSm), style.Height(theme.IconSm), style.NoShrink(true), style.TextColor(t.Muted))
		body()
	})
}

func inviteText(s string) { ui.Text(s).Style(style.Shrink(1), style.MinWidth(0)).Selectable() }

// inviteGuests is who organizes and who comes, the list on a click.
func (r *reader) inviteGuests(st *inviteState) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	v := st.v
	if v.Method == "REPLY" || v.Method == "COUNTER" {
		return
	}
	who := ""
	switch {
	case v.Organizing:
		who = i18n.T("invite.organizer_you")
	case v.Organizer.Name != "" || v.Organizer.Email != "":
		who = i18n.Tf("invite.organizer", cmp.Or(v.Organizer.Name, v.Organizer.Contact, v.Organizer.Email))
	}
	counts := guestCounts(v)
	if who == "" && counts == "" {
		return
	}
	inviteLine("guests", func() {
		ui.Row().Style(style.Wrap(true), style.Gap(th.Space(1)), style.Align(style.Center), style.Shrink(1)).Children(func() {
			if who != "" {
				name := ui.Text(who)
				if v.Organizer.Email != "" && !v.Organizing {
					kit.Tooltip(name, cmp.Or(v.Organizer.Contact, v.Organizer.Email))
				}
			}
			if counts == "" {
				return
			}
			toggle := kit.Pressable(kit.PressableOpts{OnClick: func() { defer live.Bump(); st.guests = !st.guests }}).
				Style(style.Gap(th.Space(1)), style.Align(style.Center), style.Padding(th.Space(0.5), th.Space(1)), style.Radius(t.Radius.Md)).Label(counts)
			toggle.Children(func() {
				kit.Text(counts, t.Text.Xs).Style(style.TextColor(t.Muted))
				turn := float32(0)
				if st.guests {
					turn = 180
				}
				ui.Icon(icons.Get("chevron-down")).Style(style.Width(theme.IconXs), style.Height(theme.IconXs), style.TextColor(t.Muted), style.Rotate(turn))
			})
		})
	})
	if !st.guests {
		return
	}
	ui.Column().Style(style.Gap(th.Space(1)), style.Padding(0, 0, 0, th.Space(6))).Children(func() {
		for _, a := range v.Attendees {
			icon, color, said := "question", t.Muted, "waiting"
			switch guestStatus(v, a) {
			case gomail.InviteAccepted:
				icon, color, said = "check", t.Success, "accepted"
			case gomail.InviteTentative:
				icon, color, said = "question", t.WarningText, "tentative"
			case gomail.InviteDeclined:
				icon, color, said = "x", t.Danger, "declined"
			}
			if a.Resource {
				icon = "map-pin"
			}
			row := ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.Get(icon)).Style(style.Width(theme.IconXs), style.Height(theme.IconXs), style.NoShrink(true), style.TextColor(color)).Label(inviteSaid(said))
				kit.Text(cmp.Or(a.Name, a.Email), t.Text.Xs).Style(style.SingleLine(true), style.Shrink(1))
			})
			if a.Name != "" {
				kit.Tooltip(row, a.Email)
			}
		}
	})
}

// inviteSaid is an answer's name for a screen reader.
func inviteSaid(said string) string {
	switch said {
	case "accepted":
		return i18n.T("invite.accept")
	case "tentative":
		return i18n.T("invite.maybe")
	case "declined":
		return i18n.T("invite.decline")
	}
	return i18n.Tf("invite.count_waiting", 1)
}

// inviteAnswers are the card's buttons: the three answers, the one given
// marked, a word for the organizer, and the calendar.
func (r *reader) inviteAnswers(id int64, st *inviteState, now time.Time) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	v := st.v
	if w := inviteWarning(v); w != "" {
		kit.Alert(kit.ToneWarning, w, nil)
	}
	event := v.Method == "REQUEST" || v.Method == "PUBLISH" || v.Method == "" // not someone's answer, nor the end of it
	if !event || v.Cancelled {
		return
	}
	over := !v.End.After(now) && v.Recurrence == ""
	answer := v.CanAnswer && !over
	if answer && st.noting {
		kit.TextArea(live.Sig(&st.note), kit.InputOpts{Placeholder: i18n.T("invite.note_hint")}).Label(i18n.T("invite.note_hint")).AutoFocus().
			Style(style.Width(style.Fill), style.MinHeight(th.Space(14)))
	}
	if said := map[string]string{gomail.InviteAccepted: "accepted", gomail.InviteTentative: "tentative", gomail.InviteDeclined: "declined"}[v.Status]; said != "" {
		kit.Text(i18n.T("invite.answered_"+said), t.Text.Xs).Style(style.TextColor(t.Muted))
	}
	if answer {
		ui.Row().Style(style.Wrap(true), style.Gap(th.Space(2)), style.Align(style.Center), style.Padding(th.Space(1), 0, 0, 0)).Children(func() {
			for _, x := range [][2]string{{gomail.InviteAccepted, "accept"}, {gomail.InviteTentative, "maybe"}, {gomail.InviteDeclined, "decline"}} {
				o := kit.ButtonOpts{Variant: kit.Outline, Disabled: st.sending != ""}
				switch {
				case v.Status == x[0]:
					o.Variant, o.Icon = kit.Secondary, "check"
				case x[1] == "accept" && v.Status == gomail.InviteNeedsAction && v.Warning == "":
					o.Variant = kit.Default
				}
				kit.Button(i18n.T("invite."+x[1]), o).OnClick(func() { live.Sync(); defer live.Bump(); r.answerInvitation(id, x[0], false) })
			}
			if st.sending != "" {
				kit.Spinner()
			}
		})
	}
	// Quieter, and level with the text above by the ghost buttons' own padding.
	ui.Row().Style(style.Wrap(true), style.Gap(th.Space(1)), style.Align(style.Center), style.Margin(0, 0, 0, -th.Space(2.5))).Children(func() {
		kit.Button(i18n.T("invite.add"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm, Icon: "calendar"}).OnClick(live.H(func() { r.addToCalendar(id) }))
		if answer && !st.noting && st.sending == "" {
			kit.Button(i18n.T("invite.note_add"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeSm, Icon: "square-pen"}).OnClick(func() { defer live.Bump(); st.noting = true })
		}
	})
}
