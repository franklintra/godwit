package app

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/sysproxy"
	"github.com/godwit-email/godwit/internal/theme"
)

// avatarSettingsChanged reports whether a settings change can affect whether
// or how remote sender avatars load (remote-image policy, their sources or proxy).
func avatarSettingsChanged(old, st core.Settings) bool {
	return st.RemoteImages != old.RemoteImages ||
		st.Gravatar != old.Gravatar || st.Favicons != old.Favicons || st.BIMI != old.BIMI ||
		st.ProxyMode != old.ProxyMode ||
		st.ProxyURL != old.ProxyURL ||
		!slices.Equal(st.ProxyBypass, old.ProxyBypass) ||
		st.ProxyUser != old.ProxyUser ||
		st.ProxyPassword != old.ProxyPassword ||
		st.ProxyPasswordSet != old.ProxyPasswordSet
}

// changeSettings shows st at once and saves it as a full snapshot; a save
// still waiting is replaced. A failure of the newest save reverts to the
// last confirmed settings.
func (a *App) changeSettings(st core.Settings) {
	old := a.settings
	a.settings = st
	a.settingsGen++
	a.settingsVer++
	ver := a.settingsVer
	if avatarSettingsChanged(old, st) {
		a.avatarPolicyVer++
	}
	pVer := a.avatarPolicyVer
	a.settingsEffects(old, st)
	save := a.saveSettings
	var saved core.Settings
	a.writes.Submit("settings", a.settingsGen, func(ctx context.Context) (err error) {
		saved, err = save(ctx, st)
		return err
	}, func(gen uint64, err error) {
		a.refreshTasks() // saved or not, ask again: it may name other models
		settledPolicy := false
		if err == nil {
			a.settingsOK, a.settingsSavedVer = saved, ver
			if pVer > a.avatarPolicySavedVer {
				a.avatarPolicySavedVer = pVer
				settledPolicy = true
			}
		}
		if gen != a.settingsGen {
			return
		}
		if err != nil {
			cur := a.settings
			a.settings = a.settingsOK
			a.settingsVer++
			a.settingsSavedVer = a.settingsVer
			needSettle := a.avatarPolicyVer != a.avatarPolicySavedVer || avatarSettingsChanged(cur, a.settings)
			if needSettle {
				a.avatarPolicyVer++
				a.avatarPolicySavedVer = a.avatarPolicyVer
			}
			a.settingsEffects(cur, a.settings)
			if needSettle {
				a.mail.reader.avatarsChanged(settingsSettled)
			}
			a.toastErr(err)
			return
		}
		a.settings = saved
		if settledPolicy {
			a.mail.reader.avatarsChanged(settingsSettled)
		}
	})
}

// settingsEffects tells the platform and the catalog what changed from old to st.
func (a *App) settingsEffects(old, st core.Settings) {
	if st.RemoteImages != old.RemoteImages {
		a.mail.reader.avatarsChanged(trustChanged)
		a.contacts().avatars = nil
	} else if avatarSettingsChanged(old, st) {
		a.mail.reader.avatarsChanged(settingsChanged)
		a.contacts().avatars = nil
	}
	if st.Theme != old.Theme {
		a.plat.SetThemeSource(st.Theme)
	}
	if st.UpdateChecks && !old.UpdateChecks {
		a.readLatest() // what was skipped while they were off
	}
	if on := opensAtLogin(st); on != opensAtLogin(old) {
		plat := a.plat
		a.writes.Chain("open-at-login", func(context.Context) error { return plat.SetOpenAtLogin(on) }, a.toastErr)
		a.checkLoginItem()
	}
	if st.UILanguage != old.UILanguage {
		a.setLanguage(st.UILanguage)
	}
	a.plat.SettingsChanged(st)
	if st.UnreadOnAppIcon != old.UnreadOnAppIcon {
		a.showUnread(a.inboxUnread)
	}
}

// unreadOnAppIconHelp says the badge goes with the Dock tile, which macOS
// leaves while the main window is closed if the tray icon is on (#898).
func unreadOnAppIconHelp(tray bool) string {
	if goos != "darwin" || !tray {
		return ""
	}
	return i18n.T("settings.unread_on_app_icon.help")
}

// opensAtLogin reports whether st wants Godwit's one login item: for the
// interface (开机时自动启动) or for the backend (一直继续), which Linux
// leaves to the user's own service (README: Receive mail from login on Linux).
func opensAtLogin(st core.Settings) bool {
	return st.LaunchAtLogin || st.BackgroundReceive == core.BackgroundReceiveAlways && goos != "linux"
}

