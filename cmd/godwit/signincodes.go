package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"log"
	"maps"
	"net/mail"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/glass"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

const codeBannerWidth, codeBannerHeight, codeBannerInset = 320, 48, 24

func signInCodePosition(area mygo.Rectangle, displays []mygo.Display, saved *mygo.Point) mygo.Point {
	if saved != nil {
		for _, display := range displays {
			a := display.WorkArea
			if saved.X >= a.X && saved.X < a.X+a.Width && saved.Y >= a.Y && saved.Y < a.Y+a.Height {
				return mygo.Point{
					X: max(a.X, min(saved.X, a.X+a.Width-codeBannerWidth)),
					Y: max(a.Y, min(saved.Y, a.Y+a.Height-codeBannerHeight)),
				}
			}
		}
	}
	return mygo.Point{X: area.X + max(0, (area.Width-codeBannerWidth)/2), Y: area.Y + max(0, area.Height-codeBannerHeight-codeBannerInset)}
}

const codeBannerSnap = 16    // how close, in points, a drag comes before the banner holds still
const codeBannerDeadzone = 4 // how far the pointer moves before a press drags the banner

// snapSignInCode holds a dragged banner on the work area's vertical centre
// line, and on its default spot there, once it comes within codeBannerSnap.
func snapSignInCode(pos mygo.Point, area mygo.Rectangle) mygo.Point {
	home := signInCodePosition(area, nil, nil)
	if abs(pos.X-home.X) <= codeBannerSnap {
		pos.X = home.X
		if abs(pos.Y-home.Y) <= codeBannerSnap {
			pos.Y = home.Y
		}
	}
	return pos
}

func abs(n int) int { return max(n, -n) }

func loadSignInCodePosition(path string) *mygo.Point {
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("loading code banner position: %v", err)
		}
		return nil
	}
	var position *mygo.Point
	if err := json.Unmarshal(data, &position); err != nil {
		log.Printf("loading code banner position: %v", err)
		return nil
	}
	return position
}

func saveSignInCodePosition(path string, position mygo.Point) error {
	data, err := json.Marshal(position)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600) // a torn write only loses the position: loading falls back to the default
}

func freshSignInCode(code core.SignInCode, now time.Time) bool {
	return now.Before(code.ReceivedAt.Add(15 * time.Minute))
}

func codeSender(from string) string {
	if a, err := mail.ParseAddress(from); err == nil {
		if a.Name != "" {
			return a.Name
		}
		return a.Address
	}
	return from
}

func recentCodeMenu(codes []core.SignInCode, now time.Time, icon func(core.SignInCode) *mygo.MenuIcon, use func(core.SignInCode)) []*mygo.MenuItem {
	var items []*mygo.MenuItem
	for _, code := range codes {
		if !freshSignInCode(code, now) {
			continue
		}
		label := gomail.GroupCode(code.Code)
		if code.Code == "" {
			label = i18n.T("codes.card."+code.LinkKind) + " · " + gomail.LinkHost(code.Link)
		}
		subtitle := shortSender(codeSender(code.From)) + " · " + codeAge(now.Sub(code.ReceivedAt))
		items = append(items, &mygo.MenuItem{Label: label, Subtitle: subtitle, Icon: icon(code), Click: func(*mygo.MenuItem, *mygo.Window) { use(code) }})
	}
	if len(items) == 0 {
		items = append(items, &mygo.MenuItem{Label: i18n.T("codes.empty"), Disabled: true})
	}
	return []*mygo.MenuItem{mygo.Separator(), {Label: i18n.T("codes.recent"), Submenu: items}}
}

// shortSender keeps a long sender from wrapping the subtitle, which native menus do at their own width.
func shortSender(s string) string {
	const limit = 24
	if r := []rune(s); len(r) > limit {
		return string(r[:limit-1]) + "…"
	}
	return s
}

// codeAge is how long ago a fresh code came; the app's refresh of the codes keeps it current.
func codeAge(d time.Duration) string {
	if d < time.Minute {
		return i18n.T("shell.sync.just_now")
	}
	return i18n.Plural("shell.sync.minutes_ago", int(d.Minutes()))
}

