package kit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// scrollPage is a page made anew as rev changes: a scroll container 200 high
// holding a 300 high spacer, a marker, and 300 more, the container made by
// track. Where the marker is says how far the container is scrolled.
func scrollPage(rev *ui.Signal[int], track func(el ui.Element, r int) ui.Element) func() {
	return themed(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.DynamicOn(rev.Get, func(r int) {
				track(ui.ScrollView().Style(s.Height(200)), r).Children(func() {
					ui.Box().Style(s.Height(300), s.NoShrink(true))
					ui.Text("marker").Style(s.NoShrink(true))
					ui.Box().Style(s.Height(300), s.NoShrink(true))
				})
			})
		})
	})
}

// A scroll container made anew starts where the one it replaces was scrolled
// to, until its key changes or the keeper is reset; made without a keeper, it
// starts at its top, as MyGo makes it.
func TestScrollKeeper(t *testing.T) {
	var keep ScrollKeeper
	key := "a"
	rev := ui.NewSignal(0)
	tt := ui.NewTester(scrollPage(rev, func(el ui.Element, r int) ui.Element {
		if r == 99 { // not kept
			return el
		}
		return keep.Track(el, key)
	}), 300, 220)
	y := func() float32 {
		t.Helper()
		r, ok := tt.Find("marker")
		if !ok {
			t.Fatal("no marker")
		}
		return r.Y
	}
	top := y()
	tt.Scroll(ui.Point{X: 100, Y: 100}, 0, 150)
	tt.Frame()
	scrolled := y()
	if scrolled >= top-100 {
		t.Fatalf("the wheel moved the marker from %v to %v", top, scrolled)
	}
	for r := 1; r <= 3; r++ {
		rev.Set(r)
		tt.Frame()
		if got := y(); got != scrolled {
			t.Fatalf("made anew %d times: marker at %v, want %v", r, got, scrolled)
		}
	}
	key = "b"
	rev.Set(4)
	tt.Frame()
	if got := y(); got != top {
		t.Fatalf("another key: marker at %v, want %v at the top", got, top)
	}
	tt.Scroll(ui.Point{X: 100, Y: 100}, 0, 150)
	tt.Frame()
	keep.Reset()
	rev.Set(5)
	tt.Frame()
	if got := y(); got != top {
		t.Fatalf("after Reset: marker at %v, want %v at the top", got, top)
	}
	tt.Scroll(ui.Point{X: 100, Y: 100}, 0, 150)
	tt.Frame()
	rev.Set(99) // the same page without the keeper
	tt.Frame()
	if got := y(); got != top {
		t.Fatalf("without a keeper: marker at %v, want %v at the top", got, top)
	}
}
