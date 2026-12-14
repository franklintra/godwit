package main

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/theme"
)

func TestSignInCodeGlassDoesNotCoverBackdrop(t *testing.T) {
	for _, dark := range []bool{false, true} {
		p := &platform{}
		b := &signInBanner{code: core.SignInCode{Code: "aB0012", From: "Godwit Test"}}
		tt := ui.NewTester(func() {
			tokens := theme.Light()
			if dark {
				tokens = theme.Dark()
			}
			theme.Apply(tokens)
			p.signInCodeView(b)
		}, codeBannerWidth, codeBannerHeight)
		if a := tt.Image().RGBAAt(0, 0).A; a != 0 {
			t.Errorf("dark=%v: rounded corner covered the desktop, alpha=%d", dark, a)
		}
		if a := tt.Image().RGBAAt(codeBannerWidth/2, codeBannerHeight-4).A; a == 0 || a > 96 {
			t.Errorf("dark=%v: background should be lightly translucent, alpha=%d", dark, a)
		}
		pixel := tt.Image().RGBAAt(codeBannerWidth/2, codeBannerHeight-4)
		if white := int(pixel.R) + 255 - int(pixel.A); !dark && white < 240 {
			t.Errorf("white backdrop darkened to %d/255", white)
		}
		tt.SetVibrancy(true)
		if a := tt.Image().RGBAAt(codeBannerWidth/2, codeBannerHeight-4).A; a != 0 {
			t.Errorf("dark=%v: card tinted the native blur a second time, alpha=%d", dark, a)
		}
	}
}

