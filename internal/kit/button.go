package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/theme"
)

// Variant is a button's look: Default is the primary, filled one. Danger
// and the colored tones are a Tone on an Outline or Ghost button.
type Variant int

const (
	Default Variant = iota
	Secondary
	Outline
	Ghost
	Link
)

// Size is a control's height, a step of the control scale: a button's, an
// input's or a select's. The zero value is the 32 px default.
type Size int

const (
	SizeDefault Size = iota
	SizeMini         // IconButton only: 16 round with a 12 icon, as a chip's ×
	SizeXs           // 24, in xs text with a 12 icon: an action among chips or in a dense row; buttons only
	SizeSm           // 28, in xs text with a 14 icon beside it (an icon alone stays 16)
	SizeLg           // 36
)

// ButtonOpts style a button. Icon is an icons name shown before the label.
type ButtonOpts struct {
	Variant  Variant
	Size     Size
	Disabled bool
	Flat     bool // Outline without its shadow
	Round    bool // fully rounded (pill or circle, Radius.Full)
	Icon     string
	Trailing string // an icon after the label, as a menu's chevron
	// Tone colors an Outline button (ToneWarning, ToneDanger, ToneSuccess,
	// ToneInfo: the tone's border and text on Background, its fill on hover,
	// no shadow), as the actions of a colored Alert, Toast or notice, and a
	// Ghost one (ToneDanger: Danger text, DangerBg on hover), as a delete
	// in a confirmation. Other looks and the neutral tones ignore it.
	Tone Tone
}

func button(o ButtonOpts, square bool) ui.Element {
	th := ui.Untrack(ui.Current().Theme)
	h, padX := th.Space(8), th.Space(2.5) // shadcn Nova's px-2.5 at every height but the smallest, as the web pages' buttons
	switch o.Size {
	case SizeMini:
		if square { // icon buttons only; a labelled button keeps the default size
			h, padX = th.Space(4), th.Space(1.5)
		}
	case SizeXs:
		h, padX = th.Space(6), th.Space(2)
	case SizeSm:
		h, padX = th.Space(7), th.Space(2.5)
	case SizeLg:
		h = th.Space(9)
	}
	// DimDisabled(false) turns off mygo's half-opacity dimming so a disabled
	// button shows the design's disabled colours instead. Hover, press and
	// disabled are states (s.Hover, s.Pressed, s.Disabled), so a caller's
	// .Disabled(signal) restyles it too; Disabled merges over the others.
	b := ui.ButtonBase().Disabled(o.Disabled)
	return buttonStyle(b, o, square, h, padX)
}

// buttonLook gives b, a ButtonBase made elsewhere (a toast's), a button's
// look as o says.
func buttonLook(b ui.Element, o ButtonOpts) ui.Element {
	th := ui.Untrack(ui.Current().Theme)
	h, padX := th.Space(8), th.Space(2.5)
	if o.Size == SizeSm {
		h = th.Space(7)
	}
	return buttonStyle(b, o, false, h, padX)
}

