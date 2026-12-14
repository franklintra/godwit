package kit

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/i18n"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// DateTimeOpts are a DateTimePicker's: Min, the first day that can be
// chosen (zero for any); the accessible names of the calendar (Date), the
// clock (Time) and the calendar's month buttons; and, for a time that may be
// left out, Untimed with AnyTime, the label of the switch that leaves it out.
// Locale is the interface language the month, the weekdays and the readout
// are written in, "" for the window's (Context.Locale); the first day of the
// week stays the region's.
type DateTimeOpts struct {
	Min                              time.Time
	Date, Time, PrevMonth, NextMonth string
	Untimed                          *ui.Signal[bool]
	AnyTime                          string
	Locale                           string
}

// locale is o's Locale, or the window's.
func (o DateTimeOpts) locale() string {
	c := ui.Current()
	if o.Locale != "" {
		return o.Locale
	}
	return c.Locale()
}

// DateTimePicker chooses at: a month's calendar beside a clock, the time
// typed in a field over a face whose hands both drag. A day is a large
// button (SizeLg) and the calendar seven of them wide, the face six tall;
// too narrow for both, the face goes under.
func DateTimePicker(at *ui.Signal[time.Time], o DateTimeOpts) ui.Element {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	return ui.Row().Style(mygostyle.Wrap(true), mygostyle.Align(mygostyle.Start), mygostyle.Gap(th.Space(4))).Children(func() {
		calendar(at, o)
		clockFace(at, o)
	})
}

// DateTimeDialogOpts are a DateTimeDialog's: its picker's, its title, the
// note under the picker ("" for none), and its buttons' labels. Readout
// writes the time chosen under the title (nil: Readout's). Check says why a
// time cannot be confirmed, "" when it can (nil: any can).
type DateTimeDialogOpts struct {
	DateTimeOpts
	Title, Note, Confirm, Cancel, Close string
	Readout                             func(at time.Time) string
	Check                               func(at time.Time) string
}

// refusal is the reason Check gave at the time it refused.
type refusal struct {
	why string
	at  time.Time
}

// DateTimeDialog is a Dialog choosing at in a DateTimePicker, the time
// chosen read out under its title. Confirm, or ⌘↩ wherever the focus is,
// closes it and calls onConfirm, unless Check refuses the time: the reason
// is then read out in Danger until the time changes. Cancel, Escape and the
// close button close it, at as chosen.
func DateTimeDialog(open *ui.Signal[bool], at *ui.Signal[time.Time], o DateTimeDialogOpts, onConfirm func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	refused := ui.NewSignal(refusal{})
	why := func() string {
		if r := refused.Get(); r.at.Equal(at.Get()) {
			return r.why
		}
		return ""
	}
	confirm := func() {
		if o.Check != nil {
			if w := o.Check(at.Peek()); w != "" {
				refused.Set(refusal{w, at.Peek()})
				return
			}
		}
		open.Set(false)
		onConfirm()
	}
	desc := func() string {
		if w := why(); w != "" {
			return w
		}
		if o.Readout != nil {
			return o.Readout(at.Get())
		}
		return Readout(o.locale(), at.Get(), c.Now())
	}
	style := func(d ui.Element) {
		d.Style(mygostyle.FontFeatures("tnum"), mygostyle.When(func() bool { return why() != "" }, mygostyle.TextColor(t.Danger))).Role(ui.RoleStatus) // read out as it changes
	}
	Dialog(open, o.Title, DialogOpts{DescText: desc, DescStyle: style, Close: o.Close}, func() {
		ui.Shortcut(ui.Cmd, ui.KeyEnter, confirm)
		DateTimePicker(at, o.DateTimeOpts)
		if o.Note != "" {
			ui.Row().Style(mygostyle.Gap(th.Space(1.5)), mygostyle.Align(mygostyle.Center)).Children(func() {
				InputIcon("info").Style(mygostyle.Width(theme.IconSm), mygostyle.Height(theme.IconSm), mygostyle.TextColor(t.Muted))
				Text(o.Note, t.Text.Xs).Style(mygostyle.TextColor(t.Muted), mygostyle.Shrink(1))
			})
		}
	}, func() {
		Button(o.Cancel, ButtonOpts{Variant: Outline}).OnClick(func() { open.Set(false) })
		Button(o.Confirm, ButtonOpts{}).OnClick(confirm)
	})
}

