package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// ResizerOpts are a Resizer's grip: Gap is the gap between the panes it sits
// in, or, Over, its width riding second's edge with no gap (so a sidebar's
// scroll bar sits right along the content panel's border). Label names it,
// and shows beside it on hover. OnMove hears the grip moved by d: a drag, or
// an arrow key while it has the focus; the caller changes and clamps the
// size. OnEnd hears a drag or a key's move end, the time to save; OnClick, a
// click that moved nothing. OnStep, if set, hears an arrow key's move in
// their place.
type ResizerOpts struct {
	Gap     float32
	Over    bool
	Label   string
	OnClick func()
	OnMove  func(d float32)
	OnEnd   func()
	OnStep  func(d float32)
}

// Resizer is first, size wide (followed), beside second, with a grip between
// them that the user drags (or, focused, moves with the arrows), as Claude's:
// hovered, dragged or focused, a GripWidth line of the foreground at 20%
// shows down the gap's middle.
func Resizer(size func() float32, o ResizerOpts, first, second func()) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	gap := o.Gap
	ui.Row().Style(s.Grow(1), s.Align(s.Stretch)).Children(func() {
		// ClipX, not Clip: the panes clip a sliding sidebar sideways; clipped below too, they would cut off a panel's ShadowXs.
		ui.Column().Style(s.Width(size), s.NoShrink(true), s.Overflow(s.ClipX)).Children(first)
		buildGrip := func() {
			grip := ui.Box().Group().Style(s.Width(gap), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorResizeEW)).Focusable().Role(ui.RoleSplitter).Label(o.Label)
			if o.Over {
				grip.Style(s.Position(s.Absolute), s.Left(func() float32 { return size() - gap/2 }), s.Top(0), s.Bottom(0))
			}
			move := func(d float32) {
				if d != 0 && o.OnMove != nil {
					o.OnMove(d)
				}
			}
			end := func() {
				if o.OnEnd != nil {
					o.OnEnd()
				}
			}
			var last float32
			moved := false
			grip.OnPointer(func(ev ui.PointerEvent) {
				switch ev.Kind {
				case ui.PointerPress:
					last, moved = ev.Window.X, false
				case ui.PointerMove:
					d := ev.Window.X - last
					last = ev.Window.X
					moved = moved || d != 0
					move(d)
				case ui.PointerRelease, ui.PointerCancel:
					switch {
					case moved:
						end()
					case ev.Kind == ui.PointerRelease && o.OnClick != nil:
						o.OnClick()
					}
				}
			})
			step := func(d float32) {
				if o.OnStep != nil {
					o.OnStep(d)
					return
				}
				move(d)
				end()
			}
			grip.OnShortcut(0, ui.KeyLeft, func() { step(-th.Space(2.5)) })
			grip.OnShortcut(0, ui.KeyRight, func() { step(th.Space(2.5)) })
			grip.Children(func() {
				// The tip's anchor is the line's own span, not the gap's full height,
				// so the tip shows by the line rather than at the gap's top.
				span := ui.Box().Style(s.Width(gap), s.Height(theme.GripHeight), s.Align(s.Center), s.Justify(s.Center))
				Tooltip(span, o.Label)
				span.Children(func() {
					ui.Box().Style(s.Width(theme.GripWidth), s.Height(theme.GripHeight), s.Radius(t.Radius.Full), s.Background(t.Foreground.Alpha(0.2)),
						s.Opacity(0), s.GroupHover(s.Opacity(1)), s.GroupPressed(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1)))
				})
			})
		}
		if !o.Over {
			buildGrip()
		}
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Overflow(s.ClipX)).Children(second)
		if o.Over {
			buildGrip()
		}
	})
}
