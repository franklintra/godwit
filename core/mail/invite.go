package mail

// Calendar invitations (docs/adr/0079-calendar-invitations.md): what a mail's
// text/calendar part says (RFC 5546, RFC 6047), and the answer to it.

import (
	"bytes"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxInviteEvents = 50
	maxInvitePeople = 300
)

// An attendee's answer (Invitee.Status), as PARTSTAT in lower case.
const (
	InviteNeedsAction = "needs-action"
	InviteAccepted    = "accepted"
	InviteTentative   = "tentative"
	InviteDeclined    = "declined"
	InviteDelegated   = "delegated"
)

// Invitee is the organizer or an attendee.
type Invitee struct {
	Name, Email string
	// Contact is their own address as the sender gives it, when Email is one
	// that a service reads for them (iCloud's imip.me.com); "" otherwise.
	Contact  string
	Status   string // one of the Invite… answers; "" for the organizer
	Optional bool   // their presence is not required
	Resource bool   // a room or a thing, not a person
}

// InviteRule is a recurrence (RRULE). Partial: it says more than these fields.
type InviteRule struct {
	Freq      string // daily, weekly, monthly or yearly
	Interval  int    // 1 or more
	Days      []InviteDay
	MonthDays []int // -1 is the last
	Months    []int
	SetPos    []int
	Until     time.Time // zero for none
	Count     int       // 0 for none
	Partial   bool
}

// InviteDay is a weekday (0 Sunday), the Week-th of the month when it is not
// 0, counted from its end when negative.
type InviteDay struct{ Day, Week int }

// InviteEvent is one event of the calendar.
type InviteEvent struct {
	UID string
	// Recurrence is which date of a series this is for (RECURRENCE-ID), ""
	// for an event or a whole series.
	Recurrence                     string
	Summary, Location, Description string // text, never markup
	// Start and End are in the zone the sender wrote. End is exclusive. An
	// all-day event has both at midnight UTC.
	Start, End time.Time
	AllDay     bool
	// Zone is the IANA name of that zone, "" when there is none to name.
	// ZoneUnknown: the sender named one nobody knows, and the reader's own
	// stands in for it.
	Zone        string
	ZoneUnknown bool
	// Link joins the meeting: https, on the host of a known service or the
	// one the sender gave as its conference.
	Link      string
	Organizer Invitee
	Attendees []Invitee
	// Rest are the attendees past those a card shows: the user can be one.
	Rest      []Invitee
	Sequence  int
	Stamp     time.Time
	Rule      *InviteRule
	Repeats   bool // it has a rule or a list of dates
	Cancelled bool
	Comment   string // what an attendee's answer says

	comp *icalComp
}

// Invite is a calendar part. Method is REQUEST, CANCEL, REPLY, COUNTER,
// PUBLISH or another of RFC 5546, "" for none. Event is the one the mail is
// about; Others are the other ones, without the changed dates of its series.
type Invite struct {
	Method string
	Event  InviteEvent
	Others []InviteEvent

	cal *icalComp
}

// ParseInvite reads a calendar part. loc is the reader's time zone, for times
// that name none. A part without an event is ErrNotCalendar.
func ParseInvite(data []byte, loc *time.Location) (*Invite, error) {
	cal, err := parseICal(data)
	if err != nil {
		return nil, err
	}
	v := &Invite{Method: strings.ToUpper(cal.value("METHOD")), cal: cal}
	if !icalName.MatchString(v.Method) {
		v.Method = ""
	}
	z := zonesOf(cal, loc)
	var events []InviteEvent
	for _, c := range cal.subs {
		if c.name != "VEVENT" {
			continue
		}
		if e, ok := readEvent(c, z); ok {
			e.Cancelled = e.Cancelled || v.Method == "CANCEL"
			events = append(events, e)
		}
		if len(events) == maxInviteEvents {
			break
		}
	}
	if len(events) == 0 {
		return nil, ErrNotCalendar
	}
	// The series before its changed dates, else the first one of the file.
	main := max(0, slices.IndexFunc(events, func(e InviteEvent) bool { return e.UID == events[0].UID && e.Recurrence == "" }))
	v.Event = events[main]
	for i, e := range events {
		if i != main && (e.UID != v.Event.UID || e.UID == "") {
			v.Others = append(v.Others, e)
		}
	}
	return v, nil
}

