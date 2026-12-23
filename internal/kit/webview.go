package kit

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/heap"
)

// frostedIn counts, for each window, the overlays open in it whose panel
// frosts what is behind (Glass). Each window keeps its own, so one window's
// dialog stills no other's pages. UI thread only.
var frostedIn = map[*ui.Context]*ui.Signal[int]{}

func frostedOf(c *ui.Context) *ui.Signal[int] {
	n, ok := frostedIn[c]
	if !ok {
		n = ui.NewSignal(0)
		frostedIn[c] = n
	}
	return n
}

// countFrost counts open in the window's frosted overlays while Glass
// frosts them.
func countFrost(open *ui.Signal[bool]) {
	if Glass {
		countOpen(open, frostedOf(ui.Current()))
	}
}

// ShowWebView is how kit shows a web view: ui.WebView. Tests swap in
// StandIn, as the Tester places no web view without a native side.
var ShowWebView = func(v ui.NativeWebView) ui.Element { return ui.WebView(v) }

// StandIn is a box labeled StandInLabel(v) where v's web view would show.
func StandIn(v ui.NativeWebView) ui.Element {
	return ui.Box().Style(s.AlignSelf(s.Stretch)).Label(StandInLabel(v))
}

// StandInLabel is the label of v's StandIn, for Tester.Find.
func StandInLabel(v ui.NativeWebView) string { return fmt.Sprintf("web view %p", v) }

// decodeStill decodes a page's screenshot for the still that stands in for
// it, within MaxBitmapSide: a mail's page is as tall as the mail. A var
// for tests, which look at the bitmap.
var decodeStill = func(png []byte) (ui.ImageSource, error) { return DecodeBitmap(png, 0) }

// releaseHeap is a var for tests.
var releaseHeap = heap.Release

// pageCapturer is a web view that screenshots its page (mygo.WebView).
type pageCapturer interface {
	CapturePage() ([]byte, error)
}

// Rows are the rows of a web view a screenshot has, in DIPs from the view's
// top. The zero Rows are all of them.
type Rows struct{ Y, H float32 }

// rowsCapturer is a web view that screenshots only what shows of its page,
// for one laid out as tall as the page (a mail's body).
type rowsCapturer interface {
	CaptureVisible() ([]byte, Rows, error)
}

// captureMargin is how far above and below what shows a still goes, so that a
// window made larger under its dialog still has the page there.
const captureMargin = 200

// VisibleRows are the rows to screenshot of a view tall DIPs tall which shows
// h of them from y on: those and captureMargin, within the view. None when
// nothing of it shows.
func VisibleRows(y, h, tall float32) Rows {
	top, bottom := max(y-captureMargin, 0), min(y+h+captureMargin, tall)
	if h <= 0 || bottom <= top {
		return Rows{}
	}
	return Rows{top, bottom - top}
}

// capture screenshots v's page; ok is false for a view that cannot.
func capture(v ui.NativeWebView) (shot func() ([]byte, Rows, error), ok bool) {
	switch v := v.(type) {
	case rowsCapturer:
		return v.CaptureVisible, true
	case pageCapturer:
		return func() ([]byte, Rows, error) {
			b, err := v.CapturePage()
			return b, Rows{}, err
		}, true
	}
	return nil, false
}

// pageStill is the screenshot standing in for a page, and the rows it has.
type pageStill struct {
	src  ui.ImageSource
	rows Rows
}

// WebView shows v as ui.WebView does, but while a frosted panel is up a
// screenshot of its page stands in for it: a web view is a native view under
// the window's surface, which a panel's blur cannot see. The page is modal
// behind the panel, so a still of it loses nothing. It is a box the page or
// its still fills: give it its size.
func WebView(v ui.NativeWebView) ui.Element {
	c := ui.Current()
	frosted := frostedOf(c)
	still := ui.NewSignal(pageStill{})
	shoot, can := capture(v)
	gen := 0 // the capture in flight's; the UI thread's alone
	ui.Watch(func() bool { return frosted.Get() > 0 }, func(on, _ bool) {
		gen++
		g := gen
		// Forget the still as nothing frosts, so the next panel sees the page as it is then.
		if still.Peek().src != nil {
			still.Set(pageStill{})
			releaseHeap() // tens of MB of pixels, and as many again to decode them
		}
		if !on || !can {
			return
		}
		go func() {
			b, rows, err := shoot() // waits on the main thread: never on the UI thread
			if err != nil {
				return // the page shows as it is
			}
			src, err := decodeStill(b)
			if err != nil {
				return
			}
			c.Post(func() {
				if g == gen {
					still.Set(pageStill{src, rows})
				} else {
					releaseHeap()
				}
			})
		}()
	})
	fill := s.Of(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0))
	return ui.Box().Style(s.AlignSelf(s.Stretch)).Children(func() {
		ui.Show(func() bool { return still.Get().src != nil }, func() {
			at := fill
			if r := still.Peek().rows; r.H > 0 {
				at = s.Of(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(r.Y), s.Height(r.H))
			}
			ui.Image(func() ui.ImageSource { return still.Get().src }).Fit(ui.Cover).Style(at)
		}, func() {
			ShowWebView(v).Style(fill)
		})
	})
}

// PreparingWebView lays out a live page invisibly, even under a modal: a
// screenshot cannot render the first frame that the reader is waiting for.
func PreparingWebView(v ui.NativeWebView) ui.Element {
	return ShowWebView(v).Style(s.AlignSelf(s.Stretch), s.Opacity(unseenOpacity()))
}

// unseenOpacity hides a page that must still render. GTK 4 draws no widget
// at opacity 0, and WebKitGTK gives a page it does not draw no second
// animation frame, so the page would never report its paint and the reader
// would wait on it for good (#1112). On Linux the page gets the least opacity
// GTK keeps, one step of its 8 bits: too faint to see, but drawn.
func unseenOpacity() float32 {
	if goos == "linux" {
		return 1.0 / 255
	}
	return 0
}
