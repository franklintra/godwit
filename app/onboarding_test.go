package app

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// plaintext lets the onboarding reach the loopback fake servers, which speak
// no TLS; the form itself offers only TLS and STARTTLS.
func plaintext(t *testing.T) {
	testSecurity = core.SecurityNone
	t.Cleanup(func() { testSecurity = "" })
}

// fill replaces the text of the field labelled label with value.
func (h *harness) fill(label, value string) {
	h.t.Helper()
	if r, ok := h.tt.Find(label); ok && r.H == 0 { // a field the add-account sheet's scrolling body has not shown is clipped to nothing: scroll it to the middle
		for range 20 {
			h.tt.Scroll(ui.Point{X: 720, Y: 450}, 0, r.Y-450)
			h.tt.Frame()
			if r, _ = h.tt.Find(label); r.H > 0 {
				break
			}
		}
	}
	h.click(label)
	h.tt.Command("selectAll")
	h.typeText(value)
}

func (h *harness) firstRun() *onboarding {
	h.t.Helper()
	h.until("first-run onboarding", func() bool { return h.app.route.Page == PageOnboarding })
	return h.app.pages[PageOnboarding].(*onboarding)
}

// manualServers opens the manual server settings and fills in the fake servers.
func (h *harness) manualServers() {
	h.t.Helper()
	ih, ip, sh, sp, user, _ := h.env.StartServers(h.t)
	if _, open := h.tt.Find("IMAP 服务器"); !open {
		h.click("手动设置服务器")
		h.tt.Advance(2 * theme.MotionBase) // the sheet is centred: it settles as the form opens
	}
	h.fill("IMAP 服务器", ih)
	h.fill("IMAP 端口", strconv.Itoa(ip))
	h.fill("SMTP 服务器", sh)
	h.fill("SMTP 端口", strconv.Itoa(sp))
	h.fill("用户名", user)
}

func TestOnboardingPasswordFlow(t *testing.T) {
	plaintext(t)
	h := newHarness(t)
	h.firstRun()
	h.see("先把邮箱接进来")
	h.see(i18n.T("onboarding.promise.keychain"))
	h.click("其他邮箱")
	h.fill("邮箱地址", "new@example.com")
	h.manualServers()
	h.fill("密码", "secret")
	h.click("连接")
	h.see("连接成功")
	h.see("new@example.com · 4 个文件夹") // INBOX, Sent, Trash, Archive
	o := h.app.pages[PageOnboarding].(*onboarding)
	if !o.report.OK() {
		t.Fatalf("report %+v", o.report)
	}
	if text, detail, _ := o.checkRow(o.report.Steps[1]); text != "IMAP 登录成功" || detail != "4 个文件夹" {
		t.Fatalf("imap row %q, %q", text, detail)
	}
	h.fill("发件人名称", "New Person")
	h.click("开始使用")
	h.until("the mail page", func() bool { return h.app.route.Page == PageMail })
	if h.app.route.View.Unified != "inbox" {
		t.Fatalf("route %+v", h.app.route)
	}
	accs, err := h.env.Svc.ListAccounts(context.Background())
	if err != nil || len(accs) != 1 || accs[0].Email != "new@example.com" || accs[0].Name != "New Person" || accs[0].Username != "alice" {
		t.Fatalf("accounts %+v, %v", accs, err)
	}
	for _, s := range securities {
		if s.Value == core.SecurityNone {
			t.Fatal("the form offers plaintext")
		}
	}
}

// TestOnboardingProxyFailures: a proxy failure names the proxy, never the password.
func TestOnboardingProxyFailures(t *testing.T) {
	o := &onboarding{}
	for st, want := range map[core.CheckStep]string{
		{Name: "imap", Kind: "proxy_unreachable"}: "IMAP 连接失败：连不上代理服务器",
		{Name: "imap", Kind: "proxy_refused"}:     "IMAP 连接失败：代理拒绝了连接",
		{Name: "smtp", Kind: "proxy_auth"}:        "SMTP 连接失败：代理认证失败",
		{Name: "imap", Kind: "proxy_refused", Detail: "dial imap.example:993: proxy refused the tunnel: 403 Forbidden"}: "IMAP 连接失败：代理拒绝了连接：403",
	} {
		text, next, status := o.checkRow(st)
		if text != want || next != "检查代理设置" || status != 2 {
			t.Errorf("%s: %q, %q, %d", st.Kind, text, next, status)
		}
	}
	// the sync status says the same of a failing sync
	for kind, want := range map[string]string{
		"proxy_unreachable": "连不上代理服务器，同步 imap.example 需要它",
		"proxy_refused":     "代理拒绝了到 imap.example 的连接",
		"proxy_auth":        "代理认证失败，无法连接 imap.example",
	} {
		if got := failCause(kind, "imap.example"); got != want {
			t.Errorf("failCause(%s) = %q", kind, got)
		}
	}
}

func TestOnboardingProviderEmail(t *testing.T) {
	for _, p := range append(auth.ListProviders(), otherProvider) {
		if loginOf(p) == "oauth" || !listed(p) {
			continue
		}
		t.Run(p.ID, func(t *testing.T) {
			h := newHarness(t)
			o := h.firstRun()
			h.click(tileName(p))
			want := ""
			if len(p.Domains) > 0 {
				want = "@" + p.Domains[0]
			}
			if o.email != want || !o.askEmail {
				t.Fatalf("email %q, askEmail %v; want %q, true", o.email, o.askEmail, want)
			}
			if want != "" {
				live.Bump() // the page made anew, as a background update does: the new field's caret too
				h.drain()
				h.tt.Frame()
				h.typeText("alice")
				if o.email != "alice"+want {
					t.Fatalf("typing before @: got %q", o.email)
				}
				live.Bump() // made anew again while typing: the caret is taken over, not put at the end
				h.drain()
				h.tt.Frame()
				h.typeText("2")
				if o.email != "alice2"+want {
					t.Fatalf("caret moved after typing: got %q", o.email)
				}
			}
		})
	}
}

func TestOnboardingProviderEmailPreserved(t *testing.T) {
	for _, email := range []string{"alice@company.example", "alice"} {
		t.Run(email, func(t *testing.T) {
			h := newHarness(t)
			o := h.firstRun()
			h.fill("邮箱地址", email)
			if !validEmail(email) {
				h.tt.Key(0, ui.KeyEscape)
				h.tt.Frame()
			}
			h.click("Gmail")
			if o.email != email || o.askEmail == validEmail(email) {
				t.Fatalf("email %q, askEmail %v", o.email, o.askEmail)
			}
		})
	}
}

