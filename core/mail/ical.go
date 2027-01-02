package mail

// A small, strict reader and writer of iCalendar (RFC 5545), for the
// invitations mail carries (invite.go). Anyone can send one, so everything
// read here has a limit, and nothing in it is ever fetched.

import (
	"bytes"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/emersion/go-message/charset"
)

// MaxInviteBytes is the largest calendar part read.
const MaxInviteBytes = 1 << 20

const (
	maxICalProps = 20000    // in the whole calendar
	maxICalLine  = 64 << 10 // unfolded; a longer property is left out
	maxICalDepth = 4        // VCALENDAR, VEVENT, VALARM and one to spare
)

// ErrNotCalendar is a part that is not a readable iCalendar object.
var ErrNotCalendar = errors.New("not a readable calendar")

type icalParam struct {
	name   string // upper case
	values []string
}

// icalProp is a content line. value is as written, escapes included.
type icalProp struct {
	name   string // upper case
	params []icalParam
	value  string
}

type icalComp struct {
	name  string // upper case
	props []icalProp
	subs  []*icalComp
}

// param is the first value of the parameter name, "" for none.
func (p icalProp) param(name string) string {
	for _, a := range p.params {
		if a.name == name && len(a.values) > 0 {
			return a.values[0]
		}
	}
	return ""
}

// prop is the component's first property name; ok is false for none.
func (c *icalComp) prop(name string) (icalProp, bool) {
	for _, p := range c.props {
		if p.name == name {
			return p, true
		}
	}
	return icalProp{}, false
}

func (c *icalComp) value(name string) string {
	p, _ := c.prop(name)
	return strings.TrimSpace(p.value)
}

func (c *icalComp) text(name string) string {
	p, _ := c.prop(name)
	return icalText(p.value)
}

// parseICal reads the first VCALENDAR of data. Its components must nest and
// end as they should, so a file cut short is refused; a line that is no
// property is left out.
func parseICal(data []byte) (*icalComp, error) {
	if len(data) > MaxInviteBytes {
		return nil, ErrNotCalendar
	}
	var stack []*icalComp
	props := 0
	for _, line := range unfold(data) {
		p, ok := parseICalLine(line)
		if !ok {
			continue
		}
		if props++; props > maxICalProps {
			return nil, ErrNotCalendar
		}
		name := strings.ToUpper(strings.TrimSpace(p.value))
		switch {
		case p.name == "BEGIN":
			if len(stack) == maxICalDepth || len(stack) == 0 && name != "VCALENDAR" || !icalName.MatchString(name) {
				return nil, ErrNotCalendar
			}
			c := &icalComp{name: name}
			if len(stack) > 0 {
				top := stack[len(stack)-1]
				top.subs = append(top.subs, c)
			}
			stack = append(stack, c)
		case p.name == "END":
			if len(stack) == 0 || stack[len(stack)-1].name != name {
				return nil, ErrNotCalendar
			}
			if len(stack) == 1 {
				return stack[0], nil
			}
			stack = stack[:len(stack)-1]
		case len(stack) > 0:
			top := stack[len(stack)-1]
			top.props = append(top.props, p)
		}
	}
	return nil, ErrNotCalendar
}

// unfold is data's content lines. Folding cuts anywhere, in a character
// too, so lines are joined as bytes and only then read as text.
func unfold(data []byte) []string {
	switch {
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}), bytes.HasPrefix(data, []byte{0xFF, 0xFE}):
		data = fromUTF16(data)
	}
	data = bytes.TrimPrefix(data, []byte("\uFEFF"))
	if !bytes.Contains(data, []byte("\n")) {
		data = bytes.ReplaceAll(data, []byte("\r"), []byte("\n"))
	}
	var out []string
	var cur []byte
	flush := func() {
		if len(cur) > 0 && len(cur) <= maxICalLine {
			out = append(out, dropControls(icalUTF8(cur))) // so that what is written again reads the same
		}
		cur = nil
	}
	for l := range bytes.SplitSeq(data, []byte("\n")) {
		l = bytes.TrimRight(l, "\r")
		if len(l) > 0 && (l[0] == ' ' || l[0] == '\t') {
			if len(cur) <= maxICalLine { // past it the line goes anyway
				cur = append(cur, l[1:]...)
			}
			continue
		}
		flush()
		cur = append(cur, l...)
	}
	flush()
	return out
}

func fromUTF16(data []byte) []byte {
	big := data[0] == 0xFE
	u := make([]uint16, 0, len(data)/2)
	for i := 2; i+1 < len(data); i += 2 {
		a, b := uint16(data[i]), uint16(data[i+1])
		if !big {
			a, b = b, a
		}
		u = append(u, a<<8|b)
	}
	return []byte(string(utf16.Decode(u)))
}

