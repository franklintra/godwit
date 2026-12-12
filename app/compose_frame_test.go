package app

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	strs "github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/theme"
)

// stubView stands in for the compose page's web view: the Tester places it
// and calls nothing on it.
type stubView struct{ ui.NativeWebView }

// uiPost is a ComposeFrame's post in a Tester: what it posts runs on the
// Tester's UI thread, at its next frame; n counts the posts.
type uiPost struct {
	ctx *ui.Context
	n   int
}

func (p *uiPost) post(fn func()) { p.n++; p.ctx.Post(fn) }

// view is v, which tells p its window.
func (p *uiPost) view(v func()) func() { return func() { p.ctx = ui.Current(); v() } }

// A compose window's native layer: the title bar names the draft and its save
// state above the page, and the page's toasts sit in the window's bottom
// right corner, 16 in, whatever the page draws there.
func TestComposeFrame(t *testing.T) {
	h := newHarness(t)
	p := &uiPost{}
	f := NewComposeFrame(&stubView{}, p.post)
	tt := newTester(t, p.view(h.app.ComposeView(f)), 860, 720)
	f.SetTitleBar("Re: Q4 partnership proposal", "草稿已保存 · 11:42")
	tt.Frame()
	title, ok := tt.Find("Re: Q4 partnership proposal")
	if !ok || !tt.HasText("草稿已保存 · 11:42") {
		t.Fatalf("no title bar: %q", tt.Texts())
	}
	ox, oy := f.Origin()
	if float32(oy) < title.Y+title.H || ox != 0 {
		t.Fatalf("the page at (%d, %d) is not under the title bar %v", ox, oy, title)
	}

	f.Toast(kit.ToastError, "出错了：boom")
	for range 3 {
		tt.Frame()
	}
	tt.Advance(2 * theme.MotionBase)
	msg, ok := tt.Find("出错了：boom")
	if !ok {
		t.Fatalf("no toast: %q", tt.Texts())
	}
	right, bottom := float32(860-16), float32(720-16)
	if msg.Y+msg.H > bottom || msg.Y+msg.H < bottom-80 || msg.X+msg.W > right || msg.X < right-theme.ToastWidth {
		t.Errorf("toast text at %v, want it in the 360 wide toast in the corner (%v, %v)", msg, right, bottom)
	}
	if p.n < 2 {
		t.Errorf("the setters asked for %d frames, want one each", p.n)
	}
	shoot(t, tt, "ComposeFrame.png")
}