func readEvent(c *icalComp, z *icalZones) (InviteEvent, bool) {
	e := InviteEvent{comp: c, UID: cutRunes(c.text("UID"), 1000), Summary: oneLine(c.text("SUMMARY"), 300), Location: oneLine(c.text("LOCATION"), 300),
		Description: cutRunes(strings.TrimSpace(shownText(c.text("DESCRIPTION"))), 4000), Comment: cutRunes(strings.TrimSpace(shownText(c.text("COMMENT"))), 1000),
		Cancelled: strings.EqualFold(c.value("STATUS"), "CANCELLED")}
	p, ok := c.prop("DTSTART")
	if !ok {
		return e, false
	}
	start, ok := z.time(p)
	if !ok {
		return e, false
	}
	e.Start, e.End, e.AllDay, e.ZoneUnknown = start.t, start.t, start.isDate, start.unknown
	if e.AllDay {
		e.End = e.Start.AddDate(0, 0, 1)
	}
	if p, ok := c.prop("DTEND"); ok {
		if end, ok := z.time(p); ok && end.isDate == e.AllDay && end.t.After(e.Start) {
			e.End = end.t
		}
	} else if t, ok := addDuration(e.Start, c.value("DURATION")); ok && t.After(e.Start) && saneYear(t) {
		e.End = t
	}
	if loc := e.Start.Location(); !e.AllDay && start.tzid != "" && !start.unknown && loc != time.UTC {
		e.Zone = loc.String()
	}
	// Exchange writes an all-day event as one from midnight to midnight.
	if s, n := e.Start, e.End; strings.EqualFold(c.value("X-MICROSOFT-CDO-ALLDAYEVENT"), "TRUE") && !e.AllDay && midnight(s) && midnight(n) && n.After(s) {
		e.AllDay, e.Zone, e.ZoneUnknown = true, "", false
		e.Start, e.End = time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, time.UTC), time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
	}
	if p, ok := c.prop("RECURRENCE-ID"); ok {
		if t, ok := z.time(p); ok && t.isDate {
			e.Recurrence = t.t.Format("20060102")
		} else if ok {
			e.Recurrence = t.t.UTC().Format("20060102T150405Z")
		}
	}
	e.Sequence, _ = strconv.Atoi(c.value("SEQUENCE"))
	e.Sequence = min(max(e.Sequence, 0), 1<<31-1)
	if p, ok := c.prop("DTSTAMP"); ok {
		if t, ok := z.time(p); ok {
			e.Stamp = t.t.UTC()
		}
	}
	if e.Rule = parseRule(c.value("RRULE")); e.Rule != nil && !e.Rule.Until.IsZero() {
		e.Rule.Until = lastOfSeries(e.Rule.Until, c.value("RRULE"), start, e.AllDay)
	}
	_, dates := c.prop("RDATE")
	e.Repeats = c.value("RRULE") != "" || dates
	if p, ok := c.prop("ORGANIZER"); ok {
		e.Organizer = invitee(p)
		e.Organizer.Status = ""
	}
	seen := map[string]bool{}
	for _, p := range c.props {
		if p.name != "ATTENDEE" {
			continue
		}
		a := invitee(p)
		k := strings.ToLower(a.Email)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		if len(e.Attendees) == maxInvitePeople {
			e.Rest = append(e.Rest, a)
		} else {
			e.Attendees = append(e.Attendees, a)
		}
	}
	e.Link = meetingLink(c, e)
	return e, true
}

