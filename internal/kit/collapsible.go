package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/theme"
)

// Collapsible is a muted, small trigger row with a turning chevron, and panel
// below it while open. It returns the trigger.
func Collapsible(open *ui.Signal[bool], trigger, panel func()) ui.Element {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	parts := ui.CollapsibleBase(open)
	tr := parts.Trigger.Style(s.MinHeight(th.Space(7)), s.PaddingX(th.Space(2)), s.Gap(th.Space(1.5)), s.Radius(controlRadius(th.Space(7))), s.FontSize(t.Text.Xs), s.TextColor(t.Muted),
		s.Justify(s.Start), colors(theme.MotionFast), s.Hover(s.Background(tint(t, 1))))
	tr.Children(func() {
		Chevron(open.Get, theme.IconSm)
		trigger()
	})
	parts.Panel(func(ui.Element) { panel() })
	return tr
}

// Chevron is the arrow of what opens: muted, a quarter turn clockwise while
// open says so, over MotionBase. size is theme.IconXs for a sidebar's rows
// and theme.IconSm for a Collapsible's.
func Chevron(open func() bool, size float32) ui.Element {
	return ui.Icon(icons.Get("chevron-right")).Style(s.Width(size), s.Height(size), s.NoShrink(true), s.TextColor(theme.Of().Muted),
		s.Rotate(func() float32 {
			if open() {
				return 90
			}
			return 0
		}), ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: theme.MotionBase}}))
}
