package kit

import (
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// soft holds, for each theme, its copy whose accent is the sidebar's selected
// tint and whose row hover is its hover tint.
var soft sync.Map // *ui.Theme → *ui.Theme

// List is ui.List with the selected rows in the sidebar's selected gray and
// the foreground, not mygo's accent (the primary, near-black). mygo styles a
// row from the theme current when it builds it, so the rows' content gets the
// frame's own theme back. A reordered list that chooses no rows keeps the
// accent: the line showing where dragged rows go is drawn in it.
//
// The chosen rows keep that gray whether or not the list has the keyboard
// focus (KeepAccent): since mygo 0.11 an unfocused list otherwise paints them
// in the theme's SurfacePressed, which is Godwit's border color.
func List(c *ui.Context, s *ui.ListState, n int, row func(i int)) ui.Element {
	if s.Reorder != nil && s.Selected == nil && s.Selection == nil {
		return ui.List(c, s, n, row)
	}
	s.KeepAccent = true
	base := c.Theme()
	q, ok := soft.Load(base)
	if !ok {
		t, th := theme.Of(c), *base
		th.Accent, th.AccentText = tint(t, 1.75), t.Foreground
		// Without an explicit InactiveAccent, mygo's fallback mixes AccentText
		// (near-black) toward white, turning this 7% selection gray into a
		// muddy dark gray when the window loses focus. Keep it a softer tint.
		th.InactiveAccent = tint(t, 1.25)
		th.SurfaceHover = tint(t, 1)
		q, _ = soft.LoadOrStore(base, &th)
	}
	c.SetTheme(q.(*ui.Theme))
	defer c.SetTheme(base)
	return ui.List(c, s, n, func(i int) {
		c.SetTheme(base)
		row(i)
		c.SetTheme(q.(*ui.Theme))
	})
}