func TestOnboardingSwitchUneditedProviderEmail(t *testing.T) {
	h := newHarness(t)
	o := h.firstRun()
	h.click("Gmail")
	h.click("← 换一个邮箱")
	h.click("iCloud")
	h.typeText("alice")
	if o.email != "alice@icloud.com" {
		t.Fatalf("switching provider: got %q", o.email)
	}
}

func TestOnboardingEmailAutocomplete(t *testing.T) {
	for _, keyboard := range []bool{false, true} {
		t.Run(strconv.FormatBool(keyboard), func(t *testing.T) {
			h := newHarness(t)
			o := h.firstRun()
			h.fill("邮箱地址", "alice@g")
			h.until("alice@gmail.com suggested", func() bool {
				if h.tt.HasText("alice@gmail.com") {
					return true
				}
				h.fill("邮箱地址", "alice@") // the field made anew as it was typed in shows no list until its text changes
				h.fill("邮箱地址", "alice@g")
				return h.tt.HasText("alice@gmail.com")
			})
			if h.tt.HasText("alice@qq.com") {
				t.Fatal("suggested a domain that does not match")
			}
			if keyboard {
				h.tt.Key(0, ui.KeyDown)
				h.tt.Key(0, ui.KeyEnter)
				h.drain()
				h.tt.Frame()
			} else {
				h.click("alice@gmail.com")
			}
			if o.email != "alice@gmail.com" || o.step != stepPick {
				t.Fatalf("completion: email %q, step %v", o.email, o.step)
			}
			h.advance(debounce)
			h.see("识别为 Gmail")
			h.click("继续")
			if o.prov.ID != "gmail" || o.step != stepPassword || o.askEmail {
				t.Fatalf("continue: provider %q, step %v, askEmail %v", o.prov.ID, o.step, o.askEmail)
			}
		})
	}
}

func TestOnboardingSecretWhitespace(t *testing.T) {
	for _, provider := range []string{"icloud", "gmail", "qq", "exmail", "other"} {
		t.Run(provider, func(t *testing.T) {
			h := newHarness(t)
			o := h.firstRun()
			o.prov = otherProvider
			live.Bump()
			if p, ok := auth.ByID(provider); ok {
				o.prov = p
				live.Bump()
			}
			o.email = "alice@example.com"
			live.Bump()
			o.goTo(stepPassword)
			live.Bump()
			const pasted = "\r\n abcd-efgh\tijkl\u00a0mnop \n"
			o.secret = pasted
			live.Bump()
			h.tt.Frame()
			if o.input().Password != pasted {
				t.Fatal("password changed without confirmation")
			}
			h.see("检测到空格、换行或零宽字符，可能是复制时带入的。是否清除？")
			h.click("清除空白字符")
			if o.input().Password != "abcd-efghijklmnop" {
				t.Fatalf("password after cleanup %q", o.input().Password)
			}
			if h.tt.HasText("检测到空格、换行或零宽字符") {
				t.Fatal("cleanup hint stayed after cleanup")
			}
		})
	}
}

func TestSecretZeroWidthCharacters(t *testing.T) {
	for _, invisible := range []string{"\u200b", "\ufeff", " \u200b\t\ufeff\u00a0"} {
		t.Run(strconv.Quote(invisible), func(t *testing.T) {
			secret := invisible + "abc\u200c\u200d-def" + invisible
			pasted := secret
			tt := newTester(t, func() {
				theme.Apply(theme.Light())
				secretWhitespaceHint(&secret)
			}, 800, 200)
			if secret != pasted {
				t.Fatal("password changed without confirmation")
			}
			if err := tt.Click("清除空白字符"); err != nil {
				t.Fatal(err)
			}
			if secret != "abc\u200c\u200d-def" {
				t.Fatalf("password after cleanup %q", secret)
			}
			if tt.HasText("清除空白字符") {
				t.Fatal("cleanup hint stayed for meaningful joiners")
			}
		})
	}
}

func TestOnboardingPasswordVisibility(t *testing.T) {
	h := newHarness(t)
	o := h.firstRun()
	h.click("其他邮箱")
	h.fill("密码", "typed-secret")
	h.click("显示密码")
	h.see("隐藏密码")
	if o.secret != "typed-secret" {
		t.Fatal("showing the password changed its value")
	}
	h.click("隐藏密码")
	h.see("显示密码")
	if o.secret != "typed-secret" {
		t.Fatal("hiding the password changed its value")
	}
	h.click("显示密码")
	o.goTo(stepPassword)
	live.Bump()
	h.tt.Frame()
	h.see("显示密码")
}

func TestAccountInputOuterHeights(t *testing.T) {
	var email, password string
	var shown bool
	tt := newTester(t, func() {
		theme.Apply(theme.Light())
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(20), style.Gap(12)).Children(func() {
			ui.Box().Label("email-frame").Children(func() {
				kit.Input(live.Sig(&email), kit.InputOpts{Size: kit.SizeLg})
			})
			ui.Box().Label("password-frame").Children(func() {
				secretInput(&password, &shown)
			})
		})
	}, 400, 200)
	for _, toggle := range []bool{false, true} {
		if toggle {
			if err := tt.Click("显示密码"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
		}
		for _, label := range []string{"email-frame", "password-frame"} {
			r, ok := tt.Find(label)
			if !ok || r.H != 36 {
				t.Fatalf("%s outer height %v, want 36 (shown=%v)", label, r.H, shown)
			}
		}
	}
}

func TestOnboardingCheckFailure(t *testing.T) {
	plaintext(t)
	h := newHarness(t)
	o := h.firstRun()
	h.fill("邮箱地址", "x@qq.com")
	h.advance(debounce)
	h.see("识别为 QQ 邮箱")
	h.click("继续")
	h.see("授权码")
	h.manualServers()
	h.fill("授权码", "wrong")
	h.click("连接")
	h.see("连接失败")
	h.see("IMAP 登录失败：授权码不正确")
	h.see("检查是否复制完整，或者在 QQ 邮箱里重新生成一个")
	h.see("等待上一步") // SMTP was skipped
	h.click("重新输入授权码")
	h.see("连接")
	if o.step != stepPassword || o.secret != "wrong" || o.username != "alice" || o.imapHost == "" {
		t.Fatalf("step %d, secret %q, user %q, host %q", o.step, o.secret, o.username, o.imapHost)
	}
	if !h.tt.HasText("QQ 邮箱要用「授权码」登录，不是 QQ 密码") {
		t.Fatalf("texts %q", h.tt.Texts())
	}
}

