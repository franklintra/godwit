package kit

import (
	"cmp"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/theme"
)

// switchTrack draws a switch: a 32×18 track and its thumb, following on.
func switchTrack(on func() bool) ui.Element {
	t := theme.Of()
	// The thumb is the background, but the foreground on the dark track while
	// off: a dark thumb would vanish into it.
	offThumb := s.LightDark(theme.Light().Background, theme.Dark().Foreground)
	tr := ui.Row().Style(s.Width(theme.SwitchWidth), s.Height(theme.SwitchHeight), s.NoShrink(true), s.Padding(theme.SwitchInset), s.Radius(t.Radius.Full), s.Background(t.Input), s.Justify(s.Start), colors(theme.MotionFast),
		s.When(on, s.Background(t.Primary), s.Justify(s.End)))
	return tr.Children(func() {
		ui.Box().Style(s.Width(theme.SwitchThumb), s.Height(theme.SwitchThumb), s.Radius(t.Radius.Full), s.Background(offThumb), s.When(on, s.Background(t.Background)),
			ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: theme.MotionFast, Ease: ui.EaseOut}, Position: true, Colors: true}))
	})
}

// Switch is a 32×18 switch; give it a Label.
func Switch(on *ui.Signal[bool]) ui.Element {
	el := ui.SwitchBase(on).Style(s.Radius(theme.Of().Radius.Full)).Children(func() { switchTrack(on.Get) })
	keepFocus(el, on)
	return el
}

// Checkbox is a 16×16 check box before its label.
func Checkbox(on *ui.Signal[bool], label string) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	el := ui.CheckboxBase(on)
	keepFocus(el, on)
	if label != "" {
		el.Style(s.Gap(th.Space(2)))
	}
	return el.Children(func() {
		box := ui.Box().Style(s.Width(theme.Control), s.Height(theme.Control), s.NoShrink(true), s.Radius(t.Radius.Sm), s.BorderWidth(theme.Stroke), s.BorderColor(t.Input), s.Background(t.Background), s.Align(s.Center), s.Justify(s.Center), colors(theme.MotionFast),
			s.When(on.Get, s.Background(t.Primary), s.BorderColor(t.Primary), s.TextColor(t.PrimaryText)))
		Elevate(box, theme.ShadowXs)
		box.Children(func() {
			ui.Show(on.Get, func() { iconOf("check", theme.IconXs) })
		})
		if label != "" {
			ui.Text(label)
		}
	})
}

// Radio is a radio button choosing v into sel.
func Radio[T comparable](sel *ui.Signal[T], v T, label string) ui.Element {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	return ui.RadioBase(sel, v).Style(s.Gap(th.Space(2))).Children(func() {
		radioDot(func() bool { return sel.Get() == v })
		ui.Text(label)
	})
}

// ChoiceLook is how a ChoiceCard looks while it is not the one chosen:
// ChoiceDefault the background in the border's outline; ChoiceOnCard the card
// gray with no outline, as a tile among others on a card; ChoiceDashed in a
// dashed outline, as a model on offer but not added.
type ChoiceLook uint8

const (
	ChoiceDefault ChoiceLook = iota
	ChoiceOnCard
	ChoiceDashed
)

// ChoiceCardOpts say how a ChoiceCard looks. Radio draws a radio dot before
// the content, filled while Selected.
type ChoiceCardOpts struct {
	Selected bool
	Chosen   func() bool // followed in place of Selected, when set
	Look     ChoiceLook
	Radio    bool
}

// choiceFace draws e the one way a choice is, following on: chosen, the
// hover gray in a primary outline; else the background in the border's (or
// as look says), half way to the hover gray under the pointer.
func choiceFace(e ui.Element, on func() bool, look ChoiceLook) ui.Element {
	t := theme.Of()
	fill, edge := t.Background, t.Border
	if look == ChoiceOnCard {
		fill, edge = t.Card, t.Border.Alpha(0)
	}
	off := func() bool { return !on() }
	e.Style(s.Background(fill), s.BorderWidth(theme.Stroke), s.BorderColor(edge), colors(theme.MotionFast),
		s.When(off, s.Hover(s.Background(t.Hover.Mix(fill, 0.5)))))
	if look == ChoiceDashed {
		e.Style(s.When(off, s.BorderColor(t.DividerHover), s.BorderStyle(s.Dashed)))
	}
	return e.Style(s.When(on, s.Background(tint(t, 1)), s.BorderColor(t.Primary)))
}

// ChoiceCard makes e a card one of several is picked from, or a tile that
// acts on a click (selected is then false), around content. e is the
// caller's control, a RadioBase or a Pressable{Bare}: its role, state and
// corner are its own, and so are the padding and gap of a card that has no
// radio dot (the radio card is full width, 8 padded, 8 apart, in corners of
// Lg).
func ChoiceCard(e ui.Element, o ChoiceCardOpts, content func()) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	chosen := o.Chosen
	if chosen == nil {
		chosen = func() bool { return o.Selected }
	}
	choiceFace(e, chosen, o.Look)
	if o.Radio {
		e.Style(s.Width(s.Fill)).Style(s.Align(s.Start)).Style(s.Gap(th.Space(2))).Style(s.Padding(th.Space(2))).Style(s.Radius(t.Radius.Lg))
	}
	return e.Children(func() {
		if o.Radio {
			radioDot(chosen)
		}
		content()
	})
}

// ChoiceText is a ChoiceCard's usual content: label, and help under it.
func ChoiceText(label, help string) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Column().Style(s.Grow(1), s.Shrink(1), s.Gap(th.Space(0.5))).Children(func() {
		ui.Text(label)
		Text(help, t.Text.Xs).Style(s.TextColor(t.Muted))
	})
}

