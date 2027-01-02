package app

import (
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

func TestSettingsSearchFocusRingIsNotClipped(t *testing.T) {
	for _, dark := range []bool{false, true} {
		t.Run(map[bool]string{false: "light", true: "dark"}[dark], func(t *testing.T) {
			p, a := &settingsPage{}, &App{}
			tok := theme.Light()
			if dark {
				tok = theme.Dark()
			}
			tt := newTester(t, func() {
				c := ui.Current()
				c.DisableAnimations()
				theme.Apply(tok)
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(10), s.Background(tok.Window)).Children(func() {
					ui.Column().Style(s.Grow(1)).Label("viewport").Children(func() {
						a.sidebarScroll(func() { p.searchField() })
					})
					ui.Box().Style(s.Width(10), s.Height(10)).Label("ring reference").Style(s.Background(s.Palette.Focus))
				})
			}, 240, 100)
			if err := tt.Click(i18n.T("settings.search")); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second) // the ring fades in
			in, _ := tt.Find(i18n.T("settings.search"))
			viewport, _ := tt.Find("viewport")
			ref, _ := tt.Find("ring reference")
			img := tt.Image()
			want := img.RGBAAt(int(ref.X+ref.W/2), int(ref.Y+ref.H/2))
			for x := 0; x < int(theme.RingWidth); x++ {
				got := img.RGBAAt(int(viewport.X)+x, int(in.Y+in.H/2))
				if max(diff(got.R, want.R), diff(got.G, want.G), diff(got.B, want.B)) > 3 {
					t.Errorf("left focus ring clipped at %d px: got %v, want %v", x, got, want)
				}
			}
		})
	}
}

// TestSettingsIndexCoversRows: every text a settings page shows that is a
// settings.* catalog message is in that page's search index.
func TestSettingsIndexCoversRows(t *testing.T) {
	h, acc := withAccount(t)
	h.resize(1440, 3000)
	byText := map[string][]string{}
	for _, k := range i18n.Keys() {
		if (strings.HasPrefix(k, "settings_") || strings.HasPrefix(k, "mail_folder_")) && !strings.Contains(k, "%") {
			byText[i18n.T(k)] = append(byText[i18n.T(k)], k)
		}
	}
	srv := h.env.StartCardDAV(t)
	srv.PutCollection("work", "Work")
	srv.PutCollection("family", "Family")
	ab, err := h.env.Svc.AddAddressBook(t.Context(), core.AddressBookInput{Preset: core.PresetCustom, URL: srv.URL(), Username: "alice", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	h.app.load()
	live.Bump()
	h.until("the address book loaded", func() bool { return len(h.app.addressBooks) == 1 })
	h.openSettings("none") // no such page: only the sidebar and the shell show
	chrome := map[string]bool{}
	for _, txt := range h.tt.Texts() {
		chrome[txt] = true
	}
	routes := map[string]string{"account": accountRoute(acc.ID), "addressbook": addressBookRoute(ab.ID)}
	for _, sec := range appSections {
		routes[sec] = sec
	}
	for sec, route := range routes {
		p := h.openSettings(route)
		if sec == "addressbook" { // an account page: searched with the accounts
			sec = "account"
		}
		if sec == "general" { // 自定义's rows show only in that mode
			p.proxy.mode, p.proxy.addr = core.ProxyCustom, "socks5://127.0.0.1:1080"
			h.tt.Frame()
		}
		in := map[string]bool{}
		for _, k := range settingsIndex[sec] {
			in[strings.ReplaceAll(k, ".", "_")] = true
		}
		for _, txt := range h.tt.Texts() {
			ks := byText[txt]
			if len(ks) == 0 || chrome[txt] {
				continue
			}
			found := false
			for _, k := range ks {
				found = found || in[k]
			}
			if !found {
				t.Errorf("%s: %q (%v) is not in settingsIndex", sec, txt, ks)
			}
		}
	}
}

func TestSettingsSearchFilter(t *testing.T) {
	h, acc := withAccount(t)
	p := h.openSettings("general")
	all := p.matching("")
	if len(all.apps) != len(appSections) || !all.accounts {
		t.Fatalf("empty query hides sections: %+v", all)
	}
	if m := p.matching("语言"); !slices.Equal(m.apps, []string{"general", "features"}) || m.accounts { // 界面语言; 阅读语言 on the AI 功能 page
		t.Errorf("语言: %+v", m)
	}
	if m := p.matching("签名"); !m.accounts || !slices.Equal(m.apps, []string{"sync", "devices", "signatures"}) {
		t.Errorf("签名: %+v", m)
	}
	if m := p.matching(acc.Email[:3]); !m.accounts {
		t.Errorf("email prefix: %+v", m)
	}
	for _, l := range accountOptions() { // the selects' options, which the page shows only when open
		if m := p.matching(l); !m.accounts {
			t.Errorf("option %q: %+v", l, m)
		}
	}
	for _, q := range []string{"已发送", "归档", "3 个月", "默认签名"} {
		if m := p.matching(q); !m.accounts {
			t.Errorf("%s: %+v", q, m)
		}
	}
	for q, sec := range map[string]string{"mcp": "mcp", "skill": "skills", "判断": "models", "插入图片": "signatures", "沙箱": "plugins", i18n.T("settings.keychain"): "masking", "扩展": "plugins", "智能": "models"} {
		if m := p.matching(q); !slices.Contains(m.apps, sec) {
			t.Errorf("%s: %+v, want %s", q, m, sec)
		}
	}
	if m := p.matching("zzzz"); m.accounts || len(m.apps) != 0 {
		t.Errorf("zzzz: %+v", m)
	}
}

// Enter on an email opens that account, and the sidebar lists only it.
func TestSettingsSearchEmail(t *testing.T) {
	h := newHarness(t, func(e *coretest.Env) {
		e.AddAccount(t, "alice@example.com")
		e.AddAccount(t, "bob@example.org")
	})
	h.until("initial load", func() bool { return h.app.loaded && len(h.app.accounts) == 2 })
	h.openSettings("general")
	bob := h.app.accounts[slices.IndexFunc(h.app.accounts, func(a core.Account) bool { return a.Email == "bob@example.org" })]
	h.click("搜索设置")
	h.tt.Type("bob@")
	h.tt.Frame()
	if h.tt.HasText("alice@example.com") {
		t.Fatalf("the sidebar lists alice for bob@: %q", h.tt.Texts())
	}
	h.tt.Key(0, ui.KeyEnter)
	h.drain()
	if h.app.route.Settings != accountRoute(bob.ID) {
		t.Fatalf("Enter opened %q, want bob's %q", h.app.route.Settings, accountRoute(bob.ID))
	}
}