// checkLoginItem asks the system, after the open-at-login requests before
// it, whether the login item runs: one the user turned off there shows as
// off under the settings, and Godwit does not turn it on again by itself.
func (a *App) checkLoginItem() {
	plat, want, on := a.plat, opensAtLogin(a.settings), false
	a.writes.Chain("open-at-login", func(context.Context) error { on = want && plat.OpenAtLogin(); return nil },
		func(error) { a.loginItemOff = want && !on })
}

func sameSettings(x, y core.Settings) bool {
	if !slices.Equal(x.NoTranslate, y.NoTranslate) {
		return false
	}
	x.NoTranslate, y.NoTranslate = nil, nil
	return reflect.DeepEqual(x, y)
}

// syncSettings saves what the controls changed since the last look, and
// then binds them to the App's settings again.
func (p *settingsPage) syncSettings() {
	if !sameSettings(p.st, p.shown) {
		st := p.st
		st.NoTranslate = slices.Clone(st.NoTranslate)
		p.a.changeSettings(st)
	}
	p.st = p.a.settings
	p.st.NoTranslate = slices.Clone(p.st.NoTranslate)
	p.shown = p.st
	p.shown.NoTranslate = slices.Clone(p.st.NoTranslate)
}

// languages are offered by their own names, for the UI, reading and
// no-translation settings alike, in the order of their tags.
var languages = []struct{ tag, name string }{
	{"de", "Deutsch"}, {"en", "English"}, {"es", "Español"}, {"fr", "Français"}, {"it", "Italiano"},
	{"ja", "日本語"}, {"ko", "한국어"}, {"nl", "Nederlands"}, {"pl", "Polski"}, {"pt", "Português"},
	{"ru", "Русский"}, {"tr", "Türkçe"}, {"vi", "Tiếng Việt"}, {"zh-Hans", "简体中文"}, {"zh-Hant", "繁體中文"},
}

func isZhTW(tag string) bool {
	t, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(tag, "_", "-")), ".")
	return strings.HasPrefix(t, "zh-") && (t == "zh-tw" || strings.HasSuffix(t, "-tw"))
}

func (p *settingsPage) langLabel(l struct{ tag, name string }) string {
	if l.tag == "zh-Hant" && isZhTW(p.a.sysLang) {
		return "正體中文"
	}
	return l.name
}

func langName(tag string) string {
	if isZhTW(tag) {
		return "正體中文"
	}
	switch t := strings.ToLower(tag); {
	case strings.HasPrefix(t, "de"):
		return "Deutsch"
	case strings.HasPrefix(t, "zh-hant"), strings.HasPrefix(t, "zh-hk"), strings.HasPrefix(t, "zh-mo"):
		return "繁體中文"
	case strings.HasPrefix(t, "zh"):
		return "简体中文"
	case strings.HasPrefix(t, "ja"):
		return "日本語"
	case strings.HasPrefix(t, "ko"):
		return "한국어"
	case strings.HasPrefix(t, "fr"):
		return "Français"
	case strings.HasPrefix(t, "es"):
		return "Español"
	case strings.HasPrefix(t, "pt"):
		return "Português"
	case strings.HasPrefix(t, "it"):
		return "Italiano"
	case strings.HasPrefix(t, "ru"):
		return "Русский"
	case strings.HasPrefix(t, "nl"):
		return "Nederlands"
	case strings.HasPrefix(t, "pl"):
		return "Polski"
	case strings.HasPrefix(t, "tr"):
		return "Türkçe"
	case strings.HasPrefix(t, "vi"):
		return "Tiếng Việt"
	}
	return "English"
}

func sizeOptions(sizes []int, def, cur int) []kit.Option[int] {
	if !slices.Contains(sizes, cur) {
		sizes = append(slices.Clone(sizes), cur)
		slices.Sort(sizes)
	}
	opts := make([]kit.Option[int], len(sizes))
	for i, n := range sizes {
		key := "settings.px"
		if n == def {
			key = "settings.px_default"
		}
		opts[i] = kit.Option[int]{Value: n, Label: i18n.Tf(key, n)}
	}
	return opts
}

