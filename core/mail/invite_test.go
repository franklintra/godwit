package mail

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func zone(t testing.TB, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	require.NoError(t, err)
	return loc
}

// sample is a file of testdata/invites with the line endings of a mail.
func sample(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "invites", name))
	require.NoError(t, err)
	return bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n"))
}

func invite(t testing.TB, data []byte) *Invite {
	t.Helper()
	v, err := ParseInvite(data, zone(t, "Europe/Paris"))
	require.NoError(t, err)
	return v
}

// event is a calendar of one event with lines.
func event(lines ...string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:u@x.example\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
}

func utc(t time.Time) string { return t.UTC().Format("2006-01-02 15:04") }

func TestInviteGoogle(t *testing.T) {
	v := invite(t, sample(t, "google.ics"))
	e := v.Event
	assert.Equal(t, "REQUEST", v.Method)
	assert.Equal(t, "4kq0f2u8example@google.com", e.UID)
	assert.Equal(t, "Point maquette", e.Summary)
	assert.Equal(t, "12 rue des Lilas, 75020 Paris", e.Location)
	assert.Equal(t, "2027-01-14 13:00", utc(e.Start))
	assert.Equal(t, "2027-01-14 14:00", utc(e.End))
	assert.Equal(t, "Europe/Paris", e.Zone)
	assert.Equal(t, Invitee{Name: "Camille Moreau", Email: "camille@atelier.example"}, e.Organizer)
	assert.Equal(t, []Invitee{
		{Name: "Camille Moreau", Email: "camille@atelier.example", Status: InviteAccepted},
		{Email: "alice@demo.example", Status: InviteNeedsAction},
		{Name: "Bernard, Hugo", Email: "hugo@projet.example", Status: InviteTentative, Optional: true},
		{Name: "Salle bleue", Email: "c_salle@resource.calendar.google.com", Status: InviteAccepted, Resource: true},
	}, e.Attendees)
	assert.Equal(t, "https://meet.google.com/abc-defg-hij", e.Link)
	assert.True(t, strings.HasPrefix(e.Description, "Ordre du jour :\n- la maquette, version 2\n"), e.Description)
	assert.False(t, e.Cancelled || e.Repeats || e.AllDay || e.ZoneUnknown)

	v = invite(t, sample(t, "cancel.ics"))
	assert.Equal(t, "CANCEL", v.Method)
	assert.True(t, v.Event.Cancelled)
	assert.Equal(t, 1, v.Event.Sequence)
}

func TestInviteExchange(t *testing.T) {
	e := invite(t, sample(t, "exchange.ics")).Event
	assert.Equal(t, "Point d'équipe", e.Summary)
	assert.Equal(t, "2027-01-12 09:00", utc(e.Start), "Romance Standard Time is Paris")
	assert.Equal(t, "Europe/Paris", e.Zone)
	assert.Equal(t, 2, e.Sequence)
	assert.Equal(t, "teams.microsoft.com", MeetingHost(e.Link))
	assert.Equal(t, &InviteRule{Freq: "weekly", Interval: 2, Days: []InviteDay{{Day: 2}}, Until: time.Date(2027, 6, 29, 8, 0, 0, 0, time.UTC)}, e.Rule)

	// One moved date of the series, in a zone only its own VTIMEZONE explains.
	e = invite(t, sample(t, "exchange_date.ics")).Event
	assert.Equal(t, "2027-03-24 00:00", utc(e.Start), "summer time began on March 14")
	assert.Equal(t, "20270323T230000Z", e.Recurrence)
	assert.Empty(t, e.Zone)
	assert.False(t, e.ZoneUnknown)
	assert.Empty(t, e.Link)
}

