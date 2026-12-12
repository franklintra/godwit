package kit

import (
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// The kinds of toast, for ui.Toast's Type; "" is a plain one.
const (
	ToastSuccess = "success"
	ToastWarning = "warning"
	ToastError   = "error"
)

// deadlines are the toasts' whose action is only valid until a time (an
// undo with a durable window), by ID: the host hides the action from then on,
// however long the toast itself stays (it stays while hovered). UI thread only.
var deadlines = map[string]time.Time{}

// ToastDeadline makes the action of the toast id valid only until at; add
// the toast after.
func ToastDeadline(id string, at time.Time) { deadlines[id] = at }

// toastClock is the time ToastHost judges deadlines by: the app's clock.
var toastClock = time.Now

// ToastClock sets the clock ToastHost judges deadlines by, the app's;
// without it, the system's.
func ToastClock(now func() time.Time) { toastClock = now }

// anchors are the content panels the toasts sit in the bottom right corner
// of, by window.
var anchors = map[*ui.Context]*anchor{}

// anchor is a ToastAnchor's panel and its size, which ToastHost follows.
type anchor struct {
	panel ui.Element
	size  ui.Reader[ui.Size]
}

// ToastAnchor registers panel, the content panel the toasts sit in the
// bottom right corner of, for the window's ToastHost.
func ToastAnchor(panel ui.Element) {
	c, an := ui.Current(), &anchor{panel, panel.Size()}
	anchors[c] = an
	ui.OnCleanup(func() { // its panel gone, unless a panel made since took its place
		if anchors[c] == an {
			delete(anchors, c)
		}
	})
}

// ToastHost draws the window's toasts (c.Toast, c.AddToast) in the bottom
// right corner (of ToastAnchor's panel), over everything, the newest in
// front and at most three; call it once in the view. The newest never
// moves: the older ones sit behind it, narrower, showing their edge, until
// the pointer over them or the keyboard focus in them (Enter spreads,
// Escape folds) spreads them into a column above it. A toast with a
// ToastDeadline loses its action then. One that goes by itself has no close
// button (Escape closes it); one that stays (Timeout < 0) has, named
// closeLabel (pass the translated "Close"). Its look is always neutral: only
// the leading icon tells a success, warning or error.
func ToastHost(closeLabel string) {
	c := ui.Current()
	ui.OnCleanup(func() { // the window's view gone: forget what kit kept of it
		if n, ok := frostedIn[c]; ok && n.Peek() == 0 {
			delete(frostedIn, c)
		}
	})
	t, th := theme.Of(), ui.Untrack(c.Theme)
	size := c.Size()
	gap := th.Space(2)
	inset := func() (right, bottom float32) {
		right, bottom = th.Space(4), th.Space(4)
		win := size.Get()
		an, ok := anchors[c]
		if !ok {
			return right, bottom
		}
		an.size.Get() // follow the panel as it resizes
		if b := an.panel.Bounds(); b.W > 0 {
			right, bottom = win.Width-(b.X+b.W)+right, win.Height-(b.Y+b.H)+bottom
		}
		return right, bottom
	}
	stack := ui.NewSignalFunc[[]*stacked](nil, nil).OwnedWrite() // oldest first; each toast adds itself as it is made
	over := ui.NewSignal(0)                                      // parts of the stack the pointer is over
	open := ui.NewSignal(false)                                  // spread by the keyboard
	spread := func() bool { return open.Get() || over.Get() > 0 }
	hover := func(st *stacked) func(bool) {
		return func(in bool) {
			if in != st.over {
				st.over = in
				over.Set(over.Peek() + map[bool]int{true: 1, false: -1}[in])
			}
		}
	}
	ui.ToastViewportBase(func(v ui.Element) {
		v.Style(s.Position(s.Absolute), s.Width(theme.ToastWidth), s.Dynamic(func() s.Attr {
			r, b := inset()
			list, h := stack.Get(), float32(0)
			if n := len(list); n > 0 && spread() {
				for _, st := range list {
					h += st.height() + gap
				}
				h -= gap
			} else if n > 0 {
				h = list[n-1].height() + gap*float32(n-1)
			}
			return s.Of(s.Right(r), s.Bottom(b), s.Height(h))
		}))
		// The gaps between spread toasts are the stack's too.
		gaps := &stacked{}
		v.Children(func() {
			ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.ZIndex(-theme.ToastMax-1)).OnHover(hover(gaps))
		})
		// The stack takes the focus first, as a toast's own Escape closes it.
		ui.Watch(func() bool { return len(stack.Get()) > 1 }, func(many, _ bool) { v.TabStop(many) })
		ui.Watch(v.FocusWithin, func(in, _ bool) { open.Set(in) })
		v.OnKey(func(k ui.KeyEvent) bool {
			switch {
			case k.Mods != 0 || len(stack.Peek()) < 2:
				return false
			case k.Key == ui.KeyEscape && open.Peek():
				open.Set(false)
			case k.Key == ui.KeyEnter && !open.Peek():
				open.Set(true)
			default:
				return false
			}
			return true
		})
	}, func(tst ui.ToastParts) {
		me := &stacked{size: tst.Root.Size()}
		stack.Set(append(slices.Clone(stack.Peek()), me))
		ui.OnCleanup(func() {
			hover(me)(false)
			stack.Set(slices.DeleteFunc(slices.Clone(stack.Peek()), func(st *stacked) bool { return st == me }))
		})
		back := func() int { // how many toasts are in front of it
			l := stack.Get()
			return len(l) - 1 - slices.Index(l, me)
		}
		root := tst.Root.Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(gap), s.Padding(th.Space(2), th.Space(2), th.Space(2), th.Space(3)),
			s.TextColor(t.Foreground), s.FontSize(t.Text.Sm), s.Position(s.Absolute),
			s.Dynamic(func() s.Attr {
				b, list := back(), stack.Get()
				switch {
				case b == 0:
					return s.Of(s.Right(0), s.Bottom(0), s.Width(theme.ToastWidth), s.ZIndex(0))
				case !spread():
					in := theme.ToastStackInset * float32(b)
					front := list[len(list)-1].height() // as high as the toast in front
					return s.Of(s.Right(in), s.Bottom(gap*float32(b)), s.Width(theme.ToastWidth-in-in), s.Height(front), s.ZIndex(-b))
				}
				above := float32(0)
				for _, st := range list[len(list)-b:] {
					above += st.height() + gap
				}
				return s.Of(s.Right(0), s.Bottom(above), s.Width(theme.ToastWidth), s.ZIndex(-b))
			}),
			s.Enter(s.Opacity(0), s.Y(gap)), s.Exit(s.Opacity(0)),
			ui.Animate(&ui.Transition{Opacity: true, Pose: true, Position: true, Animation: ui.Animation{Duration: theme.MotionBase, Ease: ui.EaseOut}}))
		root.OnHover(hover(me))
		toastLook(root, t.Radius.Xl)
		ui.Show(func() bool { return back() == 0 || spread() }, func() { toastContent(tst, closeLabel) })
	})
}