func (p *settingsPage) generalView(c *ui.Context) {
	p.syncSettings()
	defer p.syncSettings() // what handlers changed while building
	st := &p.st
	sel := func(label, desc string, control func() ui.Element) func() {
		return func() { settingRow(c, label, desc, control) }
	}
	sw := func(on *bool, label, help string) func() {
		return func() { kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: on}, label, help, "", nil) }
	}
	pageHeading(c, i18n.T("settings.general"), i18n.T("settings.general.sub"))
	settingsSection(c, i18n.T("settings.appearance"), "",
		func() {
			settingRow(c, i18n.T("settings.theme"), i18n.T("settings.theme.help"), func() ui.Element {
				return ui.Row(c).Gap(theme.ThemeTileGap).Children(func() {
					for _, th := range []string{"system", "light", "dark"} {
						p.themeTile(c, th)
					}
				})
			})
		},
		sel(i18n.T("settings.density"), "", func() ui.Element {
			l := i18n.T("settings.density")
			return settingSelect(c, l, &st.Density, []kit.Option[string]{
				{Value: "standard", Label: i18n.T("settings.density.standard")},
				{Value: "comfortable", Label: i18n.T("settings.density.comfortable")},
			})
		}),
		sel(i18n.T("settings.font_size"), "", func() ui.Element {
			return settingSelect(c, i18n.T("settings.font_size"), &st.FontSize, sizeOptions([]int{13, 14, 15, 16}, 14, st.FontSize))
		}),
		sel(i18n.T("settings.body_font_size"), i18n.T("settings.body_font_size.help"), func() ui.Element {
			opts := append([]kit.Option[int]{{Value: 0, Label: i18n.T("settings.body_font_size.ui")}}, sizeOptions([]int{16, 18}, 0, cmp.Or(st.BodyFontSize, 16))...)
			return settingSelect(c, i18n.T("settings.body_font_size"), &st.BodyFontSize, opts)
		}),
		sel(i18n.T("settings.list_order"), i18n.T("settings.list_order.help"), func() ui.Element {
			cur := cmp.Or(st.ListRowOrder, core.ListRowSender)
			el := settingSelect(c, i18n.T("settings.list_order"), &cur, []kit.Option[string]{
				{Value: core.ListRowSender, Label: i18n.T("settings.list_order.sender")},
				{Value: core.ListRowSubject, Label: i18n.T("settings.list_order.subject")},
			})
			if cur != cmp.Or(st.ListRowOrder, core.ListRowSender) {
				st.ListRowOrder = cur
			}
			return el
		}),
		sel(i18n.T("settings.reader_width"), i18n.T("settings.reader_width.help"), func() ui.Element {
			cur := cmp.Or(st.ReaderWidth, core.ReaderWidthNormal)
			el := settingSelect(c, i18n.T("settings.reader_width"), &cur, []kit.Option[string]{
				{Value: core.ReaderWidthNormal, Label: i18n.T("settings.reader_width.normal")},
				{Value: core.ReaderWidthWide, Label: i18n.T("settings.reader_width.wide")},
				{Value: core.ReaderWidthFull, Label: i18n.T("settings.reader_width.full")},
			})
			if cur != cmp.Or(st.ReaderWidth, core.ReaderWidthNormal) {
				st.ReaderWidth = cur
			}
			return el
		}))
	settingsSection(c, i18n.T("settings.language"), "",
		sel(i18n.T("settings.ui_language"), "", func() ui.Element {
			opts := []kit.Option[string]{
				{Value: "", Label: i18n.Tf("settings.ui_language.system", langName(cmp.Or(p.a.sysLang, i18n.Language())))},
			}
			for _, l := range languages {
				opts = append(opts, kit.Option[string]{Value: l.tag, Label: p.langLabel(l)})
			}
			return settingSelect(c, i18n.T("settings.ui_language"), &st.UILanguage, opts)
		}))
	loginHelp := func(key string, wants bool) string { // the system's login item turned off says so where it is asked for
		if wants && p.a.loginItemOff {
			return i18n.T("settings.login_item_off")
		}
		return i18n.T(key)
	}
	startup := []func(){
		sw(&st.LaunchAtLogin, i18n.T("settings.launch_at_login"), loginHelp("settings.launch_at_login.help", st.LaunchAtLogin)),
		sel(i18n.T("settings.background_receive"), loginHelp("settings.background_receive.help", st.BackgroundReceive == core.BackgroundReceiveAlways), func() ui.Element {
			cur := cmp.Or(st.BackgroundReceive, core.BackgroundReceiveUntilQuit)
			el := settingSelect(c, i18n.T("settings.background_receive"), &cur, []kit.Option[string]{
				{Value: core.BackgroundReceiveStopOnClose, Label: i18n.T("settings.background_receive.stop_on_close")},
				{Value: core.BackgroundReceiveUntilQuit, Label: i18n.T("settings.background_receive.until_quit")},
				{Value: core.BackgroundReceiveAlways, Label: i18n.T("settings.background_receive.always")},
			})
			if cur != cmp.Or(st.BackgroundReceive, core.BackgroundReceiveUntilQuit) {
				st.BackgroundReceive = cur
			}
			return el
		}),
		sel(i18n.T("settings.background_sync"), i18n.T("settings.background_sync.help"), func() ui.Element {
			cur := cmp.Or(st.BackgroundSync, core.BackgroundSyncInbox)
			el := settingSelect(c, i18n.T("settings.background_sync"), &cur, []kit.Option[string]{
				{Value: core.BackgroundSyncInbox, Label: i18n.T("settings.background_sync.inbox")},
				{Value: core.BackgroundSyncAll, Label: i18n.T("settings.background_sync.all")},
			})
			if cur != cmp.Or(st.BackgroundSync, core.BackgroundSyncInbox) {
				st.BackgroundSync = cur
			}
			return el
		}),
		sw(&st.UnreadOnAppIcon, i18n.T("settings.unread_on_app_icon"), unreadOnAppIconHelp(st.ShowTrayIcon)),
		sw(&st.ShowTrayIcon, i18n.T("settings.show_tray_icon"), i18n.T("settings.show_tray_icon.help")),
	}
	if st.ShowTrayIcon {
		startup = append(startup, sw(&st.UnreadInMenuBar, i18n.T("settings.unread_in_menu_bar"), ""))
	}
	settingsSection(c, i18n.T("settings.startup"), "", startup...)
	settingsSection(c, i18n.T("settings.notifications"), "",
		sw(&st.NotifyNewMail, i18n.T("settings.notify_new_mail"), ""),
		sw(&st.NotifyPreview, i18n.T("settings.notify_preview"), i18n.T("settings.notify_preview.help")))
	settingsSection(c, i18n.T("settings.mail"), "",
		sw(&st.ThreadView, i18n.T("settings.thread_view"), i18n.T("settings.thread_view.help")),
		sw(&st.ThreadCollapse, i18n.T("settings.thread_collapse"), i18n.T("settings.thread_collapse.help")),
		sw(&st.CollapseQuotes, i18n.T("settings.collapse_quotes"), i18n.T("settings.collapse_quotes.help")),
		func() {
			if !st.ThreadCollapse {
				return
			}
			t, th := theme.Of(c), c.Theme()
			settingRow(c, i18n.T("settings.thread_collapse_threshold"), i18n.T("settings.thread_collapse_threshold.help"), func() ui.Element {
				n := float64(st.ThreadCollapseThreshold)
				var slider ui.Element
				ui.Row(c).Width(theme.SettingsControlWidth).Gap(th.Space(3)).AlignItems(ui.Center).Children(func() {
					slider = ui.Slider(c, &n, core.MinThreadCollapse, core.MaxThreadCollapse).Step(1).Grow(1).Shrink(1).Label(i18n.T("settings.thread_collapse_threshold"))
					if slider.Changed() {
						st.ThreadCollapseThreshold = int(math.Round(n))
					}
					kit.Text(c, strconv.Itoa(st.ThreadCollapseThreshold), t.Text.Xs).Width(th.Space(10)).TextAlign(ui.End).TextColor(t.Muted)
				})
				return slider
			})
		})
	p.proxySection(c)
}