var untilForm = regexp.MustCompile(`(?i)UNTIL\s*=\s*\d{8}(T\d{6})?(Z)?`)

// lastOfSeries is until, read as UTC by parseRule from rrule, as the sender
// means it for an event that starts at start: a time without a Z is his
// clock's, and a day alone counts to its end. Of days it is the last one, at
// midnight UTC as they all are.
func lastOfSeries(until time.Time, rrule string, start icalTime, allDay bool) time.Time {
	m := untilForm.FindStringSubmatch(rrule)
	if m == nil || start.isDate {
		return until
	}
	loc := start.t.Location()
	switch {
	case m[2] != "" && !allDay:
		return until
	case m[2] != "":
		until = until.In(loc)
	case m[1] == "":
		until = until.Add(24*time.Hour - time.Second)
	}
	if allDay {
		return time.Date(until.Year(), until.Month(), until.Day(), 0, 0, 0, 0, time.UTC)
	}
	return time.Date(until.Year(), until.Month(), until.Day(), until.Hour(), until.Minute(), until.Second(), 0, loc)
}

func midnight(t time.Time) bool { return t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 }

// invitee reads an ORGANIZER or ATTENDEE. Its address is its mailto:, which
// answers go to, else the EMAIL parameter.
func invitee(p icalProp) Invitee {
	a := Invitee{Name: oneLine(strings.Trim(p.param("CN"), `"' `), 120), Status: InviteNeedsAction,
		Optional: strings.EqualFold(p.param("ROLE"), "OPT-PARTICIPANT") || strings.EqualFold(p.param("ROLE"), "NON-PARTICIPANT")}
	a.Email = inviteAddress(p)
	if c, _ := bareAddress(p.param("EMAIL")); strings.HasSuffix(strings.ToLower(a.Email), "@imip.me.com") {
		a.Contact = c
	}
	switch strings.ToUpper(p.param("CUTYPE")) {
	case "ROOM", "RESOURCE":
		a.Resource = true
	}
	switch s := strings.ToLower(p.param("PARTSTAT")); s {
	case InviteAccepted, InviteTentative, InviteDeclined, InviteDelegated:
		a.Status = s
	}
	if strings.EqualFold(a.Name, a.Email) {
		a.Name = ""
	}
	return a
}

func inviteAddress(p icalProp) string {
	v := strings.TrimSpace(p.value)
	if len(v) > 7 && strings.EqualFold(v[:7], "mailto:") {
		v, _, _ = strings.Cut(v[7:], "?")
		if u, err := url.PathUnescape(v); err == nil {
			v = u
		}
		if a, ok := bareAddress(v); ok {
			return a
		}
	}
	a, _ := bareAddress(p.param("EMAIL"))
	return a
}

var addressForm = regexp.MustCompile(`^[^\s<>()\[\],;:"\\@\x00-\x1f\x7f]{1,64}@[^\s<>()\[\],;:"\\@\x00-\x1f\x7f]{1,255}$`)

// bareAddress accepts one plain address and nothing around it: an answer is
// sent there.
func bareAddress(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if !addressForm.MatchString(s) || shownText(s) != s {
		return "", false
	}
	a, err := ParseAddress(s)
	return s, err == nil && a.Address == s
}

var ruleDayForm = regexp.MustCompile(`^([+-]?\d{1,2})?(SU|MO|TU|WE|TH|FR|SA)$`)

