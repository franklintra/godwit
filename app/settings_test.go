package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/mcpclients"
	"github.com/godwit-email/godwit/internal/theme"
	"github.com/godwit-email/godwit/rpc"
)

func TestRemoteImagesAvatarSetting(t *testing.T) {
	defer i18n.SetLanguage("zh-CN")
	for _, tc := range []struct {
		lang  string
		words []string
	}{
		{"zh-CN", []string{"发件人头像", "发件人网站和 Gravatar", "本机 IP", "阅读时间", "邮箱哈希", "Cookie"}},
		{"en", []string{"sender avatars", "sender websites and Gravatar", "IP address", "reading time", "email hash", "cookies"}},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			h, _ := mailHarness(t, nil, "alice@example.com")
			i18n.SetLanguage(tc.lang)
			p := h.app.pages[PageSettings].(*settingsPage)
			p.st = h.app.settings
			tt := newTester(t, func() { theme.Apply(theme.Light()); p.remoteImagesView() }, 1100, 800)
			text := strings.Join(tt.Texts(), " ")
			for _, word := range tc.words {
				if !strings.Contains(text, word) {
					t.Errorf("%s missing %q in %q", tc.lang, word, text)
				}
			}
		})
	}
}

// openSettings shows the settings section sec ("general", "account:<id>"…).
func (h *harness) openSettings(sec string) *settingsPage {
	h.t.Helper()
	h.navigate(Route{Page: PageSettings, Settings: sec})
	h.drain()
	h.tt.Frame()
	return h.app.pages[PageSettings].(*settingsPage)
}

// The pages of the Intelligence group, in the sidebar's order.
const (
	aiModels = iota
	aiFeatures
	aiMCP  // the MCP servers Wit uses
	aiApps // 接入 AI 应用: the Local API
)

var aiPages = []string{"models", "features", "mcp", "clients"}

// aiTab opens the Intelligence group's page of that number.
func (h *harness) aiTab(page int) *settingsPage {
	h.t.Helper()
	return h.openSettings(aiPages[page])
}