// icalUTF8 is a line in UTF-8, the charset of iCalendar. One that is not is
// taken for Windows-1252: a server that drops the part's charset (DavMail)
// leaves nothing else to go by.
func icalUTF8(line []byte) string {
	if utf8.Valid(line) {
		return string(line)
	}
	if r, err := charset.Reader("windows-1252", bytes.NewReader(line)); err == nil {
		var b bytes.Buffer
		if _, err := b.ReadFrom(r); err == nil && utf8.Valid(b.Bytes()) {
			return b.String()
		}
	}
	return string(bytes.ToValidUTF8(line, []byte("\uFFFD")))
}

var icalName = regexp.MustCompile(`^[A-Z0-9-]{1,64}$`)

// parseICalLine reads NAME;PARAM=value,"quoted value":value.
func parseICalLine(l string) (icalProp, bool) {
	end := strings.IndexAny(l, ";:")
	if end < 0 {
		return icalProp{}, false
	}
	p := icalProp{name: strings.ToUpper(strings.TrimSpace(l[:end]))}
	if !icalName.MatchString(p.name) {
		return icalProp{}, false
	}
	rest := l[end:]
	for strings.HasPrefix(rest, ";") {
		name, after, ok := strings.Cut(rest[1:], "=")
		a := icalParam{name: strings.ToUpper(strings.TrimSpace(name))}
		if !ok || !icalName.MatchString(a.name) || len(p.params) == 32 {
			return icalProp{}, false
		}
		rest = after
		for {
			var v string
			if strings.HasPrefix(rest, `"`) {
				q := strings.IndexByte(rest[1:], '"')
				if q < 0 {
					return icalProp{}, false
				}
				v, rest = rest[1:1+q], rest[2+q:]
			} else {
				n := strings.IndexAny(rest, ",;:")
				if n < 0 {
					return icalProp{}, false
				}
				v, rest = rest[:n], rest[n:]
			}
			if len(a.values) < 32 {
				a.values = append(a.values, paramEscapes.Replace(v))
			}
			if !strings.HasPrefix(rest, ",") {
				break
			}
			rest = rest[1:]
		}
		p.params = append(p.params, a)
	}
	if !strings.HasPrefix(rest, ":") {
		return icalProp{}, false
	}
	p.value = rest[1:]
	// Some write TZID=tzone://Microsoft/Custom without the quotes its colon needs.
	if n := len(p.params) - 1; n >= 0 && p.params[n].name == "TZID" && len(p.params[n].values) == 1 {
		if m := colonInZone.FindStringSubmatch(p.value); m != nil {
			p.params[n].values[0] += ":" + m[1]
			p.value = m[2]
		}
	}
	return p, true
}

var colonInZone = regexp.MustCompile(`^(.*):(\d{8}(?:T\d{6}Z?)?)$`)

var paramEscapes = strings.NewReplacer("^n", "\n", "^^", "^", "^'", `"`) // RFC 6868

// icalText undoes TEXT's escapes.
func icalText(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n', 'N':
			b.WriteByte('\n')
		case '\\', ';', ',', ':', '"': // the last two need no escape, and some senders give them one
			b.WriteByte(s[i])
		default:
			b.WriteByte('\\')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

var textEscapes = strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", `\n`)

func icalEscape(s string) string { return textEscapes.Replace(s) }

// oneLine is text to show on one line: no character that shows nothing or
// turns the text around, spaces collapsed, at most n characters.
func oneLine(s string, n int) string {
	return cutRunes(strings.Join(strings.Fields(shownText(s)), " "), n)
}

// shownText is text without control and invisible characters, lines kept.
func shownText(s string) string {
	return StripInvisible(strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ReplaceAll(s, "\r\n", "\n")))
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n-1])) + "…"
}

// write appends the component, its lines folded at 75 bytes and ended by
// CRLF as RFC 5545 asks.
func (c *icalComp) write(b *bytes.Buffer) {
	writeICalLine(b, "BEGIN:"+c.name)
	for _, p := range c.props {
		writeICalLine(b, p.String())
	}
	for _, s := range c.subs {
		s.write(b)
	}
	writeICalLine(b, "END:"+c.name)
}

func (p icalProp) String() string {
	var b strings.Builder
	b.WriteString(p.name)
	for _, a := range p.params {
		b.WriteString(";" + a.name + "=")
		for i, v := range a.values {
			if i > 0 {
				b.WriteByte(',')
			}
			v = strings.NewReplacer("^", "^^", `"`, "^'", "\r", "", "\n", "^n").Replace(v)
			if strings.ContainsAny(v, ",;:^ ") {
				v = `"` + v + `"`
			}
			b.WriteString(v)
		}
	}
	return b.String() + ":" + p.value
}

