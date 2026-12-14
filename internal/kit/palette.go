package kit

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// PaletteOpts name a Palette and its search box. OnKey sees the keys the
// box types no text with (the arrows, Enter, Tab, those with Cmd or Ctrl)
// before it does, as ui's OnTextKey: true takes the key. Chips, when set,
// builds the PaletteChips before the box. Keys, when set, holds the box
// while KeysOn holds (always when nil): it types no text, and Keys sees
// every key pressed first (a menu's letters). Send, when set, makes the box a message to send instead of a
// search: a framed text area and a button named Send, and no head or body.
// Its panel is a dialog's (Glass).
type PaletteOpts struct {
	Label, Placeholder, Close string
	OnKey                     func(k ui.TextKey) bool
	Keys                      func(mods ui.Modifiers, key ui.Key) bool
	KeysOn                    func() bool
	Send                      string
	OnSend                    func()
	Hints                     []PaletteHint
	Chips                     func()
}

// PaletteHint is a shortcut the palette's bottom bar names: Key, then Label.
// With OnClick it is a button too, at the bar's end: give it last.
type PaletteHint struct {
	Label, Key string
	OnClick    func()
}

// paletteSel is the selected PaletteRow, which the search box names to
// assistive technology and PalettePreview stands by. UI thread only.
var paletteSel = ui.NewSignal(ui.Element{})

// Palette is a modal search panel near the top of the window: a search box
// bound to query with a close button, head (the kind tabs) under it, body
// (the result list, of PaletteRows) scrolling under that, and a bar of
// o.Hints. The box has the focus; Escape, a click outside and the close
// button close it.
func Palette(open *ui.Signal[bool], query *ui.Signal[string], o PaletteOpts, head, body func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	countOpen(open, dialogs)
	countFrost(open)
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		// a dialog's scrim, but fixed near the top: as hits come and go the panel only grows down
		backdrop.Style(s.Background(t.Scrim), s.Justify(s.Start), s.Padding(th.Space(16), 0, 0, 0), fade(theme.MotionBase))
		panel.Label(o.Label).Style(rise(theme.MotionBase), s.LineHeight(theme.LineUI), s.Width(theme.DialogWideWidth), s.MaxHeight(theme.SheetMaxHeight),
			s.Radius(t.Radius.X2l), s.Overflow(s.Clip), s.BorderWidth(theme.Hairline), s.BorderColor(t.GlassBorder))
		glassPanel(panel, open)
		Elevate(panel, theme.ShadowX2l)
		var in ui.Element
		if o.Send != "" {
			ui.Column().Style(s.NoShrink(true), s.Padding(th.Space(3))).Children(func() {
				ui.Column().Style(s.Gap(th.Space(2)), s.Padding(th.Space(3)), s.Radius(t.Radius.Xl), s.BorderWidth(theme.Hairline), s.BorderColor(t.Border), s.Background(t.Background)).Children(func() {
					ta := ui.TextAreaBase(query).Placeholder(o.Placeholder)
					if o.OnKey != nil {
						ta.OnTextKey(o.OnKey)
					}
					in = ta.Label(o.Label).FocusRing(false).AutoFocus().
						Style(s.MinHeight(th.Space(14)), s.MaxHeight(th.Space(60)), s.FontSize(t.Text.Sm))
					ui.Row().Style(s.Justify(s.End)).Children(func() {
						IconButton("arrow-up", o.Send, ButtonOpts{Size: SizeSm}).
							Disabled(func() bool { return strings.TrimSpace(query.Get()) == "" }).OnClick(o.OnSend)
					})
				})
			})
			head, body = nil, nil
		} else {
			ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(th.Space(2)), s.Padding(th.Space(3), th.Space(3), th.Space(2), th.Space(4))).Children(func() {
				iconOf("search", theme.Icon).Style(s.TextColor(t.Muted))
				if o.Chips != nil {
					o.Chips()
				}
				ti := ui.TextInputBase(query).Placeholder(o.Placeholder)
				if o.OnKey != nil {
					ti.OnTextKey(o.OnKey)
				}
				if o.Keys != nil {
					on := o.KeysOn
					if on == nil {
						on = func() bool { return true }
					}
					ti.ReadOnly(on).OnKey(func(ev ui.KeyEvent) bool { return on() && o.Keys(ev.Mods, ev.Key) })
				}
				in = ti.Label(o.Label).FocusRing(false).AutoFocus().Style(s.Grow(1), s.FontSize(t.Text.Sm))
				IconButton("x", o.Close, ButtonOpts{Variant: Ghost, Size: SizeSm}).OnClick(func() { open.Set(false) })
			})
		}
		if head != nil {
			ui.Row().KeepFocus().Style(s.NoShrink(true), s.Padding(0, th.Space(3), th.Space(2), th.Space(3))).Children(head)
		}
		if body != nil {
			ui.ScrollView().Style(s.Shrink(1), s.Grow(1), s.BorderColor(t.Border), s.BorderWidth(theme.Hairline, 0, 0, 0)).Children(func() {
				ui.Column().Role(ui.RoleList).KeepFocus().Label(o.Label).Style(s.Padding(th.Space(2)), s.Gap(th.Space(0.5))).Children(body)
			})
			ui.Watch(paletteSel.Get, func(row, _ ui.Element) { in.ActiveDescendant(row) })
		}
		if len(o.Hints) > 0 {
			ui.Row().Style(s.NoShrink(true), s.Gap(th.Space(4)), s.Align(s.Center), s.Padding(th.Space(2), th.Space(4)), s.BorderColor(t.Border), s.BorderWidth(theme.Hairline, 0, 0, 0)).Children(func() {
				for _, h := range o.Hints {
					hint := func() {
						Kbd(h.Key)
						Text(h.Label, t.Text.Xs).Style(s.TextColor(t.Muted))
					}
					if h.OnClick != nil {
						ui.Spacer()
						Pressable(PressableOpts{OnClick: h.OnClick}).Label(h.Label).Style(s.Gap(th.Space(1.5)), s.Align(s.Center), s.Padding(th.Space(0.5), th.Space(1)), s.Margin(0, -th.Space(1)), s.Radius(t.Radius.Md)).Children(hint)
					} else {
						ui.Row().Style(s.Gap(th.Space(1.5)), s.Align(s.Center)).Children(hint)
					}
				}
			})
		}
	})
}