// Readout is at as a DateTimeDialog reads it out in locale at now: the
// month, the day, the weekday and the time, "Today · " or "Tomorrow · "
// before it for those days, as Intl writes them.
func Readout(locale string, at, now time.Time) string {
	when := i18n.FormatDate(locale, at, i18n.DateOptions{Skeleton: "MMMMEdjmm"})
	days := int(math.Round(day0(at).Sub(day0(now.In(at.Location()))).Hours() / 24))
	if days != 0 && days != 1 {
		return when
	}
	rel := []rune(i18n.FormatRelativeTime(locale, float64(days), i18n.RelativeDay, i18n.RelativeTimeOptions{Auto: true}))
	return strings.ToUpper(string(rel[:1])) + string(rel[1:]) + " · " + when
}

// The face's drawing in hundredths of its width from its centre: where the
// ticks run, the numerals' circle, the hands' lengths and widths (thicker
// while dragged) and the hub. These are a clock's proportions, not the
// layout's; the face is six days tall.
const (
	faceTickOut, faceTickMajor, faceTickMinor = 47, 41, 44
	faceNumerals                              = 34
	faceMinute, faceHour                      = 40, 25
	faceMinuteW, faceMinuteDragged            = 1.6, 2.2
	faceHourW, faceHourDragged                = 2.6, 3.2
	faceHub                                   = 2.4
)