// sendLater asks f's send later at at, as the page does, and draws tt until
// the dialog shows; the answer comes on the channel.
func sendLater(t *testing.T, tt *ui.Tester, f *ComposeFrame, at time.Time) chan int64 {
	t.Helper()
	got := make(chan int64, 1)
	go func() { got <- f.SendLater(at.UnixMilli()) }()
	for range 200 {
		tt.Frame()
		if tt.HasText("定时发送") {
			tt.Advance(2 * theme.MotionBase)
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no send later dialog: %q", tt.Texts())
	return nil
}

// answer is what the page got, once the dialog closed.
func answer(t *testing.T, tt *ui.Tester, got chan int64) int64 {
	t.Helper()
	tt.Frame()
	select {
	case at := <-got:
		return at
	case <-time.After(5 * time.Second):
		t.Fatal("the page got no answer")
		return 0
	}
}

// Send later from a compose window: the page's call opens the native dialog
// at the page's time, which says only a running Godwit sends; a day and a
// time picked and 定时发送 give the page that time, 取消 gives it 0, and a
// time already past is refused in the readout, the page still waiting.
func TestComposeSendLater(t *testing.T) {
	h := newHarness(t) // its clock: 9:00 on Friday 9 October 2026
	p := &uiPost{}
	f := NewComposeFrame(&stubView{}, p.post)
	tt := newTester(t, p.view(h.app.ComposeView(f)), 1440, 900)
	tt.SetLocale("zh-Hans")
	tt.SetRegion(i18n.RegionFor("zh-Hans"))
	tt.Frame()

	got := sendLater(t, tt, f, time.Date(2026, 10, 9, 10, 0, 0, 0, time.Local))
	if !tt.HasText("今天 · 10月9日周五 10:00") || !tt.HasText(strs.T("compose.send_later.note")) {
		t.Fatalf("texts %q", tt.Texts())
	}
	shoot(t, tt, "SendLater-light.png")
	if err := tt.Click("2026年10月12日"); err != nil {
		t.Fatal(err)
	}
	face, ok := tt.AccessByRole(ui.RoleSlider, "时间")
	if !ok {
		t.Fatal("no clock face")
	}
	tt.ClickAt(ui.Point{X: face.Bounds.X + face.Bounds.W/2, Y: face.Bounds.Y + face.Bounds.H*0.1}) // the minute hand, at 12
	tt.Key(0, ui.KeyUp)
	if err := tt.Click("定时发送"); err != nil {
		t.Fatal(err)
	}
	if at, want := answer(t, tt, got), time.Date(2026, 10, 12, 11, 0, 0, 0, time.Local); at != want.UnixMilli() {
		t.Errorf("scheduled %v, want %v", time.UnixMilli(at), want)
	}

	got = sendLater(t, tt, f, time.Date(2026, 10, 9, 10, 0, 0, 0, time.Local))
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if at := answer(t, tt, got); at != 0 {
		t.Errorf("cancelled, the page got %v, want 0", at)
	}

	got = sendLater(t, tt, f, time.Date(2026, 10, 9, 8, 0, 0, 0, time.Local))
	if err := tt.Click("定时发送"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("请选择一个将来的时间。") {
		t.Errorf("a past time is not refused: %q", tt.Texts())
	}
	select {
	case at := <-got:
		t.Fatalf("a past time gave the page %v", time.UnixMilli(at))
	default:
	}
	tt.Key(0, ui.KeyEscape)
	if at := answer(t, tt, got); at != 0 {
		t.Errorf("escaped, the page got %v, want 0", at)
	}

	tt.SetDark(true)
	got = sendLater(t, tt, f, time.Date(2026, 10, 9, 10, 0, 0, 0, time.Local))
	shoot(t, tt, "SendLater-dark.png")
	// Closed: a Tester never closes, and the dialog open would count for the next test's windows (kit.DialogShown).
	tt.Key(0, ui.KeyEscape)
	answer(t, tt, got)
}

// Send later writes the month and the weekdays in the interface language,
// as its readout, whatever the regional formats; the week starts on the
// region's first day, as mygo's own calendar has it.
func TestComposeSendLaterLanguage(t *testing.T) {
	h := newHarness(t) // the interface in zh-Hans
	p := &uiPost{}
	f := NewComposeFrame(&stubView{}, p.post)
	tt := newTester(t, p.view(h.app.ComposeView(f)), 1440, 900)
	tt.SetRegion(i18n.Region{Locale: "en-US", FirstWeekday: time.Sunday, HourCycle: 12})
	tt.Frame()
	sendLater(t, tt, f, time.Date(2026, 10, 9, 10, 0, 0, 0, time.Local))
	for _, s := range []string{"今天 · 10月9日周五 10:00", "2026年10月", "周日", "周一"} {
		if !tt.HasText(s) {
			t.Errorf("no %q in %q", s, tt.Texts())
		}
	}
	sun, _ := tt.Find("周日")
	mon, _ := tt.Find("周一")
	if sun.X >= mon.X {
		t.Errorf("周日 at %v, 周一 at %v: the week does not start on the region's Sunday", sun.X, mon.X)
	}
	if _, ok := tt.AccessNamed("2026年10月12日"); !ok {
		t.Errorf("the days are not named in the interface language: %q", tt.Texts())
	}
}

// A compose window closed with send later open answers the page's call
// with 0, and draws no dialog after.
func TestComposeSendLaterWindowClosed(t *testing.T) {
	h := newHarness(t)
	p := &uiPost{}
	f := NewComposeFrame(&stubView{}, p.post)
	tt := newTester(t, p.view(h.app.ComposeView(f)), 1440, 900)
	tt.SetLocale("zh-Hans")
	tt.Frame()
	got := sendLater(t, tt, f, time.Date(2026, 10, 9, 10, 0, 0, 0, time.Local))
	f.Close()
	if at := answer(t, tt, got); at != 0 {
		t.Errorf("closed, the page got %v, want 0", at)
	}
	tt.Advance(2 * theme.MotionBase)
	if tt.HasText("定时发送") {
		t.Error("the dialog stays after the window closed")
	}
}

// shoot saves tt's image as name in $GODWIT_SHOTS, when it is set.
func shoot(t *testing.T, tt *ui.Tester, name string) {
	if dir := os.Getenv("GODWIT_SHOTS"); dir != "" {
		out, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		if err := png.Encode(out, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
}