// codeIconPNG draws a sender's avatar, or its initial without an image, as a
// menu item takes it: 32 pixels, for its 16 points on a high-resolution display.
func codeIconPNG(sender string, image ui.ImageSource) ([]byte, error) {
	img := ui.Render(func() {
		c := ui.Current()
		theme.Apply(theme.Light()) // the initial's fill and ink are a pair, legible on a menu of either appearance
		c.Root().Style(style.Background(style.Transparent))
		kit.MenuAvatar(sender, image)
	}, 32, 32, 1)
	var b bytes.Buffer
	err := png.Encode(&b, img)
	return b.Bytes(), err
}

func codeMenuIcon(sender string, image ui.ImageSource) *mygo.MenuIcon {
	data, err := codeIconPNG(sender, image)
	if err != nil {
		log.Printf("sign-in code menu icon: %v", err)
		return nil
	}
	icon, err := mygo.NewMenuIcon(data, false)
	if err != nil {
		log.Printf("sign-in code menu icon: %v", err)
		return nil
	}
	return icon
}

// signInCodeIcon is a recent code's menu icon: the sender's initial at once,
// then, if the avatar policy lets one load, its image. UI thread.
func (p *platform) signInCodeIcon(code core.SignInCode) *mygo.MenuIcon {
	id := code.MessageID
	if icon, ok := p.codeIcons[id]; ok {
		return icon
	}
	sender := codeSender(code.From)
	icon := codeMenuIcon(sender, nil)
	if p.codeIcons == nil {
		p.codeIcons = map[int64]*mygo.MenuIcon{}
	}
	p.codeIcons[id] = icon
	if p.svc != nil {
		go func() {
			img := signInAvatar(context.Background(), p.svc, id)
			if img == nil {
				return
			}
			mygo.RunOnMain(func() {
				if _, ok := p.codeIcons[id]; ok { // not expired while it loaded
					p.codeIcons[id] = codeMenuIcon(sender, img)
					p.updateTray()
				}
			})
		}()
	}
	return icon
}

func (p *platform) SetSignInCodes(codes []core.SignInCode) {
	had := len(p.signInCodes) > 0
	p.signInCodes = slices.Clone(codes)
	maps.DeleteFunc(p.codeIcons, func(id int64, _ *mygo.MenuIcon) bool {
		return !slices.ContainsFunc(codes, func(c core.SignInCode) bool { return c.MessageID == id })
	})
	if p.updateTray != nil && (had || len(codes) > 0) { // the menu shows codes and their age; none twice is the same menu
		p.updateTray()
	}
	if p.codeBanner != nil && !slices.ContainsFunc(codes, func(c core.SignInCode) bool { return c.MessageID == p.codeBanner.code.MessageID }) {
		p.ShowSignInCode(nil)
	}
}

// useSignInCode copies the code, or opens a link-only entry's link.
func (p *platform) useSignInCode(code core.SignInCode) {
	b := p.codeBanner
	if b != nil && b.code.MessageID != code.MessageID {
		b = nil
	}
	if !freshSignInCode(code, time.Now()) {
		p.ShowSignInCode(nil)
		return
	}
	if code.Code == "" {
		if err := p.OpenURL(code.Link); err != nil {
			log.Printf("opening sign-in link: %v", err)
		}
		p.ShowSignInCode(nil)
		return
	}
	if err := mygo.Clipboard.Write(transfer.TextData(code.Code)); err != nil {
		log.Printf("copying sign-in code: %v", err)
		if b != nil {
			b.failed = true
		}
		return
	}
	if b == nil {
		return
	}
	// "Copied" stays a moment so the click is seen, then the banner goes.
	b.failed, b.copied = false, true
	b.timer.Reset(time.Second)
}

type signInBanner struct {
	code                      core.SignInCode
	win                       *mygo.Window
	timer                     *time.Timer
	failed, copied, hovered   bool
	lingered                  bool // the countdown found the pointer on the banner (dismissSignInBanner)
	dragging, snapped, atHome bool
	pressing, onButton        bool           // the pointer is down on the banner; it is over the button
	pressOnButton             bool           // the press began over the button: a click, never a drag
	guide                     *mygo.Window   // the centring guide shown while a drag is held on the centre line
	guideDashes               int            // dashes in each half of the guide
	dragFrom, dragStart       mygo.Point     // the cursor and the banner where the drag began
	avatar                    ui.ImageSource // the sender's image once loaded; nil keeps the initial
	stopAvatar                context.CancelFunc
	position                  mygo.Point
}