// labsView is 实验室: the features still on trial, each a switch.
func (p *settingsPage) labsView(c *ui.Context) {
	p.syncSettings()
	defer p.syncSettings() // what handlers changed while building
	st := &p.st
	pageHeading(c, i18n.T("settings.labs"), i18n.T("settings.labs.sub"))
	settingsCard(c, func() {
		kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: &st.ExperimentalJMAP}, i18n.T("settings.experimental_jmap"), i18n.T("settings.experimental_jmap.help"), "", nil)
		kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: &st.ExperimentalEWS}, i18n.T("settings.experimental_ews"), i18n.T("settings.experimental_ews.help"), "", nil)
		kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: &st.ExperimentalPOP3}, i18n.T("settings.experimental_pop3"), i18n.T("settings.experimental_pop3.help"), "", nil)
		kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: &st.ExperimentalGraph}, i18n.T("settings.experimental_graph"), i18n.T("settings.experimental_graph.help"), "", nil)
		kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: &st.ExperimentalGmailAPI}, i18n.T("settings.experimental_gmailapi"), i18n.T("settings.experimental_gmailapi.help"), "", nil)
	})
}

// proxyDraft is 网络代理 as shown: the custom address saves once it is
// usable, so 自定义 waits for one, and it outlasts other modes.
type proxyDraft struct {
	mode, addr         string // addr is scheme://host:port
	bypass             string // 不使用代理的主机, comma-separated
	addrErr, bypassErr string // why the fields can't be saved yet
	from               string // the settings the draft last matched (proxyKey)
	pass, sent         string // the password typed, never the stored one; and what of it went to the settings
}