func TestSignInCodePosition(t *testing.T) {
	primary := mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 850}
	left := mygo.Rectangle{X: -1920, Y: 0, Width: 1920, Height: 1080}
	displays := []mygo.Display{{WorkArea: primary}, {WorkArea: left}}
	for _, tc := range []struct {
		name  string
		saved *mygo.Point
		want  mygo.Point
	}{
		{"default bottom center", nil, mygo.Point{X: 560, Y: 803}},
		{"user position", &mygo.Point{X: 200, Y: 300}, mygo.Point{X: 200, Y: 300}},
		{"other display", &mygo.Point{X: -1500, Y: 400}, mygo.Point{X: -1500, Y: 400}},
		{"clamp at screen edge", &mygo.Point{X: 1430, Y: 850}, mygo.Point{X: 1120, Y: 827}},
		{"removed display", &mygo.Point{X: 4000, Y: 0}, mygo.Point{X: 560, Y: 803}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := signInCodePosition(primary, displays, tc.saved); got != tc.want {
				t.Fatalf("position %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSignInCodePositionPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "code-position.json")
	if got := loadSignInCodePosition(path); got != nil {
		t.Fatalf("missing position: %+v", got)
	}
	want := mygo.Point{X: -1500, Y: 400}
	if err := saveSignInCodePosition(path, want); err != nil {
		t.Fatal(err)
	}
	if got := loadSignInCodePosition(path); got == nil || *got != want {
		t.Fatalf("reloaded position: %+v", got)
	}
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := loadSignInCodePosition(path); got != nil {
		t.Fatalf("corrupt position: %+v", got)
	}
}

func TestRecentCodeMenuCopiesSelectedCode(t *testing.T) {
	now := time.Date(2026, 11, 5, 14, 32, 0, 0, time.UTC)
	var copied core.SignInCode
	icon := &mygo.MenuIcon{}
	var iconed []int64
	items := recentCodeMenu([]core.SignInCode{
		{MessageID: 1, Code: "aB0012", From: "Login <login@example.com>", ReceivedAt: now},
		{MessageID: 2, Code: "123456", From: "second@example.com", ReceivedAt: now.Add(-3 * time.Minute)},
		{MessageID: 3, Code: "999999", From: "old@example.com", ReceivedAt: now.Add(-15 * time.Minute)},
		{MessageID: 4, Link: "https://www.acme.example/l/1", LinkKind: "signin", From: "Acme <id@acme.example>", ReceivedAt: now},
	}, now, func(code core.SignInCode) *mygo.MenuIcon {
		iconed = append(iconed, code.MessageID)
		return icon
	}, func(code core.SignInCode) { copied = code })
	menu := items[1].Submenu
	justNow := i18n.T("shell.sync.just_now")
	if len(menu) != 3 || menu[0].Label != "aB0012" || menu[0].Subtitle != "Login · "+justNow ||
		menu[1].Label != "123 456" || menu[1].Subtitle != "second@example.com · "+i18n.Plural("shell.sync.minutes_ago", 3) ||
		menu[2].Label != i18n.T("codes.card.signin")+" · acme.example" || menu[2].Subtitle != "Acme · "+justNow {
		t.Fatalf("menu %+v", menu)
	}
	if !slices.Equal(iconed, []int64{1, 2, 4}) || menu[0].Icon != icon {
		t.Fatalf("icons for %v, item %+v", iconed, menu[0])
	}
	menu[1].Click(menu[1], nil)
	if copied.MessageID != 2 || copied.Code != "123456" {
		t.Fatalf("copied %+v", copied)
	}
	menu[2].Click(menu[2], nil)
	if copied.MessageID != 4 {
		t.Fatalf("used %+v", copied)
	}
	empty := recentCodeMenu(nil, now, nil, nil)[1].Submenu
	if len(empty) != 1 || !empty[0].Disabled {
		t.Fatalf("empty menu %+v", empty)
	}
}

func TestShortSenderKeepsTheSubtitleOnOneLine(t *testing.T) {
	if got := shortSender("Acme ID"); got != "Acme ID" {
		t.Fatalf("short sender %q", got)
	}
	got := []rune(shortSender("security@a-very-long-company-name.example"))
	if len(got) != 24 || got[23] != '…' {
		t.Fatalf("long sender %q", string(got))
	}
}

func TestCodeIconPNGIsAnAvatarOfRoundedCorners(t *testing.T) {
	data, err := codeIconPNG("Acme", nil)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 32 || b.Dy() != 32 {
		t.Fatalf("bounds %v", b)
	}
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Fatalf("corner alpha %d", a)
	}
	if _, _, _, a := img.At(3, 16).RGBA(); a == 0 {
		t.Fatal("the avatar's fill is missing")
	}
}

func TestSignInCodesForgetIconsOfExpiredCodes(t *testing.T) {
	p := &platform{}
	code := core.SignInCode{MessageID: 1, From: "a@example.com", ReceivedAt: time.Now()}
	first := p.signInCodeIcon(code)
	if first == nil || p.signInCodeIcon(code) != first {
		t.Fatal("the icon is not kept")
	}
	p.SetSignInCodes([]core.SignInCode{code})
	if p.codeIcons[1] != first {
		t.Fatal("a listed code lost its icon")
	}
	p.SetSignInCodes(nil)
	if len(p.codeIcons) != 0 {
		t.Fatalf("icons %v", p.codeIcons)
	}
}

func TestSignInLinkBannerRenders(t *testing.T) {
	p := &platform{}
	b := &signInBanner{code: core.SignInCode{Link: "https://linear.app/auth/x", LinkKind: "signin", From: "Linear <no-reply@linear.app>"}}
	tt := ui.NewTester(func() {
		theme.Apply(theme.Light())
		p.signInCodeView(b)
	}, codeBannerWidth, codeBannerHeight)
	if a := tt.Image().RGBAAt(0, 0).A; a != 0 {
		t.Errorf("rounded corner covered the desktop, alpha=%d", a)
	}
}

func TestSignInBannerShowsLoadedAvatar(t *testing.T) {
	var buf bytes.Buffer
	red := image.NewRGBA(image.Rect(0, 0, 32, 32))
	draw.Draw(red, red.Bounds(), &image.Uniform{color.RGBA{R: 255, A: 255}}, image.Point{}, draw.Src)
	if err := png.Encode(&buf, red); err != nil {
		t.Fatal(err)
	}
	img, err := ui.DecodeBitmap(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	b := &signInBanner{code: core.SignInCode{Code: "482913", From: "Acme <id@acme.example>"}, avatar: img}
	tt := ui.NewTester(func() {
		theme.Apply(theme.Light())
		(&platform{}).signInCodeView(b)
	}, codeBannerWidth, codeBannerHeight)
	// The avatar is the first 32px square after the 8px padding; the initial would be pale.
	if px := tt.Image().RGBAAt(24, 24); px.R < 200 || px.G > 120 || px.B > 120 {
		t.Fatalf("avatar center %v, want the sender's image", px)
	}
}

func TestSnapSignInCode(t *testing.T) {
	area := mygo.Rectangle{X: 0, Y: 25, Width: 1440, Height: 850} // home is {560, 803}
	for _, tc := range []struct {
		name    string
		in, out mygo.Point
	}{
		{"near the centre line", mygo.Point{X: 572, Y: 400}, mygo.Point{X: 560, Y: 400}},
		{"near home", mygo.Point{X: 550, Y: 790}, mygo.Point{X: 560, Y: 803}},
		{"near home's height only", mygo.Point{X: 700, Y: 800}, mygo.Point{X: 700, Y: 800}},
		{"free", mygo.Point{X: 200, Y: 300}, mygo.Point{X: 200, Y: 300}},
		{"just outside", mygo.Point{X: 560 + codeBannerSnap + 1, Y: 300}, mygo.Point{X: 577, Y: 300}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := snapSignInCode(tc.in, area); got != tc.out {
				t.Fatalf("snap %+v = %+v, want %+v", tc.in, got, tc.out)
			}
		})
	}
}

func TestPointerOnSignInCode(t *testing.T) {
	pos := mygo.Point{X: 560, Y: 803}
	for _, tc := range []struct {
		cursor mygo.Point
		on     bool
	}{
		{pos, true},
		{mygo.Point{X: pos.X + codeBannerWidth - 1, Y: pos.Y + codeBannerHeight - 1}, true},
		{mygo.Point{X: pos.X + codeBannerWidth, Y: pos.Y + 10}, false},
		{mygo.Point{X: pos.X + 10, Y: pos.Y - 1}, false},
	} {
		if got := pointerOnSignInCode(pos, tc.cursor); got != tc.on {
			t.Errorf("pointerOnSignInCode(%+v, %+v) = %v, want %v", pos, tc.cursor, got, tc.on)
		}
	}
}

type fakePlatformSvc struct {
	avatar func(ctx context.Context, id int64, allowRemote bool) (core.Avatar, error)
}

func (f fakePlatformSvc) SenderAvatar(ctx context.Context, id int64, allowRemote bool) (core.Avatar, error) {
	return f.avatar(ctx, id, allowRemote)
}
func (fakePlatformSvc) StoreLatestVersion(context.Context) (string, error) { return "", nil }
func (fakePlatformSvc) Proxy(*url.URL) *url.URL                            { return nil }
func (fakePlatformSvc) Redact(s string) string                             { return s }

func TestSignInAvatarUsesInterface(t *testing.T) {
	var gotID int64
	var gotRemote bool
	svc := fakePlatformSvc{avatar: func(_ context.Context, id int64, allowRemote bool) (core.Avatar, error) {
		gotID, gotRemote = id, allowRemote
		return core.Avatar{Format: "svg", Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 8 8"><rect width="8" height="8" fill="#f00"/></svg>`)}, nil
	}}
	p := &platform{svc: svc}
	if img := signInAvatar(context.Background(), p.svc, 42); img == nil {
		t.Fatal("expected decoded SVG avatar")
	}
	if gotID != 42 || gotRemote {
		t.Fatalf("SenderAvatar(%d, %v), want (42, false)", gotID, gotRemote)
	}
}

func TestSignInAvatarBitmapWithinAvatarSize(t *testing.T) {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 1024, 1024))); err != nil {
		t.Fatal(err)
	}
	svc := fakePlatformSvc{avatar: func(context.Context, int64, bool) (core.Avatar, error) {
		return core.Avatar{Format: "png", Data: b.Bytes()}, nil
	}}
	img := signInAvatar(context.Background(), svc, 42)
	if img == nil {
		t.Fatal("expected decoded PNG avatar")
	}
	if w, h := ui.ImageSize(img); int(w) != kit.AvatarMaxSide || int(h) != kit.AvatarMaxSide {
		t.Fatalf("a 1,024-pixel avatar shows at %.0f × %.0f, want %d a side", w, h, kit.AvatarMaxSide)
	}
}