// PalettePreview is a card 8px off a Palette's right edge, level with the
// selected PaletteRow, which it follows; body builds its content for that
// row, anew as the selection moves. Make it after the Palette.
func PalettePreview(body func()) {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	ui.DynamicOn(paletteSel.Get, func(row ui.Element) {
		if row == (ui.Element{}) || !row.Valid() {
			return
		}
		// The row stops the list's 8px padding short of the panel's edge.
		ui.AttachTo(row, ui.Placement{Side: ui.SideRight, Align: s.Start, Offset: th.Space(4)}, func(card ui.Element) {
			popoverCard(card)
			card.Style(s.Width(th.Space(72)), s.Gap(th.Space(2))) // the design's 8, not a popover card's 10
			body()
		})
	})
}

// PaletteRow is a one-line result of a Palette for content the caller
// builds: an option of its list, tinted while selected (followed). Give it
// its Label, Gap and Children.
func PaletteRow(selected func() bool) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	b := ui.ButtonBase().Role(ui.RoleListItem).Selected(selected).Style(s.Justify(s.Start), s.Align(s.Center), s.Height(th.Space(9)), s.Padding(0, th.Space(2.5), 0, th.Space(2.5)), s.Radius(t.Radius.Lg), s.TextColor(t.Foreground), // not a Selected button's inverted text: the tint is light
		s.When(selected, s.Background(t.HoverTint)))
	ui.Watch(selected, func(on, _ bool) {
		if on {
			paletteSel.Set(b)
		}
	})
	ui.OnCleanup(func() {
		if paletteSel.Peek() == b {
			paletteSel.Set(ui.Element{})
		}
	})
	return b
}

// PaletteChip is a filter set in a Palette's search row: its label and a
// button, named remove, which it returns for the caller's OnClick.
func PaletteChip(label, remove string) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	var x ui.Element
	ui.Row().Style(s.NoShrink(true), s.Align(s.Center), s.Gap(th.Space(0.5)), s.Height(th.Space(6)), s.Padding(0, th.Space(0.5), 0, th.Space(2)), s.Radius(t.Radius.Md), s.Background(t.HoverTint)).Children(func() {
		Text(label, t.Text.Xs).Style(s.SingleLine(true))
		x = IconButton("x", remove, ButtonOpts{Variant: Ghost, Size: SizeMini})
	})
	return x
}

// PaletteAvatar is the 24 avatar leading a PaletteRow: image, once its sender's
// is read and allowed, else the initial of name.
func PaletteAvatar(name string, image ui.ImageSource) ui.Element {
	c := ui.Current()
	t, size := theme.Of(), ui.Untrack(c.Theme).Space(6)
	if image == nil {
		return AvatarSized(name, size)
	}
	return ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Radius(t.Radius.Lg), s.Overflow(s.Clip), s.Background(t.MarkTile)).Label(name).Children(func() {
		ui.Image(func() ui.ImageSource { return image }).Fit(ui.Cover).Style(s.Width(size), s.Height(size))
	})
}