func (p *settingsPage) proxySection(c *ui.Context) {
	st, d := &p.st, &p.proxy
	if key := proxyKey(st); key != d.from {
		d.from, d.mode, d.addr = key, cmp.Or(st.ProxyMode, core.ProxySystem), st.ProxyURL
		d.bypass = strings.Join(st.ProxyBypass, ", ")
	}
	source := "" // where 跟随系统 finds the proxy
	if d.mode == core.ProxySystem {
		source = i18n.T("settings.proxy.system.settings")
		if sysproxy.FromEnvironment() {
			source = i18n.T("settings.proxy.system.env")
		}
	}
	input := func(label, msg string, v *string, opts kit.InputOpts) func() {
		return func() {
			settingRow(c, label, msg, func() ui.Element {
				return kit.Input(c, v, opts).Width(theme.SettingsControlWidth).Label(label)
			})
		}
	}
	rows := []func(){func() {
		settingRow(c, i18n.T("settings.proxy.mode"), source, func() ui.Element {
			return settingSelect(c, i18n.T("settings.proxy.mode"), &d.mode, []kit.Option[string]{
				{Value: core.ProxySystem, Label: i18n.T("settings.proxy.system")},
				{Value: core.ProxyCustom, Label: i18n.T("settings.proxy.custom")},
				{Value: core.ProxyOff, Label: i18n.T("settings.proxy.off")},
			})
		})
	}}
	if d.mode == core.ProxyCustom {
		rows = append(rows,
			input(i18n.T("settings.proxy.url"), cmp.Or(d.addrErr, i18n.T("settings.proxy.url.help")), &d.addr,
				kit.InputOpts{Invalid: d.addrErr != "", Placeholder: "socks5://127.0.0.1:1080"}),
			input(i18n.T("settings.proxy.bypass"), d.bypassErr, &d.bypass,
				kit.InputOpts{Invalid: d.bypassErr != "", Placeholder: "localhost, 127.0.0.1, *.corp.example"}),
			input(i18n.T("settings.proxy.user"), "", &st.ProxyUser, kit.InputOpts{Placeholder: i18n.T("settings.proxy.optional")}),
			func() {
				ph := i18n.T("settings.proxy.optional")
				if st.ProxyPasswordSet {
					ph = i18n.T("settings.proxy.password.kept")
				}
				settingRow(c, i18n.T("settings.proxy.password"), "", func() ui.Element {
					var field ui.Element
					ui.Row(c).Gap(c.Theme().Space(3)).AlignItems(ui.Center).Children(func() {
						field = kit.Input(c, &d.pass, kit.InputOpts{Password: true, Placeholder: ph}).Width(theme.SettingsControlWidth).Label(i18n.T("settings.proxy.password"))
						if st.ProxyPasswordSet && d.pass == "" { // a saved one shows only as the placeholder, so erasing can't reach it
							rowButton(c, i18n.T("settings.proxy.password.clear"), kit.Outline, false).OnClick(func() { st.ProxyPasswordSet = false })
						}
					})
					return field
				})
			})
	}
	// a typed password saves; erasing it removes the stored one
	if d.pass != d.sent {
		st.ProxyPassword, st.ProxyPasswordSet, d.sent = d.pass, d.pass != "", d.pass
	}
	settingsSection(c, i18n.T("settings.proxy"), i18n.T("settings.proxy.foot"), rows...)

	// what the controls changed goes to the settings once it can be saved
	d.addrErr, d.bypassErr = "", ""
	bypass := strings.FieldsFunc(d.bypass, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	if len(bypass) == 0 {
		bypass = nil // as an empty list loads
	}
	addr := strings.TrimSuffix(strings.TrimSpace(d.addr), "/")
	u, err := core.ParseProxyURL(addr)
	switch {
	case d.mode != core.ProxyCustom:
		if d.mode != cmp.Or(st.ProxyMode, core.ProxySystem) {
			st.ProxyMode = d.mode
		}
	case addr == "": // nothing to save yet; the help says what goes here
	case err != nil:
		d.addrErr = i18n.T("settings.proxy.url.invalid")
	case len(bypass) > core.MaxProxyBypass:
		d.bypassErr = i18n.Tf("settings.proxy.bypass.too_many", core.MaxProxyBypass)
	default:
		st.ProxyMode, st.ProxyURL, st.ProxyBypass = core.ProxyCustom, u.String(), bypass
	}
	d.from = proxyKey(st)
}

// proxyKey is what of st proxyDraft follows (proxyDraft.from).
func proxyKey(st *core.Settings) string {
	return st.ProxyMode + " " + st.ProxyURL + " " + strings.Join(st.ProxyBypass, ",")
}

// aiFeaturesView is the AI 功能 page: the reader's AI features, and
// the languages and translation they use.
func (p *settingsPage) aiFeaturesView(c *ui.Context) {
	p.syncSettings()
	defer p.syncSettings() // what handlers changed while building
	st := &p.st
	sel := func(label, desc string, control func() ui.Element) func() {
		return func() { settingRow(c, label, desc, control) }
	}
	sw := func(on *bool, label, help string) func() {
		return func() { kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: on}, label, help, "", nil) }
	}
	settingsSection(c, "", "",
		func() { p.summaryLevel(c, st) },
		sw(&st.QuickReplies, i18n.T("settings.quick_replies"), i18n.T("settings.quick_replies.help")),
		sw(&st.RuleAI, i18n.T("settings.rule_ai"), i18n.T("settings.rule_ai.help")), func() {
			settingRow(c, i18n.T("settings.app_deadlines"), i18n.T("settings.app_deadlines.help"), func() ui.Element {
				n := "…"
				if p.appDates >= 0 {
					n = strconv.Itoa(p.appDates)
				}
				ui.Row(c).Gap(c.Theme().Space(3)).AlignItems(ui.Center).Children(func() {
					ui.Text(c, n).TextColor(theme.Of(c).Muted)
					if rowButton(c, i18n.T("settings.app_deadlines.remove"), kit.Outline, p.appDates <= 0).Clicked() {
						p.removeAppDates()
					}
				})
				return ui.Element{}
			})
		})
	settingsSection(c, i18n.T("settings.language"), "",
		sel(i18n.T("settings.reading_language"), i18n.T("settings.reading_language.help"), func() ui.Element {
			opts := []kit.Option[string]{{Value: "", Label: i18n.T("settings.reading_language.ui")}}
			for _, l := range languages {
				opts = append(opts, kit.Option[string]{Value: l.tag, Label: p.langLabel(l)})
			}
			return settingSelect(c, i18n.T("settings.reading_language"), &st.ReadingLanguage, opts)
		}),
		sel(i18n.T("settings.reply_language"), i18n.T("settings.reply_language.help"), func() ui.Element {
			return settingSelect(c, i18n.T("settings.reply_language"), &st.ReplyLanguage, []kit.Option[string]{
				{Value: "match", Label: i18n.T("settings.reply_language.match")},
				{Value: "reading", Label: i18n.T("settings.reply_language.reading")},
			})
		}),
		sel(i18n.T("settings.translator"), i18n.T("settings.translator.help"), func() ui.Element {
			return settingSelect(c, i18n.T("settings.translator"), &st.Translator, p.translatorOptions(st.Translator))
		}),
		func() {
			settingRow(c, i18n.T("settings.no_translate"), i18n.T("settings.no_translate.help"), func() ui.Element { return p.noTranslate(c) })
		})
}