// parseRule reads an RRULE; nil for none, or one that repeats more often than
// daily or makes no sense.
func parseRule(s string) *InviteRule {
	if s == "" {
		return nil
	}
	r := &InviteRule{Interval: 1}
	ints := func(v string, limit int) []int {
		var out []int
		for x := range strings.SplitSeq(v, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(x))
			if err != nil || n == 0 || n > limit || n < -limit || len(out) == 62 {
				r.Partial = true
				continue
			}
			out = append(out, n)
		}
		return out
	}
	for part := range strings.SplitSeq(strings.ToUpper(s), ";") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch v = strings.TrimSpace(v); k {
		case "FREQ":
			r.Freq = strings.ToLower(v)
		case "INTERVAL":
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 1000 {
				r.Interval = n
			} else {
				r.Partial = true
			}
		case "COUNT":
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 100000 {
				r.Count = n
			} else {
				r.Partial = true
			}
		case "UNTIL":
			t, err := time.Parse("20060102", v[:min(len(v), 8)])
			if err == nil && len(v) > 8 {
				t, err = time.Parse("20060102T150405", strings.TrimSuffix(v, "Z"))
			}
			if err == nil && saneYear(t) {
				r.Until = t
			} else {
				r.Partial = true
			}
		case "BYDAY":
			for x := range strings.SplitSeq(v, ",") {
				m := ruleDayForm.FindStringSubmatch(strings.TrimSpace(x))
				if m == nil || len(r.Days) == 40 {
					r.Partial = true
					continue
				}
				week, _ := strconv.Atoi(m[1])
				r.Days = append(r.Days, InviteDay{Day: strings.Index("SUMOTUWETHFRSA", m[2]) / 2, Week: week})
			}
		case "BYMONTHDAY":
			r.MonthDays = ints(v, 31)
		case "BYMONTH":
			r.Months = ints(v, 12)
			if slices.ContainsFunc(r.Months, func(n int) bool { return n < 1 }) {
				r.Months, r.Partial = nil, true
			}
		case "BYSETPOS":
			r.SetPos = ints(v, 366)
		case "WKST", "":
		default:
			r.Partial = true
		}
	}
	switch r.Freq {
	case "daily", "weekly", "monthly", "yearly":
		return r
	}
	return nil
}

// linkFields are where the services write the link of their own meetings.
var linkFields = []string{"X-GOOGLE-CONFERENCE", "X-MICROSOFT-SKYPETEAMSMEETINGURL", "X-MICROSOFT-ONLINEMEETINGCONFLINK",
	"X-MICROSOFT-ONLINEMEETINGEXTERNALLINK", "URL", "LOCATION", "DESCRIPTION"}

// meetingHosts are the known meeting services, with their subdomains.
var meetingHosts = []string{"meet.google.com", "teams.microsoft.com", "teams.live.com", "teams.microsoft.us", "zoom.us", "zoom.com", "zoomgov.com", "webex.com",
	"whereby.com", "meet.jit.si", "gotomeeting.com", "meet.goto.com", "app.cal.com", "bluejeans.com", "facetime.apple.com", "visio.numerique.gouv.fr"}

var linkForm = regexp.MustCompile(`https://[^\s<>"'\\]+`)

// meetingLink is the link that joins the event: the one of a known service
// in its own field or in the text, else what the sender gives as CONFERENCE
// (RFC 7986).
func meetingLink(c *icalComp, e InviteEvent) string {
	for _, f := range linkFields {
		for _, l := range linkForm.FindAllString(c.text(f), 50) {
			if l = strings.TrimRight(l, ".,;:!?)]}*_"); MeetingHost(l) != "" && knownMeeting(MeetingHost(l)) {
				return l
			}
		}
	}
	for _, p := range c.props {
		if p.name == "CONFERENCE" {
			if l := strings.TrimSpace(p.value); linkForm.FindString(l) == l && MeetingHost(l) != "" {
				return l
			}
		}
	}
	return ""
}

func knownMeeting(host string) bool {
	return slices.ContainsFunc(meetingHosts, func(h string) bool { return host == h || strings.HasSuffix(host, "."+h) })
}

// MeetingHost is the host link goes to, as it is asked for (punycode); "" for
// a link that is not plain https, names a user or a port, or is too long: those
// only serve to look like another host.
func MeetingHost(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Hostname() == "" || len(link) > 2000 {
		return ""
	}
	return ASCIIHost(u.Hostname())
}

