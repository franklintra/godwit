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
