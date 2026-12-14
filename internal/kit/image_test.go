package kit

import (
	"bytes"
	"image"
	"image/png"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/theme"
)

// A long mail's page, screenshot under a frosted dialog, is as tall as the
// mail: the still the window is given of it stays within MaxBitmapSide, as
// a GPU texture must (Metal aborted the app on a 1,392 × 20,214 still), and
// keeps the page's proportions.
func TestTallPageStillWithinTextureLimit(t *testing.T) {
	const pw, ph = 1392, 20214
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, pw, ph))); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var made ui.ImageSource // the still's bitmap, set as it decodes off the UI thread
	decode := decodeStill
	decodeStill = func(b []byte) (ui.ImageSource, error) {
		src, err := decode(b)
		if err == nil {
			mu.Lock()
			made = src
			mu.Unlock()
		}
		return src, err
	}
	t.Cleanup(func() { decodeStill = decode })
	madeStill := func() ui.ImageSource {
		mu.Lock()
		defer mu.Unlock()
		return made
	}
	Glass = true
	t.Cleanup(func() { Glass = false })
	page := &fakePage{png: buf.Bytes()}
	open := ui.NewSignal(false)
	tt := ui.NewTester(themed(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { WebView(page).Style(s.Grow(1)) })
		Dialog(open, "T", DialogOpts{Close: "Close"}, nil, nil)
	}), 400, 300)
	tt.Frame()
	open.Set(true)
	// The still decodes off the UI thread, a 28-megapixel PNG (slow under
	// -race), and shows once it is posted back: wait for both by time.
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		tt.Advance(theme.MotionFast)
		if _, live := tt.Find(StandInLabel(page)); madeStill() != nil && !live {
			break
		}
	}
	given := madeStill()
	if given == nil {
		t.Fatalf("no still was made (%d screenshots)", page.shots.Load())
	}
	w, h := ui.ImageSize(given)
	if w > MaxBitmapSide || h > MaxBitmapSide {
		t.Fatalf("the still is %.0f × %.0f pixels, over %d a side", w, h, MaxBitmapSide)
	}
	if h != MaxBitmapSide || w < pw*MaxBitmapSide/ph-1 || w > pw*MaxBitmapSide/ph+1 {
		t.Errorf("the still is %.0f × %.0f, want the page's proportions at %d tall (%d wide)", w, h, MaxBitmapSide, pw*MaxBitmapSide/ph)
	}
	tt.Advance(2 * theme.MotionBase)
	if _, ok := tt.Find(StandInLabel(page)); ok {
		t.Error("the web view still shows under the frosted dialog")
	}
}

// DecodeBitmap keeps a picture within the size asked, and within
// MaxBitmapSide when asked for none; a smaller one keeps its size.
func TestDecodeBitmapBounds(t *testing.T) {
	encode := func(w, h int) []byte {
		var buf bytes.Buffer
		if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	for _, c := range []struct {
		w, h, max    int
		wantW, wantH int
	}{
		{1024, 1024, AvatarMaxSide, 256, 256},
		{64, 48, AvatarMaxSide, 64, 48},
		{20000, 10, 0, MaxBitmapSide, 4},
		{100, 9000, 99999, 91, MaxBitmapSide},
	} {
		bmp, err := DecodeBitmap(encode(c.w, c.h), c.max)
		if err != nil {
			t.Fatal(err)
		}
		if w, h := bmp.Size(); w != c.wantW || h != c.wantH {
			t.Errorf("%d × %d at most %d: %d × %d, want %d × %d", c.w, c.h, c.max, w, h, c.wantW, c.wantH)
		}
	}
}