func (p *platform) SignInCodeBannerSupported() bool { return p.tray != nil }

func (p *platform) signInCodeView(b *signInBanner) {
	c := ui.Current()
	t, th := theme.Of(), c.Theme()
	c.Root().Style(style.Background(style.Transparent))
	ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		vibrancy := c.Vibrancy()
		live.Show(func() bool { return !vibrancy.Get() }, func() {
			// shortcut: MyGo's glass cannot blur other windows; use translucency where native backdrop blur is unavailable.
			ui.Box().Style(style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Bottom(0), style.Radius(t.Radius.X2l), style.Opacity(0.28)).Material(glass.Glass{Style: glass.Clear, Tint: t.Background}).PassThrough(true)
		})
		row := ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(th.Space(2)), style.Gap(th.Space(3)), style.Align(style.Center))
		// The pointer moves without telling the view: while it is down, follow it every frame.
		drag := ui.OnFrame(func(ui.Frame) bool {
			p.dragSignInCode(b, b.pressing)
			return b.pressing
		})
		row.OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				b.pressing = false
				p.dragSignInCode(b, true)
				drag.Start()
			case ui.PointerRelease, ui.PointerCancel:
				b.pressing = false
				p.dragSignInCode(b, false)
			}
		})
		// The countdown waits while the pointer rests on the banner.
		row.OnHover(func(h bool) {
			if h != b.hovered && !b.copied && b.timer != nil {
				b.hovered = h
				if h {
					b.timer.Stop()
				} else {
					b.timer.Reset(12 * time.Second)
				}
			}
		})
		row.Children(func() {
			live.Page(func() { p.signInCodeRow(b) })
		})
	})
}

// signInCodeRow is the banner's content: who, the code or the link, and the
// button that copies or opens it.
func (p *platform) signInCodeRow(b *signInBanner) {
	c := ui.Current()
	t := theme.Of()
	sender := codeSender(b.code.From)
	kit.AvatarImage(sender, b.avatar)
	action, icon := i18n.T("codes.copy_button"), "copy"
	if b.code.Code != "" {
		ui.Text(gomail.GroupCode(b.code.Code)).Style(style.Font(theme.Mono), style.FontSize(t.Text.Xl), style.FontWeight(500), style.NoShrink(true))
		note, noteColor := sender, t.Muted
		switch {
		case b.copied:
			action, icon = i18n.T("codes.copied"), "check"
		case b.failed:
			note, noteColor, action = i18n.T("codes.copy_failed"), t.DangerText, i18n.T("codes.retry")
		}
		kit.Text(note, t.Text.Xs).Style(style.TextColor(noteColor), style.Grow(1), style.Shrink(1), style.SingleLine(true))
	} else {
		ui.Column().Style(style.Grow(1), style.Shrink(1)).Children(func() {
			kit.Text(i18n.T("codes.card."+b.code.LinkKind), t.Text.Sm).Style(style.FontWeight(500), style.SingleLine(true))
			kit.Text(sender+" · "+gomail.LinkHost(b.code.Link), t.Text.Xs).Style(style.TextColor(t.Muted), style.SingleLine(true))
		})
		action, icon = i18n.T("codes.open"), "external-link"
	}
	// An icon alone: a square that never changes size; its words are its label and tooltip.
	btn := kit.IconButton(icon, action, kit.ButtonOpts{Variant: kit.Ghost}).Style(style.NoShrink(true))
	btn.OnHover(func(in bool) { b.onButton = in })
	if b.copied {
		btn.Style(style.Background(t.Foreground.Alpha(0.06)), style.TextColor(t.SuccessText))
	} else {
		btn.Style(style.Background(t.Foreground.Alpha(0.06)), style.TextColor(t.Foreground), style.Hover(style.Background(t.Foreground.Alpha(0.1))))
	}
	btn.OnClick(func() { defer live.Bump(); p.useSignInCode(b.code) })
	_ = c
}

