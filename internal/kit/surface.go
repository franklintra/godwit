package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/theme"
)

// SidebarItemOpts says how a sidebar row looks and what clicking it does.
type SidebarItemOpts struct {
	Selected bool             // the page shown: highlighted, and it does not click
	Covered  bool             // selected, but something covers the page: it clicks, to show it
	Muted    bool             // a secondary action, as Add account; a group's title, in small muted text
	Small    bool             // 28 high, as a nested row or compact footer action (keeps default text size)
	Indent   float32          // more left padding, in spacing steps, as a folder under its account
	Open     *ui.Signal[bool] // a group's fold
	Title    func()           // a group's title: its content, before its Chevron and Count
	Group    func()           // the rows a group folds: set, the row is the group's title, and Title and Open are too
	Count    string           // at a group title's end, in the column of its rows' counts
	OnClick  func()
}

// SidebarItem is a row of a page's sidebar, its children left-aligned: 32
// high, highlighted while selected or hovered. Give it its Children, unless
// it is a group's title: it folds the rows of Group by Open, shows Title, a
// Chevron and Count, and is the row to give a ContextMenu. It is a group
// (Element.Group): what it holds may style the row's hover (s.GroupHover).
func SidebarItem(o SidebarItemOpts) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	var group *ui.CollapsibleParts
	var b ui.Element
	if o.Group != nil {
		group = ui.CollapsibleBase(o.Open)
		b = group.Trigger
	} else {
		b = ui.ButtonBase()
	}
	b.Group().Style(s.Height(th.Space(8)), s.Padding(0, th.Space(2), 0, th.Space(2+o.Indent)), s.Gap(th.Space(2)), s.Radius(t.Radius.Lg), s.Justify(s.Start), colors(theme.MotionFast))
	if o.Small {
		b.Style(s.Height(th.Space(7)))
	}
	if o.Muted {
		b.Style(s.TextColor(t.Muted))
		if o.Group != nil {
			b.Style(s.Height(th.Space(6)), s.Gap(th.Space(1)), s.FontSize(t.Text.Xs))
		}
	}
	if o.Selected {
		b.Style(s.Background(tint(t, 1.75)), s.Hover(s.Background(tint(t, 2.25))))
	} else {
		b.Style(s.Hover(s.Background(tint(t, 1))))
	}
	if o.OnClick != nil && (!o.Selected || o.Covered) {
		b.OnClick(o.OnClick)
	}
	if o.Group != nil {
		b.Children(func() {
			o.Title()
			Chevron(o.Open.Get, theme.IconXs)
			if o.Count != "" {
				ui.Spacer()
				Text(o.Count, t.Text.Xs).Style(s.TextColor(t.Muted))
			}
		})
		group.Panel(func(ui.Element) { // the sidebar's own gap, above and between the rows
			ui.Column().Style(s.Gap(th.Space(0.5)), s.Padding(th.Space(0.5), 0, 0, 0)).Children(o.Group)
		})
	}
	return b
}

// SidebarIcon is a SidebarItem's leading icon: muted line style until item is
// hovered; selected, the foreground fill style.
func SidebarIcon(_ ui.Element, icon string, selected bool) {
	t := theme.Of()
	if selected {
		ui.Icon(icons.Fill(icon)).Style(s.Width(theme.Icon), s.Height(theme.Icon), s.TextColor(t.Foreground))
		return
	}
	iconOf(icon, theme.Icon).Style(s.TextColor(t.Muted), s.GroupHover(s.TextColor(t.Foreground)))
}

// SidebarDropLook marks a SidebarItem as an active drag-and-drop target,
// using an inset ring so hovering does not shift the row's layout.
func SidebarDropLook() s.Attr {
	t := theme.Of()
	return s.Of(s.Background(tint(t, 1.75)), s.TextColor(t.Foreground),
		s.Shadow(s.BoxShadow{Spread: theme.Stroke, Color: t.Ring, Inset: true}))
}

// SidebarSpringLook marks a collapsed SidebarItem that will spring open if
// a drag lingers over it, without implying it takes a drop itself.
func SidebarSpringLook() s.Attr {
	t := theme.Of()
	return s.Of(s.Background(tint(t, 1)), s.TextColor(t.Foreground))
}

// Tone is the fill of a Block or a Card.
type Tone uint8

const (
	ToneCard    Tone = iota // the card gray: a region apart from the page around it
	ToneTint                // the hover tint: one that stands out more, as a note or a group being edited
	ToneOutline             // the background in a hairline: a region on the page's own white
	ToneRaised              // the background, bare: a white block on a card
	ToneWarning             // the status tints, each its -bg in a hairline of its -border under its -text: a note that warns,
	ToneDanger              // one that says what failed,
	ToneSuccess             // and one that says what went well
	ToneInfo                // blue, a note to read before acting (a draft a program wrote): the blue label's fill halfway to the background in a hairline of its edge under its text
)