func dropControls(l string) string {
	return strings.Map(func(r rune) rune {
		if r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, l)
}

func writeICalLine(b *bytes.Buffer, l string) {
	l = dropControls(l)                        // a value never starts a line of its own
	for room := 75; len(l) > room; room = 74 { // the space that folds counts too
		cut := room
		for cut > 1 && !utf8.RuneStart(l[cut]) {
			cut--
		}
		b.WriteString(l[:cut] + "\r\n ")
		l = l[cut:]
	}
	b.WriteString(l + "\r\n")
}

// icalZones reads the times of a calendar. loc is the reader's own zone, for
// a time that names none.
type icalZones struct {
	loc   *time.Location
	comps map[string]*icalComp // VTIMEZONE by TZID
	known map[string]icalZone
}

// icalZone is what a TZID stands for: a zone of the system (loc), else the
// rules the calendar gives for it (comp), else unknown, read as local time.
type icalZone struct {
	loc  *time.Location
	comp *icalComp
}

func zonesOf(cal *icalComp, loc *time.Location) *icalZones {
	z := &icalZones{loc: loc, comps: map[string]*icalComp{}, known: map[string]icalZone{}}
	for _, c := range cal.subs {
		if id := c.value("TZID"); c.name == "VTIMEZONE" && id != "" && z.comps[id] == nil {
			z.comps[id] = c
		}
	}
	return z
}

var ianaName = regexp.MustCompile(`(?:^|/)([A-Za-z_+-]+(?:/[A-Za-z0-9_+-]+){1,2})$`)

func (z *icalZones) zone(tzid string) icalZone {
	if v, ok := z.known[tzid]; ok {
		return v
	}
	v := icalZone{comp: z.comps[tzid]}
	names := []string{tzid}
	if v.comp != nil {
		names = append(names, v.comp.value("X-LIC-LOCATION"))
	}
	for _, n := range names {
		if v.loc = systemZone(n); v.loc != nil {
			break
		}
	}
	z.known[tzid] = v
	return v
}

// systemZone is the zone n names: an IANA name, alone or after the prefix of
// the program that wrote it ("/freeassociation.sourceforge.net/Europe/Paris"),
// or a Windows one.
func systemZone(n string) *time.Location {
	n = strings.Trim(strings.TrimSpace(n), `"`)
	if w := windowsZones[strings.ToLower(n)]; w != "" {
		n = w
	}
	switch strings.ToUpper(n) {
	case "UTC", "GMT", "Z", "ETC/UTC", "ETC/GMT":
		return time.UTC
	}
	for len(n) < 200 {
		m := ianaName.FindStringSubmatch(n)
		if m == nil {
			return nil
		}
		if loc, err := time.LoadLocation(m[1]); err == nil {
			return loc
		}
		// Its last three parts are not a zone ("sourceforge.net/Europe/Paris"): two may be.
		_, rest, ok := strings.Cut(m[1], "/")
		if !ok || !strings.Contains(rest, "/") {
			return nil
		}
		n = rest
	}
	return nil
}

// icalTime is a DATE or DATE-TIME as read.
type icalTime struct {
	t      time.Time // a DATE is midnight UTC
	isDate bool
	tzid   string
	// unknown: tzid names no zone anybody here knows, so t is a guess.
	unknown bool
}

// time reads a DATE or DATE-TIME property.
func (z *icalZones) time(p icalProp) (icalTime, bool) {
	v := strings.ToUpper(strings.TrimSpace(p.value))
	if len(v) == 8 {
		t, err := time.Parse("20060102", v)
		return icalTime{t: t, isDate: true}, err == nil && saneYear(t)
	}
	if u, ok := strings.CutSuffix(v, "Z"); ok {
		t, err := time.Parse("20060102T150405", u)
		return icalTime{t: t, tzid: "UTC"}, err == nil && saneYear(t)
	}
	t, err := time.Parse("20060102T150405", v)
	if err != nil || !saneYear(t) {
		return icalTime{}, false
	}
	out := icalTime{tzid: strings.TrimSpace(p.param("TZID"))}
	in := func(loc *time.Location) time.Time {
		return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, loc)
	}
	if out.tzid == "" {
		out.t = in(z.loc)
		return out, true
	}
	switch zone := z.zone(out.tzid); {
	case zone.loc != nil:
		out.t = in(zone.loc)
	case zone.comp != nil:
		off, ok := zoneOffset(zone.comp, t)
		if !ok {
			out.t, out.unknown = in(z.loc), true
			break
		}
		out.t = in(time.FixedZone("", off))
	default:
		out.t, out.unknown = in(z.loc), true
	}
	return out, true
}