// dragSignInCode moves the banner with the pointer, as DragWindow would,
// but snaps it (snapSignInCode) on the way, which a system drag cannot.
func (p *platform) dragSignInCode(b *signInBanner, pressed bool) {
	if !pressed {
		if b.dragging {
			b.snapped, b.atHome = false, false
			p.showSnapGuide(b, false, b.position, mygo.Rectangle{})
		}
		b.pressing, b.dragging = false, false
		return
	}
	cursor := mygo.Screen.CursorScreenPoint()
	if !b.pressing {
		b.pressing, b.dragFrom, b.dragStart, b.pressOnButton = true, cursor, b.position, b.onButton
	}
	// A press on Copy or Open is a click, and a hand's jitter is not a drag.
	if !b.dragging && (b.pressOnButton || abs(cursor.X-b.dragFrom.X) < codeBannerDeadzone && abs(cursor.Y-b.dragFrom.Y) < codeBannerDeadzone) {
		return
	}
	b.dragging = true
	pos := mygo.Point{X: b.dragStart.X + cursor.X - b.dragFrom.X, Y: b.dragStart.Y + cursor.Y - b.dragFrom.Y}
	area := mygo.Screen.DisplayNearestPoint(cursor).WorkArea
	pos = snapSignInCode(pos, area)
	if pos != b.position && b.win != nil {
		b.win.SetPosition(pos.X, pos.Y) // OnMove records it
	}
	home := signInCodePosition(area, nil, nil)
	onLine, atHome := pos.X == home.X, pos == home
	if onLine && !b.snapped || atHome && !b.atHome {
		snapFeedback() // a tick as it takes hold, as Keynote's guides do
	}
	b.snapped, b.atHome = onLine, atHome
	p.showSnapGuide(b, onLine, pos, area)
}

const codeGuideGap = 8  // between the banner and the guide's two halves
const codeGuideDash = 4 // each dash, and the space after it

// showSnapGuide shows, while a banner is held on the centre line, a hairline
// from each of its sides to the screen's edge: two equal lengths, as design
// tools mark something centred. It hides the guide otherwise.
func (p *platform) showSnapGuide(b *signInBanner, on bool, pos mygo.Point, area mygo.Rectangle) {
	if !on || b.win == nil {
		if b.guide != nil {
			b.guide.Hide()
		}
		return
	}
	if b.guide == nil {
		b.guide = mygo.NewFlyout(mygo.FlyoutOptions{Tray: p.tray, Width: area.Width, Height: 1, Hidden: true,
			Content: ui.View(func() {
				c := ui.Current()
				t := theme.Of()
				c.Root().Style(style.Background(style.Transparent))
				// MyGo draws no dashed strokes: each half is a run of short boxes,
				// laid from the banner outward so both halves match.
				half := func(from style.Alignment) {
					ui.Row().Style(style.Height(style.Fill), style.Grow(1), style.Overflow(style.Clip), style.Justify(from), style.Gap(codeGuideDash)).Children(func() {
						for range b.guideDashes {
							ui.Box().Style(style.Width(codeGuideDash), style.Height(1)).Style(style.NoShrink(true), style.Background(t.Unread))
						}
					})
				}
				ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(codeBannerWidth+2*codeGuideGap)).Children(func() {
					live.On(func() int { return b.guideDashes }, func(int) { // as many as the display is wide
						half(style.End)
						half(style.Start)
					})
				})
			})})
		b.guide.SetIgnoreMouseEvents(true)
	}
	b.guideDashes = (area.Width-codeBannerWidth)/2/(2*codeGuideDash) + 1
	b.guide.SetSize(area.Width, 1) // the display may have changed
	b.guide.Update(live.Bump)
	b.guide.SetPosition(area.X, pos.Y+codeBannerHeight/2)
	if !b.guide.IsVisible() {
		b.guide.ShowInactive()
	}
}