// summaryLevels are 邮件总结's levels: 收到就总结 only while core.SummaryOnArrival offers it.
func summaryLevels() []kit.Option[string] {
	opts := []kit.Option[string]{{Value: core.SummaryOff, Label: i18n.T("settings.summary.off")}, {Value: core.SummaryOpen, Label: i18n.T("settings.summary.open")}}
	if core.SummaryOnArrival {
		opts = append(opts, kit.Option[string]{Value: core.SummaryArrive, Label: i18n.T("settings.summary.arrive")})
	}
	return opts
}

// summaryLevel is 邮件总结's row, its levels in segments, and, under 收到就
// 总结, its pause for a new model service and its run over the last 30
// days' mail.
func (p *settingsPage) summaryLevel(c *ui.Context, st *core.Settings) {
	a := p.a
	var desc string
	switch st.SummaryMode {
	case core.SummaryArrive:
		desc = i18n.Tf("settings.summary.arrive.help", a.arrival.Current)
	case core.SummaryOff:
		desc = i18n.T("settings.summary.off.help")
	default:
		desc = i18n.T("settings.summary.open.help")
	}
	if st.SummaryMode != core.SummaryArrive && a.arrival.Service != "" { // chosen before: what it found stays
		desc = i18n.Tf("settings.summary.help_stopped", desc, i18n.T("settings.summary.arrive.stopped"))
	}
	settingRow(c, i18n.T("settings.summary"), desc, func() ui.Element {
		levels := summaryLevels()
		var labels []string
		for _, o := range levels {
			labels = append(labels, o.Label)
		}
		sel := max(0, slices.IndexFunc(levels, func(o kit.Option[string]) bool { return o.Value == st.SummaryMode }))
		tabs := kit.Tabs(c, &sel, kit.TabsOpts{}, kit.TabLabels(labels...)).Label(i18n.T("settings.summary"))
		if v := levels[sel].Value; v == core.SummaryArrive && st.SummaryMode != core.SummaryArrive {
			p.arriveAsk = true // mail leaves unattended from now on: the user agrees to where first (ADR 0003)
		} else {
			st.SummaryMode = v
		}
		return tabs
	})
	kit.Dialog(c, &p.arriveAsk, i18n.T("settings.summary.arrive.title"),
		kit.DialogOpts{Size: kit.DialogSm, Desc: i18n.Tf("settings.summary.arrive.help", a.arrival.Current), Close: i18n.T("common.close")}, nil, func() {
			kit.Button(c, i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { p.arriveAsk = false })
			kit.Button(c, i18n.T("settings.summary.arrive.confirm"), kit.ButtonOpts{Disabled: a.arrival.Current == ""}).OnClick(func() {
				p.arriveAsk = false
				st.SummaryMode = core.SummaryArrive
			})
		})
	if st.SummaryMode != core.SummaryArrive {
		return
	}
	if a.arrival.Paused {
		settingRow(c, i18n.Tf("settings.summary.paused", a.arrival.Current), "", func() ui.Element {
			if rowButton(c, i18n.T("settings.summary.paused.go"), kit.Outline, false).Clicked() {
				a.do(a.svc.ConfirmSummaryService, func(err error) {
					if err != nil {
						a.toastErr(err)
					}
					a.refreshTasks()
				})
			}
			return ui.Element{}
		})
	}
	settingRow(c, i18n.T("settings.summary.backfill"), i18n.T("settings.summary.backfill.help"), func() ui.Element {
		if rowButton(c, i18n.T("settings.summary.backfill.go"), kit.Outline, false).Clicked() {
			var n int
			a.query(func(ctx context.Context) (err error) { n, err = a.svc.CountUnrepliedToSummarize(ctx); return err }, func(err error) {
				switch {
				case err != nil:
					a.toastErr(err)
				case n == 0:
					a.toast(i18n.T("settings.summary.backfill.none"))
				default:
					p.backfillN, p.backfillAsk = n, true
				}
			})
		}
		return ui.Element{}
	})
	kit.Dialog(c, &p.backfillAsk, i18n.T("settings.summary.backfill.title"),
		kit.DialogOpts{Size: kit.DialogSm, Desc: i18n.Tf("settings.summary.backfill.ask", p.backfillN, a.arrival.Current), Close: i18n.T("common.close")}, nil, func() {
			kit.Button(c, i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { p.backfillAsk = false })
			kit.Button(c, i18n.T("settings.summary.backfill.start"), kit.ButtonOpts{}).OnClick(func() {
				p.backfillAsk = false
				a.do(func(ctx context.Context) error { _, err := a.svc.SummarizeUnreplied(ctx); return err }, func(err error) {
					if err != nil {
						a.toastErr(err)
					}
				})
			})
		})
}