// openSignature makes a signature the account uses, opens it, and waits
// for the signature page to show it.
func (h *harness) openSignature(accountID int64, name string) core.Signature {
	h.t.Helper()
	sig, err := h.env.Svc.CreateSignature(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	if accountID != 0 {
		if _, err := h.env.Svc.UpdateAccount(context.Background(), accountID, core.AccountPatch{SignatureID: &sig.ID}); err != nil {
			h.t.Fatal(err)
		}
	}
	h.app.load()
	live.Bump()
	h.until("the signature loads", func() bool {
		return slices.ContainsFunc(h.app.signatures, func(s core.Signature) bool { return s.ID == sig.ID })
	})
	h.openSettings(signatureRoute(sig.ID))
	h.until("the signature page shows it", func() bool { return h.plat.sigShown() == sig.ID })
	return sig
}

func (h *harness) signatureHTML(id int64) string {
	h.t.Helper()
	sigs, err := h.env.Svc.ListSignatures(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	for _, s := range sigs {
		if s.ID == id {
			return s.HTML
		}
	}
	h.t.Fatalf("no signature %d", id)
	return ""
}

func (h *harness) account(id int64) core.Account {
	h.t.Helper()
	accs, err := h.env.Svc.ListAccounts(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	for _, a := range accs {
		if a.ID == id {
			return a
		}
	}
	h.t.Fatalf("no account %d", id)
	return core.Account{}
}

func (h *harness) called(call string) {
	h.t.Helper()
	h.until(call, func() bool { return slices.Contains(h.plat.Calls(), call) })
}

func TestSettingsAccountEdit(t *testing.T) {
	h, acc := withAccount(t)
	h.openSettings(accountRoute(acc.ID))
	h.see("基本信息")
	h.see("登录与服务器")
	h.fillRow("发件人名称", "Alice Liddell")
	h.fillRow("侧栏显示名称", "个人")
	h.advance(599 * time.Millisecond)
	h.drain()
	if got := h.account(acc.ID); got.Name != "alice" {
		t.Fatalf("saved before 600 ms of quiet: %+v", got)
	}
	h.advance(time.Millisecond)
	h.until("fields saved", func() bool {
		got := h.account(acc.ID)
		return got.Name == "Alice Liddell" && got.Alias == "个人"
	})
	h.until("the form settles", func() bool {
		f := h.app.pages[PageSettings].(*settingsPage).forms[acc.ID]
		return !f.edits[0].pending && !f.edits[1].pending
	})
	// The sidebar lists the account by its sidebar name (a field's value is not a text), and a search finds it by it.
	h.see("个人")
	p := h.app.pages[PageSettings].(*settingsPage)
	h.until("a search by the sidebar name finds the account", func() bool { // once the App's load after the save lands
		got := p.accountByEmail("个人")
		return got != nil && got.ID == acc.ID
	})

	h.click("自动（推送）")
	h.click("每 15 分钟")
	h.until("polling interval saved", func() bool { return h.account(acc.ID).IMAPPollMinutes == 15 })

	// Sync range and Sync now.
	h.click("每个文件夹最近 2000 封")
	h.click("最近 3 个月")
	h.until("sync range saved", func() bool { return h.account(acc.ID).Sync == core.SyncRange{Months: 3} })
	h.click("最近 3 个月")
	h.click("全部")
	h.until("sync range saved", func() bool { return h.account(acc.ID).Sync == core.SyncRange{} })
	h.click("立即同步")
	h.see("已同步 · 刚刚")
}

// An IMAP and SMTP account has one 服务器 row naming both servers, and its 编辑
// opens the servers dialog; no row of its own for each server.
func TestSettingsAccountOneServerRow(t *testing.T) {
	h, acc := withAccount(t)
	h.openSettings(accountRoute(acc.ID))
	h.see(i18n.T("settings.account.server"))
	h.see("IMAP · " + acc.Receiving.Host)
	h.see("SMTP · " + acc.Sending.Host)
	if h.tt.HasText(i18n.T("settings.account.servers")) { // 服务器设置 is the receive-only and JMAP page's row
		t.Fatal("the plain account has the servers row of the others")
	}
	h.click("编辑")
	h.see("IMAP 服务器")
	h.see(i18n.T("settings.account.servers.security"))
}

// The servers dialog sets SMTP's own username.
func TestSettingsServersSMTPUsername(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings(accountRoute(acc.ID))
	h.click("编辑")
	h.see(i18n.T("onboarding.smtp.password"))
	// The row's label shares the field's name: click the field itself.
	field, ok := h.tt.AccessByRole(ui.RoleTextField, i18n.T("onboarding.smtp.username"))
	if !ok {
		t.Fatal("no SMTP username field")
	}
	h.tt.ClickAt(ui.Point{X: field.Bounds.X + field.Bounds.W/2, Y: field.Bounds.Y + field.Bounds.H/2})
	h.typeText("alice")
	h.click("保存")
	h.until("the dialog closes", func() bool { return p.dialog == "" })
	if got := h.account(acc.ID).SendUsername; got != "alice" {
		t.Fatalf("send username %q", got)
	}
}

// Instructions longer than core takes are not saved: they stay for the user
// to shorten, and shortened they save.
func TestSettingsAccountAIInstructions(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings(accountRoute(acc.ID))
	h.see("Wit 指令")
	f := p.forms[acc.ID]
	long := strings.Repeat("长", core.MaxAIInstructions+1)
	f.ai = long
	p.edited(acc.ID, f, fieldAI)
	h.advance(accountSaveDelay)
	h.drain()
	h.see("最多 2000 个字")
	if got := h.account(acc.ID).AIInstructions; got != "" {
		t.Fatalf("too long instructions saved: %d runes", len([]rune(got)))
	}
	if f.ai != long {
		t.Fatalf("too long instructions dropped")
	}

	f.ai = "电话：+86 10 12345678"
	p.edited(acc.ID, f, fieldAI)
	h.advance(accountSaveDelay)
	h.until("saved", func() bool { return h.account(acc.ID).AIInstructions == "电话：+86 10 12345678" })
	h.until("the form settles", func() bool { return !f.edits[fieldAI].pending })
}

func TestSettingsAccountIcon(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings(accountRoute(acc.ID))
	p.openDialog("icon", acc)
	live.Bump()
	if !p.open || p.dialog != "icon" {
		t.Fatalf("dialog not open: %v, %v", p.open, p.dialog)
	}

	p.iconSelected = "label:shield-keyhole"
	live.Bump()
	h.click("保存")
	// The save is written before its result closes the dialog, a frame on: wait for both.
	h.until("icon saved, the dialog closed", func() bool {
		return h.account(acc.ID).Icon == "label:shield-keyhole" && !p.open
	})

	p.openDialog("icon", h.account(acc.ID))
	p.iconSelected = ""
	live.Bump()
	h.click("保存")
	h.until("icon reset", func() bool {
		return h.account(acc.ID).Icon == ""
	})
}

func TestSettingsAccountCustomIconUpload(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings(accountRoute(acc.ID))
	p.openDialog("icon", acc)
	live.Bump()

	svgData := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="10" fill="red"/></svg>`
	tmpFile := filepath.Join(t.TempDir(), "icon.svg")
	if err := os.WriteFile(tmpFile, []byte(svgData), 0o600); err != nil {
		t.Fatal(err)
	}
	h.plat.files = []string{tmpFile}
	p.uploadAccountIcon()
	h.until("custom icon uploaded into selection", func() bool { return string(p.iconUpload) == svgData })
	h.click("保存")
	h.until("custom icon saved to account", func() bool {
		return strings.HasPrefix(h.account(acc.ID).Icon, "image:")
	})
	icon, err := h.env.Svc.AccountIcon(context.Background(), acc.ID)
	if err != nil || icon.ContentType != "image/svg+xml" || string(icon.Data) != svgData {
		t.Fatalf("stored icon = %q %q, %v", icon.ContentType, icon.Data, err)
	}
}

func TestSettingsAccountEditFailureReverts(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings(accountRoute(acc.ID))
	p.update = func(context.Context, int64, core.AccountPatch) (core.Account, error) {
		return core.Account{}, errors.New("disk full")
	}
	h.fillRow("发件人名称", "Nope")
	h.advance(600 * time.Millisecond)
	h.see("出错了：disk full")
	h.until("name reverted", func() bool { return p.forms[acc.ID].name == "alice" })
}

func TestSettingsDefaultAccount(t *testing.T) {
	var a, b core.Account
	h := newHarness(t, func(e *coretest.Env) {
		a = e.AddAccount(t, "alice@example.com")
		b = e.AddAccount(t, "bob@example.com")
	})
	h.until("initial load", func() bool { return h.app.loaded })
	h.openSettings(accountRoute(b.ID))
	h.see("bob@example.com")
	if h.tt.HasText("· 默认发件") {
		t.Fatalf("bob shows as the default: %q", h.tt.Texts())
	}
	h.click("设为默认发件账户")
	h.until("bob is the default", func() bool { return h.account(b.ID).IsDefault && !h.account(a.ID).IsDefault })
	h.until("the header says so", func() bool { return h.tt.HasText("· 默认发件") })
}

func TestSettingsReorderAccounts(t *testing.T) {
	var a, b, c core.Account
	h := newHarness(t, func(e *coretest.Env) {
		a = e.AddAccount(t, "alice@example.com")
		b = e.AddAccount(t, "bob@example.com")
		c = e.AddAccount(t, "carol@example.com")
	})
	h.until("initial load", func() bool { return h.app.loaded })
	h.openSettings("general")
	first, _ := h.tt.Find("alice@example.com")
	second, _ := h.tt.Find("bob@example.com")
	row := second.Y - first.Y
	x, y := first.X, first.Y+first.H/2
	h.tt.MoveTo(ui.Point{X: x, Y: y})
	h.tt.Press(ui.Point{X: x, Y: y}, 0)
	h.tt.MoveTo(ui.Point{X: x, Y: y + row/2})
	h.tt.MoveTo(ui.Point{X: x, Y: y + row*2.4}) // below carol: the end
	h.tt.Release(ui.Point{X: x, Y: y + row*2.4})
	h.drain()
	ids := func(accs []core.Account) []int64 {
		var out []int64
		for _, acc := range accs {
			out = append(out, acc.ID)
		}
		return out
	}
	want := []int64{b.ID, c.ID, a.ID}
	h.until("the new order saved", func() bool {
		accs, err := h.env.Svc.ListAccounts(context.Background())
		return err == nil && slices.Equal(ids(accs), want)
	})
	if got := ids(h.app.accounts); !slices.Equal(got, want) {
		t.Fatalf("shown order %v, want %v", got, want)
	}
	h.click("carol@example.com")
	h.until("a row still opens its account", func() bool { return h.app.route.Settings == accountRoute(c.ID) })
}

func TestSettingsRemoveAccount(t *testing.T) {
	h, acc := withAccount(t)
	h.openSettings(accountRoute(acc.ID))
	h.clickRemove()
	h.see("服务器上的邮件不受影响。")
	h.click("删除")
	h.until("onboarding", func() bool { return h.app.route.Page == PageOnboarding })
	if accs, err := h.env.Svc.ListAccounts(context.Background()); err != nil || len(accs) != 0 {
		t.Fatalf("accounts %+v, %v", accs, err)
	}
}

// Removing an account can take a while: the confirm button spins until it ends (#1193).
func TestSettingsRemoveAccountSpins(t *testing.T) {
	h, acc := withAccount(t)
	h.openSettings(accountRoute(acc.ID))
	release := make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(free)
	h.app.writes.Chain(accountRoute(acc.ID), func(context.Context) error { <-release; return nil }, nil) // the removal waits its turn after it
	h.clickRemove()
	width := func() float32 { // the button's content is no node of its own: the spinner shows as the room it takes
		b, ok := h.tt.AccessByRole(ui.RoleButton, "删除")
		if !ok {
			t.Fatalf("no confirm button: %q", h.tt.Texts())
		}
		return b.Bounds.W
	}
	idle := width()
	h.click("删除")
	h.until("the spinner", func() bool { return width() >= idle+theme.Icon })
	free()
	h.until("onboarding", func() bool { return h.app.route.Page == PageOnboarding })
}

func TestSettingsReauthBanner(t *testing.T) {
	h, acc := withAccount(t)
	h.openSettings(accountRoute(acc.ID))
	h.see("已同步")
	h.env.IMAP(acc.ID).SetPassword("x")
	_ = h.env.Svc.SyncNow(context.Background(), acc.ID)
	banner := "。本地邮件仍可查看和搜索，写好的邮件会留在发件箱，重新登录后自动发出。"
	h.until("the banner", func() bool {
		h.advance(refreshEvery)
		return h.tt.HasText(banner)
	})
	r, ok := h.tt.Find("需要处理")
	if !ok {
		t.Fatalf("no red dot: %q", h.tt.Texts())
	}
	got, want := h.tt.Image().RGBAAt(int(r.X+r.W/2), int(r.Y+r.H/2)), theme.Light().Danger.SRGB() // signing in again is the user's to do
	if d := max(diff(got.R, want.R), diff(got.G, want.G), diff(got.B, want.B)); d > 8 {
		t.Fatalf("dot %v, want red %v", got, want)
	}

	h.env.IMAP(acc.ID).SetPassword("secret") // the user changed it back on the server
	h.click("更新密码")
	h.fill("密码", "secret")
	h.click("保存")
	h.until("signed in again", func() bool { return h.account(acc.ID).Status == "ok" })
	h.until("the banner goes", func() bool { return !h.tt.HasText(banner) })
}

func TestSettingsPasswordWhitespace(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings(accountRoute(acc.ID))
	p.openDialog("password", acc)
	const pasted = "\r\n abcd-efgh\tijkl\u00a0mnop \n"
	p.secret = pasted
	live.Bump()
	h.tt.Frame()
	h.see("检测到空格、换行或零宽字符，可能是复制时带入的。是否清除？")
	if p.secret != pasted {
		t.Fatal("password changed without confirmation")
	}
	h.click("清除空白字符")
	if p.secret != "abcd-efghijklmnop" {
		t.Fatalf("password after cleanup %q", p.secret)
	}
	if h.tt.HasText("检测到空格、换行或零宽字符") {
		t.Fatal("cleanup hint stayed after cleanup")
	}
}

func TestSettingsPasswordVisibility(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings(accountRoute(acc.ID))
	p.openDialog("password", acc)
	live.Bump()
	h.tt.Frame()
	h.fill("密码", "typed-secret")
	h.click("显示密码")
	h.see("隐藏密码")
	if p.secret != "typed-secret" {
		t.Fatal("showing the password changed its value")
	}
	h.click("隐藏密码")
	h.see("显示密码")
	if p.secret != "typed-secret" {
		t.Fatal("hiding the password changed its value")
	}
	h.click("显示密码")
	h.click("取消")
	p.openDialog("password", acc)
	live.Bump()
	h.tt.Frame()
	if p.secret != "" {
		t.Fatal("reopening the password dialog kept the password")
	}
	h.see("显示密码")
}

func diff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func TestSettingsCache(t *testing.T) {
	h, acc := withAccount(t)
	ctx := context.Background()
	h.env.Deliver(t, acc.ID, "INBOX", coretest.Msg("bob@example.com", "alice@example.com", "Report", "see attached",
		coretest.Attachment("report.txt", "text/plain", []byte("quarterly numbers"))))
	if err := h.env.Svc.SyncNow(ctx, acc.ID); err != nil {
		t.Fatal(err)
	}
	page, err := h.env.Svc.ListMessages(ctx, core.View{Unified: "inbox"}, "", 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("messages %+v, %v", page, err)
	}
	m, err := h.env.Svc.GetMessage(ctx, page.Items[0].ID, false)
	if err != nil || len(m.Attachments) != 1 {
		t.Fatalf("message %+v, %v", m, err)
	}
	if _, _, err := h.env.Svc.GetAttachment(ctx, m.Attachments[0].ID); err != nil {
		t.Fatal(err)
	}
	p := h.openSettings(accountRoute(acc.ID))
	h.until("usage", func() bool { return p.usage[acc.ID] > 0 })
	h.see(formatBytes(p.usage[acc.ID]))
	h.click("清理附件缓存")
	h.see("清理附件缓存？")
	h.click("清理")
	h.until("cleared", func() bool { return p.usage[acc.ID] == 0 })
	h.see("0 B")
	if n, err := h.env.Svc.AttachmentCacheUsage(ctx, acc.ID); err != nil || n != 0 {
		t.Fatalf("usage %d, %v", n, err)
	}
}

func TestSettingsGeneralApplies(t *testing.T) {
	t.Cleanup(func() { i18n.SetLanguage("zh-CN") })
	h, _ := withAccount(t)
	h.openSettings("general")
	h.see("外观")
	h.click("深色")
	h.called("SetThemeSource dark")
	px := h.tt.Image().RGBAAt(2, 400) // the window's left inset shows its color
	if int(px.R)+int(px.G)+int(px.B) > 3*96 {
		t.Fatalf("window pixel %v is not dark", px)
	}
	h.click("开机时自动启动")
	h.called("SetOpenAtLogin true")
	if got := langName("zh-TW"); got != "正體中文" {
		t.Fatalf("langName(zh-TW) = %q, want 正體中文", got)
	}
	if got := langName("zh-Hant-TW"); got != "正體中文" {
		t.Fatalf("langName(zh-Hant-TW) = %q, want 正體中文", got)
	}
	if got := langName("zh-HK"); got != "繁體中文" {
		t.Fatalf("langName(zh-HK) = %q, want 繁體中文", got)
	}
	h.click(i18n.Tf("settings.ui_language.system", langName(h.app.sysLang)))
	h.click("English")
	h.see("General")
	h.see("Privacy & security")
	h.until("saved", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.Theme == "dark" && st.LaunchAtLogin && st.UILanguage == "en"
	})
}

func TestSettingsTrayIconToggle(t *testing.T) {
	h, _ := withAccount(t)
	h.openSettings("general")
	h.see(i18n.T("settings.show_tray_icon"))
	h.see(i18n.T("settings.unread_in_menu_bar"))

	// Toggle tray icon off
	h.click(i18n.T("settings.show_tray_icon"))
	h.until("tray setting saved off", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && !st.ShowTrayIcon
	})
	h.until("unread in menu bar row hidden", func() bool {
		return !h.tt.HasText(i18n.T("settings.unread_in_menu_bar"))
	})

	// Toggle tray icon back on
	h.click(i18n.T("settings.show_tray_icon"))
	h.until("tray setting saved on", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.ShowTrayIcon
	})
	h.see(i18n.T("settings.unread_in_menu_bar"))
}

func TestSettingsRapidTogglesOrdered(t *testing.T) {
	h, _ := withAccount(t)
	release := make(chan struct{})
	var calls atomic.Int32
	save := h.app.saveSettings
	h.app.saveSettings = func(ctx context.Context, st core.Settings) (core.Settings, error) {
		if calls.Add(1) == 1 {
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return save(ctx, st)
	}
	released := false
	t.Cleanup(func() {
		if !released {
			close(release)
		}
	})
	h.openSettings("general")
	h.click("开机时自动启动")
	h.until("the first save blocks", func() bool { return calls.Load() == 1 })
	h.click("在菜单栏显示未读数")
	h.click("通知里显示邮件预览")
	h.click("开机时自动启动")
	close(release)
	released = true
	h.until("saves done", func() bool { return h.app.writes.keys["settings"] == nil })
	st, err := h.env.Svc.GetSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.LaunchAtLogin || !st.UnreadInMenuBar || st.NotifyPreview { // preview starts on
		t.Fatalf("saved %+v", st)
	}
	if ui := h.app.settings; ui.LaunchAtLogin != st.LaunchAtLogin || ui.UnreadInMenuBar != st.UnreadInMenuBar || ui.NotifyPreview != st.NotifyPreview {
		t.Fatalf("UI %+v, saved %+v", ui, st)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("%d saves, want 2 (the waiting ones coalesce)", n)
	}
}

func TestSettingsSaveFailureReverts(t *testing.T) {
	h, _ := withAccount(t)
	h.app.saveSettings = func(context.Context, core.Settings) (core.Settings, error) {
		return core.Settings{}, errors.New("disk full")
	}
	h.openSettings("general")
	h.click("开机时自动启动")
	h.called("SetOpenAtLogin true")
	h.see("出错了：disk full")
	if h.app.settings.LaunchAtLogin {
		t.Fatal("the failed setting stayed on")
	}
	h.called("SetOpenAtLogin false")
}

// loginCalls are the platform's SetOpenAtLogin calls so far.
func (h *harness) loginCalls() []string {
	return slices.DeleteFunc(h.plat.Calls(), func(c string) bool { return !strings.HasPrefix(c, "SetOpenAtLogin") })
}

func TestSettingsLoginItemFollowsBothSettings(t *testing.T) {
	old := goos
	goos = "darwin" // Linux registers 一直继续 not at all (TestSettingsLoginItemNotForBackendOnLinux)
	t.Cleanup(func() { goos = old })
	h, _ := withAccount(t)
	h.setLayout(func(st *core.Settings) { st.BackgroundReceive = core.BackgroundReceiveAlways })
	h.until("registered for 一直继续", func() bool { return slices.Equal(h.loginCalls(), []string{"SetOpenAtLogin true"}) })
	h.setLayout(func(st *core.Settings) { st.LaunchAtLogin = true }) // the one login item serves both
	h.setLayout(func(st *core.Settings) { st.BackgroundReceive = core.BackgroundReceiveUntilQuit })
	h.setLayout(func(st *core.Settings) { st.LaunchAtLogin = false })
	h.until("unregistered once neither wants it", func() bool {
		return slices.Equal(h.loginCalls(), []string{"SetOpenAtLogin true", "SetOpenAtLogin false"})
	})
}

func TestSettingsLoginItemNotForBackendOnLinux(t *testing.T) {
	old := goos
	goos = "linux"
	t.Cleanup(func() { goos = old })
	h, _ := withAccount(t)
	h.setLayout(func(st *core.Settings) { st.BackgroundReceive = core.BackgroundReceiveAlways })
	h.setLayout(func(st *core.Settings) { st.LaunchAtLogin = true })
	h.until("only 开机时自动启动 registers", func() bool { return slices.Equal(h.loginCalls(), []string{"SetOpenAtLogin true"}) })
}

func TestSettingsLoginItemOffInSystem(t *testing.T) {
	h, _ := withAccount(t)
	h.plat.mu.Lock()
	h.plat.loginOff = true // the user turned it off in the system's login items
	h.plat.mu.Unlock()
	h.openSettings("general")
	h.click("开机时自动启动")
	h.see("系统设置里已关闭 Godwit 的登录启动")
	h.plat.mu.Lock()
	h.plat.loginOff = false
	h.plat.mu.Unlock()
	h.post(func() { h.app.SetForeground(true) }) // back from the system's settings
	h.until("the note gone", func() bool { h.tt.Frame(); return !h.tt.HasText("系统设置里已关闭 Godwit 的登录启动") })
	if got := h.loginCalls(); !slices.Equal(got, []string{"SetOpenAtLogin true"}) {
		t.Fatalf("login calls %v: Godwit must not register again by itself", got)
	}
}

// A login item that waits for the user's approval in the system says so,
// not as an unknown error with a button to report it (#875).
func TestSettingsLoginItemNeedsApproval(t *testing.T) {
	h, _ := withAccount(t)
	h.plat.mu.Lock()
	h.plat.loginOff = true
	h.plat.loginErr = fmt.Errorf("%w: mygo: allow Godwit to open at login in System Settings > General > Login Items", ErrLoginItemOff)
	h.plat.mu.Unlock()
	h.openSettings("general")
	h.click("开机时自动启动")
	h.see(i18n.T("toast.close"))
	if h.tt.HasText(i18n.T("error.report")) || h.tt.HasText("mygo:") {
		t.Fatal("the login item waiting for approval shows as an unknown error to report")
	}
}

func TestSettingsPrivacyAndAbout(t *testing.T) {
	h, _ := withAccount(t)
	h.openSettings("masking")
	h.see(i18n.T("settings.keychain.ok"))
	h.openSettings("about")
	h.see("版本 " + Version)
	h.called("NewBirdView") // failed here: the logo stands in
	h.click("加星标")          // no gh: GitHub stars it
	h.called("OpenURL https://github.com/godwit-email/godwit")
	h.click("检查更新")
	h.called("CheckForUpdates")
	h.plat.mu.Lock()
	h.plat.latest = "9.0.0"
	h.plat.mu.Unlock()
	h.openSettings("masking")
	h.openSettings("about")
	h.click("升级到 9.0.0")
	h.plat.mu.Lock()
	h.plat.gh = true
	h.plat.mu.Unlock()
	h.openSettings("masking")
	sp := h.openSettings("about")
	h.until("gh found", func() bool { return sp.gh }) // asked off the UI thread as the page opens
	h.click("加星标")
	h.called("StarRepo")
	h.see("GitHub") // starred: a link like the others
}

// blockingUpdate is the Service's UpdateAccount, whose first call waits
// for release; it records each call's IMAP host as it starts and ends.
type blockingUpdate struct {
	svc     *core.Service
	mu      sync.Mutex
	log     []string
	release chan struct{}
	calls   int
}

func (b *blockingUpdate) update(ctx context.Context, id int64, p core.AccountPatch) (core.Account, error) {
	b.mu.Lock()
	b.calls++
	n := b.calls
	host := p.Servers.Receiving.Host
	b.log = append(b.log, "start "+host)
	b.mu.Unlock()
	if n == 1 {
		<-b.release
	}
	acc, err := b.svc.UpdateAccount(ctx, id, p)
	b.mu.Lock()
	b.log = append(b.log, "end "+host)
	b.mu.Unlock()
	return acc, err
}

func (b *blockingUpdate) Log() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.log)
}

// saveServers opens the servers dialog, sets the hosts and saves.
func (h *harness) saveServers(imap, smtp string) {
	h.t.Helper()
	h.click("编辑")
	h.fill("IMAP 服务器", imap)
	h.fill("SMTP 服务器", smtp)
	h.click("保存")
}

func TestSettingsAccountWritesOrdered(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings(accountRoute(acc.ID))
	b := &blockingUpdate{svc: h.env.Svc, release: make(chan struct{})}
	p.update = b.update
	h.saveServers("localhost", "127.0.0.1")
	h.until("the first save blocks", func() bool { return len(b.Log()) == 1 })
	h.click("取消")
	h.saveServers("127.0.0.1", "localhost")
	h.drain()
	if got := b.Log(); len(got) != 1 {
		t.Fatalf("the second save started while the first ran: %q", got)
	}
	close(b.release)
	want := []string{"start localhost", "end localhost", "start 127.0.0.1", "end 127.0.0.1"}
	h.until("both saves", func() bool { return slices.Equal(b.Log(), want) })
	h.until("the dialog closes", func() bool { return p.dialog == "" })
	if got := h.account(acc.ID); got.Receiving.Host != "127.0.0.1" || got.Sending.Host != "localhost" {
		t.Fatalf("stored IMAP %q SMTP %q, want the second save's 127.0.0.1 / localhost", got.Receiving.Host, got.Sending.Host)
	}
}

func TestSettingsStaleDialogResult(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings(accountRoute(acc.ID))
	b := &blockingUpdate{svc: h.env.Svc, release: make(chan struct{})}
	p.update = b.update
	h.saveServers("localhost", "127.0.0.1")
	h.until("the first save blocks", func() bool { return len(b.Log()) == 1 })
	h.click("取消")
	h.click("编辑")
	h.fill("IMAP 服务器", "typing.example")
	close(b.release)
	h.until("the first save ends", func() bool { return len(b.Log()) == 2 })
	h.until("the reload after it", func() bool { h.drain(); return h.app.writes.chains[accountRoute(acc.ID)] == nil })
	h.tt.Frame()
	if p.dialog != "servers" || !p.open || p.busy || p.servers.imapHost != "typing.example" {
		t.Fatalf("the old save touched the new dialog: %q open %v busy %v host %q", p.dialog, p.open, p.busy, p.servers.imapHost)
	}
}

func TestSettingsSavedFieldSurvivesStaleLoad(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings(accountRoute(acc.ID))
	stale := slices.Clone(h.app.accounts)
	release, releaseAgain := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	fetch := h.app.fetch
	h.app.fetch = func(ctx context.Context) (core.Settings, []core.Account, error) {
		st, accs, err := fetch(ctx)
		switch calls.Add(1) {
		case 1: // read before the save: hand back the old accounts
			<-release
			return st, stale, err
		case 2: // the reload the save asked for: held so the stale load is seen alone
			<-releaseAgain
		}
		return st, accs, err
	}
	h.app.load()
	live.Bump()
	staleGen := h.app.loads.Gen()
	h.until("the stale load runs", func() bool { return calls.Load() == 1 })
	h.fillRow("发件人名称", "Alice Liddell")
	h.advance(accountSaveDelay)
	h.until("saved", func() bool { return p.forms[acc.ID].ok.Name == "Alice Liddell" })
	if h.app.accounts[0].Name != "Alice Liddell" {
		t.Fatalf("the saved account was not merged: %+v", h.app.accounts[0])
	}
	// Loads are single-flight: the save's reload waits for the stale load,
	// which lands after the save with the old accounts: the merged copy stays.
	close(release)
	h.until("the stale load applies", func() bool { return h.app.accountsGen == staleGen })
	if h.app.accounts[0].Name != "Alice Liddell" {
		t.Fatalf("a stale load took the save back: %+v", h.app.accounts[0])
	}
	h.tt.Frame()
	if f := p.forms[acc.ID]; f.name != "Alice Liddell" {
		t.Fatalf("a stale load reverted the field to %q", f.name)
	}
	h.until("the reload after the save runs", func() bool { return calls.Load() == 2 })
	close(releaseAgain)
	h.until("the reload after the save applies", func() bool { return h.app.accountsGen > staleGen })
	h.tt.Frame()
	if f := p.forms[acc.ID]; f.name != "Alice Liddell" || h.app.accounts[0].Name != "Alice Liddell" {
		t.Fatalf("after the reload: field %q, account %+v", f.name, h.app.accounts[0])
	}
}

func TestSettingsStaleLoadKeepsSavedSettings(t *testing.T) {
	h, _ := withAccount(t)
	release := make(chan struct{})
	var calls atomic.Int32
	fetch := h.app.fetch
	h.app.fetch = func(ctx context.Context) (core.Settings, []core.Account, error) {
		st, accs, err := fetch(ctx) // reads the settings before the save
		if calls.Add(1) == 1 {
			<-release
		}
		return st, accs, err
	}
	h.app.load()
	live.Bump()
	h.until("the load read", func() bool { return calls.Load() == 1 })
	h.openSettings("general")
	h.click("开机时自动启动")
	h.until("saved", func() bool { return h.app.writes.keys["settings"] == nil && h.app.settingsOK.LaunchAtLogin })
	gen := h.app.loads.Gen()
	close(release)
	h.until("the old load finishes", func() bool { return h.app.accountsGen == gen })
	if !h.app.settings.LaunchAtLogin {
		t.Fatal("a load begun before the save reverted the setting")
	}
}

func TestSettingsLanguageAtStart(t *testing.T) {
	t.Cleanup(func() { i18n.SetLanguage("zh-CN") })
	h := newHarness(t, func(e *coretest.Env) {
		e.AddAccount(t, "alice@example.com")
		st, err := e.Svc.GetSettings(context.Background())
		if err == nil {
			st.UILanguage = "en"
			_, err = e.Svc.SetSettings(context.Background(), st)
		}
		if err != nil {
			t.Fatal(err)
		}
	})
	h.see("Mail")
	h.see("Settings")
}

// gatedSettings blocks the App's first settings save until releaseSave, and
// (once armed) a load after it read the settings until releaseLoad.
type gatedSettings struct {
	releaseSave, releaseLoad chan struct{}
	saves                    atomic.Int32
	armed, read              atomic.Bool
}

func gateSettings(h *harness) *gatedSettings {
	g := &gatedSettings{releaseSave: make(chan struct{}), releaseLoad: make(chan struct{})}
	save, fetch := h.app.saveSettings, h.app.fetch
	h.app.saveSettings = func(ctx context.Context, st core.Settings) (core.Settings, error) {
		if g.saves.Add(1) == 1 {
			select {
			case <-g.releaseSave:
			case <-ctx.Done():
			}
		}
		return save(ctx, st)
	}
	h.app.fetch = func(ctx context.Context) (core.Settings, []core.Account, error) {
		st, accs, err := fetch(ctx)
		if g.armed.CompareAndSwap(true, false) {
			g.read.Store(true)
			select {
			case <-g.releaseLoad:
			case <-ctx.Done():
			}
		}
		return st, accs, err
	}
	return g
}

// staleLoad starts a load that reads the stored settings now and is held;
// it returns the load's gen.
func (g *gatedSettings) staleLoad(h *harness) uint64 {
	g.armed.Store(true)
	h.app.load()
	live.Bump()
	gen := h.app.loads.Gen()
	h.until("the load read", func() bool { return g.read.Load() })
	return gen
}

func TestSettingsLoadDuringSaveKeepsEdit(t *testing.T) {
	h, _ := withAccount(t)
	g := gateSettings(h)
	h.openSettings("general")
	h.click("开机时自动启动")
	h.until("the save blocks", func() bool { return g.saves.Load() == 1 })
	gen := g.staleLoad(h)
	close(g.releaseSave)
	h.until("saved", func() bool { return h.app.writes.keys["settings"] == nil && h.app.settingsOK.LaunchAtLogin })
	close(g.releaseLoad)
	h.until("the load applies", func() bool { return h.app.accountsGen == gen })
	if !h.app.settings.LaunchAtLogin {
		t.Fatal("a load that read before the save reverted the edit")
	}
}

func TestSettingsLoadBeforeSaveKeepsBothEdits(t *testing.T) {
	h, _ := withAccount(t)
	g := gateSettings(h)
	h.openSettings("general")
	h.click("开机时自动启动")
	h.until("the save blocks", func() bool { return g.saves.Load() == 1 })
	gen := g.staleLoad(h)
	close(g.releaseLoad)
	h.until("the load applies", func() bool { return h.app.accountsGen == gen })
	if !h.app.settings.LaunchAtLogin {
		t.Fatal("a load during the save reverted the edit")
	}
	h.click("在菜单栏显示未读数")
	close(g.releaseSave)
	h.until("saves done", func() bool { return h.app.writes.keys["settings"] == nil })
	st, err := h.env.Svc.GetSettings(context.Background())
	if err != nil || !st.LaunchAtLogin || !st.UnreadInMenuBar {
		t.Fatalf("stored %+v, %v; want both edits", st, err)
	}
}

func TestCloseSavesSettings(t *testing.T) {
	h, acc := withAccount(t)
	h.openSignature(acc.ID, "Work")
	h.plat.sigType("<p>Bye</p>")
	closed := false
	h.app.BeforeClose(func() {
		closed = true
		if got := h.account(acc.ID).Signature; got != core.SignatureHTMLPrefix+"<p>Bye</p>" {
			t.Errorf("closed before the signature saved: %q", got)
		}
	})
	h.until("closed", func() bool { return closed })

	// A settings snapshot still saving holds the close until it is done.
	release := make(chan struct{})
	save := h.app.saveSettings
	h.app.saveSettings = func(ctx context.Context, st core.Settings) (core.Settings, error) {
		<-release
		return save(ctx, st)
	}
	st := h.app.settings
	st.Theme = "dark"
	h.app.changeSettings(st)
	live.Bump()
	closed = false
	h.app.BeforeClose(func() { closed = true })
	h.drain()
	if closed {
		t.Fatal("closed while the settings were saving")
	}
	close(release)
	h.until("closed after the settings saved", func() bool { return closed })
}

// localAPISock is the socket the settings show for the harness's data
// directory, /tmp/gw.
var localAPISock = filepath.Join("/tmp/gw", rpc.SocketName)

// localAPIHarness is withAccount with the stored settings set by edit
// before the App starts, and the data directory /tmp/gw.
func localAPIHarness(t *testing.T, edit func(*core.Settings)) *harness {
	h := newHarness(t, func(e *coretest.Env) {
		e.AddAccount(t, "alice@example.com")
		if edit != nil {
			st, err := e.Svc.GetSettings(context.Background())
			if err == nil {
				edit(&st)
				_, err = e.Svc.SetSettings(context.Background(), st)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	})
	h.plat.mu.Lock()
	h.plat.dataDir = "/tmp/gw"
	h.plat.mu.Unlock()
	h.until("initial load", func() bool { return h.app.loaded })
	return h
}

func TestLocalAPIDefaultOff(t *testing.T) {
	h := localAPIHarness(t, nil)
	if h.app.settings.LocalAPI {
		t.Fatal("the Local API is on by default")
	}
	h.aiTab(aiApps)
	h.see("允许外部应用和脚本接入")
	if h.tt.HasText(localAPISock) || h.tt.HasText(`"mcp"`) {
		t.Fatal("the socket shows while the Local API is off")
	}
}

func TestLocalAPISwitch(t *testing.T) {
	h := localAPIHarness(t, nil)
	h.aiTab(aiApps)
	h.click("允许外部应用和脚本接入")
	h.see(localAPISock)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	q, _ := json.Marshal(exe)
	config := `{"command": ` + string(q) + `, "args": ["mcp"]}`
	if h.tt.HasText(config) {
		t.Fatal("the config shows; it is only copied")
	}
	h.click("复制配置")
	if got := h.tt.Clipboard(); got != config {
		t.Fatalf("clipboard %q, want %q", got, config)
	}
	h.see("已复制")
	h.click("复制路径")
	if got := h.tt.Clipboard(); got != localAPISock {
		t.Fatalf("clipboard %q, want the socket", got)
	}
	h.until("saved on", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.LocalAPI
	})
	h.click("允许外部应用和脚本接入")
	h.until("the socket hides", func() bool { h.tt.Frame(); return !h.tt.HasText(localAPISock) })
	h.until("saved off", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && !st.LocalAPI
	})
}

// A stored LocalAPI shows the socket once the settings first load.
func TestLocalAPIStartsOnLoad(t *testing.T) {
	h := localAPIHarness(t, func(st *core.Settings) { st.LocalAPI = true })
	h.aiTab(aiApps)
	h.see(localAPISock)
}

func TestLocalAPICopyWarnsFullAccess(t *testing.T) {
	t.Cleanup(func() { i18n.SetLanguage("zh-CN") })
	h := localAPIHarness(t, nil)
	h.aiTab(aiApps)
	h.see("允许这台电脑上的 AI 工具（godwit mcp）和脚本（godwit call）连接 Godwit")
	h.see("完整的本机 API 能读取邮件、发送邮件、修改账户和设置")
	h.see("只能读取邮件及附件、写草稿，能读哪些邮件看「AI 工具能访问的邮件」，能否发信看「通过 MCP 发送」")
	i18n.SetLanguage("en")
	live.Bump()
	h.tt.Frame()
	h.see("Lets AI tools (godwit mcp) and scripts (godwit call) on this computer connect to Godwit")
	h.see("The full Local API can read mail, send mail, and change accounts and settings")
	h.see("can only read mail and its attachments and write drafts, Mail AI tools can access decides which mail, and Send through MCP decides whether they can send")
}

// A data directory other than the default goes into the MCP config.
func TestLocalAPIMCPConfigDataDir(t *testing.T) {
	h := localAPIHarness(t, func(st *core.Settings) { st.LocalAPI = true })
	h.plat.mu.Lock()
	h.plat.dataDir, h.plat.customDir = `/tmp/gw "x"`, true
	h.plat.mu.Unlock()
	h.aiTab(aiApps)
	exe, _ := os.Executable()
	q, _ := json.Marshal(exe)
	config := `{"command": ` + string(q) + `, "args": ["mcp","--data-dir","/tmp/gw \"x\""]}`
	if h.tt.HasText(config) {
		t.Fatal("the config shows; it is only copied")
	}
	h.click("复制配置")
	if got := h.tt.Clipboard(); got != config {
		t.Fatalf("clipboard %q, want %q", got, config)
	}
}

// fillRow fills the input at the right of the settings row labelled label; the
// row's text sits in the label's name too, so a click lands beside it.
func (h *harness) fillRow(label, value string) {
	h.t.Helper()
	r, ok := h.tt.Find(label)
	if !ok {
		h.t.Fatalf("no row %q", label)
	}
	if r.Y < 0 || r.Y+r.H > 820-8 { // below the window where fonts set the page taller (Linux): scroll it in, as click does
		h.tt.Scroll(ui.Point{X: 900, Y: 400}, 0, r.Y-400)
		h.tt.Frame()
		r, _ = h.tt.Find(label)
	}
	h.tt.ClickAt(ui.Point{X: r.X + r.W + theme.SettingsControlWidth/2, Y: r.Y + r.H/2})
	h.tt.Command("selectAll")
	h.typeText(value)
}

// clickRemove presses the 删除账户 button, found by its accessible label (the visible text is also the section title).
func (h *harness) clickRemove() { h.t.Helper(); h.click("删除账户 alice@example.com") }

// quietAccount is an account on a harness with no background sync, so only the test's own events set a sync time.
func quietAccount(t *testing.T) (*harness, core.Account) {
	var acc core.Account
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) { acc = e.AddAccount(t, "alice@example.com") })
	h.until("initial load", func() bool { return h.app.loaded })
	return h, acc
}

// syncedHoursAgo delivers a SyncFinished through the app's event path and moves the clock on.
func (h *harness) syncedHoursAgo(id int64, hours int) {
	h.app.onEvent(events.Event{Type: events.SyncFinished, AccountID: id})
	live.Bump()
	h.advance(time.Duration(hours) * time.Hour)
	h.tt.Frame()
}

func TestAccountHeaderMeta(t *testing.T) {
	h, acc := quietAccount(t)
	st := h.app.settings
	st.Theme = "dark"
	h.app.changeSettings(st)
	live.Bump()
	h.openSettings(accountRoute(acc.ID))
	if _, ok := h.tt.Find("已同步"); !ok {
		t.Fatalf("no bare chip before a sync: %q", h.tt.Texts())
	}
	h.syncedHoursAgo(acc.ID, 3)
	h.see("已同步 · 3 小时前")
	// The header's sync status follows the meta, a green dot left of its text.
	status, ok := h.tt.Find("已同步 · 3 小时前")
	if !ok {
		t.Fatalf("no sync status: %q", h.tt.Texts())
	}
	img, want, found := h.tt.Image(), theme.Dark().Success.SRGB(), false
	y := int(status.Y + status.H/2)
	for x := int(status.X) - 1; x > int(status.X)-theme.Icon && !found; x-- {
		got := img.RGBAAt(x, y)
		found = max(diff(got.R, want.R), diff(got.G, want.G), diff(got.B, want.B)) <= 8
	}
	if !found {
		t.Fatalf("no Success dot left of the status on row %d", y)
	}
}

func TestReauthBannerElapsed(t *testing.T) {
	h, acc := quietAccount(t)
	h.env.IMAP(acc.ID).SetPassword("x")
	_ = h.env.Svc.SyncNow(context.Background(), acc.ID) // fails: no SyncFinished
	h.openSettings(accountRoute(acc.ID))
	h.until("unknown-time banner", func() bool {
		h.advance(refreshEvery)
		return h.tt.HasText("登录已过期") && h.tt.HasText("已停止同步。")
	})
	h.syncedHoursAgo(acc.ID, 3)
	h.see("3 小时前起停止同步。")
	h.see("需要重新登录")
}

func TestDeleteAccountOutline(t *testing.T) {
	h, acc := withAccount(t)
	h.openSettings(accountRoute(acc.ID))
	help := i18n.T("settings.account.remove.help")
	h.see(strings.TrimSuffix(help, "。"))
	if h.tt.HasText(help) {
		t.Fatal("row desc keeps the trailing 。")
	}
	h.clickRemove()
	h.see("删除 alice@example.com？") // the dialog keeps the email
}

// TestSyncRangeLabels: onboarding recommends 2000, settings lists it plain.
func TestSyncRangeLabels(t *testing.T) {
	for _, lang := range []string{"zh-CN", "en"} {
		i18n.SetLanguage(lang)
		onb, set := i18n.T("onboarding.sync.2000"), rangeOptions()[0].Label
		if !strings.Contains(onb, "（推荐）") && !strings.Contains(onb, "recommended") || strings.Contains(set, "推荐") || strings.Contains(set, "recommended") || set == "" {
			t.Errorf("%s: onboarding %q, settings %q", lang, onb, set)
		}
	}
	i18n.SetLanguage("zh-CN")
	live.Bump()
}

// The ranges are 2000, 3 months and all, nothing else; the header counts the
// folders once synced.
func TestSyncRangeOptionsAndFolders(t *testing.T) {
	opts := rangeOptions()
	var got []string
	for _, o := range opts {
		got = append(got, o.Label)
	}
	if want := "每个文件夹最近 2000 封|最近 3 个月|全部"; strings.Join(got, "|") != want {
		t.Fatalf("options %q", got)
	}
	// A limit set outside the app shows as it is, as an option of its own.
	if o := rangeOptions(core.SyncRange{Limit: 500}, core.SyncRange{Months: 3}); len(o) != 4 || o[3].Label != "每个文件夹最近 500 封" {
		t.Fatalf("options with 500: %+v", o)
	}
	h, acc := withAccount(t)
	h.syncNow(acc)
	h.openSettings(accountRoute(acc.ID))
	h.waitMail("the header counts the folders", func() bool { return h.tt.HasText("其他邮箱 · 4 个文件夹") })
}

// A signature page that never answers the flush holds the close for
// signatureFlushWait, then the window asks.
func TestCloseAsksWhenSignatureUnsaved(t *testing.T) {
	h, acc := withAccount(t)
	h.openSignature(acc.ID, "Work")
	h.plat.sigMute()
	closed := false
	h.app.BeforeClose(func() { closed = true })
	h.drain()
	if closed || h.app.closeAsk {
		t.Fatalf("settled before the flush: closed %v, ask %v", closed, h.app.closeAsk)
	}
	h.advance(signatureFlushWait)
	h.until("asks", func() bool { return h.app.closeAsk })
	if closed {
		t.Fatal("closed with the signature unsaved")
	}
	h.see("签名没有保存成功")
	// A save that lands late settles the close it held.
	h.plat.sigAnswer(true)
	h.until("closed after the late save", func() bool { return closed })
}

// A signature page that never ran holds no edit: closing neither waits
// nor asks.
func TestCloseIgnoresDeadSignaturePage(t *testing.T) {
	h, acc := withAccount(t)
	h.openSignature(acc.ID, "Work")
	h.plat.sigMute()
	h.plat.sigDead()
	closed := false
	h.app.BeforeClose(func() { closed = true })
	h.until("closed", func() bool { return closed })
	if h.app.closeAsk {
		t.Fatal("asked")
	}
}

// Closing the App closes the signature page.
func TestAppCloseClosesSignatureView(t *testing.T) {
	h, acc := withAccount(t)
	h.openSignature(acc.ID, "Work")
	h.app.Close()
	h.called("CloseSignatureView")
}

// The signature page saves a signature's edit as that one when native
// switches it to another; the other is untouched.
func TestSignatureSwitchKeepsSignatures(t *testing.T) {
	h, acc := withAccount(t)
	a := h.openSignature(acc.ID, "A")
	h.plat.sigType("<p>Alice</p>")
	b := h.openSignature(0, "B")
	if got := h.signatureHTML(a.ID); got != core.SignatureHTMLPrefix+"<p>Alice</p>" {
		t.Fatalf("a's signature %q", got)
	}
	if got := h.signatureHTML(b.ID); got != "" {
		t.Fatalf("b's signature %q", got)
	}
	if n := len(slices.DeleteFunc(h.plat.Calls(), func(c string) bool { return c != "NewSignatureView" })); n != 1 {
		t.Fatalf("%d signature views, want one", n)
	}
}

// The HTML mode edits the stored code in MyGo's editor in the page's
// place: saved clean as typing pauses, too many images said and not
// saved; the toggle goes back to the page, which reads it again.
func TestSignatureHTMLMode(t *testing.T) {
	h, acc := withAccount(t)
	sig := h.openSignature(acc.ID, "A")
	text := core.SignatureHTMLPrefix + "<p>Alice</p>"
	if _, err := h.env.Svc.UpdateSignature(context.Background(), sig.ID, core.SignaturePatch{HTML: &text}); err != nil {
		t.Fatal(err)
	}
	p := h.app.pages[PageSettings].(*settingsPage)
	h.app.SignatureHTML()
	h.until("the code loads", func() bool { return p.sigCode != nil && !p.sigCode.loading })
	if got := p.sigCode.st.Buffer.String(); got != "<p>Alice</p>" {
		t.Fatalf("code %q", got)
	}
	h.see("保存时会去掉脚本、事件属性和外链图片。图片在代码里写作 cid:…，要加新图片请切回富文本用「插入图片」上传。")

	p.sigCode.st.Buffer.Set(`<p onclick="x()">Bob</p><script>alert(1)</script>`)
	h.tt.Advance(codeLook) // the mode looks for an edit
	h.advance(accountSaveDelay)
	h.until("saved clean", func() bool { return h.signatureHTML(sig.ID) == core.SignatureHTMLPrefix+"<p>Bob</p>" })

	five := "<p>Bob</p>"
	for i := range core.SignatureImagesMax + 1 {
		five += `<img src="data:image/png;base64,` + tinyPNG(t, uint8(i)) + `">`
	}
	p.sigCode.st.Buffer.Set(five)
	h.tt.Advance(codeLook) // the mode looks for an edit
	h.advance(accountSaveDelay)
	h.see("最多 4 张图片，这次修改没有保存")
	if got := h.signatureHTML(sig.ID); got != core.SignatureHTMLPrefix+"<p>Bob</p>" {
		t.Fatalf("a refused save changed the signature: %q", got)
	}

	shows := len(slices.DeleteFunc(h.plat.Calls(), func(c string) bool { return !strings.HasPrefix(c, "ShowSignature") }))
	h.click("HTML 代码")
	// The close saves in the background; a click before it answers is ignored.
	h.until("the close's save answers", func() bool { return p.sigCode == nil || !p.sigCode.closing })
	if p.sigCode == nil {
		t.Fatal("left the HTML mode with its save refused: the edit would be lost")
	}
	p.sigCode.st.Buffer.Set("<p>Bobby</p>")
	h.tt.Advance(codeLook) // the mode looks for an edit
	h.click("HTML 代码")
	h.until("back to the page, which reads it again", func() bool {
		return p.sigCode == nil && len(slices.DeleteFunc(h.plat.Calls(), func(c string) bool { return !strings.HasPrefix(c, "ShowSignature") })) > shows
	})
}

// Deleting a signature open in the HTML mode drops its code: the HTML
// mode works for the next one.
func TestSignatureDeletedInHTMLMode(t *testing.T) {
	h, acc := withAccount(t)
	h.openSignature(0, "Other")
	sig := h.openSignature(acc.ID, "A")
	p := h.app.pages[PageSettings].(*settingsPage)
	h.app.SignatureHTML()
	h.until("the code loads", func() bool { return p.sigCode != nil && !p.sigCode.loading })
	h.click("删除签名「A」")
	h.click("删除")
	h.until("deleted", func() bool { return h.app.route.Settings == "signatures" })
	h.until("its code dropped", func() bool { return p.sigCode == nil })
	_ = sig
	h.click("Other")
	h.until("the page shows Other", func() bool { return h.plat.sigShown() != 0 && h.app.route.Settings != "signatures" })
	h.app.SignatureHTML()
	h.until("the HTML mode opens again", func() bool { return p.sigCode != nil && !p.sigCode.loading })
}

// An HTML-mode save that failed is tried again when the App closes: the
// code shown is never dropped unsaved.
func TestSignatureHTMLFailedSaveRetriedOnClose(t *testing.T) {
	h, acc := withAccount(t)
	sig := h.openSignature(acc.ID, "A")
	p := h.app.pages[PageSettings].(*settingsPage)
	h.app.SignatureHTML()
	h.until("the code loads", func() bool { return p.sigCode != nil && !p.sigCode.loading })

	db, err := sqlite.Open(t.Context(), filepath.Join(h.env.DataDir, "godwit.db"), sqlite.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(q string) {
		if _, err := db.Execute(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec("ALTER TABLE signatures RENAME TO signatures_away")
	p.sigCode.st.Buffer.Set("<p>Kept</p>")
	h.tt.Advance(codeLook) // the mode looks for an edit
	h.advance(accountSaveDelay)
	h.until("the save failed", func() bool { return p.sigCode.stop == nil && len(h.app.writes.chains) == 0 })
	exec("ALTER TABLE signatures_away RENAME TO signatures")
	if got := h.signatureHTML(sig.ID); got == core.SignatureHTMLPrefix+"<p>Kept</p>" {
		t.Fatal("the first save did not fail")
	}

	closed := false
	h.app.BeforeClose(func() { closed = true })
	h.until("closed", func() bool { return closed })
	if got := h.signatureHTML(sig.ID); got != core.SignatureHTMLPrefix+"<p>Kept</p>" {
		t.Fatalf("stored %q: the close did not save the code again", got)
	}
}

// tinyPNG is a 1×1 PNG of a shade, base64.
func tinyPNG(t *testing.T, shade uint8) string {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.Gray{Y: shade})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

// 签名: the empty state makes one and opens it; the list shows each with
// its users and text; a row opens it.
func TestSignaturesList(t *testing.T) {
	h, acc := withAccount(t)
	h.openSettings("signatures")
	h.see("还没有签名")
	if h.tt.HasText("在签名前加分隔线（-- ）") {
		t.Error("the options show with no signature")
	}
	h.click("新建签名")
	h.until("made and opened", func() bool { return strings.HasPrefix(h.app.route.Settings, "signature:") })
	h.see("未命名签名")
	h.see("没有账户在用")

	sig := h.openSignature(acc.ID, "Work")
	text := core.SignatureHTMLPrefix + "<p><b>Alice</b></p><p>CEO</p><p>Acme</p>"
	if _, err := h.env.Svc.UpdateSignature(context.Background(), sig.ID, core.SignaturePatch{HTML: &text}); err != nil {
		t.Fatal(err)
	}
	h.app.load()
	live.Bump()
	h.openSettings("signatures")
	h.see("1 个账户在用")
	h.see("CEO")
	if h.tt.HasText("Acme") {
		t.Error("the preview shows more than two lines")
	}
	h.see("方便 Mutt、Thunderbird 这类客户端识别和折叠签名")
	h.click("在签名前加分隔线（-- ）")
	h.until("the delimiter is on", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.SignatureDelimiter
	})
	h.click("Work")
	h.until("opened", func() bool { return h.app.route.Settings == signatureRoute(sig.ID) })
	h.click("后退") // the title bar's back: the list was the route before
	h.until("back to the list", func() bool { return h.app.route.Settings == "signatures" })
}

// A signature's page: its name saves once typing pauses; 默认用于 switches
// replace an account's signature; 删除签名 says who loses it, then deletes.
func TestSignatureDetail(t *testing.T) {
	var a, b core.Account
	h := newHarness(t, func(e *coretest.Env) {
		a = e.AddAccount(t, "alice@example.com")
		b = e.AddAccount(t, "bob@example.com")
	})
	h.until("initial load", func() bool { return h.app.loaded })
	other := h.openSignature(b.ID, "Other")
	sig := h.openSignature(a.ID, "Work")
	h.see("1 个账户在用")
	h.see("正在用这个签名")
	h.see("现在用「Other」")

	h.fillRow("名称", "Work 2")
	h.advance(accountSaveDelay)
	h.until("renamed", func() bool { return h.signatureHTML(sig.ID) == "" && h.app.signatures[1].Name == "Work 2" })

	h.click("bob@example.com 默认用这个签名")
	h.until("bob uses it", func() bool { return h.account(b.ID).SignatureID == sig.ID })
	h.see("2 个账户在用")
	h.see("删除后，alice@example.com、bob@example.com 写信时不再带签名")
	_ = other

	h.click("alice@example.com 默认用这个签名")
	h.until("alice has none", func() bool { return h.account(a.ID).SignatureID == 0 })
	h.see("现在不带签名")

	h.click("删除签名「Work 2」")
	h.see("删除「Work 2」？")
	h.click("删除")
	h.until("deleted", func() bool { return h.account(b.ID).SignatureID == 0 && h.app.route.Settings == "signatures" })
	h.see("Other")
}

// The account page picks its default signature and previews it.
func TestAccountDefaultSignature(t *testing.T) {
	h, acc := withAccount(t)
	sig := h.openSignature(0, "Work")
	text := core.SignatureHTMLPrefix + "<p>Alice at work</p>"
	if _, err := h.env.Svc.UpdateSignature(context.Background(), sig.ID, core.SignaturePatch{HTML: &text}); err != nil {
		t.Fatal(err)
	}
	h.app.load()
	live.Bump()
	h.openSettings(accountRoute(acc.ID))
	h.click("不使用签名")
	h.click("Work")
	h.until("picked", func() bool { return h.account(acc.ID).SignatureID == sig.ID })
	h.see("Alice at work")
	h.click("设置 › 签名")
	h.until("opened", func() bool { return h.app.route.Settings == "signatures" })
}

// 隐私与安全 lists the trusted senders; 移除 stops trusting one.
func TestSettingsTrustedSenders(t *testing.T) {
	h, _ := withAccount(t)
	h.openSettings("images")
	h.see("还没有信任的发件人")
	if err := h.env.Svc.TrustImageSender(context.Background(), "Bob <bob@example.com>"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.advance(refreshEvery)
	h.see("bob@example.com")
	h.click("移除 bob@example.com") // the button names whom it removes
	h.until("untrusted", func() bool {
		l, err := h.env.Svc.TrustedImageSenders(context.Background())
		return err == nil && len(l) == 0
	})
	h.settle()
	h.advance(refreshEvery)
	h.see("还没有信任的发件人")
}

func TestMailboxRoleOptions(t *testing.T) {
	b := &mailbox{folders: []core.Folder{{ID: 1, Name: "INBOX", Role: "inbox"}, {ID: 2, Name: "Sent", Role: "sent"},
		{ID: 3, Name: "Trash", Role: "trash"}, {ID: 4, Name: "Archive", Role: "archive"}, {ID: 5, Name: "Bin"}},
		roles: [5]int64{0, 2, 0, 3, 4}}
	labels := func(i int) string {
		var out []string
		for _, o := range roleOptions(b, i) {
			out = append(out, o.Label)
		}
		return strings.Join(out, "|")
	}
	for i, want := range []string{
		"不使用|Bin",  // drafts: none yet; never another role's folder
		"Sent|Bin", // sent: no 不使用 once set
		"不使用|Bin",  // junk
		"Trash|Bin",
		"Archive|Bin|不使用", // archive keeps 不使用
	} {
		if got := labels(i); got != want {
			t.Errorf("%s: %q, want %q", mailboxRoles[i], got, want)
		}
	}
}

func TestSettingsMailboxPurge(t *testing.T) {
	h, acc := withAccount(t)
	h.syncNow(acc)
	h.openSettings(accountRoute(acc.ID))
	h.see("邮箱行为")
	h.see("超过这个时间的已删除邮件会被永久删除")
	h.click("永不") // junk's purge comes first
	h.click("一周后")
	h.until("the junk purge saved", func() bool {
		p, err := h.env.Svc.Purges(context.Background(), acc.ID)
		return err == nil && p["junk"].Days == 7 && p["trash"].Days == 0
	})
}

// 链接 on the signature page asks in a native dialog: a bad address is
// said, a good one answered; 移除链接 for a link already there; 取消 and
// leaving the page cancel.
func TestSignatureLinkDialog(t *testing.T) {
	h, acc := withAccount(t)
	h.openSignature(acc.ID, "A")
	type ans struct {
		url string
		ok  bool
	}
	var got []ans
	answer := func(url string, ok bool) { got = append(got, ans{url, ok}) }

	h.app.SignatureLink("", answer)
	h.see("链接地址")
	h.fill("链接地址", "example.com")
	h.click("添加链接")
	h.see("请输入以 http://、https:// 或 mailto: 开头的地址")
	r, _ := h.tt.Find("链接地址") // the field under its label: the error moved the focus off it
	h.tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H + 16})
	h.tt.Command("selectAll")
	h.typeText("https://example.com/a")
	h.click("添加链接")
	h.until("answered", func() bool { return len(got) == 1 })
	if got[0] != (ans{"https://example.com/a", true}) {
		t.Fatalf("answer %+v", got[0])
	}

	h.app.SignatureLink("https://example.com/a", answer)
	h.click("移除链接")
	h.until("taken off", func() bool { return len(got) == 2 && got[1] == ans{"", true} })

	h.app.SignatureLink("", answer)
	h.click("取消")
	h.until("cancelled", func() bool { return len(got) == 3 && got[2] == ans{"", false} })

	h.app.SignatureLink("", answer)
	h.openSettings("general")
	h.until("leaving cancels", func() bool { return len(got) == 4 && got[3] == ans{"", false} })
}

func TestLinkHref(t *testing.T) {
	for in, want := range map[string]string{
		" https://example.com/a ": "https://example.com/a",
		"HTTP://Example.com":      "http://Example.com",
		"mailto:bob@example.com":  "mailto:bob@example.com",
		"example.com":             "",
		"https://":                "",
		"mailto:":                 "",
		"javascript:alert(1)":     "",
	} {
		got, ok := linkHref(in)
		if got != want || ok != (want != "") {
			t.Errorf("linkHref(%q) = %q, %v", in, got, ok)
		}
	}
}

func TestSettingsBlockedSenders(t *testing.T) {
	h, _ := withAccount(t)
	h.openSettings("blocked")
	h.see("没有已屏蔽的发件人")
	if err := h.env.Svc.BlockSender(context.Background(), "spammer@example.com"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	h.advance(refreshEvery)
	h.see("spammer@example.com")
	h.click("取消屏蔽 spammer@example.com")
	h.until("unblocked", func() bool {
		l, err := h.env.Svc.BlockedSenders(context.Background())
		return err == nil && len(l) == 0
	})
	h.settle()
	h.advance(refreshEvery)
	h.see("没有已屏蔽的发件人")
}

// 接入 AI 应用 offers the AI apps on this computer; a click writes godwit
// mcp into one's config, another takes it out.
func TestConnectAIApp(t *testing.T) {
	h := localAPIHarness(t, func(st *core.Settings) { st.LocalAPI = true })
	config := filepath.Join(h.home, ".claude.json")
	if err := os.MkdirAll(filepath.Join(h.home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := h.aiTab(aiApps)
	h.see("选中的应用可以读取你的邮件、起草回复。其他应用请复制配置手动添加。")
	h.see("Claude Code")
	if h.tt.HasText("ChatGPT (Codex)") {
		t.Fatal("Codex is offered, though it is not on this computer")
	}
	h.click("Claude Code")
	h.see("已接入 Claude Code，新开一个会话后生效。")
	h.until("written", func() bool {
		b, err := os.ReadFile(config)
		return err == nil && strings.Contains(string(b), `"godwit"`) && strings.Contains(string(b), `"mcp"`)
	})
	// A click toggles the state last read, and the toast comes before the read after it.
	h.until("the row shows it connected", func() bool { return p.clients[mcpclients.ClaudeCode] == mcpclients.On })
	h.click("Claude Code")
	h.see("已断开 Claude Code。")
	h.until("taken out", func() bool { b, _ := os.ReadFile(config); return !strings.Contains(string(b), `"godwit"`) })
}

// Claude (the desktop app) is opened with Godwit's extension to install;
// installed, only Claude can take it out.
func TestConnectClaudeExtension(t *testing.T) {
	h := localAPIHarness(t, func(st *core.Settings) { st.LocalAPI = true })
	if err := os.MkdirAll(filepath.Join(h.home, "Library", "Application Support", "Claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.aiTab(aiApps)
	h.click("Claude")
	h.see("已在 Claude 中打开，在弹窗里点安装即可。")
	h.until("bundled", func() bool { _, err := os.Stat(filepath.Join(h.home, "Godwit.mcpb")); return err == nil })
	installClaudeExtension(t, h.home, h.app.mcpServer())
	h.openSettings("general") // back: the AI apps are read again
	p := h.aiTab(aiApps)
	h.until("the row shows it installed", func() bool { return p.clients[mcpclients.Claude] == mcpclients.On })
	h.click("Claude")
	h.see("请在 Claude 的设置 › 扩展中移除 Godwit。")
}

// installClaudeExtension puts Godwit's extension where Claude installs it.
func installClaudeExtension(t *testing.T, home string, s mcpclients.Server) {
	dir := filepath.Join(home, "Library", "Application Support", "Claude", "Claude Extensions", "local.mcpb.godwit.godwit")
	b, _ := json.Marshal(map[string]any{"server": map[string]any{"mcp_config": map[string]any{"command": s.Command, "args": s.Args}}})
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsSecuritySection(t *testing.T) {
	h, _ := withAccount(t)
	h.openSettings("security")
	h.see(i18n.T("settings.security"))
	h.see(i18n.T("settings.security.ai"))

	if !h.app.settings.SecurityWarnings || !h.app.settings.VerifiedBadge || h.app.settings.SecurityAI {
		t.Fatalf("defaults: SecurityWarnings=%v, VerifiedBadge=%v, SecurityAI=%v, want true, true, false",
			h.app.settings.SecurityWarnings, h.app.settings.VerifiedBadge, h.app.settings.SecurityAI)
	}

	// Warnings, badges and rescan come from the native checks: shown with AI off.
	h.see(i18n.T("settings.security.warnings"))
	h.see(i18n.T("settings.security.verified"))
	h.see(i18n.T("settings.security.rescan"))

	h.click(i18n.T("settings.security.warnings"))
	h.until("warnings toggled off", func() bool { return !h.app.settings.SecurityWarnings })

	h.click(i18n.T("settings.security.verified"))
	h.until("verified badge toggled off", func() bool { return !h.app.settings.VerifiedBadge })

	// With every feature off there is nothing to rescan.
	h.until("rescan hidden", func() bool { return !h.tt.HasText(i18n.T("settings.security.rescan")) })

	h.click(i18n.T("settings.security.ai"))
	h.until("security AI toggled on", func() bool { return h.app.settings.SecurityAI })
	h.see(i18n.T("settings.security.rescan"))
}

func TestSettingsSecurityRescan(t *testing.T) {
	var acc core.Account
	h := newHarnessWith(t, []coretest.Option{coretest.WithoutAutoSync()}, func(e *coretest.Env) { acc = e.AddAccount(t, "alice@example.com") })
	h.until("initial load", func() bool { return h.app.loaded })
	for _, s := range []string{"a", "b", "c"} {
		// A signed message with ambiguous authentication is queued even on the
		// first import. The test drives no background worker/model itself.
		raw := append([]byte("DKIM-Signature: v=1; d=example.com; s=test; b=invalid\r\n"), coretest.Msg("bob@example.com", acc.Email, s, s)...)
		h.put(acc, "INBOX", raw)
	}
	h.syncNow(acc)
	st := h.app.settings
	st.SecurityAI = true
	h.app.changeSettings(st)
	live.Bump()
	p := h.openSettings("security")
	h.until("background security queue shown", func() bool { return p.secLoaded && p.secBusy })
	h.see(i18n.T("settings.security.rescan.busy"))
	p.startSecurityRescan() // the background queue must block even direct invocation
	if p.secStarting {
		t.Fatal("started another run during background analysis")
	}
	if err := h.env.Svc.StopSecurityRescan(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.readSecurityProgress()
	h.until("rescan ready", func() bool { h.advance(time.Second); return !p.securityRescanBlocked() })
	h.see(i18n.T("settings.security.rescan"))
	h.click(i18n.T("settings.security.rescan.redo"))
	h.click(i18n.T("settings.security.rescan.start"))
	p.startSecurityRescan() // synchronous guard also covers a second rapid click
	h.until("the progress shows", func() bool {
		h.tt.Frame()
		return h.tt.HasText(i18n.T("settings.security.rescan.stop"))
	})
	h.see(i18n.T("settings.security.rescan.progress"))
	h.click(i18n.T("settings.security.rescan.stop"))
	h.until("idle again", func() bool {
		h.tt.Frame()
		return h.tt.HasText(i18n.T("settings.security.rescan.start"))
	})
}

// An account on Thunderbird's client signs in again with it, or moves to an own client.
func TestSettingsReauthPublicClient(t *testing.T) {
	h, acc := withAccount(t)
	fo := &fakeOAuth{flows: map[string]chan flowResult{}}
	h.app.oauth = fo
	live.Bump()
	gmail, _ := auth.ByID("gmail")
	pub := gmail.OAuth.Public
	fetch := h.app.fetch
	h.app.fetch = func(ctx context.Context) (core.Settings, []core.Account, error) {
		st, accs, err := fetch(ctx)
		for i := range accs {
			accs[i].Provider, accs[i].AuthType, accs[i].OAuthClientID = "gmail", "oauth", pub.ID
		}
		return st, accs, err
	}
	h.app.load()
	live.Bump()
	h.until("the account signs in with OAuth", func() bool { a, _ := h.app.accountByID(acc.ID); return a.AuthType == "oauth" })
	p := h.openSettings(accountRoute(acc.ID))

	h.click("重新登录")
	h.see("使用前请知悉")
	h.click("在浏览器中登录")
	h.until("the sign-in page opens", func() bool { return len(fo.began()) == 1 })
	if got, want := fo.began()[0], (core.OAuthClient{ID: pub.ID, Secret: pub.Secret}); got != want {
		t.Fatalf("client %+v, want Thunderbird's", got)
	}
	fo.fail("f1", context.Canceled)
	h.until("the wait ends", func() bool { return !p.reauth[acc.ID] })

	h.click("重新登录")
	h.click("自己创建的")
	if p.client.id != "" {
		t.Fatalf("own client ID %q: Thunderbird's must not fill it", p.client.id)
	}
	h.fill("客户端 ID", "9-own.apps.googleusercontent.com")
	p.client.secret = "GOCSPX-9"
	live.Bump()
	h.click("在浏览器中登录")
	h.until("the sign-in with the own client", func() bool { return len(fo.began()) == 2 })
	if got, want := fo.began()[1], (core.OAuthClient{ID: "9-own.apps.googleusercontent.com", Secret: "GOCSPX-9"}); got != want {
		t.Fatalf("client %+v, want %+v", got, want)
	}
}

// Signing in again with the user's own OAuth client asks for it, the saved ID
// filled in: a blank secret keeps the saved one, a new one replaces it.
func TestSettingsReauthOwnClient(t *testing.T) {
	h, acc := withAccount(t)
	fo := &fakeOAuth{flows: map[string]chan flowResult{}}
	h.app.oauth = fo
	live.Bump()
	fetch := h.app.fetch
	h.app.fetch = func(ctx context.Context) (core.Settings, []core.Account, error) {
		st, accs, err := fetch(ctx)
		for i := range accs {
			accs[i].Provider, accs[i].AuthType, accs[i].OAuthClientID = "gmail", "oauth", "id.apps.googleusercontent.com"
		}
		return st, accs, err
	}
	h.app.load()
	live.Bump()
	h.until("the account signs in with OAuth", func() bool { a, _ := h.app.accountByID(acc.ID); return a.AuthType == "oauth" })
	p := h.openSettings(accountRoute(acc.ID))

	h.click("重新登录")
	h.see("客户端 ID")
	if p.client.id != "id.apps.googleusercontent.com" {
		t.Fatalf("client ID %q, want the saved one", p.client.id)
	}
	h.click("在浏览器中登录")
	h.until("the sign-in page opens", func() bool { return len(fo.began()) == 1 })
	if got := fo.began()[0]; got != (core.OAuthClient{Account: acc.ID}) {
		t.Fatalf("client %+v, want the saved one", got)
	}
	fo.fail("f1", context.Canceled)
	h.until("the wait ends", func() bool { return !p.reauth[acc.ID] })

	h.click("重新登录")
	h.fill("客户端密钥", " n3w ")
	h.click("在浏览器中登录")
	h.until("the sign-in page opens again", func() bool { return len(fo.began()) == 2 })
	if got, want := fo.began()[1], (core.OAuthClient{ID: "id.apps.googleusercontent.com", Secret: "n3w"}); got != want {
		t.Fatalf("client %+v, want %+v", got, want)
	}
	fo.fail("f2", context.Canceled)
	h.until("the second wait ends", func() bool { return !p.reauth[acc.ID] })

	path := filepath.Join(t.TempDir(), "client_secret_9.json")
	if err := os.WriteFile(path, []byte(`{"installed":{"client_id":"9-new.apps.googleusercontent.com","client_secret":"GOCSPX-9"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.plat.mu.Lock()
	h.plat.files = []string{path}
	h.plat.mu.Unlock()
	h.click("重新登录")
	h.click("选择文件…")
	h.see("已导入")
	h.click("在浏览器中登录")
	h.until("the sign-in with the file's client", func() bool { return len(fo.began()) == 3 })
	if got, want := fo.began()[2], (core.OAuthClient{ID: "9-new.apps.googleusercontent.com", Secret: "GOCSPX-9"}); got != want {
		t.Fatalf("client %+v, want %+v", got, want)
	}
}

// TestUpdateCard: a newer version shows in the sidebar a minute after launch
// and every check after; it opens the updater, and once it installed itself
// asks for a relaunch.
func TestUpdateCard(t *testing.T) {
	h, _ := withAccount(t)
	h.plat.mu.Lock()
	h.plat.latest = "9.0.0"
	h.plat.mu.Unlock()
	if h.advance(latestFirst - time.Second); h.tt.HasText("有新版本") {
		t.Fatal("the card shows before the updater's own check had its head start")
	}
	h.advance(time.Second)
	h.click("有新版本 v9.0.0")
	h.called("CheckForUpdates")
	h.plat.mu.Lock()
	h.plat.autoUpdates = true
	h.plat.mu.Unlock()
	h.advance(latestEvery)
	h.see("重启以更新")
	h.plat.mu.Lock()
	h.plat.latest = "" // relaunched elsewhere, or the feed took it back
	h.plat.mu.Unlock()
	h.advance(latestEvery)
	h.until("the card gone", func() bool { h.tt.Frame(); return !h.tt.HasText("重启以更新") })
}

// The remote images page lets the user keep unused cached images for a while, or until the cache is full.
func TestImageRetentionRow(t *testing.T) {
	h, _ := mailHarness(t, nil, "alice@example.com")
	p := h.app.pages[PageSettings].(*settingsPage)
	for days, want := range map[int]string{0: i18n.T("settings.remote_images.keep.forever"), 14: i18n.Tf("settings.remote_images.keep.days", 14)} {
		p.st = h.app.settings
		p.st.ImageRetentionDays = days
		tt := newTester(t, func() { theme.Apply(theme.Light()); p.remoteImagesView() }, 1100, 800)
		text := strings.Join(tt.Texts(), "|")
		for _, w := range []string{i18n.T("settings.remote_images.keep"), want} {
			if !strings.Contains(text, w) {
				t.Errorf("%d days: %q is not on the page: %q", days, w, text)
			}
		}
	}
}

func TestSettingsAccountExport(t *testing.T) {
	var arch core.Account
	h := newHarness(t, func(e *coretest.Env) {
		acc := e.AddAccount(t, "alice@example.com")
		sig := "Best,\nAlice"
		if _, err := e.Svc.UpdateAccount(context.Background(), acc.ID, core.AccountPatch{Signature: &sig, Sync: &core.SyncRange{Months: 3}}); err != nil {
			t.Fatal(err)
		}
		e.Deliver(t, acc.ID, "INBOX", coretest.Msg("bob@example.com", acc.Email, "Secret Subject", "Secret Body"))
		var err error
		if arch, err = e.Svc.AddLocalArchive(context.Background(), "Old Mail"); err != nil {
			t.Fatal(err)
		}
	})
	h.until("accounts loaded", func() bool { return h.app.loaded && len(h.app.accounts) == 2 })
	h.resize(1440, 3000)

	var mailAcc core.Account
	for _, a := range h.app.accounts {
		if a.Kind != core.KindLocalArchive {
			mailAcc = a
		}
	}

	// Local archive page does not offer account export.
	h.openSettings(accountRoute(arch.ID))
	if h.tt.HasText(i18n.T("settings.account.export.button")) {
		t.Fatal("local archive page showed export button")
	}

	// Mail account page offers export; cancelling SaveFile writes nothing and shows no toast.
	h.openSettings(accountRoute(mailAcc.ID))
	h.see(i18n.T("settings.account.export"))
	h.click(i18n.T("settings.account.export.button"))
	h.called("SaveFile godwit-accounts.json")
	h.drain()
	h.tt.Frame()
	if h.tt.HasText(i18n.T("settings.account.export.done")) {
		t.Fatal("cancelling SaveFile toasted export done")
	}

	// Choosing a path writes the versioned JSON file without credentials, mail or local archives.
	dst := filepath.Join(t.TempDir(), "godwit-accounts.json")
	h.plat.mu.Lock()
	h.plat.savePath = dst
	h.plat.calls = nil
	h.plat.mu.Unlock()

	h.click(i18n.T("settings.account.export.button"))
	h.called("SaveFile godwit-accounts.json")
	h.until("export file written", func() bool {
		b, err := os.ReadFile(dst)
		return err == nil && len(b) > 0
	})
	h.see(i18n.T("settings.account.export.done"))

	raw, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, forbidden := range []string{"secret", "Secret Subject", "Secret Body", "Old Mail", core.KindLocalArchive} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("exported file leaked %q:\n%s", forbidden, text)
		}
	}
	var exported core.AccountExport
	if err := json.Unmarshal(raw, &exported); err != nil {
		t.Fatalf("unmarshal export: %v", err)
	}
	if exported.Version != core.AccountExportVersion || len(exported.Accounts) != 1 {
		t.Fatalf("unexpected export: %+v", exported)
	}
	got := exported.Accounts[0]
	if got.Email != "alice@example.com" || got.Sync.Months != 3 || got.Signature == nil || got.Signature.HTML != "Best,\nAlice" {
		t.Fatalf("unexpected exported account: %+v", got)
	}
}

// An export bigger than one Local API message (signatures repeat per
// account) is read by the backend from its path: the preview opens, and
// the connection survives.
func TestSettingsAccountImportBigFile(t *testing.T) {
	h, alice := withAccount(t)
	exp := core.AccountExport{Version: core.AccountExportVersion, Accounts: []core.ExportedAccount{{
		Email: "carol@example.com", Username: "carol@example.com",
		Receiving: core.ExportedServer{Protocol: "imap", Host: "imap.example.com", Port: 993, Security: core.SecurityTLS, Auth: core.AuthPassword},
		Sending:   core.ExportedServer{Protocol: "smtp", Host: "smtp.example.com", Port: 465, Security: core.SecurityTLS, Auth: core.AuthPassword},
	}}}
	data, err := json.Marshal(exp)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, bytes.Repeat([]byte(" "), 20<<20)...) // over the 16 MiB message as it is
	big := filepath.Join(t.TempDir(), "big.json")
	if err := os.WriteFile(big, data, 0o600); err != nil {
		t.Fatal(err)
	}
	h.plat.mu.Lock()
	h.plat.files = []string{big}
	h.plat.mu.Unlock()
	h.openSettings(accountRoute(alice.ID))
	h.click(i18n.T("settings.account.import.button"))
	h.see(i18n.T("settings.account.import.desc"))
	h.see("carol@example.com")
	if _, err := h.ui.ListAccounts(context.Background()); err != nil {
		t.Fatalf("the connection did not survive: %v", err)
	}
}

func TestSettingsAccountImport(t *testing.T) {
	h, alice := withAccount(t)
	h.resize(1440, 3000)

	ih2, ip2, sh2, sp2, user2, pass2 := h.env.StartServers(t)

	// 1. Cancelling OpenFiles writes nothing and opens no dialog.
	h.openSettings(accountRoute(alice.ID))
	h.see(i18n.T("settings.account.import.row"))
	h.click(i18n.T("settings.account.import.button"))
	h.called("OpenFiles false")
	h.drain()
	h.tt.Frame()
	if h.tt.HasText(i18n.T("settings.account.import.desc")) {
		t.Fatal("cancelling OpenFiles opened import confirmation dialog")
	}

	// 2. Corrupted JSON and unsupported format version show clear errors and write nothing.
	badFile := filepath.Join(t.TempDir(), "corrupt.json")
	if err := os.WriteFile(badFile, []byte(`{"version": 1, broken`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.plat.mu.Lock()
	h.plat.files = []string{badFile}
	h.plat.mu.Unlock()
	h.click(i18n.T("settings.account.import.button"))
	h.see(i18n.T("error.bad_account_export"))

	verFile := filepath.Join(t.TempDir(), "future.json")
	if err := os.WriteFile(verFile, []byte(`{"version": 99, "accounts": []}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.plat.mu.Lock()
	h.plat.files = []string{verFile}
	h.plat.mu.Unlock()
	h.click(i18n.T("settings.account.import.button"))
	h.see(i18n.T("error.unsupported_export_version"))

	if accs, err := h.env.Svc.ListAccounts(context.Background()); err != nil || len(accs) != 1 {
		t.Fatalf("expected 1 account after failed imports, got %d (err=%v)", len(accs), err)
	}

	// 3. Valid file previews accounts + server hosts first; cancelling dialog writes nothing; confirming imports and skips existing.
	exportDoc := core.AccountExport{
		Version: core.AccountExportVersion,
		Accounts: []core.ExportedAccount{
			{
				Email:     alice.Email,
				Name:      alice.Name,
				Username:  alice.Username,
				Provider:  alice.Provider,
				Receiving: core.ExportedServer{Protocol: alice.Receiving.Protocol, Host: alice.Receiving.Host, Port: alice.Receiving.Port, Security: alice.Receiving.Security, Auth: alice.Receiving.Auth},
				Sending:   core.ExportedServer{Protocol: alice.Sending.Protocol, Host: alice.Sending.Host, Port: alice.Sending.Port, Security: alice.Sending.Security, Auth: alice.Sending.Auth},
			},
			{
				Email:     "bob@example.com",
				Name:      "Bob",
				Username:  user2,
				Provider:  "other",
				Receiving: core.ExportedServer{Protocol: auth.IMAP, Host: ih2, Port: ip2, Security: core.SecurityNone, Auth: core.AuthPassword},
				Sending:   core.ExportedServer{Protocol: auth.SMTP, Host: sh2, Port: sp2, Security: core.SecurityNone, Auth: core.AuthPassword},
				Sync:      core.ExportedSyncRange{Limit: 2000},
			},
			{
				Email:     "carol@outlook.com",
				Name:      "Carol",
				Username:  "carol@outlook.com",
				Provider:  "outlook",
				Receiving: core.ExportedServer{Protocol: auth.IMAP, Host: "outlook.office365.com", Port: 993, Security: core.SecurityTLS, Auth: "oauth"},
				Sending:   core.ExportedServer{Protocol: auth.SMTP, Host: "smtp-mail.outlook.com", Port: 587, Security: core.SecurityStartTLS, Auth: "oauth"},
				Sync:      core.ExportedSyncRange{Limit: 2000},
			},
		},
	}
	goodBytes, err := json.Marshal(exportDoc)
	if err != nil {
		t.Fatal(err)
	}
	goodFile := filepath.Join(t.TempDir(), "accounts.json")
	if err := os.WriteFile(goodFile, goodBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	h.plat.mu.Lock()
	h.plat.files = []string{goodFile}
	h.plat.mu.Unlock()
	h.click(i18n.T("settings.account.import.button"))
	h.see(i18n.T("settings.account.import.desc"))
	h.see("bob@example.com")
	h.see("carol@outlook.com")
	h.see("outlook.office365.com:993")
	h.see("smtp-mail.outlook.com:587")
	h.see(i18n.T("settings.account.import.existing"))

	// Nothing written before confirmation!
	if accs, err := h.env.Svc.ListAccounts(context.Background()); err != nil || len(accs) != 1 {
		t.Fatalf("accounts written before user confirmed: %d (err=%v)", len(accs), err)
	}

	// Cancel confirmation -> still nothing written.
	h.click(i18n.T("common.cancel"))
	h.drain()
	if accs, err := h.env.Svc.ListAccounts(context.Background()); err != nil || len(accs) != 1 {
		t.Fatalf("accounts written after cancelling confirmation: %d (err=%v)", len(accs), err)
	}

	// Re-open and confirm import.
	h.click(i18n.T("settings.account.import.button"))
	h.see(i18n.T("settings.account.import.desc"))
	h.click(i18n.T("settings.account.import.confirm"))

	h.until("imported accounts loaded", func() bool { return len(h.app.accounts) == 3 })
	h.see(i18n.Tf("settings.account.import.done", 2))
	h.see(i18n.Tf("settings.account.import.skipped", 1))

	// Navigated to imported bob@example.com showing clear needs-reauthorization state.
	h.see(i18n.T("settings.account.status.reauth_required"))
	h.see(i18n.T("settings.account.reauth.imported"))

	// One-click password entry reauthorizes bob@example.com!
	p := h.app.pages[PageSettings].(*settingsPage)
	var bob core.Account
	for _, a := range h.app.accounts {
		if a.Email == "bob@example.com" {
			bob = a
		}
	}
	p.openDialog("password", bob)
	live.Bump()
	h.tt.Frame()
	p.secret = pass2
	live.Bump()
	h.click(i18n.T("common.save"))
	h.until("bob reauthorized", func() bool {
		a, ok := h.app.accountByID(bob.ID)
		return ok && a.Status == "ok"
	})

	// 4. An address already here on another protocol is shown and skipped; the rest still imports.
	jmap := core.ExportedServer{Protocol: auth.JMAP, Host: "127.0.0.1", Port: 8080, Security: core.SecurityNone, Auth: core.AuthAPIToken}
	clashBytes, err := json.Marshal(core.AccountExport{Version: core.AccountExportVersion, Accounts: []core.ExportedAccount{
		{Email: "bob@example.com", Receiving: jmap, Sending: jmap},
		{Email: "dave@example.com", Receiving: jmap, Sending: jmap},
	}})
	if err != nil {
		t.Fatal(err)
	}
	clashFile := filepath.Join(t.TempDir(), "clash.json")
	if err := os.WriteFile(clashFile, clashBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	h.plat.mu.Lock()
	h.plat.files = []string{clashFile}
	h.plat.mu.Unlock()
	h.click(i18n.T("settings.account.import.button"))
	h.see(i18n.Tf("settings.account.import.protocol", "IMAP"))
	h.click(i18n.T("settings.account.import.confirm"))
	h.until("dave imported", func() bool { return len(h.app.accounts) == 4 })
	h.see(i18n.Tf("settings.account.import.skipped_protocol", 1))
	if a, _ := h.app.accountByID(bob.ID); a.Receiving.Protocol != auth.IMAP || a.Status != "ok" {
		t.Fatalf("local bob changed by the clashing import: %+v", a)
	}
}

func TestSettingsImportedOAuthOwnClientRequiresSecret(t *testing.T) {
	h, acc := withAccount(t)
	fo := &fakeOAuth{flows: map[string]chan flowResult{}}
	h.app.oauth = fo
	live.Bump()
	fetch := h.app.fetch
	h.app.fetch = func(ctx context.Context) (core.Settings, []core.Account, error) {
		st, accs, err := fetch(ctx)
		for i := range accs {
			accs[i].Provider = "gmail"
			accs[i].AuthType = "oauth"
			accs[i].OAuthClientID = "imported-own.apps.googleusercontent.com"
			accs[i].Status = "reauth_required"
			accs[i].StatusDetail = "credentials_missing"
			accs[i].Folders = 0
		}
		return st, accs, err
	}
	h.app.load()
	live.Bump()
	h.until("imported oauth state loaded", func() bool {
		a, _ := h.app.accountByID(acc.ID)
		return a.StatusDetail == "credentials_missing"
	})
	p := h.openSettings(accountRoute(acc.ID))
	h.see(i18n.T("settings.account.reauth.imported"))

	h.click(i18n.T("settings.account.reauth.browser"))
	h.see("客户端 ID")
	if h.tt.HasText(i18n.T("settings.account.client.secret_help")) {
		t.Fatal("missing-credentials dialog claimed saved secret can be kept by leaving blank")
	}
	// Clicking sign-in with blank secret does nothing because client secret is missing.
	h.click(i18n.T("onboarding.own_client.signin"))
	h.drain()
	if len(fo.began()) != 0 {
		t.Fatalf("began OAuth without client secret: %+v", fo.began())
	}

	h.fill("客户端密钥", "secret-123")
	h.click(i18n.T("onboarding.own_client.signin"))
	h.until("sign-in started with supplied secret", func() bool { return len(fo.began()) == 1 })
	if got, want := fo.began()[0], (core.OAuthClient{ID: "imported-own.apps.googleusercontent.com", Secret: "secret-123"}); got != want {
		t.Fatalf("got client %+v, want %+v", got, want)
	}
	fo.fail("f1", context.Canceled)
	h.until("reauth ended", func() bool { return !p.reauth[acc.ID] })
}

func TestOnboardingAccountImport(t *testing.T) {
	h := newHarness(t)
	h.until("onboarding shown", func() bool { return h.app.route.Page == PageOnboarding })
	ih, ip, sh, sp, user, pass := h.env.StartServers(t)
	_ = pass

	exportBytes, err := json.Marshal(core.AccountExport{
		Version: core.AccountExportVersion,
		Accounts: []core.ExportedAccount{
			{
				Email:     "newpc@example.com",
				Name:      "New PC",
				Username:  user,
				Provider:  "other",
				IsDefault: true,
				Receiving: core.ExportedServer{Protocol: auth.IMAP, Host: ih, Port: ip, Security: core.SecurityNone, Auth: core.AuthPassword},
				Sending:   core.ExportedServer{Protocol: auth.SMTP, Host: sh, Port: sp, Security: core.SecurityNone, Auth: core.AuthPassword},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "godwit-accounts.json")
	if err := os.WriteFile(f, exportBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	h.plat.mu.Lock()
	h.plat.files = []string{f}
	h.plat.mu.Unlock()

	h.click(i18n.T("settings.import_accounts"))
	h.see(i18n.T("settings.account.import.title"))
	h.see("newpc@example.com")
	h.click(i18n.T("settings.account.import.confirm"))

	h.until("routed to imported account settings", func() bool {
		return h.app.route.Page == PageSettings && len(h.app.accounts) == 1
	})
	h.see(i18n.T("settings.account.reauth.imported"))
}

// 复制诊断信息 copies the version and the recent log, masked as a report's,
// for a user to paste into an issue without a terminal.
func TestCopyDiagnostics(t *testing.T) {
	h, _ := withAccount(t)
	fmt.Fprintln(RecentLog, "sync bob@acme.io: dial imap.acme.io: EOF")
	h.openSettings("about")
	h.click("复制")
	h.until("diagnostics copied", func() bool {
		h.tt.Frame()
		return strings.Contains(h.tt.Clipboard(), "sync <email>: dial <host>: EOF")
	})
	if got := h.tt.Clipboard(); !strings.Contains(got, "Godwit "+Version) || strings.Contains(got, "acme") {
		t.Fatalf("copied %q", got)
	}
}

// A load that read the accounts before a field's save lands after it: the
// saved copy stays, as a search by the new sidebar name finds it.
func TestSettingsAccountEditOutlivesOlderLoad(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings(accountRoute(acc.ID))
	h.until("no load in flight", func() bool { return !h.app.loads.loading })
	read, release, later := make(chan struct{}), make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(later) })
	fetch := h.app.fetch
	h.app.fetch = func(ctx context.Context) (core.Settings, []core.Account, error) {
		st, accs, err := fetch(ctx) // before the save below
		close(read)
		<-release
		return st, accs, err
	}
	h.app.load()
	live.Bump()
	<-read
	h.app.fetch = func(ctx context.Context) (core.Settings, []core.Account, error) { // the load the save asks for: held
		select {
		case <-later:
		case <-ctx.Done():
		}
		return core.Settings{}, nil, context.Canceled
	}
	saved := false
	p.write(acc.ID, fieldPatch(fieldAlias, "个人"), func(core.Account, error) { saved = true })
	h.until("saved", func() bool { return saved && h.app.loadAgain })
	close(release)
	h.until("the older load landed", func() bool { return !h.app.loadAgain })
	if got := p.accountByEmail("个人"); got == nil || got.ID != acc.ID {
		t.Fatalf("the older load took the save back: %+v", h.app.accounts)
	}
}
