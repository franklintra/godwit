package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/theme"
)

// LabelChipOpts is a mail label as a chip. Icon is a label icon's name without
// the "label-" prefix; Tip shows on hover. Auto draws the chip the model set:
// the same color, an edge instead of a fill. Display is core.LabelDisplay*:
// "both" (the default; "" too), "icon" or "text".
type LabelChipOpts struct {
	Text, Icon, Tip string
	Display         string
	Color           theme.LabelColor
	Auto            bool
	Menu            func(*ui.Menu) // set: the chip is a button with this menu
	OnRemove        func()         // set: a trailing × named RemoveLabel
	RemoveLabel     string
}

// LabelChip is a mail label's chip: 20 high, its icon and name in the label's color.
func LabelChip(o LabelChipOpts) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	var chip ui.Element
	if o.Menu != nil {
		chip = ui.ButtonBase().Label(o.Text).Menu(o.Menu)
	} else {
		chip = ui.Row()
	}
	showIcon := o.Display != "text" && o.Icon != ""
	showText := o.Display != "icon" && o.Text != ""
	if !showIcon && !showText {
		showText = true
	}
	if !showText {
		chip.Label(o.Text) // an icon-only row chip has no text for screen readers
	}
	right := th.Space(1.5)
	if o.OnRemove != nil {
		right = th.Space(0.5)
	}
	chip.Style(s.Align(s.Center), s.Gap(th.Space(1)), s.Height(theme.LabelChip), s.Padding(0, right, 0, th.Space(1.5)),
		s.Radius(t.Radius.Sm), s.TextColor(o.Color.Text), s.FontSize(t.Text.Xs))
	if o.Auto {
		chip.Style(s.BorderWidth(theme.Stroke), s.BorderColor(o.Color.Edge))
	} else {
		chip.Style(s.Background(o.Color.Fill)).Style(s.BorderWidth(theme.Stroke), s.BorderColor(o.Color.Fill))
	}
	chip.Children(func() {
		if showIcon {
			ui.Icon(icons.Get("label-"+o.Icon)).Style(s.Width(theme.IconXs), s.Height(theme.IconXs))
		}
		if showText {
			ui.Text(o.Text).Style(s.SingleLine(true))
		}
		if o.OnRemove != nil {
			// a tint of the label's own color, deeper pressed
			x := ui.ButtonBase().Label(o.RemoveLabel).Style(s.Width(theme.LabelChipX), s.Height(theme.LabelChipX), s.Radius(t.Radius.Xs), s.Justify(s.Center), s.Align(s.Center), colors(theme.MotionFast),
				s.Hover(s.Background(o.Color.Text.Alpha(0.15))), s.Pressed(s.Background(o.Color.Text.Alpha(0.25))))
			x.OnClick(o.OnRemove)
			x.Children(func() { ui.Icon(icons.Get("x")).Style(s.Width(theme.LabelChipXIcon), s.Height(theme.LabelChipXIcon)) })
		}
	})
	tip := o.Tip
	if !showText && o.Text != "" {
		if tip != "" {
			tip = o.Text + " · " + tip
		} else {
			tip = o.Text
		}
	}
	if tip != "" {
		Tooltip(chip, tip)
	}
	return chip
}