// A failed OAuth check in the first-run window, which has no other way out,
// offers going back to the provider list besides signing in again (#981).
func TestOnboardingOAuthCheckFailureGoesBack(t *testing.T) {
	h := newHarness(t)
	o := h.firstRun()
	fo := &fakeOAuth{flows: map[string]chan flowResult{}}
	h.app.oauth = fo
	live.Bump()
	h.click("Outlook / Hotmail")
	h.click("在浏览器中登录")
	h.until("OpenURL of the sign-in page", func() bool {
		return slices.Contains(h.plat.Calls(), "OpenURL https://login.example/authorize?n=1")
	})
	fo.finish("f1", "me@outlook.com")
	h.until("the check", func() bool { return o.step == stepChecking })
	// The fake flow left no grant in the Service, so the check fails.
	h.see("连接失败")
	h.see("重新登录")
	h.click("← 换一个邮箱")
	h.until("the provider list", func() bool { return o.step == stepPick })
	h.see("Outlook / Hotmail")
}

func TestOnboardingDetect(t *testing.T) {
	h := newHarness(t)
	h.firstRun()
	h.fill("邮箱地址", "x@qq.com")
	if h.tt.HasText("识别为") {
		t.Fatal("detected before the debounce")
	}
	h.advance(debounce)
	h.see("识别为 QQ 邮箱")
	h.click("继续")
	h.see("授权码")
	h.see("在网页版 QQ 邮箱打开「设置 → 账号」")
	h.click("打开 QQ 邮箱设置 ↗")
	h.until("OpenURL", func() bool {
		return slices.Contains(h.plat.Calls(), "OpenURL https://service.mail.qq.com/detail/0/75")
	})
}

type flowResult struct {
	email string
	err   error
}

// fakeOAuth hands out flows f1, f2, …; Await returns once the test finishes the flow.
type fakeOAuth struct {
	mu       sync.Mutex
	canceled []string
	flows    map[string]chan flowResult
	clients  []core.OAuthClient // each Begin's
	noClient bool               // this build has no OAuth client: a Begin without the user's own fails
}

func (f *fakeOAuth) Begin(_ context.Context, provider, hint string, client core.OAuthClient) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clients = append(f.clients, client)
	if f.noClient && client.ID == "" {
		return "", "", auth.ErrOAuthNotConfigured
	}
	n := strconv.Itoa(len(f.flows) + 1)
	f.flows["f"+n] = make(chan flowResult, 1)
	return "f" + n, "https://login.example/authorize?n=" + n, nil
}

func (f *fakeOAuth) Await(ctx context.Context, flowID string) (string, error) {
	f.mu.Lock()
	ch := f.flows[flowID]
	f.mu.Unlock()
	select {
	case r := <-ch:
		return r.email, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// finish signs flowID in as email.
func (f *fakeOAuth) finish(flowID, email string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.flows[flowID] <- flowResult{email: email}
}

func (f *fakeOAuth) fail(flowID string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.flows[flowID] <- flowResult{err: err}
}

func (f *fakeOAuth) Cancel(flowID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.canceled = append(f.canceled, flowID)
	if ch, ok := f.flows[flowID]; ok {
		select {
		case ch <- flowResult{err: context.Canceled}:
		default:
		}
	}
}

// began is each Begin's client so far.
func (f *fakeOAuth) began() []core.OAuthClient {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.clients)
}

func (f *fakeOAuth) Canceled() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.canceled)
}

func TestOnboardingOAuth(t *testing.T) {
	h, _ := withAccount(t)
	fo := &fakeOAuth{flows: map[string]chan flowResult{}}
	h.app.oauth = fo
	live.Bump()
	h.app.openAddAccount()
	live.Bump()
	h.see("添加账户")
	h.click("Outlook / Hotmail")
	h.click("在浏览器中登录")
	h.see("已在浏览器中打开登录页")
	h.until("OpenURL of the sign-in page", func() bool {
		return slices.Contains(h.plat.Calls(), "OpenURL https://login.example/authorize?n=1")
	})
	// Leaving the step cancels its flow.
	h.click("← 换一个邮箱")
	h.until("Cancel f1", func() bool { return slices.Equal(fo.Canceled(), []string{"f1"}) })

	h.click("Outlook / Hotmail")
	h.click("在浏览器中登录")
	h.until("OpenURL of the second flow", func() bool {
		return slices.Contains(h.plat.Calls(), "OpenURL https://login.example/authorize?n=2")
	})
	h.click("重新打开浏览器")
	h.until("the sign-in page again", func() bool {
		n := 0
		for _, c := range h.plat.Calls() {
			if c == "OpenURL https://login.example/authorize?n=2" {
				n++
			}
		}
		return n == 2
	})
	fo.finish("f2", "me@outlook.com")
	h.until("the window in front", func() bool { return h.hasCall("ShowWindow") })
	o := h.app.addAccount
	h.until("the check", func() bool { return o.step == stepChecking })
	h.see("me@outlook.com")
	// The fake flow left no grant in the Service, so the check fails at the settings step.
	h.see("连接失败")
	h.click("关闭")
	if h.app.addAccount != nil {
		t.Fatal("sheet still open")
	}
	h.until("Cancel f2", func() bool { return slices.Equal(fo.Canceled(), []string{"f1", "f2"}) })
}