// clockFace is DateTimePicker's time of day: a field to type it in, level with
// the calendar's month, over a face whose hands both drag. Time runs on
// through 12: the minute hand past 12 carries the hour, the hour hand past
// 12 turns the morning into the afternoon. The minute hand snaps to 5
// minutes; on the face ←→ step 5 minutes, ↑↓ an hour.
func clockFace(at *ui.Signal[time.Time], o DateTimeOpts) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	cell := th.Space(9)
	off := func() bool { return o.Untimed != nil && o.Untimed.Get() }
	mins := func() int { a := at.Peek(); return a.Hour()*60 + a.Minute() }
	put := func(v int) {
		v = (v%1440 + 1440) % 1440
		a := at.Peek()
		y, mo, d := a.Date()
		at.Set(time.Date(y, mo, d, v/60, v%60, 0, 0, a.Location()))
	}
	ui.Column().Style(mygostyle.Align(mygostyle.Center), mygostyle.Gap(th.Space(4)), mygostyle.NoShrink(true)).Children(func() {
		ui.Row().Style(mygostyle.Height(cell), mygostyle.Align(mygostyle.Center)).Children(func() {
			hh := th.Space(8)
			ui.Show(off, func() { // no time: where one goes, at's kept for when one is put in
				ui.Row().Style(mygostyle.Height(hh), mygostyle.Radius(controlRadius(hh)), mygostyle.Background(t.Background), mygostyle.BorderWidth(theme.Stroke), mygostyle.BorderColor(t.Input), mygostyle.Align(mygostyle.Center), mygostyle.Padding(0, th.Space(2.5), 0, th.Space(2.5))).Label(o.Time).Role(ui.RoleGroup).Disabled(true).Children(func() {
					Text("--:--", t.Text.Sm).Style(mygostyle.TextColor(t.Muted), mygostyle.FontFeatures("tnum")).Role(ui.RoleNone)
				})
			}, func() {
				ui.TimeInput(at).Label(o.Time).Style(mygostyle.Height(hh), mygostyle.Radius(controlRadius(hh)), mygostyle.Background(t.Background), mygostyle.BorderWidth(theme.Stroke), mygostyle.BorderColor(t.Input))
			})
		})
		size := cell * 6
		// hands is the time the hands show: both up at 12 with no time.
		hands := func(peek bool) (h, m int) {
			a, none := at.Get, off
			if peek {
				a, none = at.Peek, func() bool { return o.Untimed != nil && o.Untimed.Peek() }
			}
			if none() {
				return 0, 0
			}
			return a().Hour(), a().Minute()
		}
		var grab byte // the hand a press holds: 'h', 'm' or none
		face := ui.Box().Style(mygostyle.Width(size), mygostyle.Height(size), mygostyle.NoShrink(true), mygostyle.When(off, mygostyle.Opacity(0.5)),
			mygostyle.Cursor(mygostyle.CursorGrab), mygostyle.Pressed(mygostyle.Cursor(mygostyle.CursorGrabbing))).
			Focusable().Disabled(off).Role(ui.RoleSlider).Label(o.Time).
			Range(0, 1439, func() float64 { h, m := hands(false); return float64(h*60 + m) }).
			Value(func() string {
				if off() {
					return ""
				}
				h, m := hands(false)
				return fmt.Sprintf("%d:%02d", h, m)
			})
		face.OnShortcut(0, ui.KeyRight, func() { put(mins() + 5) })
		face.OnShortcut(0, ui.KeyLeft, func() { put(mins() - 5) })
		face.OnShortcut(0, ui.KeyUp, func() { put(mins() + 60) })
		face.OnShortcut(0, ui.KeyDown, func() { put(mins() - 60) })
		face.OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerRelease, ui.PointerCancel:
				grab = 0
				face.Repaint()
				return
			case ui.PointerPress, ui.PointerMove:
			default:
				return
			}
			h, m := hands(true)
			// The pointer in hundredths of the face, and its turn round the centre.
			x, y := ev.X/size*100, ev.Y/size*100
			a := math.Atan2(float64(x-50), float64(50-y))
			turn := math.Mod(a/(2*math.Pi)+1, 1)
			if grab == 0 { // the hand whose tip is nearer; a press elsewhere moves the minutes
				mx, my := facePoint(float64(m)/60, faceMinute)
				hx, hy := facePoint((float64(h%12)+float64(m)/60)/12, faceHour)
				grab = 'm'
				if math.Hypot(float64(x)-hx, float64(y)-hy) < math.Hypot(float64(x)-mx, float64(y)-my) {
					grab = 'h'
				}
			}
			// The nearest way round from the hand's place to the pointer, so the time runs on through 12.
			wrap := func(d, n int) int { return ((d+n/2)%n+n)%n - n/2 }
			if grab == 'm' {
				put(mins() + wrap(int(math.Round(turn*12))%12*5-m, 60))
			} else {
				put(mins() + wrap(int(math.Round(turn*12-float64(m)/60))-h%12, 12)*60)
			}
			face.Repaint()
		})
		ui.Effect(func() { hands(false); face.Repaint() }) // Draw follows nothing: repaint as the time changes
		face.Draw(func(p *ui.Painter, r ui.Rect) {
			h, m := hands(true)
			s := r.W / 100
			at := func(turn, rr float64) [2]float32 {
				x, y := facePoint(turn, rr)
				return [2]float32{r.X + float32(x)*s, r.Y + float32(y)*s}
			}
			p.Fill(r, t.Raised, r.W/2)
			if h >= 12 {
				p.Fill(r, tint(t, 1), r.W/2)
			}
			p.Border(r, t.Border, theme.Stroke, r.W/2)
			for i := range 60 {
				w, end, col := float32(1), float64(faceTickMinor), t.Muted
				if i%5 == 0 {
					w, end, col = 2, faceTickMajor, t.Foreground
				}
				p.StrokePolyline([][2]float32{at(float64(i)/60, faceTickOut), at(float64(i)/60, end)}, w, col)
			}
			hw, mw := float32(faceHourW), float32(faceMinuteW)
			if grab == 'h' {
				hw = faceHourDragged
			}
			if grab == 'm' {
				mw = faceMinuteDragged
			}
			centre := at(0, 0)
			p.StrokePolyline([][2]float32{centre, at((float64(h%12)+float64(m)/60)/12, faceHour)}, hw*s, t.Foreground)
			p.StrokePolyline([][2]float32{centre, at(float64(m)/60, faceMinute)}, mw*s, t.Foreground)
			hub := float32(faceHub) * s
			p.Fill(ui.Rect{X: centre[0] - hub, Y: centre[1] - hub, W: 2 * hub, H: 2 * hub}, t.Foreground, hub)
		})
		face.Children(func() {
			// The numerals in the interface's text, placed in percent of the face.
			for _, n := range []int{12, 3, 6, 9} {
				x, y := facePoint(float64(n)/12, faceNumerals)
				Text(strconv.Itoa(n), t.Text.Xs).Style(mygostyle.TextColor(t.Muted), mygostyle.FontFeatures("tnum"), mygostyle.Position(mygostyle.Absolute),
					mygostyle.Left(mygostyle.Percent(float32(x))), mygostyle.Top(mygostyle.Percent(float32(y))), mygostyle.TranslatePercent(-50, -50)).PassThrough(true).AccessHidden(true)
			}
		})
		if o.Untimed != nil {
			ui.Row().Style(mygostyle.Align(mygostyle.Center), mygostyle.Gap(th.Space(2))).Children(func() {
				Switch(o.Untimed).Label(o.AnyTime)
				Text(o.AnyTime, t.Text.Sm).Role(ui.RoleNone)
			})
		}
	})
}