func TestInviteApple(t *testing.T) {
	e := invite(t, sample(t, "apple.ics")).Event
	assert.True(t, e.AllDay)
	assert.Equal(t, time.Date(2027, 2, 13, 0, 0, 0, 0, time.UTC), e.Start)
	assert.Equal(t, time.Date(2027, 2, 16, 0, 0, 0, 0, time.UTC), e.End)
	assert.Equal(t, "Chalet des Cimes Route du Col, 74000 Annecy, France", e.Location, "one line")
	assert.Equal(t, "2_GEYTEMBXGAZDAMRREXAMPLE@imip.me.com", e.Organizer.Email, "answers go through Apple")
	assert.Equal(t, "jeanne@maison.example", e.Organizer.Contact)
	assert.Equal(t, "Jeanne Roux", e.Organizer.Name)
	assert.Empty(t, e.Attendees[1].Contact)
}

func TestInviteOthers(t *testing.T) {
	e := invite(t, sample(t, "calcom.ics")).Event
	assert.Equal(t, "2027-01-15 09:00", utc(e.End), "DURATION")
	assert.Equal(t, "us02web.zoom.us", MeetingHost(e.Link))
	assert.Equal(t, InviteAccepted, e.Attendees[0].Status)

	v := invite(t, sample(t, "airline.ics"))
	assert.Empty(t, v.Method)
	assert.Equal(t, "2027-02-20 09:15", utc(v.Event.Start))
	assert.Equal(t, "2027-02-20 17:40", utc(v.Event.End), "it lands in another zone")
	require.Len(t, v.Others, 1)
	assert.Equal(t, "Vol EX 1235 New York JFK - Paris CDG", v.Others[0].Summary)

	v = invite(t, sample(t, "reply.ics"))
	assert.Equal(t, "REPLY", v.Method)
	assert.Equal(t, InviteDeclined, v.Event.Attendees[0].Status)
	assert.Equal(t, "Désolé, je suis en congé.", v.Event.Comment)
	assert.Equal(t, "COUNTER", invite(t, sample(t, "counter.ics")).Method)
}

func TestInviteSeriesWithChangedDates(t *testing.T) {
	v := invite(t, []byte("BEGIN:VCALENDAR\nMETHOD:REQUEST\n"+
		"BEGIN:VEVENT\nUID:a\nRECURRENCE-ID:20270202T090000Z\nDTSTART:20270203T090000Z\nEND:VEVENT\n"+
		"BEGIN:VEVENT\nUID:a\nDTSTART:20270105T090000Z\nRRULE:FREQ=WEEKLY\nEND:VEVENT\nEND:VCALENDAR\n"))
	assert.Empty(t, v.Event.Recurrence, "the series, not its changed date")
	assert.True(t, v.Event.Repeats)
	assert.Empty(t, v.Others)
}