// Block makes e a region inside a page or a card and returns it: tone's
// fill at radius-lg. Give it its Padding, Gap and Children; a page rounds
// and fills no box of its own.
func Block(e ui.Element, tone Tone) ui.Element {
	t := theme.Of()
	return toned(e.Style(s.Radius(t.Radius.Lg)), t, tone, false)
}

// Card makes e a section of a page and returns it: tone's fill at
// radius-xl, the card gray in a hairline too.
func Card(e ui.Element, tone Tone) ui.Element {
	t := theme.Of()
	return toned(e.Style(s.Radius(t.Radius.Xl)), t, tone, true)
}

// toned fills e as tone; edged also outlines the card gray.
func toned(e ui.Element, t theme.Tokens, tone Tone, edged bool) ui.Element {
	hair := func(c s.Color) s.Attr { return s.Of(s.BorderWidth(theme.Hairline), s.BorderColor(c)) }
	switch tone {
	case ToneCard:
		e.Style(s.Background(t.Card))
		if edged {
			e.Style(hair(t.Border))
		}
	case ToneTint:
		e.Style(s.Background(tint(t, 1)))
	case ToneOutline:
		e.Style(s.Background(t.Background), hair(t.Border))
	case ToneRaised:
		e.Style(s.Background(t.Background))
	default:
		if bg, border, text, ok := toneColors(t, tone); ok {
			e.Style(s.Background(bg), hair(border), s.TextColor(text))
		}
	}
	return e
}

// toneColors are a colored tone's fill, outline and text: what a Block of it
// draws, and what a Button on it (ButtonOpts.Tone) follows. ok is false for
// the neutral tones.
func toneColors(t theme.Tokens, tone Tone) (bg, border, text s.Color, ok bool) {
	switch tone {
	case ToneWarning:
		return t.WarningBg, t.WarningBorder, t.WarningText, true
	case ToneDanger:
		return t.DangerBg, t.DangerBorder, t.DangerText, true
	case ToneSuccess:
		return t.SuccessBg, t.SuccessBorder, t.SuccessText, true
	case ToneInfo:
		return t.InfoBg, t.InfoBorder, t.InfoText, true
	}
	return // neutral: no colors of its own
}

// PressableOpts say how a Pressable looks and what clicking it does.
type PressableOpts struct {
	Selected bool
	Glass    bool // frosted glass appearance with hairline border and GlassHover (no blur)
	Bare     bool // no hover or selected background: the caller draws its own
	OnClick  func()
}

// Pressable is a clickable surface for content the caller builds, left-aligned.
// Give it its Label, Padding, Gap and Children. A selected one does not click.
func Pressable(o PressableOpts) ui.Element {
	t := theme.Of()
	b := ui.ButtonBase().Style(s.Justify(s.Start), s.Radius(t.Radius.Lg), colors(theme.MotionFast))
	if o.Glass {
		b.Style(s.Overflow(s.Clip), s.Background(t.GlassBg), s.Hover(s.Background(t.GlassHover)),
			s.BorderWidth(theme.Hairline), s.BorderColor(t.GlassBorder))
		Elevate(b, theme.ShadowXs)
	}
	if !o.Bare && !o.Glass {
		if o.Selected { // tints, as a SidebarItem's: they show on a card too
			b.Style(s.Background(tint(t, 1.75)))
		} else {
			b.Style(s.Hover(s.Background(tint(t, 1))))
		}
	}
	if o.OnClick != nil && !o.Selected {
		b.OnClick(o.OnClick)
	}
	return b
}

// Panel is a region of a page on the window material, as the mail list or
// the reading pane: a white card in the border's hairline with ShadowXs,
// corners of radius. Give it its size and Children.
func Panel(radius float32) ui.Element {
	t := theme.Of()
	return Elevate(ui.Column().Style(s.Radius(radius), s.Overflow(s.Clip), s.Background(t.Background), s.BorderWidth(theme.Hairline), s.BorderColor(t.Border)), theme.ShadowXs)
}

// FloatCard gives e the floating composer surface: 16 round translucent frosted
// glass (MaterialBar over blurred content), ShadowFloat in either appearance
// plus FloatInset's inner edge in the dark.
func FloatCard(e ui.Element) ui.Element {
	t := theme.Of()
	e.Style(s.Radius(t.Radius.X2l)).Material(Bar(t.MaterialBar))
	return e.Style(Shadow(theme.ShadowFloat, s.BoxShadow{Blur: theme.FloatInsetBlur, Color: t.FloatInset, Inset: true}))
}

// CardHeader is a Card's title with an optional description under it.
func CardHeader(title, description string) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Column().Style(s.Gap(th.Space(1))).Children(func() {
		Text(title, t.Text.Base).Style(s.FontWeight(600))
		if description != "" {
			Text(description, t.Text.Xs).Style(s.TextColor(t.Muted))
		}
	})
}

// CardFooter is a right-aligned row for a Card's actions.
func CardFooter(children func()) {
	c := ui.Current()
	ui.Row().Style(s.Justify(s.End), s.Gap(ui.Untrack(c.Theme).Space(2))).Children(children)
}