// Without an app password, Gmail signs in with the user's own OAuth client.
func TestOnboardingOwnOAuthClient(t *testing.T) {
	h, _ := withAccount(t)
	fo := &fakeOAuth{flows: map[string]chan flowResult{}}
	h.app.oauth = fo
	live.Bump()
	h.app.openAddAccount()
	live.Bump()
	h.click("Gmail")
	h.see("应用专用密码")
	h.see("没开两步验证、加入了高级保护计划，或者管理员禁用了应用专用密码，就生成不了，改用浏览器登录。")
	h.fill("邮箱地址", "me@gmail.com")
	o := h.app.addAccount
	o.secret = "abcd" // the field shares its label with its tab
	o.showSecret = true
	live.Bump()
	h.click("浏览器登录")
	h.until("the password hidden again, for its tab's return", func() bool { return !o.showSecret })
	h.click("手动填写客户端 ID 和密钥")
	h.fill("客户端 ID", " 123.apps.googleusercontent.com ")
	o.client.secret = "GOCSPX-s3cret" // below the sheet's fold
	o.tab = 0                         // back to the app password and over again: each tab keeps what was typed in it
	live.Bump()
	h.tt.Frame()
	if o.secret != "abcd" {
		t.Fatalf("app password %q after switching tabs", o.secret)
	}
	h.click("浏览器登录")
	h.click("在浏览器中登录")
	h.see("需要在浏览器里登录 Google 账户")
	h.until("OpenURL of the sign-in page", func() bool {
		return slices.Contains(h.plat.Calls(), "OpenURL https://login.example/authorize?n=1")
	})
	fo.mu.Lock()
	got := fo.clients
	fo.mu.Unlock()
	if want := []core.OAuthClient{{ID: "123.apps.googleusercontent.com", Secret: "GOCSPX-s3cret"}}; !slices.Equal(got, want) {
		t.Fatalf("clients %+v, want %+v", got, want)
	}
	fo.finish("f1", "me@gmail.com")
	h.until("the check", func() bool { return o.step == stepChecking })
	if in := o.input(); in.OAuthFlowID != "f1" || in.Password != "" {
		t.Fatalf("input %+v signs in with neither the flow nor only it", in)
	}
	h.see("连接失败") // the fake flow left no grant in the Service
	h.click("重新登录")
	h.until("the second flow, with the same client", func() bool {
		fo.mu.Lock()
		defer fo.mu.Unlock()
		return len(fo.clients) == 2 && fo.clients[1] == fo.clients[0]
	})
	h.click("← 换一个邮箱")
	h.click("Gmail")
	h.see("应用专用密码")
	if o.tab != 0 {
		t.Fatal("a fresh pick starts on the browser sign-in, not the app password")
	}
}

// The client_secret_….json Google Cloud offers fills the own client in, chosen or dropped.
func TestOnboardingClientFile(t *testing.T) {
	h, _ := withAccount(t)
	fo := &fakeOAuth{flows: map[string]chan flowResult{}}
	h.app.oauth = fo
	live.Bump()
	dir := t.TempDir()
	file := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	desktop := file("client_secret_123.json", `{"installed":{"client_id":"123-abc.apps.googleusercontent.com","client_secret":"GOCSPX-s3cret"}}`)
	web := file("client_secret_web.json", `{"web":{"client_id":"9-web.apps.googleusercontent.com","client_secret":"GOCSPX-web"}}`)
	other := file("notes.txt", "hello")

	h.app.openAddAccount()
	live.Bump()
	h.click("Gmail")
	h.fill("邮箱地址", "me@company.com")
	h.click("浏览器登录")
	drop := "把下载的 client_secret_….json 拖到这里"
	h.see(drop)
	dropOn := func(path string) {
		h.t.Helper()
		// As click: out of the window or clipped to nothing by the sheet's scroller, scroll it to the middle;
		// retry while the centred sheet still moves under the point.
		deadline := time.Now().Add(10 * time.Second)
		for {
			r, _ := h.tt.Find(drop)
			if r.Y < 0 || r.Y+r.H > 820-8 || r.H == 0 {
				h.tt.Scroll(ui.Point{X: 900, Y: 400}, 0, r.Y-400)
			} else if h.tt.DropFiles(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}, path) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("the drop row took no file (row %v)", r)
			}
			h.drain()
			h.tt.Frame()
			h.tt.Advance(time.Second / 60)
		}
		h.drain()
		h.tt.Frame()
	}

	o := h.app.addAccount
	o.client.id = "typed.apps.googleusercontent.com"
	live.Bump()
	dropOn(web)
	h.see("这是「Web 应用」客户端，要用「桌面应用」")
	h.see("手动填写客户端 ID 和密钥") // what was typed stays in sight
	h.click("换一个")
	if o.client.id != "typed.apps.googleusercontent.com" {
		t.Fatalf("client ID %q: a failed file dropped what was typed", o.client.id)
	}
	dropOn(other)
	h.see("这不是 OAuth 客户端文件")
	h.click("换一个")

	h.plat.mu.Lock()
	h.plat.files = []string{desktop}
	h.plat.mu.Unlock()
	h.click("选择文件…")
	h.see("已导入")
	h.click("← 换一个邮箱")
	h.click("QQ 邮箱")
	h.click("← 换一个邮箱")
	h.click("Gmail")
	h.click("浏览器登录")
	h.see(drop) // another provider in between drops the import
	h.click("选择文件…")
	h.see("已导入")
	h.click("换一个")
	h.see(drop)
	h.click("选择文件…")
	h.see("123-abc.apps.googleusercontent.com")
	h.click("在浏览器中登录")
	h.until("the sign-in, with the file's client", func() bool {
		fo.mu.Lock()
		defer fo.mu.Unlock()
		return len(fo.clients) == 1 && fo.clients[0] == core.OAuthClient{ID: "123-abc.apps.googleusercontent.com", Secret: "GOCSPX-s3cret"}
	})
}

// Thunderbird's verified client signs Gmail in with nothing to fill in, under a notice of what it means.
func TestOnboardingPublicClient(t *testing.T) {
	h, _ := withAccount(t)
	fo := &fakeOAuth{flows: map[string]chan flowResult{}}
	h.app.oauth = fo
	live.Bump()
	gmail, _ := auth.ByID("gmail")
	pub := gmail.OAuth.Public
	if pub == nil {
		t.Fatal("Gmail offers no public client")
	}
	h.app.openAddAccount()
	live.Bump()
	h.click("Gmail")
	h.fill("邮箱地址", "me@gmail.com")
	h.click("浏览器登录")
	h.click("Thunderbird 的公开客户端")
	h.see("使用前请知悉")
	h.see("Godwit 与 Mozilla 没有关联")
	if h.tt.HasText("把下载的 client_secret_….json 拖到这里") {
		t.Fatal("the own client's file row shows for Thunderbird's client")
	}
	h.click("在浏览器中登录")
	h.until("the sign-in, with Thunderbird's client", func() bool {
		fo.mu.Lock()
		defer fo.mu.Unlock()
		return len(fo.clients) == 1 && fo.clients[0] == core.OAuthClient{ID: pub.ID, Secret: pub.Secret}
	})
}