func TestInviteTimes(t *testing.T) {
	for _, c := range []struct{ name, start, rest, from, to, zone string }{
		{"no zone is the reader's", "DTSTART:20270114T140000", "", "2027-01-14 13:00", "2027-01-14 13:00", ""},
		{"utc", "DTSTART:20270114T140000Z", "DURATION:PT1H30M", "2027-01-14 14:00", "2027-01-14 15:30", ""},
		{"prefixed zone", "DTSTART;TZID=/freeassociation.sourceforge.net/America/New_York:20270714T140000", "", "2027-07-14 18:00", "2027-07-14 18:00", "America/New_York"},
		{"three part zone", "DTSTART;TZID=America/Argentina/Buenos_Aires:20270714T140000", "", "2027-07-14 17:00", "2027-07-14 17:00", "America/Argentina/Buenos_Aires"},
		{"quoted windows zone", `DTSTART;TZID="Tokyo Standard Time":20270714T140000`, "", "2027-07-14 05:00", "2027-07-14 05:00", "Asia/Tokyo"},
		{"days keep the hour", "DTSTART;TZID=Europe/Paris:20270327T120000", "DURATION:P1D", "2027-03-27 11:00", "2027-03-28 10:00", "Europe/Paris"},
		{"end before start", "DTSTART:20270114T140000Z", "DTEND:20270114T130000Z", "2027-01-14 14:00", "2027-01-14 14:00", ""},
		{"negative duration", "DTSTART:20270114T140000Z", "DURATION:-PT1H", "2027-01-14 14:00", "2027-01-14 14:00", ""},
		{"a date lasts a day", "DTSTART;VALUE=DATE:20270114", "", "2027-01-14 00:00", "2027-01-15 00:00", ""},
		{"two weeks", "DTSTART;VALUE=DATE:20270114", "DURATION:P2W", "2027-01-14 00:00", "2027-01-28 00:00", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := invite(t, event(c.start, c.rest)).Event
			assert.Equal(t, c.from, utc(e.Start))
			assert.Equal(t, c.to, utc(e.End))
			assert.Equal(t, c.zone, e.Zone)
			assert.False(t, e.ZoneUnknown)
		})
	}
	e := invite(t, event("DTSTART;TZID=Ma zone:20270114T140000")).Event
	assert.True(t, e.ZoneUnknown, "the card says that the time is a guess")
	assert.Equal(t, "2027-01-14 13:00", utc(e.Start))
	e = invite(t, event("X-MICROSOFT-CDO-ALLDAYEVENT:TRUE", "DTSTART;TZID=Romance Standard Time:20270114T000000", "DTEND;TZID=Romance Standard Time:20270115T000000")).Event
	assert.True(t, e.AllDay)
	assert.Equal(t, time.Date(2027, 1, 14, 0, 0, 0, 0, time.UTC), e.Start)
}

func TestInviteVTimezone(t *testing.T) {
	cal, err := parseICal(sample(t, "exchange_date.ics"))
	require.NoError(t, err)
	z := cal.subs[0]
	for at, want := range map[string]int{"20270313T120000": -5, "20270314T030000": -4, "20270701T000000": -4, "20271107T120000": -5, "20270101T000000": -5} {
		d, _ := time.Parse("20060102T150405", at)
		off, ok := zoneOffset(z, d)
		assert.True(t, ok)
		assert.Equal(t, want*3600, off, at)
	}
}

func TestInviteCharsets(t *testing.T) {
	plain := string(event("SUMMARY:Réunion d'été", "DTSTART:20270114T140000Z"))
	u := []byte{0xFF, 0xFE}
	for _, c := range utf16.Encode([]rune(plain)) {
		u = append(u, byte(c), byte(c>>8))
	}
	latin := bytes.ReplaceAll([]byte(plain), []byte("é"), []byte{0xE9})
	cut := strings.Replace(plain, "é", "\xC3\r\n \xA9", 1) // folded inside the character
	for name, data := range map[string][]byte{"utf-8": []byte(plain), "bom": []byte("\uFEFF" + plain), "utf-16": u, "latin1": latin, "folded": []byte(cut),
		"lf": []byte(strings.ReplaceAll(plain, "\r\n", "\n")), "cr": []byte(strings.ReplaceAll(plain, "\r\n", "\r"))} {
		assert.Equal(t, "Réunion d'été", invite(t, data).Event.Summary, name)
	}
}