// stacked is a toast in ToastHost's stack.
type stacked struct {
	size ui.Reader[ui.Size]
	over bool // the pointer is over it
}

func (st *stacked) height() float32 { return st.size.Get().Height }

// toastContent builds what a toast holds: its icon, its text, its action
// while that is valid, its close button.
func toastContent(tst ui.ToastParts, closeLabel string) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	if icon, color := toastIcon(t, tst.Type); icon != "" {
		iconOf(icon, theme.Icon).Style(s.TextColor(color), s.NoShrink(true))
	}
	ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(th.Space(0.5))).Children(func() {
		if tst.Description == "" {
			Text(tst.Title, t.Text.Sm).Style(s.MaxLines(2))
			return
		}
		Text(tst.Title, t.Text.Sm).Style(s.FontWeight(500), s.MaxLines(1))
		Text(tst.Description, t.Text.Xs).Style(s.TextColor(t.Muted), s.MaxLines(2))
	})
	if tst.Action != "" {
		live := ui.NewSignal(true)
		if at, ok := deadlines[tst.ID]; ok {
			if d := at.Sub(toastClock()); d > 0 {
				c.After(d, func() { live.Set(false) })
			} else {
				live.Set(false)
			}
		}
		ui.Show(live, func() {
			ui.Box().Style(s.Width(theme.Stroke), s.Height(th.Space(5)), s.Background(t.Border), s.NoShrink(true))
			action := tst.ActionButton()
			buttonLook(action, ButtonOpts{Variant: Ghost, Size: SizeSm}).Style(s.NoShrink(true)).Children(func() { ui.Text(tst.Action) })
		})
	}
	if tst.Timeout < 0 {
		closer := tst.CloseButton().Label(closeLabel)
		tooltip(closer, closeLabel, false)
		buttonLook(closer, ButtonOpts{Variant: Ghost, Size: SizeSm}).Style(s.TextColor(t.Muted), s.NoShrink(true)).Children(func() {
			iconOf("x", iconSize(SizeSm, true))
		})
	}
}

// toastIcon is the leading icon of a toast of typ and its color; a plain
// toast has none.
func toastIcon(t theme.Tokens, typ string) (string, s.Color) {
	switch typ {
	case ToastSuccess:
		return "circle-check", t.Success
	case ToastWarning:
		return "triangle-alert", t.WarningText
	case ToastError:
		return "circle-x", t.Danger
	}
	return "", t.Foreground
}