func TestBackendTrayMenuAndHeadlessBannerDismiss(t *testing.T) {
	now := time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC)
	p := &platform{
		signInCodes: []core.SignInCode{{MessageID: 9, Code: "654321", From: "Login <id@example.com>", ReceivedAt: now}},
	}
	var synced, hidden, quit bool
	items := p.trayMenuItems(trayActions{
		syncAll: func() { synced = true },
		hide:    func() { hidden = true },
		quit:    func() { quit = true },
	}, now)
	if len(items) != 7 {
		t.Fatalf("backend tray menu len = %d, want 7: %+v", len(items), items)
	}
	for _, it := range items {
		if it.Label == i18n.T("tray.open") || it.Label == i18n.T("mail.compose") {
			t.Fatalf("backend tray menu must omit Open and Compose: %+v", it)
		}
	}
	if items[0].Label != i18n.T("tray.sync_all") ||
		items[1].Type != mygo.MenuItemSeparator ||
		items[2].Label != i18n.T("codes.recent") || len(items[2].Submenu) != 1 || items[2].Submenu[0].Label != "654 321" ||
		items[3].Type != mygo.MenuItemSeparator ||
		items[4].Label != i18n.T("tray.hide") ||
		items[5].Type != mygo.MenuItemSeparator ||
		items[6].Label != i18n.T("tray.quit") {
		t.Fatalf("unexpected backend tray menu items: %+v", items)
	}
	items[0].Click(items[0], nil)
	items[4].Click(items[4], nil)
	items[6].Click(items[6], nil)
	if !synced || !hidden || !quit {
		t.Fatalf("clicks synced=%v hidden=%v quit=%v", synced, hidden, quit)
	}

	// Under 一直继续, 退出并停止收信 follows Quit.
	var quitStop bool
	p.trayQuitStop = true
	items = p.trayMenuItems(trayActions{syncAll: func() {}, hide: func() {}, quit: func() {}, quitStop: func() { quitStop = true }}, now)
	if len(items) != 8 || items[6].Label != i18n.T("tray.quit") || items[7].Label != i18n.T("tray.quit_stop") {
		t.Fatalf("unexpected backend tray menu under 一直继续: %+v", items)
	}
	items[7].Click(items[7], nil)
	if !quitStop {
		t.Fatal("退出并停止收信 did nothing")
	}
	p.trayQuitStop = false

	var opened, composed bool
	guiItems := p.trayMenuItems(trayActions{
		open:    func() { opened = true },
		compose: func() { composed = true },
		syncAll: func() {},
		hide:    func() {},
		quit:    func() {},
	}, now)
	if len(guiItems) != 9 || guiItems[0].Label != i18n.T("tray.open") || guiItems[1].Label != i18n.T("mail.compose") {
		t.Fatalf("unexpected GUI tray menu items: %+v", guiItems)
	}
	guiItems[0].Click(guiItems[0], nil)
	guiItems[1].Click(guiItems[1], nil)
	if !opened || !composed {
		t.Fatalf("GUI clicks opened=%v composed=%v", opened, composed)
	}

	// Dismissing a sign-in banner when p.win == nil (backend tray-only mode) must not panic.
	b := &signInBanner{code: core.SignInCode{MessageID: 9, Code: "654321"}}
	p.codeBanner = b
	p.dismissSignInBanner(b, func(f func()) { f() })
	if p.codeBanner != nil {
		t.Fatalf("codeBanner was not cleared: %+v", p.codeBanner)
	}
}