// What a stranger writes is shown as text, and answers go to plain addresses only.
func TestInviteHostile(t *testing.T) {
	e := invite(t, event("DTSTART:20270114T140000Z", "SUMMARY:<b>gras</b>\u202e\\nfin\u0007", "ORGANIZER:mailto:a@b.example%0D%0ABcc:x@y.example",
		"ATTENDEE:mailto:x@y.example\\,z@y.example", "ATTENDEE:mailto:ok@y.example?cc=z@y.example", "ATTENDEE:mailto:OK@y.example", "ATTENDEE:urn:uuid:1",
		"LOCATION:https://meet.google.com@evil.example/x https://meet.google.com.evil.example/y https://evil.example/?u=https://zoom.us/j/1 http://zoom.us/j/2 https://zoom.us:8443/j/3")).Event
	assert.Equal(t, "<b>gras</b> fin", e.Summary)
	assert.Empty(t, e.Organizer.Email)
	assert.Equal(t, []Invitee{{Email: "ok@y.example", Status: InviteNeedsAction}}, e.Attendees)
	assert.Empty(t, e.Link)

	assert.Equal(t, "https://meet.example/x", invite(t, event("DTSTART:20270114T140000Z", "CONFERENCE;VALUE=URI:https://meet.example/x")).Event.Link)
	for _, l := range []string{"javascript:alert(1)", "https://a@b.example/", "https://", "http://x.example", "https://x.example/" + strings.Repeat("a", 3000)} {
		assert.Empty(t, MeetingHost(l), l)
	}

	for name, data := range map[string]string{
		"empty": "", "text": "Bonjour", "no event": "BEGIN:VCALENDAR\nEND:VCALENDAR", "cut": "BEGIN:VCALENDAR\nBEGIN:VEVENT\nDTSTART:20270114T140000Z\n",
		"crossed":  "BEGIN:VCALENDAR\nBEGIN:VEVENT\nDTSTART:20270114T140000Z\nEND:VCALENDAR\nEND:VEVENT",
		"no start": string(event("SUMMARY:x")), "bad start": string(event("DTSTART:20271314T140000Z")), "year 0": string(event("DTSTART:00000101T000000Z")),
		"deep": "BEGIN:VCALENDAR\n" + strings.Repeat("BEGIN:VEVENT\n", 100), "big": string(event("SUMMARY:" + strings.Repeat("a", MaxInviteBytes))),
		"many": string(event(strings.Repeat("X-A:b\r\n", maxICalProps))),
	} {
		_, err := ParseInvite([]byte(data), time.UTC)
		assert.ErrorIs(t, err, ErrNotCalendar, name)
	}

	people := make([]string, 0, 1000)
	for i := range 1000 {
		people = append(people, "ATTENDEE:mailto:p"+strings.Repeat("x", i%40)+string(rune('a'+i%26))+strings.Repeat("y", i/40)+"@x.example")
	}
	e = invite(t, event(append(people, "DTSTART:20270114T140000Z")...)).Event
	assert.Len(t, e.Attendees, maxInvitePeople)
	assert.NotEmpty(t, e.Rest)
}

func TestInviteRules(t *testing.T) {
	assert.Nil(t, parseRule("FREQ=SECONDLY"))
	assert.Nil(t, parseRule("INTERVAL=2"))
	assert.Equal(t, &InviteRule{Freq: "monthly", Interval: 1, Days: []InviteDay{{5, -1}}, Count: 6}, parseRule("FREQ=MONTHLY;BYDAY=-1FR;COUNT=6"))
	assert.Equal(t, &InviteRule{Freq: "yearly", Interval: 1, MonthDays: []int{14}, Months: []int{7}}, parseRule("FREQ=YEARLY;BYMONTHDAY=14;BYMONTH=7"))
	assert.True(t, parseRule("FREQ=DAILY;BYHOUR=9,15").Partial)
	assert.True(t, parseRule("FREQ=DAILY;INTERVAL=0").Partial)
}

// The last day of a series is the one the sender means, however UNTIL is written.
func TestInviteUntil(t *testing.T) {
	const ny, paris, date = "DTSTART;TZID=America/New_York:20270105T090000", "DTSTART;TZID=Europe/Paris:20270105T230000", "DTSTART;VALUE=DATE:20270105"
	for _, c := range []struct{ name, start, until, last string }{
		{"utc", ny, "20270629T130000Z", "2027-06-29 09:00"},
		{"a day", ny, "20270629", "2027-06-29 23:59"},
		{"a day, east", paris, "20270629", "2027-06-29 23:59"},
		{"the sender's clock", paris, "20270629T230000", "2027-06-29 23:00"},
		{"days", date, "20270629", "2027-06-29 00:00"},
		{"days from midnight to midnight", "X-MICROSOFT-CDO-ALLDAYEVENT:TRUE\r\nDTSTART;TZID=Romance Standard Time:20270105T000000\r\nDTEND;TZID=Romance Standard Time:20270106T000000",
			"20270628T220000Z", "2027-06-29 00:00"},
	} {
		e := invite(t, event(c.start, "RRULE:FREQ=WEEKLY;UNTIL="+c.until)).Event
		assert.Equal(t, c.last, e.Rule.Until.In(e.Start.Location()).Format("2006-01-02 15:04"), c.name)
	}
}