// ToggleChipFrame is a chip that is on or off without its content: 28 high
// in xs text, muted while off. Give it its Label, Children and OnClick.
func ToggleChipFrame(on bool, look ChoiceLook) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	b := ui.ButtonBase().Style(s.Height(th.Space(7)), s.Padding(0, th.Space(2.5), 0, th.Space(2.5)), s.Gap(th.Space(1.5)), s.Radius(controlRadius(th.Space(7))), s.FontSize(t.Text.Xs), s.TextColor(t.Muted))
	if on {
		b.Style(s.TextColor(t.Foreground))
	}
	return choiceFace(b, func() bool { return on }, look)
}

// ToggleChip is a ToggleChipFrame showing label: a filter that is on or
// off, a model added or not.
func ToggleChip(label string, on bool, look ChoiceLook) ui.Element {
	return ToggleChipFrame(on, look).Label(label).Children(func() { ui.Text(label) })
}

func radioDot(on func() bool) {
	t := theme.Of()
	dot := ui.Box().Style(s.Width(theme.Control), s.Height(theme.Control), s.Radius(t.Radius.Full), s.BorderWidth(theme.Stroke), s.BorderColor(t.Input), s.Background(t.Background), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), colors(theme.MotionFast),
		s.When(on, s.BorderColor(t.Primary)))
	Elevate(dot, theme.ShadowXs)
	dot.Children(func() {
		ui.Show(on, func() {
			ui.Box().Style(s.Width(theme.RadioDot), s.Height(theme.RadioDot), s.Radius(t.Radius.Full), s.Background(t.Primary))
		})
	})
}

// Option is one choice of a Select.
type Option[T comparable] struct {
	Value    T
	Label    string
	Disabled bool // listed, muted, and not chosen
}

// SelectOpts style a SelectWith: Size is its height as an Input's, zero
// MinWidth the default, zero MaxWidth unbounded; Flat drops the shadow.
type SelectOpts struct {
	Size               Size
	MinWidth, MaxWidth float32
	Flat               bool
	// OnChoose hears a new choice, the signal set, as OnChange does, but
	// also from a menu left open as the select was made anew, whose
	// element's handlers are gone with it.
	OnChoose func()
}

// selectFace makes e a select's face showing current: the input frame with
// the text and a chevron.
func selectFace(e ui.Element, current func() string, o SelectOpts) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	inputFrame(e, InputOpts{Flat: o.Flat, Size: o.Size})
	h, padX := inputSize(o.Size)
	e.Style(s.Height(h)).Style(s.Padding(0, padX-th.Space(0.5), 0, padX)).Style(s.Gap(th.Space(1.5))).Style(s.MinWidth(cmp.Or(o.MinWidth, theme.SelectMinWidth))).Children(func() { // the chevron's side is half a step tighter
		ui.Text(current).Style(s.SingleLine(true), s.Grow(1), s.Shrink(1))
		ui.Icon(icons.Get("chevron-down")).Style(s.Width(theme.Icon), s.Height(theme.Icon)).Style(s.TextColor(t.Muted))
	})
	if o.MaxWidth > 0 {
		e.Style(s.MaxWidth(o.MaxWidth))
	}
	return e
}

// SelectButton is a button with a select's face showing text, for a choice
// a Select cannot hold, as several at once: it opens the caller's popover.
// Give it a Label and an OnClick.
func SelectButton(text string, o SelectOpts) ui.Element {
	return selectFace(ui.ButtonBase().Style(s.Justify(s.Start)), func() string { return text }, o)
}

// Select is a 32-high select of opts; give it a Label.
func Select[T comparable](sel *ui.Signal[T], opts []Option[T]) ui.Element {
	return SelectWith(SelectOpts{}, sel, opts)
}

// SelectWith is Select styled by o. Its options open as the system's menu
// under the trigger, the current one checked; OnChange hears a new choice.
func SelectWith[T comparable](o SelectOpts, sel *ui.Signal[T], opts []Option[T]) ui.Element {
	current := func() string {
		v := sel.Get()
		for _, opt := range opts {
			if opt.Value == v {
				return opt.Label
			}
		}
		return ""
	}
	trigger := selectFace(ui.ButtonBase().Style(s.Justify(s.Start)), current, o)
	// a pop-up button whose value is the choice, as ui.SelectBase is: Menu keeps a role set before it
	trigger.Role(ui.RolePopUpButton).Value(current)
	choose := func(v T) {
		if v != sel.Peek() {
			sel.Set(v)
			trigger.SetChanged()
			if o.OnChoose != nil {
				o.OnChoose()
			}
		}
	}
	// A menu open as its select is made anew (its page is) chooses in the new one.
	field, mine := FieldOf(sel), &chooser{choose}
	if field != nil {
		choosers[field] = mine
		ui.OnCleanup(func() {
			if choosers[field] == mine {
				delete(choosers, field)
			}
		})
	}
	trigger.Menu(func(m *ui.Menu) {
		for _, opt := range opts {
			m.Item(opt.Label).Checked(opt.Value == sel.Peek()).Disabled(opt.Disabled).OnClick(func() {
				if last := choosers[field]; last != nil && field != nil {
					last.fn.(func(T))(opt.Value)
					return
				}
				choose(opt.Value)
			})
		}
	})
	keepFocus(trigger, sel)
	return trigger
}

// choosers are the selects that last, by the field they edit (FieldOf):
// the one made last for each. UI thread only.
var choosers = map[any]*chooser{}

type chooser struct{ fn any } // a func(T)