// facePoint is the point of the face at turn (0 at 12, clockwise) and r from
// the centre, in hundredths of its width from its top left.
func facePoint(turn, r float64) (x, y float64) {
	return 50 + r*math.Sin(turn*2*math.Pi), 50 - r*math.Cos(turn*2*math.Pi)
}

// day0 is t's day, at midnight.
func day0(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// onDay is at on day d, at at's time of day.
func onDay(at, d time.Time) time.Time {
	y, m, dd := d.Date()
	return time.Date(y, m, dd, at.Hour(), at.Minute(), at.Second(), at.Nanosecond(), at.Location())
}

// calendar is DateTimePicker's month: the title between buttons to the
// months around, the weekdays, and six weeks of days. The arrows move the
// day chosen while it has the focus.
func calendar(at *ui.Signal[time.Time], o DateTimeOpts) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	cell := th.Space(9)
	// The words in the interface language; the week from the region, or the
	// language's when the region is unknown, as mygo's own calendar does.
	locale, region := o.locale(), c.Region().Peek() // as the calendar opens
	if region.HourCycle != 12 && region.HourCycle != 24 {
		region = i18n.RegionFor(locale)
	}
	first := region.FirstWeekday
	loc := at.Peek().Location()
	min := time.Time{}
	if !o.Min.IsZero() {
		min = day0(o.Min.In(loc))
	}
	choose := func(d time.Time) {
		if d = day0(d); !d.Before(min) {
			at.Set(onDay(at.Peek(), d))
		}
	}
	monthOf := func(a time.Time) time.Time { return time.Date(a.Year(), a.Month(), 1, 0, 0, 0, 0, a.Location()) }
	shown := ui.NewSignal(monthOf(at.Peek()))
	// the month follows the day the app or the keys set
	ui.Watch(func() time.Time { return day0(at.Get()) }, func(d, _ time.Time) { shown.Set(monthOf(d)) })
	grid := ui.Column().Style(mygostyle.Width(th.Space(7*9)), mygostyle.NoShrink(true)).Focusable().Role(ui.RoleTable).Label(o.Date) // seven days wide
	grid.OnShortcut(0, ui.KeyLeft, func() { choose(at.Peek().AddDate(0, 0, -1)) })
	grid.OnShortcut(0, ui.KeyRight, func() { choose(at.Peek().AddDate(0, 0, 1)) })
	grid.OnShortcut(0, ui.KeyUp, func() { choose(at.Peek().AddDate(0, 0, -7)) })
	grid.OnShortcut(0, ui.KeyDown, func() { choose(at.Peek().AddDate(0, 0, 7)) })
	grid.Children(func() {
		ui.Row().Style(mygostyle.Height(cell), mygostyle.Align(mygostyle.Center)).Children(func() {
			IconButton("chevron-left", o.PrevMonth, ButtonOpts{Variant: Ghost, Size: SizeLg}).OnClick(func() {
				shown.Set(shown.Peek().AddDate(0, -1, 0))
			})
			Text(func() string { return i18n.FormatDate(locale, shown.Get(), i18n.DateOptions{Skeleton: "yMMMM"}) }, t.Text.Sm).
				Style(mygostyle.FontWeight(500), mygostyle.Grow(1), mygostyle.TextAlign(mygostyle.Center))
			IconButton("chevron-right", o.NextMonth, ButtonOpts{Variant: Ghost, Size: SizeLg}).OnClick(func() {
				shown.Set(shown.Peek().AddDate(0, 1, 0))
			})
		})
		names := i18n.Weekdays(locale, i18n.Short, true)
		ui.Row().Style(mygostyle.Height(th.Space(7))).Children(func() {
			for i := range 7 {
				Text(names[(int(first)+i)%7], t.Text.Xs).Style(mygostyle.Width(cell), mygostyle.TextAlign(mygostyle.Center), mygostyle.TextColor(t.Muted), mygostyle.Padding(th.Space(1), 0, 0, 0)).Role(ui.RoleColumnHeader)
			}
		})
		type key struct{ month, chosen time.Time }
		ui.DynamicOn(func() key { return key{shown.Get(), day0(at.Get())} }, func(k key) {
			month := k.month
			start := month.AddDate(0, 0, -((int(month.Weekday()) - int(first) + 7) % 7))
			today := day0(c.Now().In(loc))
			for w := range 6 {
				ui.Row().Role(ui.RoleRow).Children(func() {
					for d := range 7 {
						day := start.AddDate(0, 0, w*7+d)
						dayCell(day, dayLook{
							chosen: day.Equal(k.chosen), today: day.Equal(today),
							outside: day.Month() != month.Month(), off: day.Before(min),
						}, locale, func() {
							choose(day)
							grid.Focus() // the keys move on from here: the day's button goes as the days are made anew
						})
					}
				})
			}
		})
	})
}