// InviteAnswer is what the user answers.
type InviteAnswer struct {
	Attendee string // the address that was invited, as the organizer wrote it
	Status   string // InviteAccepted, InviteTentative or InviteDeclined
	Note     string
	Stamp    time.Time
}

// Reply is the calendar part of the answer: an iTIP REPLY for the event of v.
// It has what the organizer's calendar matches it by, as the invitation wrote
// it: the UID, the sequence number, the date of the series and the time zone
// that date is in.
func (v *Invite) Reply(a InviteAnswer) []byte {
	e := v.Event.comp
	out := &icalComp{name: "VCALENDAR", props: []icalProp{{name: "PRODID", value: "-//Godwit//Godwit//EN"}, {name: "VERSION", value: "2.0"},
		{name: "CALSCALE", value: "GREGORIAN"}, {name: "METHOD", value: "REPLY"}}}
	ev := &icalComp{name: "VEVENT"}
	copied := map[string]bool{}
	take := func(names ...string) {
		for _, n := range names {
			if p, ok := e.prop(n); ok {
				ev.props = append(ev.props, p)
				if id := p.param("TZID"); id != "" && !copied[id] {
					copied[id] = true
					for _, c := range v.cal.subs {
						if c.name == "VTIMEZONE" && c.value("TZID") == id {
							out.subs = append(out.subs, c)
							break
						}
					}
				}
			}
		}
	}
	take("UID", "RECURRENCE-ID", "SEQUENCE")
	if _, ok := e.prop("SEQUENCE"); !ok {
		ev.props = append(ev.props, icalProp{name: "SEQUENCE", value: "0"})
	}
	ev.props = append(ev.props, icalProp{name: "DTSTAMP", value: a.Stamp.UTC().Format("20060102T150405Z")})
	take("DTSTART", "DTEND", "DURATION", "SUMMARY", "ORGANIZER")
	me := icalProp{name: "ATTENDEE", value: "mailto:" + a.Attendee, params: []icalParam{{"PARTSTAT", []string{strings.ToUpper(a.Status)}}}}
	for _, x := range slices.Concat(v.Event.Attendees, v.Event.Rest) {
		if x.Name != "" && strings.EqualFold(x.Email, a.Attendee) { // the name the organizer knows them by, no other
			me.params = append(me.params, icalParam{"CN", []string{x.Name}})
			break
		}
	}
	ev.props = append(ev.props, me)
	if a.Note != "" {
		ev.props = append(ev.props, icalProp{name: "COMMENT", value: icalEscape(a.Note)})
	}
	out.subs = append(out.subs, ev)
	return out.bytes()
}

// File is the calendar for a calendar app to open: as it was sent, without
// its alarms and attachments, which would make that app play, run or fetch
// what the sender chose. attendee's answer is status, when it is not "".
func (v *Invite) File(attendee, status string) []byte {
	out := &icalComp{name: v.cal.name, props: v.cal.props}
	for _, c := range v.cal.subs {
		if c.name == "VEVENT" {
			ev := &icalComp{name: c.name}
			for _, p := range c.props {
				switch {
				case p.name == "ATTACH" || p.name == "IMAGE" || p.name == "STRUCTURED-DATA":
					continue
				case p.name == "ATTENDEE" && status != "" && strings.EqualFold(inviteAddress(p), attendee):
					p.params = slices.DeleteFunc(slices.Clone(p.params), func(a icalParam) bool { return a.name == "PARTSTAT" || a.name == "RSVP" })
					p.params = append(p.params, icalParam{"PARTSTAT", []string{strings.ToUpper(status)}})
				}
				ev.props = append(ev.props, p)
			}
			c = ev // and no VALARM, which is all a VEVENT can hold
		} else if c.name != "VTIMEZONE" {
			continue
		}
		out.subs = append(out.subs, c)
	}
	return out.bytes()
}

func (c *icalComp) bytes() []byte {
	var b bytes.Buffer
	c.write(&b)
	return b.Bytes()
}