func lines(b []byte) []string { return unfold(b) }

func TestInviteReply(t *testing.T) {
	at := time.Date(2027, 1, 5, 9, 30, 0, 0, zone(t, "Europe/Paris"))
	b := invite(t, sample(t, "google.ics")).Reply(InviteAnswer{Attendee: "alice@demo.example", Status: InviteAccepted, Note: "Avec plaisir, à jeudi ;\nAlice", Stamp: at})
	s := string(b)
	assert.NotContains(t, strings.ReplaceAll(s, "\r\n", ""), "\n")
	for l := range strings.SplitSeq(s, "\r\n") {
		assert.LessOrEqual(t, len(l), 75, l)
	}
	got := lines(b)
	assert.Equal(t, []string{"BEGIN:VCALENDAR", "PRODID:-//Godwit//Godwit//EN", "VERSION:2.0", "CALSCALE:GREGORIAN", "METHOD:REPLY", "BEGIN:VTIMEZONE", "TZID:Europe/Paris"}, got[:7])
	assert.Equal(t, []string{"BEGIN:VEVENT", "UID:4kq0f2u8example@google.com", "SEQUENCE:0", "DTSTAMP:20270105T083000Z",
		"DTSTART;TZID=Europe/Paris:20270114T140000", "DTEND;TZID=Europe/Paris:20270114T150000", "SUMMARY:Point maquette",
		`ORGANIZER;CN="Camille Moreau":mailto:camille@atelier.example`, "ATTENDEE;PARTSTAT=ACCEPTED:mailto:alice@demo.example",
		`COMMENT:Avec plaisir\, à jeudi \;\nAlice`, "END:VEVENT", "END:VCALENDAR"}, got[len(got)-12:])
	assert.Equal(t, 1, strings.Count(s, "ATTENDEE"), "nobody else's answer")
	assert.NotContains(t, s, "VALARM")

	// A changed date of a series is matched by the date it had, in its zone.
	b = invite(t, sample(t, "exchange_date.ics")).Reply(InviteAnswer{Attendee: "alice@travail.example", Status: InviteDeclined, Stamp: at})
	assert.Contains(t, lines(b), `RECURRENCE-ID;TZID="tzone://Microsoft/Custom":20270323T190000`)
	assert.Contains(t, lines(b), "TZID:tzone://Microsoft/Custom")
	assert.Contains(t, lines(b), "SEQUENCE:3")
	assert.Contains(t, lines(b), "ATTENDEE;PARTSTAT=DECLINED;CN=\"Alice Martin\":mailto:alice@travail.example")
	back := invite(t, b)
	assert.Equal(t, "20270323T230000Z", back.Event.Recurrence)

	// A note cannot add a line of its own.
	b = invite(t, sample(t, "google.ics")).Reply(InviteAnswer{Attendee: "alice@demo.example", Status: InviteAccepted, Note: "x\r\nATTENDEE:mailto:z@z.example", Stamp: at})
	assert.Len(t, invite(t, b).Event.Attendees, 1)
}