func TestAddAccountSheet(t *testing.T) {
	plaintext(t)
	h, _ := withAccount(t)
	h.app.openAddAccount()
	live.Bump()
	h.see("添加账户")
	h.click("其他邮箱")
	h.fill("邮箱地址", "second@example.com")
	h.manualServers()
	h.fill("密码", "secret")
	h.click("连接")
	h.see("连接成功")
	o := h.app.addAccount
	b := o.confetti
	if b == nil {
		t.Fatal("no confetti on success")
	}
	h.tt.Frame()
	if o.confetti != b {
		t.Fatalf("confetti %p, want %p", o.confetti, b)
	}
	h.advance(confettiLife)
	h.tt.Frame()
	if o.confetti != nil {
		t.Fatal("confetti still in the air after its life")
	}
	h.fill("发件人名称", "Second") // the pieces never covered the form
	h.click("完成")
	h.until("the new account's settings", func() bool { return h.app.route.Page == PageSettings })
	if h.app.addAccount != nil {
		t.Fatal("sheet still open")
	}
	accs, err := h.env.Svc.ListAccounts(context.Background())
	if err != nil || len(accs) != 2 {
		t.Fatalf("accounts %+v, %v", accs, err)
	}
	var added core.Account
	for _, a := range accs {
		if a.Email == "second@example.com" {
			added = a
		}
	}
	if want := "account:" + strconv.FormatInt(added.ID, 10); added.ID == 0 || h.app.route.Settings != want || added.Name != "Second" || added.Sync != (core.SyncRange{Limit: 2000}) {
		t.Fatalf("route %+v, added %+v", h.app.route, added)
	}
}

// toDone takes the first-run onboarding through the check of a new account
// on fake servers, to the done page.
func (h *harness) toDone(email string) *onboarding {
	h.t.Helper()
	o := h.firstRun()
	h.click("其他邮箱")
	h.fill("邮箱地址", email)
	h.manualServers()
	h.fill("密码", "secret")
	h.click("连接")
	h.see("连接成功")
	h.fill("发件人名称", "Saved Name")
	return o
}

func TestOnboardingSaveDisablesEdits(t *testing.T) {
	plaintext(t)
	h := newHarness(t)
	o := h.toDone("new@example.com")
	release := make(chan struct{})
	add := o.add
	o.add = func(ctx context.Context, in core.AccountInput) (core.Account, error) {
		<-release
		return add(ctx, in)
	}
	h.click("开始使用")
	h.until("saving", func() bool { return o.adding })
	h.click("发件人名称")
	h.typeText("Changed")
	if o.name != "Saved Name" {
		t.Fatalf("name edited while saving: %q", o.name)
	}
	close(release)
	h.until("the mail page", func() bool { return h.app.route.Page == PageMail })
	accs, err := h.env.Svc.ListAccounts(context.Background())
	if err != nil || len(accs) != 1 || accs[0].Name != "Saved Name" {
		t.Fatalf("accounts %+v, %v", accs, err)
	}
}

// The range chosen is saved with the account, in one write: a sync started
// by the add never sees the default first.
func TestOnboardingSyncRangeRetry(t *testing.T) {
	plaintext(t)
	h := newHarness(t)
	o := h.toDone("new@example.com")
	o.sync = core.SyncRange{Months: 3}
	live.Bump()
	adds, fails := 0, 1
	add := o.add
	o.add = func(ctx context.Context, in core.AccountInput) (core.Account, error) {
		adds++
		if in.Sync == nil || *in.Sync != (core.SyncRange{Months: 3}) {
			t.Errorf("added with %+v", in.Sync)
		}
		if fails > 0 {
			fails--
			return core.Account{}, errors.New("boom")
		}
		return add(ctx, in)
	}
	h.click("开始使用")
	h.see("出错了：boom")
	if h.app.route.Page != PageOnboarding || o.step != stepDone {
		t.Fatalf("finished after a failed add: route %+v, step %d", h.app.route, o.step)
	}
	h.click("重试")
	h.until("the mail page", func() bool { return h.app.route.Page == PageMail })
	accs, err := h.env.Svc.ListAccounts(context.Background())
	if err != nil || len(accs) != 1 || accs[0].Sync != (core.SyncRange{Months: 3}) || adds != 2 {
		t.Fatalf("accounts %+v, %v, %d adds", accs, err, adds)
	}
}

func TestOnboardingSettingsErrors(t *testing.T) {
	h := newHarness(t)
	h.firstRun()
	h.click("其他邮箱")
	h.fill("邮箱地址", "new@example.com")
	h.fill("密码", "secret")
	h.click("连接")
	h.see("服务器设置有误：没有填写 IMAP 服务器")
	h.see("在「手动设置服务器」里填写服务器地址")
	h.click("手动设置服务器")
	h.fill("IMAP 服务器", "127.0.0.1")
	h.fill("SMTP 服务器", "127.0.0.1")
	h.fill("IMAP 端口", "99999")
	h.click("连接")
	h.see("服务器设置有误：IMAP 端口「99999」无效")
	h.see("端口是 1 到 65535 之间的数字，例如 993 或 465")
	for _, s := range h.tt.Texts() {
		if strings.Contains(s, "required") || strings.Contains(s, "range") {
			t.Fatalf("raw core error shown: %q", s)
		}
	}
}

func TestOnboardingDetectedBadgeInInput(t *testing.T) {
	h := newHarness(t)
	h.firstRun()
	h.fill("邮箱地址", "x@qq.com")
	h.advance(debounce)
	h.see("识别为 QQ 邮箱")
	h.tt.Advance(2 * theme.MotionFast)
	in, ok1 := h.tt.Find("邮箱地址")
	badge, ok2 := h.tt.Find("识别为 QQ 邮箱")
	if !ok1 || !ok2 {
		t.Fatalf("input %v, badge %v", ok1, ok2)
	}
	if in.H != 34 {
		t.Fatalf("email input is %v high, want 34 inside its 36-high frame", in.H)
	}
	if badge.X < in.X+in.W || badge.Y < in.Y || badge.Y+badge.H > in.Y+in.H {
		t.Fatalf("badge %v is not trailing the input %v", badge, in)
	}
	// The row around them draws the box: its right border sits just past the badge.
	img, want, found := h.tt.Image(), theme.Light().Ring.SRGB(), false // focused after the fill
	y := int(badge.Y + badge.H/2)
	for x := int(badge.X + badge.W); x < int(badge.X+badge.W)+24 && !found; x++ { // the badge's and the box's padding
		got := img.RGBAAt(x, y)
		found = max(diff(got.R, want.R), diff(got.G, want.G), diff(got.B, want.B)) <= 4
	}
	if !found {
		t.Fatal("no input border right of the badge")
	}
}

