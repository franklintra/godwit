package kit

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/theme"
)

// TabsLook is how a Tabs list is drawn.
type TabsLook uint8

const (
	TabsSegmented TabsLook = iota // a hover-tinted track, the chosen tab raised on the background
	TabsUnderline                 // a hairline under the tabs, the chosen one over a primary line
	TabsPill                      // tabs on no track, the chosen one tinted: a palette's kinds
)

// TabsOpts say how a Tabs list looks.
type TabsOpts struct {
	Look TabsLook
	Fill bool // segmented only: across its row, every tab the same width
}

// TabItem is a tab: its label, and the icon before it if Icon is set.
type TabItem struct{ Icon, Label string }

// TabLabels are the items of tabs that have labels alone.
func TabLabels(labels ...string) []TabItem {
	items := make([]TabItem, len(labels))
	for i, l := range labels {
		items[i].Label = l
	}
	return items
}

// tabPill is the raised background of a segmented tab list's chosen segment:
// one per list, told apart by its sel, so that it slides from the segment
// left to the one chosen. tabLine is an underlined list's line, sliding the
// same way; tabContent is the icon and name of a list's i-th tab where
// every one has an icon, which slide from where they were as the pill does.
type (
	tabPill    struct{ sel *ui.Signal[int] }
	tabLine    struct{ sel *ui.Signal[int] }
	tabContent int
)