func TestInviteFile(t *testing.T) {
	b := invite(t, sample(t, "apple.ics")).File("alice@demo.example", InviteTentative)
	s := string(b)
	assert.NotContains(t, s, "VALARM")
	assert.NotContains(t, s, "ATTACH")
	assert.NotContains(t, s, "plan.pdf")
	v := invite(t, b)
	assert.Equal(t, "REQUEST", v.Method)
	assert.Equal(t, InviteTentative, v.Event.Attendees[1].Status)
	assert.Equal(t, InviteAccepted, v.Event.Attendees[0].Status)
	assert.Equal(t, InviteNeedsAction, invite(t, invite(t, sample(t, "apple.ics")).File("", "")).Event.Attendees[1].Status)
	assert.Len(t, invite(t, invite(t, sample(t, "airline.ics")).File("", "")).Others, 1)
}

func FuzzParseInvite(f *testing.F) {
	names, _ := filepath.Glob("testdata/invites/*.ics")
	for _, n := range names {
		b, _ := os.ReadFile(n)
		f.Add(b)
	}
	f.Add(event("DTSTART:20270114T140000", "RRULE:FREQ=YEARLY;BYMONTH=1;BYDAY=5MO"))
	f.Fuzz(func(t *testing.T, data []byte) {
		v, err := ParseInvite(data, time.UTC)
		if err != nil {
			return
		}
		e := v.Event
		if e.End.Before(e.Start) {
			t.Fatalf("ends before it starts: %v %v", e.Start, e.End)
		}
		for _, out := range [][]byte{v.File("a@b.example", InviteAccepted), v.Reply(InviteAnswer{Attendee: "a@b.example", Status: InviteAccepted, Note: string(data[:min(len(data), 50)]), Stamp: time.Unix(1800000000, 0)})} {
			if len(out) > MaxInviteBytes {
				return // folding made it longer
			}
			w, err := ParseInvite(out, time.UTC)
			if err != nil {
				t.Fatalf("what it writes is not readable: %v\n%q", err, out)
			}
			if !w.Event.Start.Equal(e.Start) {
				t.Fatalf("start %v became %v\n%q", e.Start, w.Event.Start, out)
			}
		}
	})
}

// The costliest calendars that fit in the limits are still read at once.
func TestInviteIsQuick(t *testing.T) {
	fill := func(s string) string { return strings.Repeat(s, (MaxInviteBytes-20000)/len(s)) }
	zone := "BEGIN:VTIMEZONE\nTZID:z\nBEGIN:STANDARD\nDTSTART:19700101T000000\nTZOFFSETTO:+0100\nTZOFFSETFROM:+0200\n%\nEND:STANDARD\nEND:VTIMEZONE\n"
	events := strings.Repeat("BEGIN:VEVENT\nUID:u\nDTSTART;TZID=z:20270114T140000\nDTEND;TZID=z:20270114T150000\nEND:VEVENT\n", 200)
	for name, body := range map[string]string{
		"dates":   strings.Replace(zone, "%", fill("RDATE:"+strings.Repeat("19800101T000000,", 4000)+"\n"), 1) + events,
		"links":   "BEGIN:VEVENT\nDTSTART:20270114T140000Z\n" + fill("DESCRIPTION:"+strings.Repeat("https://a ", 6000)+"\n") + "END:VEVENT\n",
		"folds":   "BEGIN:VEVENT\nDTSTART:20270114T140000Z\nSUMMARY:x\n" + fill(" a\n") + "END:VEVENT\n",
		"escapes": "BEGIN:VEVENT\nDTSTART:20270114T140000Z\nDESCRIPTION:" + strings.Repeat(`\n`, 30000) + "\nEND:VEVENT\n",
		"zones":   strings.Repeat("BEGIN:VEVENT\nUID:u\nDTSTART;TZID="+strings.Repeat("a/", 9000)+"b:20270114T140000\nEND:VEVENT\n", 50),
	} {
		start := time.Now()
		_, err := ParseInvite([]byte("BEGIN:VCALENDAR\n"+body+"END:VCALENDAR\n"), time.UTC)
		assert.NoError(t, err, name)
		assert.Less(t, time.Since(start), 2*time.Second, name)
		t.Log(name, time.Since(start))
	}
}