func TestOnboardingDoneBadgeUsesSuccessTokens(t *testing.T) {
	plaintext(t)
	h := newHarness(t)
	h.toDone("done@example.com")
	title, ok := h.tt.Find("连接成功")
	if !ok {
		t.Fatal("no done title")
	}
	img, want := h.tt.Image(), theme.Light().SuccessBg.SRGB()
	found := false
	for x := int(title.X) - theme.DoneBadge - 12; x < int(title.X) && !found; x++ { // the badge is left of the title
		for y := int(title.Y) - 12; y < int(title.Y)+30 && !found; y++ {
			got := img.RGBAAt(x, y)
			found = max(diff(got.R, want.R), diff(got.G, want.G), diff(got.B, want.B)) <= 4
		}
	}
	if !found {
		t.Fatal("no SuccessBg badge left of the done title")
	}
}

func TestOnboardingManualLabels(t *testing.T) {
	h := newHarness(t)
	h.firstRun()
	h.click("其他邮箱")
	if _, open := h.tt.Find("IMAP 服务器"); !open {
		h.click("手动设置服务器")
	}
	h.see("IMAP 服务器")
	if _, ok := h.tt.Find("端口"); !ok {
		t.Fatalf("no bare 端口 label: %q", h.tt.Texts())
	}
}

func TestOnboardingEmailRowRingsOnFocus(t *testing.T) {
	h := newHarness(t)
	h.firstRun()
	h.click("邮箱地址")
	h.tt.Advance(2 * theme.MotionFast)
	in, _ := h.tt.Find("邮箱地址")
	img, want := h.tt.Image(), theme.Light().Ring.SRGB()
	y, found := int(in.Y+in.H/2), false
	for x := int(in.X) - 16; x < int(in.X) && !found; x++ { // the row's left border, left of its padding
		got := img.RGBAAt(x, y)
		found = max(diff(got.R, want.R), diff(got.G, want.G), diff(got.B, want.B)) <= 4
	}
	if !found {
		t.Fatal("focused email row has no ring-coloured border")
	}
}

func TestOnboardingFeishuLarkTile(t *testing.T) {
	h := newHarness(t)
	o := h.firstRun()
	h.see("飞书/Lark 邮箱")
	if lark, _ := auth.ByID("lark"); listed(lark) {
		t.Fatal("Lark has a tile of its own")
	}
	h.click("飞书/Lark 邮箱")
	h.see("飞书/Lark 邮箱")
	if o.prov.ID != "feishu" || o.imapHost != "imap.feishu.cn" {
		t.Fatalf("tile chose %s on %s", o.prov.ID, o.imapHost)
	}
	lark, _ := auth.ByID("lark")
	o.email = "a@corp.example"
	live.Bump()
	o.found(lark, o.email)
	if o.prov.ID != "lark" || o.imapHost != "imap.larksuite.com" || o.smtpHost != "smtp.larksuite.com" {
		t.Fatalf("a Lark address left %s on %s/%s", o.prov.ID, o.imapHost, o.smtpHost)
	}
	h.see("Lark 邮箱")

	feishu, _ := auth.ByID("feishu")
	o.smtpHost = "smtp.custom.example"
	live.Bump()
	o.found(feishu, o.email)
	if o.prov.ID != "lark" || o.imapHost != "imap.larksuite.com" || o.smtpHost != "smtp.custom.example" {
		t.Fatalf("edited servers were replaced: %s on %s/%s", o.prov.ID, o.imapHost, o.smtpHost)
	}
}

func TestOnboardingFeishuLarkTileAfterDetection(t *testing.T) {
	h := newHarness(t)
	o := h.firstRun()
	lark, _ := auth.ByID("lark")
	o.email = "a@corp.example"
	live.Bump()
	o.found(lark, o.email) // detected on the pick screen
	h.click("飞书/Lark 邮箱")
	if o.prov.ID != "lark" || o.imapHost != "imap.larksuite.com" {
		t.Fatalf("tile chose %s on %s for a Lark address", o.prov.ID, o.imapHost)
	}
}

func TestOnboardingOtherTileFillsDetectedServers(t *testing.T) {
	h := newHarness(t)
	o := h.firstRun()
	h.click("其他邮箱")
	o.email = "a@corp.example"
	live.Bump()

	// A blind guess leaves the manual fields empty.
	o.detectedSrc = auth.SourceGuess
	live.Bump()
	o.found(auth.Provider{ID: "other", Entries: auth.IMAPSMTP(auth.Server{Host: "imap.corp.example", Port: 993, Security: core.SecurityTLS},
		auth.Server{Host: "smtp.corp.example", Port: 465, Security: core.SecurityTLS}, "password")}, o.email)
	if o.imapHost != "" || o.smtpHost != "" {
		t.Fatalf("guess filled manual hosts: %q / %q", o.imapHost, o.smtpHost)
	}

	// An MX-detected corporate host fills the manual fields unless edited.
	o.detectedSrc = auth.SourceMX
	live.Bump()
	o.found(auth.Provider{ID: "other", Entries: auth.IMAPSMTP(auth.Server{Host: "imap.icoremail.net", Port: 993, Security: core.SecurityTLS},
		auth.Server{Host: "smtp.icoremail.net", Port: 465, Security: core.SecurityTLS}, "password")}, o.email)
	if o.imapHost != "imap.icoremail.net" || o.smtpHost != "smtp.icoremail.net" || !o.manual {
		t.Fatalf("MX hosts not filled: %q / %q (manual=%v)", o.imapHost, o.smtpHost, o.manual)
	}

	o.smtpHost = "smtp.custom.example"
	live.Bump()
	o.found(auth.Provider{ID: "other", Entries: auth.IMAPSMTP(auth.Server{Host: "imap.qiye.aliyun.com", Port: 993, Security: core.SecurityTLS},
		auth.Server{Host: "smtp.qiye.aliyun.com", Port: 465, Security: core.SecurityTLS}, "password")}, o.email)
	if o.imapHost != "imap.icoremail.net" || o.smtpHost != "smtp.custom.example" {
		t.Fatalf("edited servers were replaced: %q / %q", o.imapHost, o.smtpHost)
	}
}