type dayLook struct{ chosen, today, outside, off bool }

// dayCell is a day of the calendar: a ghost button, the day chosen filled
// with the primary, today in the hover tint, the days of the months around
// muted and those that cannot be chosen faded.
func dayCell(day time.Time, l dayLook, locale string, onClick func()) {
	t := theme.Of()
	b := button(ButtonOpts{Variant: Ghost, Size: SizeLg, Disabled: l.off}, true).Style(mygostyle.FontWeight(400)).
		Label(i18n.FormatDate(locale, day, i18n.DateOptions{Skeleton: "yMMMMd"})).Checked(l.chosen)
	fg := t.Foreground
	switch {
	case l.chosen:
		b.Style(mygostyle.Background(t.Primary))
		fg = t.PrimaryText
	case l.today:
		b.Style(mygostyle.Background(tint(t, 1)))
	}
	if l.outside && !l.chosen {
		fg = t.Muted
	}
	if l.off {
		fg = t.Muted.Alpha(0.5)
	}
	b.Children(func() {
		Text(i18n.FormatNumber(locale, day.Day(), i18n.NumberOptions{}), t.Text.Sm).Style(mygostyle.TextColor(fg), mygostyle.FontFeatures("tnum")).Role(ui.RoleNone)
	})
	b.OnClick(onClick)
}
