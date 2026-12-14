package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/godwit-email/godwit/core"
)

// An avatar decodes to at most kit.AvatarMaxSide pixels a side: a 1,024-pixel
// photo shown at 72 DIP holds 256 KB, not 4 MB, as the mail list keeps one
// per sender. A small one keeps its size.
func TestAvatarImageBounded(t *testing.T) {
	encode := func(side int) []byte {
		img := image.NewNRGBA(image.Rect(0, 0, side, side))
		for y := range side {
			for x := range side {
				img.Set(x, y, color.NRGBA{uint8(x), uint8(y), 128, 255})
			}
		}
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	big, small := encode(1024), encode(64)
	for _, c := range []struct {
		data []byte
		want int
	}{{big, 256}, {small, 64}} {
		img, err := avatarImage(core.Avatar{Format: "png", Data: c.data})
		if err != nil {
			t.Fatal(err)
		}
		if w, h := ui.ImageSize(img); int(w) != c.want || int(h) != c.want {
			t.Errorf("a %d-byte avatar shows at %.0f×%.0f, want %d a side", len(c.data), w, h, c.want)
		}
	}
	// What twenty large avatars hold.
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	keep := make([]ui.ImageSource, 20)
	for i := range keep {
		keep[i], _ = avatarImage(core.Avatar{Format: "png", Data: big})
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(keep)
	t.Logf("20 avatars of 1024 px hold %d KB", (int64(after.HeapAlloc)-int64(before.HeapAlloc))>>10)
}

// An icon of a file type or an account's upload decodes within the same
// bound: such a bitmap may be of any size.
func TestDecodeIconBounded(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 1024, 512))); err != nil {
		t.Fatal(err)
	}
	icon := decodeIcon("image/png", b.Bytes())
	if icon == nil {
		t.Fatal("a 1,024 × 512 PNG icon did not decode")
	}
	if w, h := ui.ImageSize(icon); int(w) != 256 || int(h) != 128 {
		t.Errorf("a 1,024 × 512 icon shows at %.0f × %.0f, want 256 × 128", w, h)
	}
}