// readAppDates reads how many reply dates other apps and Wit set, for AI 功能.
func (p *settingsPage) readAppDates() {
	a := p.a
	var n int
	a.query(func(ctx context.Context) (err error) { n, err = a.svc.CountAppAndWitDeadlines(ctx); return err }, func(err error) {
		if err == nil {
			p.appDates = n
		}
	})
}

// removeAppDates is 全部去掉: every reply date other apps and Wit set goes,
// in effect or not, with a toast to put them back that counts as the row did.
func (p *settingsPage) removeAppDates() {
	a, shown := p.a, p.appDates
	var removed []core.RemovedDeadline
	a.do(func(ctx context.Context) (err error) { removed, err = a.svc.RemoveAppAndWitDeadlines(ctx); return err }, func(err error) {
		a.mailWritten() // the views that wait on reply dates count again
		p.readAppDates()
		if err != nil {
			a.toastErr(err)
			return
		}
		if len(removed) == 0 {
			return
		}
		now := a.clock.Now()
		a.toasts = append(a.toasts, ui.Toast{ID: fmt.Sprintf("app-dates-%d", now.UnixNano()), Title: i18n.Tf("settings.app_deadlines.removed", shown),
			Action: i18n.T("compose.undo"), Timeout: viewUndoWindow, Data: kit.ToastData{Deadline: now.Add(viewUndoWindow)}, OnAction: func() {
				a.do(func(ctx context.Context) error { return a.svc.UndoRemoveAppAndWitDeadlines(ctx, removed) }, func(err error) {
					a.mailWritten()
					if err != nil {
						a.toastErr(err)
					}
					p.readAppDates()
				})
			}})
	})
}

// themeTile is a small picture of the window in a theme: rail, sidebar and
// content; "system" is the light window on its left half and the dark one on
// its right. Its name sits under it, in the foreground once chosen.
func (p *settingsPage) themeTile(c *ui.Context, th string) {
	t := theme.Of(c)
	label := i18n.T("settings.theme." + th)
	color := t.Muted
	if p.st.Theme == th {
		color = t.Foreground
	}
	ui.Column(c).AlignItems(ui.Center).Gap(c.Theme().Space(1.5)).Children(func() {
		p.themePicture(c, th, label)
		kit.Text(c, label, t.Text.Xs).TextColor(color)
	})
}