// Tabs is a tab list choosing sel among items, one Tab stop whose arrow keys,
// Home and End move the choice; OnChange on it reports a new one. A segmented
// list is a track 32 high at radius-lg, its tabs 28 at radius-md in 500, the
// chosen one on the background under ShadowSm. An underlined one is tabs 32
// high over a hairline, muted at 400, the chosen one in the foreground at 500
// over a 2 px primary line. A pill list's tabs are 28 high in xs, the chosen
// one tinted.
//
// An item's icon is muted line style before its label, the foreground when
// chosen (the fill style in a segmented list). A hugging segmented list whose
// items all have icons shows only the chosen one's label: the others are 28
// wide icon-only tabs named by a tooltip, in the foreground on hover.
//
// The labels of a segmented list are a row of their own over its tabs: an
// absolute element paints over its siblings, and the pill sliding past would
// cover the labels of the tabs before it. The tabs of an icon-only list take
// their new widths at once, so that what slides heads for where it ends.
func Tabs(sel *ui.Signal[int], o TabsOpts, items []TabItem) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	tabs := ui.TabsBase(sel)
	segmented := o.Look == TabsSegmented
	iconOnly := segmented && !o.Fill && !slices.ContainsFunc(items, func(it TabItem) bool { return it.Icon == "" })
	gap := th.Space(1.5)
	motion := ui.Animation{Duration: theme.MotionBase, Ease: ui.EaseOut}

	// seg sizes a segmented tab and the label drawn over it alike: 28 in the
	// track's Space(0.5), a 32 control, at 500 chosen or not, so that
	// choosing one moves nothing.
	seg := func(e ui.Element, chosen func() bool) ui.Element {
		e.Style(s.Height(th.Space(7)), s.PaddingX(th.Space(2.5)), s.Align(s.Center), s.Justify(s.Center), s.FontWeight(500), s.Gap(gap))
		if o.Fill {
			e.Style(s.Grow(1), s.Basis(0))
		}
		if iconOnly { // the icon in 28 unchosen, its name after it chosen
			e.Style(s.Padding(0, gap, 0, gap), s.When(chosen, s.Padding(0, th.Space(2.5), 0, gap)))
		}
		return e
	}
	content := func(it TabItem, chosen func() bool, unseen bool) {
		if it.Icon != "" {
			icon := func(svg *ui.SVG) {
				ui.Icon(svg).Style(s.Width(theme.Icon), s.Height(theme.Icon), s.NoShrink(true)).PassThrough(true)
			}
			if segmented {
				ui.Show(chosen, func() { icon(icons.Fill(it.Icon)) }, func() { icon(icons.Get(it.Icon)) })
			} else {
				icon(icons.Get(it.Icon))
			}
		}
		label := func() {
			l := ui.Text(it.Label).Style(s.SingleLine(true), s.NoShrink(true)).PassThrough(true)
			if unseen {
				l.Role(ui.RoleNone)
			}
		}
		if iconOnly {
			ui.Show(chosen, label)
		} else {
			label()
		}
	}

	list := tabs.List
	switch o.Look {
	case TabsSegmented:
		list.Style(s.Padding(th.Space(0.5)), s.Gap(th.Space(0.5)), s.Radius(t.Radius.Lg), s.Background(tint(t, 1)))
		if iconOnly {
			list.Style(s.Overflow(s.Clip), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: theme.MotionBase}, Size: true}))
		}
	case TabsUnderline:
		list.Style(s.Gap(th.Space(1)), s.BorderColor(t.Border), s.BorderWidth(0, 0, theme.Hairline, 0))
	case TabsPill:
		list.Style(s.Gap(th.Space(1)))
	}
	hovered := make([]*ui.Signal[bool], len(items))
	for i := range hovered {
		hovered[i] = ui.NewSignal(false)
	}
	return list.Children(func() {
		for i, it := range items {
			chosen := func() bool { return sel.Get() == i }
			tab := tabs.Tab().Label(it.Label).Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(gap)).OnHover(hovered[i].Set)
			switch o.Look {
			case TabsSegmented:
				seg(tab, chosen).Style(s.Radius(t.Radius.Md)) // its corner is the track's less that inset
				if iconOnly {                                 // named by its tooltip, but the chosen one, whose name shows
					tooltipIf(tab, it.Label, true, func() bool { return !chosen() })
				}
				tab.Children(func() {
					ui.Row().Style(s.Gap(gap), s.Align(s.Center), s.Opacity(0)).Children(func() { content(it, chosen, true) }) // sizes the tab unseen
					ui.Show(chosen, func() {
						pill := ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Radius(t.Radius.Md), s.Background(t.Background)).PassThrough(true)
						Elevate(pill, theme.ShadowSm).Style(ui.Animate(&ui.Transition{Animation: motion, Position: true, Size: true, Colors: true, Shadow: true, Match: tabPill{sel}}))
					})
				})
			case TabsUnderline:
				// every tab keeps the 2 px border (transparent unless chosen) so choosing one shifts nothing
				tab.Style(s.Height(th.Space(8)), s.PaddingX(th.Space(3)), s.FontSize(t.Text.Sm), s.TextColor(t.Muted), s.BorderColor(t.Border.Alpha(0)), s.BorderWidth(0, 0, theme.TabUnderline, 0),
					s.When(chosen, s.FontWeight(500), s.TextColor(t.Foreground)))
				tab.Children(func() {
					content(it, chosen, false)
					ui.Show(chosen, func() { // over the tab's own clear border, where the line was
						ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(-theme.TabUnderline), s.Height(theme.TabUnderline), s.Background(t.Primary), ui.Animate(&ui.Transition{Animation: motion, Position: true, Size: true, Colors: true, Shadow: true, Match: tabLine{sel}})).PassThrough(true)
					})
				})
			case TabsPill:
				tab.Style(s.Height(th.Space(7)), s.PaddingX(th.Space(2.5)), s.Radius(t.Radius.Md), s.FontSize(t.Text.Xs), s.TextColor(t.Muted), colors(theme.MotionFast),
					s.When(chosen, s.Background(t.HoverTint), s.TextColor(t.Foreground)))
				tab.Children(func() { content(it, chosen, false) })
			}
		}
		if !segmented {
			return
		}
		over := ui.Row().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Padding(th.Space(0.5)), s.Gap(th.Space(0.5))).PassThrough(true)
		if o.Fill {
			over.Style(s.Right(0))
		}
		over.Children(func() {
			// Made anew for each choice, so that a new one appears and slides
			// from where its Match was, clipping the name as it widens.
			ui.DynamicOn(sel.Get, func(cur int) {
				for i, it := range items {
					chosen := func() bool { return i == cur }
					e := seg(ui.Row(), chosen).Style(s.TextColor(t.Muted)).PassThrough(true)
					if i == cur {
						e.Style(s.TextColor(t.Foreground))
					} else if iconOnly {
						e.Style(s.When(hovered[i], s.TextColor(t.Foreground)))
					}
					if iconOnly {
						e.Style(s.Overflow(s.Clip), ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: theme.MotionBase}, Position: true, Size: true, Match: tabContent(i)}))
					}
					e.Children(func() { content(it, chosen, false) })
				}
			})
		})
	})
}
