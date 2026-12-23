package kit

import (
	"bytes"
	"image"
	"image/png"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// fakePage is a web view whose page screenshots to a 1×1 PNG.
type fakePage struct {
	ui.NativeWebView
	png   []byte
	shots atomic.Int32
}

func (f *fakePage) CapturePage() ([]byte, error) {
	f.shots.Add(1)
	return f.png, nil
}

// tallPage is a page taller than the window: only some rows screenshot.
type tallPage struct {
	fakePage
	rows Rows
}

func (f *tallPage) CaptureVisible() ([]byte, Rows, error) {
	b, err := f.CapturePage()
	return b, f.rows, err
}

// TestVisibleRows: what shows and a margin around it, within the view.
func TestVisibleRows(t *testing.T) {
	for _, c := range []struct {
		y, h, tall float32
		want       Rows
	}{
		{0, 800, 10000, Rows{0, 1000}},
		{5000, 800, 10000, Rows{4800, 1200}},
		{9200, 800, 10000, Rows{9000, 1000}},
		{0, 300, 300, Rows{0, 300}},
		{0, 0, 10000, Rows{}},
		{0, 800, 0, Rows{}},
	} {
		if got := VisibleRows(c.y, c.h, c.tall); got != c.want {
			t.Errorf("VisibleRows(%v, %v, %v) = %v, want %v", c.y, c.h, c.tall, got, c.want)
		}
	}
}

// TestWebViewStillOfRows: a still of some of a page's rows shows where they
// are in the view, and its memory is given back once the dialog closes.
func TestWebViewStillOfRows(t *testing.T) {
	Glass = true
	was := releaseHeap
	released := 0
	releaseHeap = func() { released++ }
	t.Cleanup(func() { Glass, releaseHeap = false, was })
	img := image.NewNRGBA(image.Rect(0, 0, 40, 10))
	for i := range img.Pix {
		img.Pix[i] = 0xff
		if i%4 == 1 || i%4 == 2 {
			img.Pix[i] = 0 // red
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	page := &tallPage{fakePage{png: buf.Bytes()}, Rows{100, 100}}
	open := ui.NewSignal(false)
	tt := ui.NewTester(themed(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { WebView(page).Style(s.Grow(1)) })
		countFrost(open) // frosts, with no panel over the page
	}), 400, 300)
	tt.Frame()
	open.Set(true)
	shown := func() bool { _, ok := tt.Find(StandInLabel(page)); return ok }
	for i := 0; i < 1000 && shown(); i++ {
		tt.Advance(theme.MotionFast)
		time.Sleep(time.Millisecond)
	}
	if shown() {
		t.Fatal("the web view still shows")
	}
	tt.Frame()
	shot := tt.Image()
	scale := shot.Bounds().Dy() / 300
	for y, want := range map[int]bool{50: false, 90: false, 110: true, 190: true, 210: false} {
		r, g, _, _ := shot.At(200*scale, y*scale).RGBA()
		if red := r>>8 > 200 && g>>8 < 60; red != want {
			t.Errorf("row %d shows the still: %v, want %v", y, red, want)
		}
	}
	if released != 0 {
		t.Errorf("released %d times while the still shows", released)
	}
	open.Set(false)
	tt.Frame()
	if !shown() || released != 1 {
		t.Errorf("closed: web view back %v, released %d times, want 1", shown(), released)
	}
}

// TestWebViewShotUnderGlass: while a frosted dialog is up, a screenshot of
// the page stands in for the web view, so the panel has pixels to blur; it
// is taken once, and the web view comes back when the dialog closes.
func TestWebViewShotUnderGlass(t *testing.T) {
	Glass = true
	t.Cleanup(func() { Glass = false })
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	page := &fakePage{png: buf.Bytes()}
	open := ui.NewSignal(false)
	other := &fakePage{png: buf.Bytes()} // another window's page, under no dialog
	tt := ui.NewTester(themed(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { WebView(page).Style(s.Grow(1)) })
		Dialog(open, "T", DialogOpts{Close: "Close"}, nil, nil)
	}), 400, 300)
	ot := ui.NewTester(themed(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { WebView(other).Style(s.Grow(1)) })
	}), 400, 300)
	shows := func(tt *ui.Tester, v ui.NativeWebView) bool {
		_, ok := tt.Find(StandInLabel(v))
		return ok
	}
	tt.Frame()
	if !shows(tt, page) {
		t.Fatal("no web view before the dialog")
	}
	open.Set(true)
	for i := 0; i < 100 && shows(tt, page); i++ {
		tt.Advance(theme.MotionFast)
		time.Sleep(time.Millisecond)
	}
	if shows(tt, page) {
		t.Fatalf("the web view still shows under the frosted dialog (%d screenshots)", page.shots.Load())
	}
	ot.Frame()
	if !shows(ot, other) || other.shots.Load() != 0 {
		t.Errorf("one window's dialog stilled another window's page (%d screenshots)", other.shots.Load())
	}
	tt.Advance(2 * theme.MotionBase)
	if n := page.shots.Load(); n != 1 {
		t.Errorf("%d screenshots, want 1", n)
	}
	open.Set(false)
	tt.Advance(2 * theme.MotionBase)
	if !shows(tt, page) {
		t.Error("the web view did not come back after the dialog")
	}
}
