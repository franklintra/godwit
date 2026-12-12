package app

import (
	"math"
	"math/rand/v2"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// Trimmed from mygo's examples/confetti (MIT): canvas-confetti's defaults,
// thrown up once, squares and circles only, slower and wider to stay in
// the window from the sheet's top.
const (
	confettiCount = 50
	confettiTicks = 200 // sixtieths of a second
	confettiLife  = confettiTicks * time.Second / 60
)

// burst is confetti in the air: the whole burst falls and fades, and in it
// each piece bursts out, tilted, and spins, every motion a pose.
type burst struct {
	fall   s.Transform
	ease   ui.Easing // of the pieces' burst
	pieces []piece
}

type piece struct {
	w, h       float32
	color      int // into confettiColors, picked as it builds to follow the appearance
	circle     bool
	to         s.Transform
	spin       float32 // degrees it turns in its plane
	tilt, turn float32 // how that plane turns from the viewer
}

// confettiColors are the theme's status hues and Primary, in place of
// canvas-confetti's own palette.
func confettiColors(t theme.Tokens) []s.Color {
	return append([]s.Color(nil), t.Success, t.Attention, t.Unread, t.Danger, t.Primary)
}

func newBurst() *burst {
	const decay, ticks, speed = 0.9, float64(confettiTicks), 25.0
	b := &burst{
		fall:   s.Transform{Y: 3 * confettiTicks},
		ease:   decayEase(decay, ticks),
		pieces: make([]piece, confettiCount),
	}
	reach := (1 - math.Pow(decay, ticks)) / (1 - decay) // what the decaying speed adds up to
	spread := 90 * math.Pi / 180
	for i := range b.pieces {
		dir := -math.Pi/2 + spread/2 - rand.Float64()*spread
		v := speed*0.5 + rand.Float64()*speed
		p := piece{
			color:  rand.IntN(5),
			circle: rand.IntN(2) == 0,
			to:     s.Transform{X: float32(math.Cos(dir) * v * reach), Y: float32(math.Sin(dir) * v * reach)},
			tilt:   45 + 40*rand.Float32(),
			turn:   360 * rand.Float32(),
		}
		if p.circle {
			p.w, p.h = 8, 8 // a circle looks the same however it spins
		} else {
			p.w, p.h = 10, 10*(0.5+0.4*rand.Float32())
			turns := (0.6 + 0.8*rand.Float64()) * confettiLife.Seconds()
			if rand.IntN(2) == 0 {
				turns = -turns
			}
			p.spin = float32(turns * 360)
		}
		b.pieces[i] = p
	}
	return b
}

// decayEase is how far a burst has gone, as a fraction of how far it goes,
// t of the way through ticks ticks of its speed keeping decay of itself.
func decayEase(decay, ticks float64) ui.Easing {
	k := math.Log(decay) * ticks
	total := 1 - math.Exp(k)
	return func(t float32) float32 { return float32((1 - math.Exp(k*float64(t))) / total) }
}

// build builds the burst from the centre of anchor, over everything and
// letting the pointer through. It shows where it starts for a frame, then
// heads off.
func (b *burst) build(anchor ui.Element) {
	c := ui.Current()
	t := theme.Of()
	colors := confettiColors(t)
	fall := ui.NewAnimated(0, ui.Animation{Duration: confettiLife, Ease: ui.Linear})
	out := ui.NewAnimated(0, ui.Animation{Duration: confettiLife, Ease: b.ease})
	c.Post(func() { fall.Set(1); out.Set(1) })
	anchorSize := anchor.Size()
	from := func(y bool) func() float32 {
		return func() float32 {
			anchorSize.Get() // where it is once laid out
			x, yy := anchor.LocalToWindow(theme.DoneBadge/2, theme.DoneBadge/2)
			if y {
				return yy
			}
			return x
		}
	}
	group := ui.Box().Style(s.Position(s.Absolute), s.Left(from(false)), s.Top(from(true)), s.Width(theme.Stroke), s.Height(theme.Stroke),
		s.Y(func() float32 { return b.fall.Y * fall.Get() }), s.Opacity(func() float32 { return 1 - fall.Get() })).PassThrough(true)
	group.Children(func() {
		for i := range b.pieces {
			p := &b.pieces[i]
			shape := func(e ui.Element) {
				e.Style(s.Background(colors[p.color]))
				if p.circle {
					e.Style(s.Radius(t.Radius.Full))
				}
			}
			// Spun in a plane tilted away, a piece tumbles.
			e := ui.Box().Style(s.Position(s.Absolute), s.Left(-p.w/2), s.Top(-p.h/2), s.Width(p.w), s.Height(p.h),
				s.X(func() float32 { return p.to.X * out.Get() }), s.Y(func() float32 { return p.to.Y * out.Get() }),
				s.RotateX(p.tilt), s.Rotate(p.turn)).PassThrough(true)
			if p.spin == 0 {
				shape(e)
				continue
			}
			e.Children(func() {
				in := ui.Box().Style(s.Width(p.w), s.Height(p.h), s.Rotate(func() float32 { return p.spin * fall.Get() })).PassThrough(true)
				shape(in)
			})
		}
	})
}