func saneYear(t time.Time) bool { return t.Year() >= 1900 && t.Year() < 3000 }

// zoneOffset is how far VTIMEZONE c is from UTC, in seconds, at the local
// time t: what its rule that began last says.
func zoneOffset(c *icalComp, t time.Time) (int, bool) {
	var last, first time.Time
	off, before, found := 0, 0, false
	for _, o := range c.subs[:min(len(c.subs), 200)] {
		to, ok := utcOffset(o.value("TZOFFSETTO"))
		start, err := time.Parse("20060102T150405", o.value("DTSTART"))
		if !ok || err != nil || o.name != "STANDARD" && o.name != "DAYLIGHT" {
			continue
		}
		if first.IsZero() || start.Before(first) {
			first = start
			if before, ok = utcOffset(o.value("TZOFFSETFROM")); !ok {
				before = to
			}
		}
		if on := onset(o, start, t); !on.IsZero() && (!found || on.After(last)) {
			last, off, found = on, to, true
		}
	}
	if !found {
		return before, !first.IsZero()
	}
	return off, true
}

// onset is when observance o last began at or before t, all in local time;
// zero when it had not yet.
func onset(o *icalComp, start, t time.Time) time.Time {
	var last time.Time
	add := func(on time.Time) {
		if !on.Before(start) && !on.After(t) && on.After(last) {
			last = on
		}
	}
	add(start)
	dates := 0
	for _, p := range o.props {
		if p.name == "RDATE" {
			for v := range strings.SplitSeq(p.value, ",") {
				if dates++; dates > 200 {
					break
				}
				if on, err := time.Parse("20060102T150405", strings.TrimSpace(v)); err == nil {
					add(on)
				}
			}
		}
	}
	r := parseRule(o.value("RRULE"))
	if r == nil || r.Freq != "yearly" || len(r.Months) != 1 {
		return last
	}
	for y := t.Year() - 1; y <= t.Year(); y++ {
		on, ok := ruleDay(r, y, start.Day())
		if !ok {
			continue
		}
		on = on.Add(start.Sub(time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)))
		if r.Until.IsZero() || !on.After(r.Until.AddDate(0, 0, 1)) { // UNTIL is in UTC: a day covers any zone
			add(on)
		}
	}
	return last
}

// ruleDay is the day in year y that a yearly rule of one month names: its nth
// weekday, the first such weekday among its days of the month, or a day.
func ruleDay(r *InviteRule, y, day int) (time.Time, bool) {
	first := time.Date(y, time.Month(r.Months[0]), 1, 0, 0, 0, 0, time.UTC)
	end := first.AddDate(0, 1, -1).Day()
	if len(r.Days) == 0 {
		if len(r.MonthDays) == 1 && r.MonthDays[0] > 0 {
			day = r.MonthDays[0]
		}
		return first.AddDate(0, 0, day-1), day <= end
	}
	d := r.Days[0]
	var hits []int
	for n := 1; n <= end; n++ {
		if int(first.AddDate(0, 0, n-1).Weekday()) == d.Day && (len(r.MonthDays) == 0 || slices.Contains(r.MonthDays, n)) {
			hits = append(hits, n)
		}
	}
	i := 0
	switch {
	case d.Week > 0:
		i = d.Week - 1
	case d.Week < 0:
		i = len(hits) + d.Week
	}
	if i < 0 || i >= len(hits) {
		return time.Time{}, false
	}
	return first.AddDate(0, 0, hits[i]-1), true
}

var offsetForm = regexp.MustCompile(`^([+-])([01]\d)([0-5]\d)([0-5]\d)?$`)

func utcOffset(s string) (int, bool) {
	m := offsetForm.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	n := func(s string) int { v, _ := strconv.Atoi(s); return v }
	v := n(m[2])*3600 + n(m[3])*60 + n(m[4])
	if m[1] == "-" {
		v = -v
	}
	return v, true
}

var durationForm = regexp.MustCompile(`^\+?P(?:(\d{1,4})W|(?:(\d{1,5})D)?(?:T(?:(\d{1,5})H)?(?:(\d{1,6})M)?(?:(\d{1,7})S)?)?)$`)

// addDuration is t after a DURATION: days keep the clock's hour over a change
// of summer time. A negative one, or none, is not ok.
func addDuration(t time.Time, s string) (time.Time, bool) {
	m := durationForm.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(s)))
	if m == nil || strings.Join(m[1:], "") == "" {
		return t, false
	}
	n := func(i int) int { v, _ := strconv.Atoi(m[i]); return v }
	return t.AddDate(0, 0, 7*n(1)+n(2)).Add(time.Duration(n(3))*time.Hour + time.Duration(n(4))*time.Minute + time.Duration(n(5))*time.Second), true
}
