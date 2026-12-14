package main

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo"
	"github.com/godwit-email/godwit/internal/theme"
)

// fakeWindows is the compose windows as the quit hook sees them.
type fakeWindows struct {
	n  int
	ok bool // what CloseAll reports
}

func (w *fakeWindows) Count() int { return w.n }
func (w *fakeWindows) CloseAll(done func(bool)) {
	if w.ok {
		w.n = 0
	}
	done(w.ok)
}

func TestQuitHookWebThenNative(t *testing.T) {
	quits := 0
	old := quitApp
	quitApp = func() { quits++ }
	t.Cleanup(func() { quitApp = old })
	natives := 0
	ws := &fakeWindows{n: 2}
	resets, kept := 0, 0
	hook := quitHook(ws, func(*mygo.QuitEvent) { natives++ }, func() { resets++ }, func() { kept++ })

	e := &mygo.QuitEvent{}
	hook(e)
	if !e.DefaultPrevented() || natives != 0 || quits != 0 || kept != 1 {
		t.Fatalf("a window kept: prevented %v, native %d, quit %d, kept %d", e.DefaultPrevented(), natives, quits, kept)
	}

	ws.ok = true
	e = &mygo.QuitEvent{}
	hook(e)
	if !e.DefaultPrevented() || natives != 0 || quits != 1 {
		t.Fatalf("all closed: prevented %v, native %d, quit %d", e.DefaultPrevented(), natives, quits)
	}

	e = &mygo.QuitEvent{} // the quit again, with no compose window
	hook(e)
	if natives != 1 || quits != 1 || resets != 2 {
		t.Fatalf("no windows: native %d, quit %d, reset %d", natives, quits, resets)
	}
}

// A quit the native flush ran for, then cancelled by a compose window the
// user kept, flushes again on the next quit instead of closing the App.
func TestQuitCancelledThenNativeFlushesAgain(t *testing.T) {
	old := quitApp
	quitApp = func() {}
	t.Cleanup(func() { quitApp = old })
	var proceed func()
	flushes, closes, quits := 0, 0, 0
	nq := &nativeQuit{beforeClose: func(p func()) { flushes++; proceed = p }, close: func() { closes++ }, quit: func() { quits++ }}
	ws := &fakeWindows{}
	hook := quitHook(ws, nq.onQuit, nq.reset, nil)

	e := &mygo.QuitEvent{} // e.g. the main window's close: no compose window yet
	hook(e)
	if !e.DefaultPrevented() || flushes != 1 {
		t.Fatalf("first quit: prevented %v, flushes %d", e.DefaultPrevented(), flushes)
	}
	proceed() // saved; it quits again
	if quits != 1 || !nq.flushed {
		t.Fatalf("after the flush: quits %d, flushed %v", quits, nq.flushed)
	}

	ws.n = 1 // a compose window opened meanwhile; the user keeps it
	e = &mygo.QuitEvent{}
	hook(e)
	if !e.DefaultPrevented() || closes != 0 {
		t.Fatalf("kept window: prevented %v, closes %d", e.DefaultPrevented(), closes)
	}

	ws.n = 0 // the user edits in the main window, closes the compose window, quits
	e = &mygo.QuitEvent{}
	hook(e)
	if !e.DefaultPrevented() || flushes != 2 || closes != 0 {
		t.Fatalf("next quit: prevented %v, flushes %d, closes %d", e.DefaultPrevented(), flushes, closes)
	}
	proceed()
	e = &mygo.QuitEvent{}
	hook(e)
	if e.DefaultPrevented() || closes != 1 {
		t.Fatalf("flushed quit: prevented %v, closes %d", e.DefaultPrevented(), closes)
	}
}

// A native save still running when a later quit's reset ran (the user then
// kept a compose window) must not quit the App when it completes.
func TestStaleNativeFlushDoesNotQuit(t *testing.T) {
	var proceed func()
	quits := 0
	nq := &nativeQuit{beforeClose: func(p func()) { proceed = p }, close: func() {}, quit: func() { quits++ }}
	e := &mygo.QuitEvent{}
	nq.onQuit(e) // native save starts
	old := proceed
	nq.reset() // a second quit found a compose window; the user kept it
	old()      // the first native save completes
	if quits != 0 || nq.flushed {
		t.Fatalf("stale proceed: quits %d, flushed %v", quits, nq.flushed)
	}
	nq.onQuit(&mygo.QuitEvent{}) // the next quit flushes again and its own proceed quits
	proceed()
	if quits != 1 || !nq.flushed {
		t.Fatalf("fresh proceed: quits %d, flushed %v", quits, nq.flushed)
	}
}