func (p *settingsPage) themePicture(c *ui.Context, th, label string) {
	t := theme.Of(c)
	on := p.st.Theme == th
	light, dark := theme.Light(), theme.Dark()
	if th == "dark" {
		light = dark
	}
	// fill paints a part spanning x0 to x0+w of the picture: in "system", light
	// left of the picture's middle and dark right of it, each part cut where it crosses.
	fill := func(e ui.Element, x0, w float32, l, d ui.Color) ui.Element {
		f := (theme.ThemeTileWidth/2 - x0) / w
		switch {
		case th != "system" || f >= 1:
			return e.Background(l)
		case f <= 0:
			return e.Background(d)
		}
		return e.LinearGradient(ui.LinearGradient{From: l, To: d, Angle: 90, Start: f, End: f})
	}
	b := kit.Pressable(c, kit.PressableOpts{Bare: true, OnClick: func() { p.st.Theme = th }}).Label(label).Role(ui.RoleRadio).Checked(on).
		Size(theme.ThemeTileWidth, theme.ThemeTileHeight).Radius(t.Radius.Md).Clip().Border(theme.Stroke, t.Border)
	fill(b, 0, theme.ThemeTileWidth, light.Window, dark.Window)
	if on {
		b.Border(theme.SelectedBorder, t.Primary)
	}
	const content = theme.TileRail + theme.TileSide                  // the content's left edge
	const inner = theme.ThemeTileWidth - content - 2*theme.TileInset // its lines' full width
	b.AlignItems(ui.Stretch).Children(func() {
		ui.Box(c).Width(theme.TileRail).Shrink(0)
		fill(ui.Box(c).Width(theme.TileSide).Shrink(0).Margin(theme.TileInset, 0, 0, 0).Radius(t.Radius.Md, 0, 0, 0), theme.TileRail, theme.TileSide, light.Sidebar, dark.Sidebar)
		col := ui.Column(c).Grow(1).Margin(theme.TileInset, 0, 0, 0).Padding(theme.TileInset).Gap(theme.TileGap)
		fill(col, content, theme.ThemeTileWidth-content, light.Background, dark.Background).Children(func() {
			for _, pct := range []float32{70, 45} {
				fill(ui.Box(c).Height(theme.TileLine).WidthPercent(pct).Radius(t.Radius.Xs), content+theme.TileInset, inner*pct/100, light.Border, dark.Border)
			}
		})
	})
}

// noTranslate picks the languages that need no translation; it returns the
// select button.
func (p *settingsPage) noTranslate(c *ui.Context) ui.Element {
	th := c.Theme()
	var names []string
	for _, l := range languages {
		if slices.Contains(p.st.NoTranslate, l.tag) {
			names = append(names, p.langLabel(l))
		}
	}
	label := strings.Join(names, i18n.T("mail.list_sep"))
	if label == "" {
		label = i18n.T("settings.no_translate.none")
	}
	anchor := kit.SelectButton(c, label, kit.SelectOpts{Flat: true, MinWidth: theme.SettingsControlWidth, MaxWidth: theme.SettingsSelectMax}).
		Label(i18n.T("settings.no_translate")).OnClick(func() { p.noTrans = !p.noTrans })
	kit.Popover(c, anchor, &p.noTrans, func() {
		ui.Column(c).Gap(th.Space(2)).Children(func() {
			for _, l := range languages {
				on := slices.Contains(p.st.NoTranslate, l.tag)
				if kit.Checkbox(c.Key(l.tag), &on, p.langLabel(l)).Changed() {
					if i := slices.Index(p.st.NoTranslate, l.tag); i >= 0 {
						p.st.NoTranslate = slices.Delete(p.st.NoTranslate, i, i+1)
					} else {
						p.st.NoTranslate = append(p.st.NoTranslate, l.tag)
					}
				}
			}
		})
	})
	return anchor
}

// translatorOptions are the 翻译方式 choices: the model, then each plugin
// that can translate (marked when off), and the chosen one if it is gone.
func (p *settingsPage) translatorOptions(cur string) []kit.Option[string] {
	opts := []kit.Option[string]{{Value: "", Label: i18n.T("settings.translator.model")}}
	found := cur == ""
	for _, tr := range p.translators {
		if tr.ID == "" {
			continue
		}
		label := tr.Name
		if tr.Builtin {
			label = tr.Title.For(i18n.Language())
		}
		for _, en := range p.ext.reg.Entries {
			if en.Name == tr.Name {
				label = entryTitle(en)
				break
			}
		}
		if !tr.Running {
			label = i18n.Tf("settings.translator.off", label)
		}
		opts = append(opts, kit.Option[string]{Value: tr.ID, Label: label})
		found = found || tr.ID == cur
	}
	if !found {
		opts = append(opts, kit.Option[string]{Value: cur, Label: i18n.Tf("settings.translator.gone", strings.TrimPrefix(cur, "plugin/"))})
	}
	return opts
}
