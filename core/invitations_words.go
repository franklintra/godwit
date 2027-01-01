package core

import (
	"strconv"
	"time"

	mygoi18n "github.com/egoist/mygo/i18n"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
)

// recurrenceWords says in lang how e repeats: "Toutes les 2 semaines, le
// mardi, jusqu'au 29 juin 2027". A rule with more to it than a sentence can
// hold is only said to repeat: half of it would be wrong.
func recurrenceWords(e gomail.InviteEvent, lang string) string {
	if !e.Repeats {
		return ""
	}
	day := func(t time.Time, skeleton string) string {
		return mygoi18n.FormatDate(lang, t, mygoi18n.DateOptions{Skeleton: skeleton})
	}
	weekday := func(d int) string { return day(time.Date(2027, 1, 3+d, 0, 0, 0, 0, time.UTC), "EEEE") } // the 3rd is a Sunday
	plain := i18n.TIn(lang, "invite.repeats")
	r := e.Rule
	if r == nil || r.Partial || len(r.SetPos) > 0 {
		return plain
	}
	every := func(what string, on ...any) string {
		return i18n.TfIn(lang, "invite.repeats."+what, append([]any{r.Interval}, on...)...)
	}
	inMonth := len(r.Months) == 0 || r.Freq == "yearly" && len(r.Months) == 1 && r.Months[0] == int(e.Start.Month())
	nth := len(r.Days) == 1 && len(r.MonthDays) == 0 && (r.Days[0].Week >= 1 && r.Days[0].Week <= 4 || r.Days[0].Week == -1)
	sameDay := len(r.Days) == 0 && (len(r.MonthDays) == 0 || len(r.MonthDays) == 1 && r.MonthDays[0] == e.Start.Day())
	var s string
	switch {
	case !inMonth:
		return plain
	case r.Freq == "daily" && len(r.Days)+len(r.MonthDays) == 0:
		s = every("daily")
	case r.Freq == "weekly" && len(r.MonthDays) == 0:
		days := [7]bool{}
		for _, d := range r.Days {
			if d.Week != 0 {
				return plain
			}
			days[d.Day] = true
		}
		if len(r.Days) == 0 {
			days[e.Start.Weekday()] = true
		}
		if r.Interval == 1 && days == [7]bool{false, true, true, true, true, true, false} {
			s = i18n.TIn(lang, "invite.repeats.weekdays")
			break
		}
		var names []string
		for i := range 7 { // from Monday
			if d := (i + 1) % 7; days[d] {
				names = append(names, weekday(d))
			}
		}
		s = every("weekly", mygoi18n.FormatList(lang, names, mygoi18n.ListOptions{}))
	case r.Freq == "monthly" && nth:
		s = every("monthly_weekday", i18n.TfIn(lang, "invite.repeats.nth."+map[bool]string{true: "last", false: strconv.Itoa(r.Days[0].Week)}[r.Days[0].Week < 0], weekday(r.Days[0].Day)))
	case r.Freq == "monthly" && sameDay:
		s = every("monthly", e.Start.Day())
	case r.Freq == "yearly" && sameDay:
		s = every("yearly", day(e.Start, "MMMMd"))
	default:
		return plain
	}
	switch {
	case !r.Until.IsZero():
		until := r.Until
		if !e.AllDay {
			until = until.In(e.Start.Location())
		}
		s = i18n.TfIn(lang, "invite.repeats.until", s, day(until, "yMMMMd"))
	case r.Count > 0:
		s = i18n.TfIn(lang, "invite.repeats.count", s, r.Count)
	}
	return s
}
