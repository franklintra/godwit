// Package kit is Godwit's component set: shadcn/ui Nova looks (neutral) built
// on mygo's *Base widgets. Colors come only from theme.Of(c); variants are
// arguments, not method chains.
package kit

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// tint is the fill of what stands a step off the surface it is on: n steps
// of the foreground's hover tint, which shows on a dialog's frost, on a card
// and on the window's material as it does on white, where one step is the
// hover gray. A solid gray is lighter than a frosted panel and goes unseen
// there. A badge, a tab list's track, a secondary button at rest and a
// chosen choice are one step; hovered and pressed add one each.
func tint(t theme.Tokens, n float32) s.Color {
	if t.HoverTint.Themed() { // Adaptive: its Alpha scales only down
		return theme.Tint(n)
	}
	return t.HoverTint.Alpha(n)
}

// controlRadius is the corner of a control h high: Md under the default 32
// (the 28 and 24 ones), Lg from there, so that a button, an input and a
// select of one height, side by side, round alike.
func controlRadius(h float32) float32 {
	c := ui.Current()
	if h < ui.Untrack(c.Theme).Space(8) {
		return theme.Of().Radius.Md
	}
	return theme.Of().Radius.Lg
}

func colors(d time.Duration) s.Attr {
	return ui.Animate(&ui.Transition{Colors: true, Animation: ui.Animation{Duration: d}})
}