// The password must not go to the servers found for the address typed before.
func TestOnboardingOtherTileClearsServersOfPreviousAddress(t *testing.T) {
	h := newHarness(t)
	o := h.firstRun()
	h.click("其他邮箱")

	o.email = "a@corp.example"
	o.detectedSrc = auth.SourceMX
	live.Bump()
	o.found(auth.Provider{ID: "other", Entries: auth.IMAPSMTP(auth.Server{Host: "c3.icoremail.net", Port: 993, Security: core.SecurityTLS},
		auth.Server{Host: "c3.icoremail.net", Port: 465, Security: core.SecurityTLS}, "password")}, o.email)

	o.email = "a@corp.example.cn"
	o.detectedSrc = auth.SourceGuess
	live.Bump()
	o.found(auth.Provider{ID: "other", Entries: auth.IMAPSMTP(auth.Server{Host: "imap.corp.example.cn", Port: 993, Security: core.SecurityTLS},
		auth.Server{Host: "smtp.corp.example.cn", Port: 465, Security: core.SecurityTLS}, "password")}, o.email)
	if o.imapHost != "" || o.smtpHost != "" || imapOf(o.prov).Host != "" {
		t.Fatalf("kept the previous address's servers: %q / %q", o.imapHost, o.smtpHost)
	}
	if o.imapPort != "993" || o.smtpPort != "465" || o.imapSec != core.SecurityTLS || o.smtpSec != core.SecurityTLS {
		t.Fatalf("defaults not restored: %s %s / %s %s", o.imapPort, o.imapSec, o.smtpPort, o.smtpSec)
	}

	// With nothing filled in, a guess leaves what the user chose alone.
	o.imapPort = "143"
	o.email = "a@other.example"
	live.Bump()
	o.found(auth.Provider{ID: "other", Entries: auth.IMAPSMTP(auth.Server{Host: "imap.other.example", Port: 993, Security: core.SecurityTLS},
		auth.Server{Host: "smtp.other.example", Port: 465, Security: core.SecurityTLS}, "password")}, o.email)
	if o.imapPort != "143" {
		t.Fatalf("guess replaced the edited port: %s", o.imapPort)
	}
}

// Connecting before the new address's detection finished must wait for it.
func TestOnboardingOtherTileConnectWaitsForDetection(t *testing.T) {
	h := newHarness(t)
	o := h.firstRun()
	h.click("其他邮箱")

	o.email, o.secret = "a@corp.example", "secret"
	o.detectedSrc = auth.SourceMX
	live.Bump()
	o.found(auth.Provider{ID: "other", Entries: auth.IMAPSMTP(auth.Server{Host: "stale.invalid", Port: 993, Security: core.SecurityTLS},
		auth.Server{Host: "stale.invalid", Port: 465, Security: core.SecurityTLS}, "password")}, o.email)

	o.email = "a@no-mx.invalid"
	live.Bump()
	o.connect()
	h.until("detected", func() bool { return o.detectedFor == o.email })
	if o.imapHost != "" || o.smtpHost != "" {
		t.Fatalf("connected with the previous address's servers: %q / %q", o.imapHost, o.smtpHost)
	}
	if o.invalid == "" {
		t.Fatal("no servers left, but the check was not refused")
	}
}

// SRV finds IMAP and SMTP apart: the same IMAP host says nothing about SMTP.
func TestOnboardingOtherTileAppliesServersWithSameIMAPHost(t *testing.T) {
	h := newHarness(t)
	o := h.firstRun()
	h.click("其他邮箱")

	imap := auth.Server{Host: "mail.example", Port: 993, Security: core.SecurityTLS}
	o.email = "a@one.example"
	o.detectedSrc = auth.SourceSRV
	live.Bump()
	o.found(auth.Provider{ID: "other", Entries: auth.IMAPSMTP(imap, auth.Server{Host: "smtp.one.example", Port: 465, Security: core.SecurityTLS}, "password")}, o.email)

	two := auth.Server{Host: "smtp.two.example", Port: 587, Security: core.SecurityStartTLS}
	o.email = "a@two.example"
	live.Bump()
	o.found(auth.Provider{ID: "other", Entries: auth.IMAPSMTP(imap, two, "password")}, o.email)
	if o.smtpHost != two.Host || o.smtpPort != "587" || o.smtpSec != two.Security {
		t.Fatalf("kept the previous address's SMTP: %s:%s %s", o.smtpHost, o.smtpPort, o.smtpSec)
	}

	// The same servers again leave an edited port alone.
	o.imapPort = "1993"
	live.Bump()
	o.found(auth.Provider{ID: "other", Entries: auth.IMAPSMTP(imap, two, "password")}, o.email)
	if o.imapPort != "1993" {
		t.Fatalf("same servers replaced the edited port: %s", o.imapPort)
	}
}

// The username found for the address before goes with it; one the user typed stays.
func TestOnboardingOtherTileUsernameFollowsDetection(t *testing.T) {
	o := &onboarding{step: stepPassword, prov: otherProvider, email: "a@web.de"}
	o.setServers(otherProvider)
	found := otherProvider
	found.Entries = auth.IMAPSMTP(auth.Server{Host: "imap.web.de", Port: 993, Security: core.SecurityTLS}, auth.Server{Host: "smtp.web.de", Port: 465, Security: core.SecurityTLS}, "password")
	o.detectedSrc = auth.SourceDomain
	live.Bump()

	found.Username = "a"
	o.found(found, "a@web.de")
	if o.username != "a" {
		t.Fatalf("username = %q, want a", o.username)
	}
	o.imapPort = "1143"
	live.Bump()
	found.Username = "b"
	o.found(found, "b@web.de") // same servers
	if o.username != "b" {
		t.Fatalf("username = %q, want b", o.username)
	}
	if o.imapPort != "1143" {
		t.Fatalf("imap port = %q, a new username must not reset it", o.imapPort)
	}
	o.username = "typed"
	live.Bump()
	found.Username = "c"
	o.found(found, "c@web.de")
	if o.username != "typed" {
		t.Fatalf("username = %q, want what was typed", o.username)
	}
}