func buttonStyle(b ui.Element, o ButtonOpts, square bool, h, padX float32) ui.Element {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	b.DimDisabled(false)
	b.Style(s.Gap(th.Space(1.5)), s.Justify(s.Center), colors(theme.MotionFast))
	if o.Size == SizeXs || o.Size == SizeSm { // shadcn Nova's small buttons: smaller text, a tighter gap
		b.Style(s.Gap(th.Space(1)), s.FontSize(t.Text.Xs))
	}
	if o.Variant == Link { // inline text: no height, padding or fill, always underlined
		return b.Style(s.TextColor(t.Foreground), s.Underline(true),
			s.Hover(s.TextColor(t.Muted)), s.Disabled(s.TextColor(t.Idle)))
	}
	b.Style(s.Height(h), s.Radius(controlRadius(h)), s.FontWeight(500)) // what acts is at 500, whatever its look
	if square {
		b.Style(s.Width(h))
		if o.Size == SizeMini {
			b.Style(s.Radius(t.Radius.Full))
		}
	} else {
		b.Style(s.PaddingX(padX)) // the same with an icon: the web pages' buttons do not mark theirs, and stay even
	}
	if o.Round {
		b.Style(s.Radius(t.Radius.Full))
	}
	// rest is the look at rest, which Disabled keeps over hover and press.
	var rest, hover, pressed, disabled []s.Attr
	if bg, border, text, ok := toneColors(t, o.Tone); ok && (o.Variant == Outline || o.Variant == Ghost && o.Tone == ToneDanger) {
		if o.Tone == ToneDanger {
			text = t.Danger
		}
		rest = append(rest, s.TextColor(text), s.Background(s.Transparent))
		if o.Variant == Outline {
			rest = append(rest, s.Background(t.Background), s.BorderWidth(theme.Stroke), s.BorderColor(border))
		}
		hover = append(hover, s.Background(bg))
		if o.Tone == ToneDanger {
			pressed = append(pressed, s.Background(t.DangerBg.Mix(t.Danger, 0.12)))
		} else {
			pressed = append(pressed, s.Background(bg.Mix(border, 0.5)))
		}
		disabled = append(disabled, s.TextColor(t.Idle))
		return b.Style(s.Of(rest...), s.Hover(hover...), s.Pressed(pressed...), s.Disabled(append(rest[1:], disabled...)...))
	}
	switch o.Variant {
	case Default:
		rest = []s.Attr{s.Background(t.Primary), s.TextColor(t.PrimaryText)}
		hover = []s.Attr{s.Background(t.Primary.Mix(t.Background, 0.1))}
		pressed = []s.Attr{s.Background(t.Primary.Mix(t.Background, 0.2))}
		// itself at half, as shadcn's opacity-50: a button on any surface, frosted or not
		disabled = []s.Attr{s.Background(t.Primary.Alpha(0.5)), s.TextColor(t.PrimaryText.Alpha(0.5))}
	case Secondary:
		rest = []s.Attr{s.Background(tint(t, 1)), s.TextColor(t.Foreground)}
		hover = []s.Attr{s.Background(tint(t, 2))}
		pressed = []s.Attr{s.Background(tint(t, 3))}
		disabled = []s.Attr{s.Background(tint(t, 1)), s.TextColor(t.Idle)}
	case Outline:
		rest = []s.Attr{s.Background(t.Background), s.BorderWidth(theme.Stroke), s.BorderColor(t.Input), s.TextColor(t.Foreground)}
		if !o.Flat {
			Elevate(b, theme.ShadowXs)
		}
		hover = []s.Attr{s.Background(t.Hover)}
		pressed = []s.Attr{s.Background(t.Hover.Mix(t.Foreground, 0.08))} // over its own opaque fill
		disabled = []s.Attr{s.Background(t.Background), s.TextColor(t.Idle)}
	case Ghost:
		fg := t.Foreground
		if square {
			fg = t.Muted
		}
		rest = []s.Attr{s.TextColor(fg)}
		hover = []s.Attr{s.Background(t.HoverTint), s.TextColor(t.Foreground)}
		pressed = []s.Attr{s.Background(tint(t, 2))}
		disabled = []s.Attr{s.Background(s.Transparent), s.TextColor(t.Idle)}
	}
	return b.Style(s.Of(rest...), s.Hover(hover...), s.Pressed(pressed...), s.Disabled(disabled...))
}

// iconSize is the icon of a button of size s, shadcn Nova's: 16, 12 in a 24
// one and a 16 round one, and 14 beside a 28 one's label (alone in a 28
// square it stays 16).
func iconSize(s Size, alone bool) float32 {
	switch {
	case s == SizeMini || s == SizeXs:
		return theme.IconXs
	case s == SizeSm && !alone:
		return theme.IconSm
	}
	return theme.Icon
}

// ButtonFrame is the styled button without children.
func ButtonFrame(o ButtonOpts) ui.Element { return button(o, false) }

// Button is a button of a label.
func Button(label string, o ButtonOpts) ui.Element {
	return button(o, false).Label(label).Children(func() {
		if o.Icon != "" {
			iconOf(o.Icon, iconSize(o.Size, false))
		}
		ui.Text(label)
		if o.Trailing != "" {
			iconOf(o.Trailing, theme.IconSm)
		}
	})
}

// SwapButton is a Button whose label changes in place, as Copy turning
// into Copied: the old label fades out as the new one fades in. It is as
// wide as the widest of label and others, the labels it may show, and its
// content starts at its left edge, so neither it nor its icon moves.
func SwapButton(label string, o ButtonOpts, others ...string) ui.Element {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	content := func(text string) ui.Element {
		return ui.Row().Style(s.Gap(th.Space(1.5)), s.Align(s.Center)).Children(func() {
			if o.Icon != "" {
				iconOf(o.Icon, iconSize(o.Size, false))
			}
			ui.Text(text).Role(ui.RoleNone) // the button's Label names it
		})
	}
	return button(o, false).Label(label).Children(func() {
		ui.Column().Style(s.Align(s.Start)).Children(func() {
			// A zero Motion was transparent: a fade.
			content(label).Key(label).Style(s.Enter(s.Opacity(0)), s.Exit(s.Opacity(0)),
				ui.Animate(&ui.Transition{Opacity: true, Animation: ui.Animation{Duration: theme.MotionBase}}))
			// Every label, unseen and of no height, widens the column to the widest.
			for _, l := range append([]string{label}, others...) {
				content(l).Style(s.Height(0), s.Opacity(0)).PassThrough(true)
			}
		})
	})
}

// IconButton is a square button showing only an icon, named label for
// assistive technology and tests. A SizeMini one, 16 round, and a SizeXs
// one, 24, hold a 12 icon; the others a 16.
func IconButton(icon, label string, o ButtonOpts) ui.Element {
	b := button(o, true).Label(label)
	tooltip(b, label, false)
	size := iconSize(o.Size, true)
	return b.Children(func() {
		iconOf(icon, size)
	})
}

// iconOf is the icon of icons named name, size square.
func iconOf(name string, size float32) ui.Element {
	return ui.Icon(icons.Get(name)).Style(s.Width(size), s.Height(size))
}