func TestComposeWindowNavigation(t *testing.T) {
	for _, entry := range []string{"mygo://localhost/compose.html", "http://localhost:5173/compose.html"} {
		if !sameDocument(entry, entry) || !sameDocument(entry, entry+"#x") {
			t.Errorf("%s denied itself", entry)
		}
		for _, u := range []string{"https://example.com/", "file:///etc/passwd", "mygo://localhost/other.html", "", "javascript:alert(1)"} {
			if sameDocument(entry, u) {
				t.Errorf("%s allowed %q", entry, u)
			}
		}
	}
	if sameDocument("", "") {
		t.Error("no entry yet allowed a navigation")
	}
}

func TestComposeWindowOptions(t *testing.T) {
	for _, goos := range []string{"darwin", "windows", "linux"} {
		o := composeWindowOptions(goos, micaBuild)
		url := "/compose.html"
		switch goos {
		case "darwin":
			url += "?material" // the main window's material, which the page tints
			if o.Vibrancy != mygo.VibrancySidebar {
				t.Errorf("darwin: vibrancy %q, want the main window's", o.Vibrancy)
			}
		case "windows":
			url += "?material"
			if o.Vibrancy != mygo.VibrancyMica || o.TitleBarHeight != 40 {
				t.Errorf("windows: vibrancy %q barH %d, want mica 40", o.Vibrancy, o.TitleBarHeight)
			}
		}
		if o.URL != url || o.Width != 860 || o.Height != 720 || o.MinWidth != 640 || o.MinHeight != 480 || o.StateKey != "compose" || o.Title != "新邮件" {
			t.Fatalf("%s: options %+v", goos, o)
		}
		want := mygo.TitleBarHiddenInset // matches main window so Windows/Linux draw native caption buttons without a duplicate title bar or menu strip
		if goos == "darwin" {
			want = mygo.TitleBarHidden // the traffic lights over the page's top bar
			if p := o.TrafficLightPosition; p == nil || p.X != trafficLightInset || p.Y != (theme.TopBarHeight-trafficLightSize)/2 {
				t.Errorf("darwin: traffic lights at %+v, want centered in the top bar as the main window's", p)
			}
		}
		if o.TitleBarStyle != want {
			t.Errorf("%s: title bar %q, want %q", goos, o.TitleBarStyle, want)
		}
	}
	// Without Mica (Windows 10) the page covers the window with its own color (#979).
	if o := composeWindowOptions("windows", 19045); o.URL != "/compose.html" || o.Vibrancy != mygo.VibrancyNone || o.TitleBarHeight != 40 {
		t.Errorf("windows 10: url %q vibrancy %q barH %d, want a bare page", o.URL, o.Vibrancy, o.TitleBarHeight)
	}
}

// fakePlaced is a window with a position.
type fakePlaced struct{ x, y int }

func (w *fakePlaced) Position() (int, int) { return w.x, w.y }
func (w *fakePlaced) SetPosition(x, y int) { w.x, w.y = x, y }

func TestComposeWindowCascade(t *testing.T) {
	var c cascade
	first := &fakePlaced{100, 80} // where the saved state put it
	c.place(first)
	if *first != (fakePlaced{100, 80}) {
		t.Fatalf("the first window moved to %+v", *first)
	}
	second := &fakePlaced{100, 80}
	c.place(second)
	if *second != (fakePlaced{124, 104}) {
		t.Fatalf("second at %+v", *second)
	}
	second.SetPosition(300, 200) // the user moves it
	third := &fakePlaced{100, 80}
	c.place(third)
	if *third != (fakePlaced{324, 224}) {
		t.Fatalf("third at %+v, want past the last open one", *third)
	}
	c.closed(third)
	c.closed(second)
	fourth := &fakePlaced{100, 80}
	c.place(fourth)
	if *fourth != (fakePlaced{124, 104}) {
		t.Fatalf("fourth at %+v, want past the first, the last still open", *fourth)
	}
}

func TestQuitHookIsNotARelaunch(t *testing.T) {
	quitHook(&fakeWindows{}, func(*mygo.QuitEvent) {}, func() {}, nil)(&mygo.QuitEvent{})
	if relaunching.Load() {
		t.Fatal("a plain quit counted as a relaunch")
	}
}

// The compose and Wit pages show the window's material through a
// transparent view; Linux has none, and its transparent views blink as the
// pointer moves (#1005): an opaque view in the window's color there.
func TestPageViewOptions(t *testing.T) {
	for _, goos := range []string{"darwin", "windows"} {
		if o := pageViewOptions(goos); !o.Transparent || o.BackgroundColor != "" {
			t.Errorf("%s: %+v, want transparent", goos, o)
		}
	}
	o := pageViewOptions("linux")
	if o.Transparent {
		t.Fatalf("linux: transparent, want opaque (#1005)")
	}
	l, d := theme.Light().Window, theme.Dark().Window
	want := fmt.Sprintf("light-dark(#%02x%02x%02x, #%02x%02x%02x)", l.R, l.G, l.B, d.R, d.G, d.B)
	if o.BackgroundColor != want {
		t.Errorf("linux: background %q, want the window's %q", o.BackgroundColor, want)
	}
}