// Fastmail has a tile; its sign-in is IMAP and SMTP with an app password,
// and JMAP's API token is asked for only once the server form picks JMAP.
func TestOnboardingFastmailSignsInToIMAP(t *testing.T) {
	fm, ok := auth.ByID("fastmail")
	if !ok || !listed(fm) {
		t.Fatalf("fastmail: in table %v, has a tile %v", ok, listed(fm))
	}
	h := newHarness(t)
	o := h.firstRun()
	o.email = "a@fastmail.com"
	live.Bump()
	o.choose(fm)
	if o.imapHost != "imap.fastmail.com" || o.smtpHost != "smtp.fastmail.com" || o.secretName() != "应用专用密码" {
		t.Fatalf("servers %s / %s, secret %q", o.imapHost, o.smtpHost, o.secretName())
	}
}

// A second account added from the sheet opens on its own settings page with
// 设为默认发件账户 off and operable: the first account keeps the default until
// the user turns it on.
func TestAddAccountSheetNewAccountOffersDefaultSender(t *testing.T) {
	plaintext(t)
	h, first := withAccount(t)
	h.app.openAddAccount()
	live.Bump()
	h.click("其他邮箱")
	h.fill("邮箱地址", "second@example.com")
	h.manualServers()
	h.fill("密码", "secret")
	h.click("连接")
	h.see("连接成功")
	h.click("完成")
	h.until("the new account's settings", func() bool { return h.app.route.Page == PageSettings })
	var added core.Account
	h.until("the new account listed", func() bool {
		for _, acc := range h.app.accounts {
			if acc.Email == "second@example.com" {
				added = acc
			}
		}
		return added.ID != 0
	})
	h.until("its settings page", func() bool { _, ok := h.tt.AccessNamed("设为默认发件账户"); return ok })
	info, _ := h.tt.AccessNamed("设为默认发件账户")
	if info.Checked || info.Disabled || added.IsDefault || added.ReceiveOnly {
		t.Fatalf("the default-sender switch: %+v, account %+v", info, added)
	}
	h.click("设为默认发件账户")
	h.until("the new account is the default", func() bool { return h.account(added.ID).IsDefault && !h.account(first.ID).IsDefault })
	h.until("the switch on and spent", func() bool {
		info, _ := h.tt.AccessNamed("设为默认发件账户")
		return info.Checked && info.Disabled
	})
}

// The pick step is the design's: Continue beside the address field, and the
// import button on the line that introduces the providers.
func TestOnboardingPickStepRows(t *testing.T) {
	h := newHarness(t)
	h.firstRun()
	h.see("先把邮箱接进来")
	field, ok1 := h.tt.Find("邮箱地址")
	next, ok2 := h.tt.Find("继续")
	if !ok1 || !ok2 || next.X < field.X+field.W || next.Y > field.Y+field.H || next.Y+next.H < field.Y {
		t.Errorf("Continue %v (found %v) is not beside the address field %v (found %v)", next, ok2, field, ok1)
	}
	intro, ok1 := h.tt.Find("或选择服务商")
	imp, ok2 := h.tt.Find("导入账户…")
	if !ok1 || !ok2 || imp.X < intro.X+intro.W || imp.Y > intro.Y+intro.H || imp.Y+imp.H < intro.Y {
		t.Errorf("the import button %v (found %v) is not on the line of %v (found %v)", imp, ok2, intro, ok1)
	}
}

// A failed check ends in its way on at the foot of the card, on the right:
// the servers, then the sign-in again as the main action.
func TestOnboardingCheckFailureActionsFootTheCard(t *testing.T) {
	plaintext(t)
	h := newHarness(t)
	h.firstRun()
	h.fill("邮箱地址", "x@qq.com")
	h.advance(debounce)
	h.see("识别为 QQ 邮箱")
	h.click("继续")
	h.see("授权码")
	h.manualServers()
	h.fill("授权码", "wrong")
	h.click("连接")
	h.see("连接失败")
	last, ok1 := h.tt.Find("等待上一步")
	manual, ok2 := h.tt.Find("手动设置服务器")
	retype, ok3 := h.tt.Find("重新输入授权码")
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("last step %v, manual %v, retype %v in %q", ok1, ok2, ok3, h.tt.Texts())
	}
	if manual.Y < last.Y+last.H || retype.Y < last.Y+last.H || manual.X+manual.W > retype.X {
		t.Errorf("actions manual %v, retype %v are not in order under the steps (last %v)", manual, retype, last)
	}
	if got, want := retype.X+retype.W, last.X+last.W; math.Abs(float64(got-want)) > 1 { // the steps' text fills the card's width
		t.Errorf("the actions end at %v, the steps at %v", got, want)
	}
}

// The server form's SMTP username and password go to the account; a JMAP
// account sends through its session and gets neither.
func TestOnboardingSMTPLogin(t *testing.T) {
	h := newHarness(t, experimentalJMAP)
	o := h.openServers("new@example.com")
	h.fill(i18n.T("onboarding.smtp.username"), "relay")
	h.fill(i18n.T("onboarding.smtp.password"), "relay-pass")
	if in := o.input(); in.SendUsername != "relay" || in.SendPassword != "relay-pass" || in.Username != "" {
		t.Fatalf("input %q %q %q", in.Username, in.SendUsername, in.SendPassword)
	}
	h.click(i18n.T("onboarding.protocol.jmap"))
	if h.tt.HasText(i18n.T("onboarding.smtp.username")) {
		t.Fatal("a JMAP account asks for an SMTP username")
	}
	if in := o.input(); in.SendUsername != "" || in.SendPassword != "" {
		t.Fatalf("JMAP input %q %q", in.SendUsername, in.SendPassword)
	}
}

// An SMTP login is for the sending server it was typed for: picking another
// provider drops it, picking the same one again keeps it.
func TestOnboardingSMTPLoginFollowsServer(t *testing.T) {
	fm, _ := auth.ByID("fastmail")
	h := newHarness(t)
	o := h.openServers("new@example.com")
	h.fill(i18n.T("onboarding.smtp.username"), "relay")
	h.fill(i18n.T("onboarding.smtp.password"), "relay-pass")
	o.choose(fm)
	if o.smtpUsername != "" || o.smtpSecret != "" {
		t.Fatalf("fastmail kept %q %q", o.smtpUsername, o.smtpSecret)
	}
	o.smtpUsername, o.smtpSecret = "relay", "relay-pass"
	o.choose(fm)
	if o.smtpUsername != "relay" || o.smtpSecret != "relay-pass" {
		t.Fatalf("fastmail again dropped %q %q", o.smtpUsername, o.smtpSecret)
	}
}