// signInAvatar is the sender's image as the reader shows it. Without the
// user's per-message permission, the message's remote-image policy decides.
func signInAvatar(ctx context.Context, svc backendService, id int64) ui.ImageSource {
	av, err := svc.SenderAvatar(ctx, id, false)
	if err != nil || len(av.Data) == 0 {
		if err != nil && ctx.Err() == nil {
			log.Printf("sign-in code avatar: %v", err)
		}
		return nil
	}
	var img ui.ImageSource
	if av.Format == "svg" {
		img, err = ui.ParseSVG(av.Data)
	} else {
		img, err = kit.DecodeBitmap(av.Data, kit.AvatarMaxSide)
	}
	if err != nil {
		log.Printf("sign-in code avatar: %v", err)
		return nil
	}
	return img
}

// dismissSignInBanner is the countdown's end. The banner's process (the
// backend, an accessory app) is never the active app, so AppKit sends it no
// hover: the pointer itself is checked, and while it rests on the banner the
// banner stays, its countdown starting again once the pointer leaves.
func (p *platform) dismissSignInBanner(b *signInBanner, onMain func(func())) {
	onMain(func() {
		if p.codeBanner != b {
			return
		}
		switch {
		case !b.copied && b.win != nil && pointerOnSignInCode(b.position, mygo.Screen.CursorScreenPoint()):
			b.lingered = true
			b.timer.Reset(time.Second)
		case !b.copied && b.lingered:
			b.lingered = false
			b.timer.Reset(12 * time.Second)
		default:
			p.ShowSignInCode(nil)
		}
	})
}

// pointerOnSignInCode reports whether cursor is on a banner at pos.
func pointerOnSignInCode(pos, cursor mygo.Point) bool {
	return cursor.X >= pos.X && cursor.X < pos.X+codeBannerWidth && cursor.Y >= pos.Y && cursor.Y < pos.Y+codeBannerHeight
}

// A tray flyout with Focusable=false keeps the target app's keyboard even
// when Copy is clicked. A normal ShowInactive window would activate on click.
func (p *platform) ShowSignInCode(code *core.SignInCode) {
	if b := p.codeBanner; b != nil {
		p.codeBanner = nil
		if b.timer != nil {
			b.timer.Stop()
		}
		if b.win != nil {
			b.win.Close()
		}
	}
	if code == nil || p.tray == nil || !freshSignInCode(*code, time.Now()) {
		return
	}
	b := &signInBanner{code: *code}
	b.win = mygo.NewFlyout(mygo.FlyoutOptions{Tray: p.tray, Placement: mygo.PlacementBottomEnd,
		Width: codeBannerWidth, Height: codeBannerHeight, Hidden: true, Shadow: true, Content: ui.View(func() {
			p.signInCodeView(b)
		})})
	signInCodeMaterial(b.win)
	path := filepath.Join(p.dataDir, "code-banner-position.json")
	b.position = signInCodePosition(mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint()).WorkArea, mygo.Screen.Displays(), loadSignInCodePosition(path))
	b.win.SetPosition(b.position.X, b.position.Y)
	initialPosition := b.position
	b.timer = time.AfterFunc(12*time.Second, func() {
		p.dismissSignInBanner(b, mygo.RunOnMain)
	})
	p.codeBanner = b
	ctx, stop := context.WithCancel(context.Background())
	b.stopAvatar = stop
	if p.svc != nil {
		go func() {
			if img := signInAvatar(ctx, p.svc, code.MessageID); img != nil && ctx.Err() == nil {
				mygo.RunOnMain(func() {
					if ctx.Err() != nil || p.codeBanner != b || b.win == nil || b.win.IsDestroyed() {
						return
					}
					b.win.Update(func() { b.avatar = img; live.Bump() })
				})
			}
		}()
	}
	b.win.OnMove(func() {
		b.position.X, b.position.Y = b.win.Position()
		if !b.hovered && !b.copied { // a drag ends under the pointer, where the countdown waits
			b.timer.Reset(12 * time.Second)
		}
	})
	b.win.OnClosed(func() {
		b.timer.Stop()
		b.stopAvatar()
		if b.guide != nil {
			b.guide.Close()
		}
		if b.position != initialPosition {
			if err := saveSignInCodePosition(path, b.position); err != nil {
				log.Printf("saving code banner position: %v", err)
			}
		}
		if p.codeBanner == b {
			p.codeBanner = nil
		}
	})
	b.win.ShowInactive()
}
