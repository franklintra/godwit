package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/plugins"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// extView is the Skill, 插件 and MCP pages. Writes chain per kind ("skills",
// "plugins", "mcp"); a result for a form replaced since leaves the new form
// alone.
type extView struct {
	a               *App
	list            latest // the plugins and MCP servers; only the newest read applies
	skillsRead      latest // a skill write drops it: an old read cannot replace a toggle
	skills          []core.SkillInfo
	plugins         []core.PluginInfo
	servers         []core.MCPServer
	plugin          string                 // the installed plugin open; "" none
	cfgs            map[string]*pluginForm // each plugin's settings form, read once; absent while it loads
	cfgBusy         map[string]bool        // a form read is in flight
	mcp             int64                  // the server shown
	mform           *mcpForm               // the add or edit form; nil when closed
	later           map[string]bool        // pending plugins collapsed with 暂不启用, this session only
	confirm         string                 // the open confirmation: "plugin", "mcp", "login"; "" none
	reg             core.RegistryView      // the plugin directory
	onDirectory     bool                   // the plugin directory's subpage shows
	detail          string                 // the directory entry whose install dialog shows; "" none
	detailOpen      bool                   // that dialog shows
	readmes         map[string]*pluginReadme
	open            bool   // the confirmation shows
	installing      string // ":folder" for a local install, otherwise the registry plugin name; "" when idle
	installProgress core.PluginInstallProgress
	logins          map[string]core.PluginLogin // what each sign-in plugin answered
	loginFlow       string                      // the plugin signing in; "" none
	loginCancel     context.CancelFunc          // gives up on that sign-in
	loginPage       string                      // the page awaiting the user's yes; "" none
	loginPageOpen   bool                        // its dialog shows
	loginAnswer     chan bool                   // receives that yes or no
}

// extChange: the event changes what the page lists.
func extChange(ev events.Event) bool {
	return ev.Type == events.PluginsChanged || ev.Type == events.MCPChanged
}

func (e *extView) loadSkills() {
	if len(e.a.writes.chains["skills"]) > 0 {
		e.skillsRead.Stop()
		return // 等待队列中所有开关写回完成，再读取最终状态。
	}
	var skills []core.SkillInfo
	e.skillsRead.Run(e.a, func(ctx context.Context) (err error) {
		skills, err = e.a.svc.ListSkills(ctx)
		return err
	}, e.a.here(func(err error) {
		if err != nil {
			e.a.toastErr(err)
			return
		}
		e.skills = skills
	}))
}

func (e *extView) load() {
	e.loadSkills()
	a := e.a
	var pl []core.PluginInfo
	var ms []core.MCPServer
	var rv core.RegistryView
	e.list.Run(a, func(ctx context.Context) (err error) {
		if rv, err = a.svc.ListPluginRegistry(ctx); err != nil { // a cache that fails its signature: say so, list nothing
			rv, err = core.RegistryView{On: true, Stale: err.Error()}, nil
		}
		if pl, err = a.svc.ListPlugins(ctx); err != nil {
			return err
		}
		ms, err = a.svc.ListMCPServers(ctx)
		return err
	}, a.here(func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		e.plugins, e.servers, e.reg = pl, ms, rv
		e.loadLogins()
		for _, p := range pl {
			if !p.Builtin { // no config, nothing installed
				e.loadCfg(p.Name)
			}
		}
		for n := range e.cfgs { // uninstalled
			if !slices.ContainsFunc(pl, func(p core.PluginInfo) bool { return p.Name == n }) {
				delete(e.cfgs, n)
			}
		}
		if _, ok := e.pluginInfo(); !ok {
			e.plugin = ""
		}
		if _, ok := e.server(); !ok && e.mcp >= 0 && len(ms) > 0 { // -1: the user closed them all
			e.mcp = ms[0].ID
		}
	}))
}

// signsIn reports whether p offers a sign-in now.
func signsIn(p core.PluginInfo) bool {
	return p.Enabled && !p.NeedsGrant && slices.Contains(p.Capabilities, "login")
}

// loadLogins asks each sign-in plugin apart from the list: its process may
// have to start. One that cannot answer offers nothing, and shows its error.
// The next read of the list drops the answers.
func (e *extView) loadLogins() {
	a := e.a
	for _, p := range e.plugins {
		if !signsIn(p) {
			continue
		}
		name := p.Name
		var st core.PluginLogin
		e.list.Also(a, func(ctx context.Context) (err error) {
			st, err = a.svc.PluginLoginStatus(ctx, name)
			return err
		}, func(err error) {
			if err != nil {
				delete(e.logins, name)
				return
			}
			if e.logins == nil {
				e.logins = map[string]core.PluginLogin{}
			}
			e.logins[name] = st
		})
	}
}

// startLogin runs a sign-in to its end: a page opened once, then polling,
// until it ends or the user gives up.
func (e *extView) startLogin(name string) {
	a := e.a
	ctx, cancel := context.WithTimeout(a.ctx, auth.FlowTimeout)
	e.loginFlow, e.loginCancel = name, cancel
	a.do(func(context.Context) error {
		flow, err := a.svc.BeginPluginLogin(ctx, name)
		if err != nil {
			return err
		}
		finished, page := false, ""
		answer := make(chan bool, 1)
		defer func() {
			if !finished { // the plugin would otherwise go on waiting for the browser
				a.svc.CancelPluginLogin(context.WithoutCancel(ctx), name, flow)
			}
		}()
		for {
			st, err := a.svc.PollPluginLogin(ctx, name, flow)
			if err != nil {
				return err
			}
			switch st.State {
			case "open":
				if page == "" { // the page the user agrees to is the one that opens
					page = st.URL
					a.onUI(func() { e.loginPage, e.loginPageOpen, e.loginAnswer = page, true, answer })
				}
			case "done":
				finished = true
				return nil
			case "failed":
				finished = true
				return errors.New(st.Message)
			}
			// Polling goes on while the user reads: it keeps the plugin from
			// going idle. On the app's clock, as its other waits are.
			tick := make(chan struct{}, 1)
			stop := a.clock.AfterFunc(time.Second, func() { tick <- struct{}{} })
			select {
			case <-ctx.Done():
				stop()
				return ctx.Err()
			case yes := <-answer:
				stop()
				if !yes {
					return context.Canceled
				}
				if err := a.plat.OpenURL(page); err != nil {
					return err
				}
			case <-tick:
			}
		}
	}, func(err error) {
		cancel()
		e.loginFlow, e.loginCancel, e.loginPage, e.loginPageOpen, e.loginAnswer = "", nil, "", false, nil
		if !errors.Is(err, context.Canceled) {
			a.toastErr(err)
		}
		e.load()
	})
}

// refreshRegistry fetches the plugin directory in the background and lists
// again; a failure shows as the directory's stale note, not a toast.
func (e *extView) refreshRegistry() {
	a := e.a
	a.do(func(ctx context.Context) error {
		a.svc.RefreshPluginRegistry(ctx) // ErrRegistryOff at once when there is none
		return nil
	}, func(error) { e.load() })
}

func (e *extView) pluginInfo() (core.PluginInfo, bool) {
	i := slices.IndexFunc(e.plugins, func(p core.PluginInfo) bool { return p.Name == e.plugin })
	if i < 0 {
		return core.PluginInfo{}, false
	}
	return e.plugins[i], true
}

func (e *extView) server() (core.MCPServer, bool) {
	i := slices.IndexFunc(e.servers, func(s core.MCPServer) bool { return s.ID == e.mcp })
	if i < 0 {
		return core.MCPServer{}, false
	}
	return e.servers[i], true
}

// write chains fn on key, then shows its error and reads the lists again.
func (e *extView) write(key string, fn func(ctx context.Context) error, done func(err error)) {
	a := e.a
	if key == "skills" {
		e.skillsRead.Stop()
	}
	a.writes.Chain(key, fn, func(err error) {
		a.toastErr(err)
		if done != nil {
			done(err)
		}
		if key == "skills" {
			if len(a.writes.chains[key]) == 1 {
				a.onUI(e.loadSkills) // Chain 在当前回调之后才移除已完成的写入。
			}
		} else {
			e.load()
		}
	})
}

// skillsPage is the Skill page.
func (e *extView) skillsPage() {
	pageHeading(pageName("skills"), i18n.T("settings.skills.sub"))
	e.skillsView()
	e.confirmView()
	e.loginPageView()
}

// pluginsPage is the 插件 page, or its subpage, the plugin directory.
func (e *extView) pluginsPage() {
	if e.onDirectory && e.reg.On {
		e.directoryView()
		return
	}
	pageHeading(pageName("plugins"), i18n.T("settings.plugins.sub"))
	e.pluginsView()
	e.confirmView()
	e.loginPageView()
}

// --- skills

var skillTargets = []string{"message", "thread", "selection", "draft"}

// skillsView is the skills in sections: those a gateway manages (one section
// per gateway), the ones the user wrote, then the built-in ones.
func (e *extView) skillsView() {
	t := theme.Of()
	row := func(i int) func() {
		s := e.skills[i]
		return func() {
			desc := s.Description
			if s.Error != "" {
				desc = i18n.Tf("settings.ext.skill.error", s.Error)
			} else if desc == "" {
				desc = skillOn(s)
			}
			iconRow(func() {
				ui.Icon(icons.Get(s.Icon)).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Foreground))
			}, s.Label(), desc, func() {
				on := s.Enabled
				kit.Switch(live.Sig(&on)).Label(i18n.Tf("settings.ext.skill.enable", s.Label())).OnChange(func() {
					live.Sync()
					defer live.Bump()
					on = !s.Enabled // the switch may have written an older frame's copy
					e.skills[i].Enabled = on
					name := s.Name
					e.write("skills", func(ctx context.Context) error { return e.a.svc.SetSkillEnabled(ctx, name, on) }, nil)
				})
			})
		}
	}
	var titles []string
	groups := map[string][]func(){}
	for i, s := range e.skills {
		title := i18n.T("settings.ext.sec.skills")
		switch {
		case s.ManagedBy != "":
			title = i18n.Tf("settings.managed_by", s.ManagedBy)
		case s.Builtin:
			title = i18n.T("settings.ext.builtin")
		}
		if groups[title] == nil {
			titles = append(titles, title)
		}
		groups[title] = append(groups[title], row(i))
	}
	builtin := i18n.T("settings.ext.builtin")
	if i := slices.Index(titles, builtin); i >= 0 { // built-in last
		titles = append(slices.Delete(titles, i, i+1), builtin)
	}
	for _, title := range titles {
		settingsSection(title, "", groups[title]...)
	}
}

func skillOn(s core.SkillInfo) string {
	var on []string
	for _, k := range skillTargets {
		if slices.Contains(s.On, k) {
			on = append(on, i18n.T("settings.ext.skill.on."+k))
		}
	}
	if len(on) == 0 {
		return i18n.T("settings.ext.skill.wit_only")
	}
	return i18n.Tf("settings.ext.skill.on", strings.Join(on, i18n.T("mail.list_sep")))
}

// --- plugins

// install asks for a plugin folder off the UI thread, then installs it.
func (e *extView) install() {
	if e.installing != "" {
		return
	}
	a, plat := e.a, e.a.plat
	e.installing = ":folder"
	e.installProgress = core.PluginInstallProgress{}
	var dir string
	a.do(func(context.Context) (err error) {
		dir, err = plat.OpenDirectory()
		return err
	}, func(err error) {
		if err != nil || dir == "" {
			e.installing = ""
			a.toastErr(err)
			return
		}
		var info core.PluginInfo
		e.write("plugins", func(ctx context.Context) (err error) {
			info, err = a.svc.InstallPlugin(ctx, dir)
			return err
		}, func(err error) {
			e.installing = ""
			if err == nil {
				e.plugin = info.Name
			}
		})
	})
}

// permissionList names everything a script plugin may do, then what it may not.
func permissionList(pm plugins.Permissions, capabilities []string) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	ui.Column().Style(style.Gap(th.Space(1.5))).Children(func() {
		perm := func(tag, text string, muted bool) {
			r := ui.Row().Style(style.Gap(th.Space(2.5)), style.Align(style.Center))
			if muted {
				r.Style(style.TextColor(t.Muted))
			}
			r.Children(func() {
				kit.BadgeWith(tag, kit.BadgeOpts{Mono: true}).Style(style.NoShrink(true))
				kit.Text(text, t.Text.Sm).Style(style.Shrink(1))
			})
		}
		if slices.Contains(pm.Mail, "read") {
			perm("mail:read", i18n.T("settings.ext.perm.mail_read"), false)
		}
		if slices.Contains(pm.Mail, "write") {
			perm("mail:write", i18n.T("settings.ext.perm.mail_write"), false)
		}
		if len(pm.Net) > 0 {
			perm("net", i18n.Tf("settings.ext.perm.net", strings.Join(pm.Net, i18n.T("mail.list_sep"))), false)
		}
		if slices.Contains(capabilities, "translate") { // it gets the mail the user translates, and may send it to its hosts unasked
			perm("translate", i18n.T("settings.ext.perm.translate"), false)
		}
		if pm.LLM {
			perm("llm", i18n.T("settings.ext.perm.llm"), false)
		}
		if len(pm.Mail) == 0 && len(pm.Net) == 0 && !pm.LLM {
			ui.Text(i18n.T("settings.ext.perm.none")).Style(style.TextColor(t.Muted))
		}
		perm(i18n.T("settings.ext.excluded"), pluginExcluded(pm), true)
	})
}

// pluginExcluded is the 不包含 line: what the plugin did not ask for. Sending
// is always named: no plugin can send.
func pluginExcluded(pm plugins.Permissions) string {
	var no []string
	if !slices.Contains(pm.Mail, "read") {
		no = append(no, i18n.T("settings.ext.excl.read"))
	}
	if !slices.Contains(pm.Mail, "write") {
		no = append(no, i18n.T("settings.ext.excl.write"))
	}
	if len(pm.Net) == 0 {
		no = append(no, i18n.T("settings.ext.excl.net"))
	}
	if !pm.LLM {
		no = append(no, i18n.T("settings.ext.excl.llm"))
	}
	no = append(no, i18n.T("settings.ext.excl.send"))
	return strings.Join(no, i18n.T("mail.list_sep"))
}

// pluginsView: 已安装, a settings row per plugin (name, description, switch); a
// plugin awaiting consent opens to its permissions, config and 允许并启用,
// an installed one to its permissions, config and uninstall on a click. Then
// 添加插件: the plugin directory's subpage and a folder.
func (e *extView) pluginsView() {
	t := theme.Of()
	rows := make([]func(), len(e.plugins))
	for i, p := range e.plugins {
		rows[i] = func() {
			e.pluginRow(p)
		}
	}
	if len(rows) > 0 {
		settingsSection(i18n.T("settings.ext.sec.installed"), "", rows...)
	} else {
		ui.Text(i18n.T("settings.ext.plugins.empty")).Style(style.TextColor(t.Muted))
	}
	var add []func()
	if e.reg.On {
		add = append(add, func() {
			kit.Pressable(kit.PressableOpts{Bare: true, OnClick: func() { defer live.Bump(); e.onDirectory = true }}).Label(i18n.T("settings.ext.browse")).Style(style.Width(style.Fill)).Children(func() {
				iconRow(func() {
					ui.Icon(icons.Get("globe")).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Foreground))
				}, i18n.T("settings.ext.browse"), i18n.T("settings.ext.browse.hint"), func() {
					ui.Icon(icons.Get("chevron-right")).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Muted))
				})
			})
		})
	}
	add = append(add, func() {
		iconRow(func() {
			ui.Icon(icons.Get("folder")).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Foreground))
		}, i18n.T("settings.ext.install"), i18n.T("settings.ext.install.hint"), func() {
			if e.installing == ":folder" {
				e.installProgressView()
				return
			}
			kit.Button(i18n.T("settings.ext.install.choose"), kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Outline, Disabled: e.installing != ""}).OnClick(live.H(e.install))
		})
	})
	settingsSection(i18n.T("settings.ext.sec.add"), i18n.T("settings.ext.no_send"), add...)
}

// entry is the directory's entry for an installed plugin.
func (e *extView) entry(name string) (core.RegistryEntry, bool) {
	i := slices.IndexFunc(e.reg.Entries, func(r core.RegistryEntry) bool { return r.Name == name })
	if i < 0 {
		return core.RegistryEntry{}, false
	}
	return e.reg.Entries[i], true
}

func (e *extView) pluginRow(p core.PluginInfo) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	name, title := p.Name, p.Name
	open := p.Name == e.plugin && !p.Builtin // a built-in one has nothing to open: no permissions, config or uninstall
	if p.NeedsGrant {
		open = !e.later[name]
	}
	if p.Builtin {
		title = p.Title.For(i18n.Language())
	}
	ui.Column().Style(style.Width(style.Fill)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(3)), style.Padding(th.Space(2), th.Space(4)), style.MinHeight(th.Space(12)), style.Align(style.Center)).Children(func() {
			kit.Pressable(kit.PressableOpts{Bare: true, OnClick: func() {
				defer live.Bump()
				switch {
				case p.NeedsGrant:
					if e.later == nil {
						e.later = map[string]bool{}
					}
					e.later[name] = open
				case open:
					e.plugin = ""
				default:
					e.plugin = name
				}
			}}).Label(title).Expanded(open).Style(style.Grow(1)).Style(style.Shrink(1)).Style(style.Gap(th.Space(3))).Style(style.Align(style.Center)).Children(func() {
				icon := "puzzle"
				if en, ok := e.entry(name); ok {
					icon = entryIcon(en)
				}
				kit.Tile(th.Space(8), th.Space(8), kit.ToneTint).Children(func() {
					ui.Icon(icons.Get(icon)).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Foreground))
				})
				ui.Column().Style(style.Gap(th.Space(0.5)), style.Shrink(1)).Children(func() {
					kit.Text(title, t.Text.Sm).Style(style.FontWeight(500))
					var parts []string // what the plugin is, then what it does
					if p.Builtin {
						parts = append(parts, i18n.T("settings.ext.builtin"))
					}
					if p.Native {
						parts = append(parts, i18n.T("settings.ext.native"))
					}
					if p.NeedsGrant && p.Version != "" {
						parts = append(parts, p.Version)
					}
					if d := p.Description.For(i18n.Language()); d != "" {
						parts = append(parts, d)
					}
					if d := strings.Join(parts, " · "); d != "" { // untrusted length: one line, all of it in the tooltip
						kit.Tooltip(kit.Text(d, t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.SingleLine(true)).Style(style.Shrink(1)), d)
					}
				})
			})
			chevron := func() { // a built-in one has nothing to open: its place stays, as the switches line up
				ui.Row().Style(style.Width(th.Space(6)), style.Height(th.Space(6))).Style(style.NoShrink(true), style.Justify(style.Center), style.Align(style.Center)).Children(func() {
					if !p.Builtin {
						chev := ui.Icon(icons.Get("chevron-down")).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Muted))
						if open {
							chev.Style(style.Rotate(180))
						}
					}
				})
			}
			if p.NeedsGrant {
				statusLine(line{i18n.T("settings.ext.status.pending"), lookUntested})
				chevron()
				return
			}
			if e.installing == name {
				e.installProgressView()
				return
			}
			if en, ok := e.entry(name); ok && en.Update {
				e.updateButton(en)
			}
			if st, ok := e.logins[name]; signsIn(p) && ok && !st.SignedIn {
				if e.loginFlow == name {
					kit.Button(i18n.T("settings.ext.login.cancel"), kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Outline}).OnClick(func() { defer live.Bump(); e.loginCancel() })
				} else {
					kit.Button(i18n.T("settings.ext.login"), kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Outline, Disabled: e.loginFlow != ""}).
						OnClick(func() { defer live.Bump(); e.plugin, e.confirm, e.open = name, "login", true })
				}
			}
			on := p.Enabled
			kit.Switch(live.Sig(&on)).Label(i18n.Tf("settings.ext.skill.enable", title)).OnChange(func() {
				live.Sync()
				defer live.Bump()
				e.setPluginEnabled(name, !p.Enabled)
			})
			chevron()
		})
		if open {
			e.pluginBody(p)
		}
	})
}

func (e *extView) pluginBody(p core.PluginInfo) {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	f := e.cfgs[p.Name]
	ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(3))).Style(style.Padding(th.Space(1), th.Space(4), th.Space(4))).Children(func() {
		ui.Box().Style(style.Width(th.Space(8)), style.NoShrink(true)) // under the row's icon: the details start at its text
		ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(4))).Children(func() { e.pluginDetails(p, f) })
	})
}

func (e *extView) pluginDetails(p core.PluginInfo, f *pluginForm) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	name := p.Name
	if p.Error != "" {
		kit.Alert(kit.ToneDanger, p.Error, nil)
	} else if p.DisabledReason == "trust_revoked" && !p.Enabled {
		kit.Alert(kit.ToneWarning, i18n.T("settings.ext.revoked"), nil)
	} else if p.DisabledReason != "" && !p.Enabled {
		kit.Alert(kit.ToneWarning, p.DisabledReason, nil)
	}
	if en, ok := e.entry(name); ok && en.DataFlow != "" {
		dataFlowCard(en)
	}
	if p.Native {
		nativeCard(p)
	} else {
		ui.Column().Style(style.Width(style.Fill), style.Gap(th.Space(2))).Children(func() {
			kit.Text(i18n.T("settings.ext.perms"), t.Text.Sm)
			if p.Trust == "listed" {
				kit.Text(i18n.T("settings.ext.native.trust.listed"), t.Text.Xs).Style(style.TextColor(t.Muted))
			}
			permissionList(p.Permissions, p.Capabilities)
		})
	}
	if st, ok := e.logins[name]; signsIn(p) && ok && st.SignedIn {
		ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
			label := i18n.Tf("settings.ext.signed_in", st.Account)
			kit.Text(label, t.Text.Sm).Style(style.Grow(1)).Style(style.Shrink(1))
			kit.Button(i18n.T("settings.ext.logout"), kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Outline}).OnClick(func() {
				defer live.Bump()
				e.write("plugins", func(ctx context.Context) error { return e.a.svc.PluginLogout(ctx, name) }, nil)
			})
		})
	}
	if f != nil && len(p.Config) > 0 {
		kit.Separator(false)
		e.configView(f, p.Config, !p.NeedsGrant)
	}
	ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(2)), style.Justify(style.End)).Children(func() {
		if !p.NeedsGrant {
			kit.Button(i18n.T("settings.ext.uninstall"), kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Ghost, Tone: kit.ToneDanger}).
				OnClick(func() { defer live.Bump(); e.plugin, e.confirm, e.open = name, "plugin", true })
			return
		}
		kit.Button(i18n.T("settings.ext.not_now"), kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Outline}).OnClick(func() {
			defer live.Bump()
			if e.later == nil {
				e.later = map[string]bool{}
			}
			e.later[name] = true
		})
		allow, opts := i18n.T("settings.ext.allow"), kit.ButtonOpts{Size: kit.SizeSm, Disabled: f != nil && f.busy}
		if p.Native && p.Trust != "listed" { // consent to the risk of an unreviewed file
			allow, opts.Variant, opts.Tone = i18n.T("settings.ext.native.allow"), kit.Ghost, kit.ToneDanger
		}
		kit.Button(allow, opts).OnClick(func() { defer live.Bump(); e.allow(name, f, p.Config) })
	})
}

// nativeCard stands in for the permissions card of a native plugin: no
// permission binds native code, so it states the risk, how the current
// file came to be allowed, and which file that is.
func nativeCard(p core.PluginInfo) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	trust := i18n.T("settings.ext.native.trust.unlisted")
	switch p.Trust {
	case "user":
		trust = i18n.T("settings.ext.native.trust.user")
	case "listed":
		trust = ""
		if p.Error == "" {
			trust = i18n.T("settings.ext.native.trust.listed")
		}
	}
	h := p.LibraryHash
	if len(h) > 12 {
		h = h[:8] + "…" + h[len(h)-4:]
	}
	kit.Block(ui.Column(), kit.ToneRaised).Style(style.Width(style.Fill)).Style(style.Gap(th.Space(2))).Style(style.Padding(th.Space(3), th.Space(4))).Children(func() {
		title, body := i18n.T("settings.ext.native.risk.title"), i18n.T("settings.ext.native.risk.body")
		if p.Trust == "listed" && p.Error == "" {
			title, body, trust = trust, i18n.T("settings.ext.native.reviewed.body"), ""
		}
		kit.Text(title, t.Text.Sm).Style(style.FontWeight(500))
		for _, s := range []string{body, trust} {
			if s != "" {
				kit.Text(s, t.Text.Sm)
			}
		}
		kit.Text(i18n.Tf("settings.ext.native.file", plugins.LibraryName(), h), t.Text.Xs).Style(style.Font(theme.Mono)).Style(style.TextColor(t.Muted))
	})
}

// allow saves what the pending plugin's form holds, grants its permissions
// and enables it, as one chained write (not one transaction: a failure keeps
// the steps before it); a config error stays on its field.
func (e *extView) allow(name string, f *pluginForm, fields []plugins.ConfigField) {
	a := e.a
	var vals map[string]json.RawMessage
	if f != nil {
		if f.busy {
			return
		}
		vals = f.values(fields)
		f.busy, f.err = true, ""
		for _, v := range f.vals {
			v.err = ""
		}
	}
	a.writes.Chain("plugins", func(ctx context.Context) error {
		if len(vals) > 0 {
			if err := a.svc.SetPluginConfig(ctx, name, vals); err != nil {
				return err
			}
		}
		if err := a.svc.GrantPermission(ctx, name); err != nil {
			return err
		}
		return a.svc.SetPluginEnabled(ctx, name, true)
	}, func(err error) {
		if f != nil {
			f.busy = false
		}
		switch {
		case err == nil:
			delete(e.cfgs, name) // read again: the saved values
		case f != nil && e.cfgs[name] == f:
			f.fieldError(err, fields)
		default:
			a.toastErr(err)
		}
		e.load()
	})
}

func (e *extView) setPluginEnabled(name string, on bool) {
	if i := slices.IndexFunc(e.plugins, func(p core.PluginInfo) bool { return p.Name == name }); i >= 0 {
		e.plugins[i].Enabled = on
	}
	e.write("plugins", func(ctx context.Context) error { return e.a.svc.SetPluginEnabled(ctx, name, on) }, nil)
}

// loadCfg reads a plugin's settings form once; a form already read or being read stays.
func (e *extView) loadCfg(name string) {
	a := e.a
	if e.cfgs[name] != nil || e.cfgBusy[name] {
		return
	}
	if e.cfgBusy == nil {
		e.cfgBusy = map[string]bool{}
	}
	e.cfgBusy[name] = true
	var vals []core.ConfigValue
	a.query(func(ctx context.Context) (err error) {
		vals, err = a.svc.GetPluginConfig(ctx, name)
		return err
	}, func(err error) {
		delete(e.cfgBusy, name)
		if err != nil {
			a.toastErr(err)
			return
		}
		if e.cfgs == nil {
			e.cfgs = map[string]*pluginForm{}
		}
		if e.cfgs[name] == nil {
			e.cfgs[name] = newPluginForm(name, vals)
		}
	})
}

// --- MCP

// mcpForm adds (id 0) or edits a server. Environment variables and headers
// are lines of KEY=VALUE; editing shows the keys only, and an empty value
// keeps the stored one.
type mcpForm struct {
	id                       int64
	title                    string
	name, transport, command string
	args, env, url, headers  string
	busy                     bool
	err                      string
}

func keyLines(keys []string) string {
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// lines are s's lines verbatim, without the blank ones.
func lines(s string) []string {
	var out []string
	for l := range strings.Lines(s) {
		if l = strings.TrimRight(l, "\r\n"); strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// keyValues reads KEY=VALUE lines; values stay verbatim.
func keyValues(s string) map[string]string {
	m := map[string]string{}
	for _, l := range lines(s) {
		k, v, _ := strings.Cut(l, "=")
		m[strings.TrimSpace(k)] = v
	}
	return m
}

func (f *mcpForm) input() core.MCPServerInput {
	in := core.MCPServerInput{Name: strings.TrimSpace(f.name), Transport: f.transport}
	if f.transport == "http" {
		in.URL, in.Headers = strings.TrimSpace(f.url), keyValues(f.headers)
	} else {
		in.Command, in.Args, in.Env = strings.TrimSpace(f.command), lines(f.args), keyValues(f.env)
	}
	return in
}

// fields are what the user edits.
func (f *mcpForm) fields() [7]string {
	return [...]string{f.name, f.transport, f.command, f.args, f.env, f.url, f.headers}
}

func (e *extView) editServer(s core.MCPServer) {
	e.mform = &mcpForm{id: s.ID, title: s.Name, name: s.Name, transport: s.Transport, command: s.Command,
		args: strings.Join(s.Args, "\n"), env: keyLines(s.EnvKeys), url: s.URL, headers: keyLines(s.HeaderKeys)}
}

func (e *extView) saveServer(f *mcpForm) {
	a, in, id := e.a, f.input(), f.id
	f.busy, f.err = true, ""
	snap := f.fields()
	var saved core.MCPServer
	a.writes.Chain("mcp", func(ctx context.Context) (err error) {
		if id == 0 {
			saved, err = a.svc.AddMCPServer(ctx, in)
		} else {
			saved, err = a.svc.UpdateMCPServer(ctx, id, in)
		}
		return err
	}, func(err error) {
		f.busy = false
		switch {
		case e.mform != f:
			a.toastErr(err)
		case err != nil:
			f.err = humanize(err)
		case f.fields() != snap: // edited while it saved: the form stays, now for the saved server
			f.id, f.title, e.mcp = saved.ID, saved.Name, saved.ID
		default:
			e.mform, e.mcp = nil, saved.ID
		}
		e.load()
	})
}

func mcpStatus(s core.MCPServer) (string, bool) {
	switch {
	case !s.Granted:
		return i18n.T("settings.ext.status.needs_grant"), true
	case s.Error != "":
		return i18n.T("settings.ext.status.error"), true
	case s.Enabled:
		return i18n.T("settings.ext.status.enabled"), false
	}
	return i18n.T("settings.ext.status.disabled"), false
}

func (e *extView) mcpView() {
	t := theme.Of()
	if len(e.servers) == 0 && e.mform == nil {
		ui.Text(i18n.T("settings.ext.mcp.empty")).Style(style.TextColor(t.Muted))
	}
	for _, s := range e.servers {
		open := s.ID == e.mcp && e.mform == nil
		rows := []func(){func() { e.serverHead(s, open) }}
		if open {
			rows = append(rows, e.serverRows(s)...)
		}
		settingsSection("", "", rows...)
	}
	if f := e.mform; f != nil {
		e.mcpFormView(f)
	}
}

func (e *extView) mcpFormView(f *mcpForm) {
	c := ui.Current()
	th := ui.Untrack(c.Theme)
	title := i18n.T("settings.ext.mcp.add")
	if f.id != 0 {
		title = i18n.Tf("settings.ext.mcp.edit.title", f.title)
	}
	settingsSection(title, "", func() {
		settingBlock(func() {
			ui.Field(i18n.T("settings.ext.mcp.name"), func() { kit.Input(live.Sig(&f.name), kit.InputOpts{}) })
			ui.Field(i18n.T("settings.ext.mcp.transport"), func() {
				ui.Row().Style(style.Gap(th.Space(4))).Children(func() {
					kit.Radio(live.SigChoice(&f.transport), "stdio", "stdio")
					kit.Radio(live.SigChoice(&f.transport), "http", "http")
				})
			})
			kv := func(label string, s *string) {
				ui.Field(label, func() { kit.TextArea(live.Sig(s), kit.InputOpts{Mono: true}).Style(style.Height(th.Space(20))) }).
					Description(i18n.T("settings.ext.mcp.kv.help"))
			}
			if f.transport == "http" {
				ui.Field(i18n.T("settings.ext.mcp.url"), func() { kit.Input(live.Sig(&f.url), kit.InputOpts{Mono: true}) })
				kv(i18n.T("settings.ext.mcp.headers"), &f.headers)
			} else {
				ui.Field(i18n.T("settings.ext.mcp.command"), func() { kit.Input(live.Sig(&f.command), kit.InputOpts{Mono: true}) })
				ui.Field(i18n.T("settings.ext.mcp.args"), func() { kit.TextArea(live.Sig(&f.args), kit.InputOpts{Mono: true}).Style(style.Height(th.Space(20))) }).
					Description(i18n.T("settings.ext.mcp.args.help"))
				kv(i18n.T("settings.ext.mcp.env"), &f.env)
			}
			if f.err != "" {
				kit.Alert(kit.ToneDanger, f.err, nil)
			}
			ui.Row().Style(style.Gap(th.Space(2))).Children(func() {
				kit.Button(i18n.T("common.save"), kit.ButtonOpts{Disabled: f.busy}).OnClick(func() { defer live.Bump(); e.saveServer(f) })
				kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { defer live.Bump(); e.mform = nil })
			})
		})
	})
}

// mcpTarget is what s reaches: its URL's host, or the command it starts
// with its arguments.
func mcpTarget(s core.MCPServer) string {
	if s.URL != "" {
		if u, err := url.Parse(s.URL); err == nil && u.Host != "" {
			return u.Host
		}
		return s.URL
	}
	return strings.Join(append([]string{s.Command}, s.Args...), " ")
}

// serverHead is an MCP server's first row: its name and what it runs, the
// switch that turns it on (or the grant that must come first), and a chevron
// that opens or closes its tools.
func (e *extView) serverHead(s core.MCPServer, open bool) {
	c := ui.Current()
	a, t, th := e.a, theme.Of(), ui.Untrack(c.Theme)
	id := s.ID
	st, _ := mcpStatus(s)
	// What it connects to or runs stays in view, before the grant above all.
	desc := s.Transport + " · " + mcpTarget(s) + " · " + i18n.Plural("settings.ext.mcp.tools", len(s.Tools))
	if !s.Granted {
		desc = s.Transport + " · " + mcpTarget(s) + " · " + i18n.T("settings.ext.mcp.grant.help")
	}
	if s.Error != "" {
		desc += " · " + st + " · " + s.Error
	}
	if s.ManagedBy != "" {
		desc += " · " + i18n.Tf("settings.managed_by", s.ManagedBy)
	}
	ui.Row().Style(style.Width(style.Fill), style.Gap(th.Space(3)), style.Padding(th.Space(2), th.Space(4)), style.MinHeight(th.Space(12)), style.Align(style.Center)).Children(func() {
		kit.Pressable(kit.PressableOpts{Bare: true, OnClick: func() {
			defer live.Bump()
			e.mform = nil
			if e.mcp = id; open {
				e.mcp = -1
			}
		}}).Label(s.Name).Expanded(open).Style(style.Grow(1)).Style(style.Shrink(1)).Style(style.Gap(th.Space(3))).Style(style.Align(style.Center)).Children(func() {
			iconLabel(func() {
				ui.Icon(icons.Get("cpu")).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Foreground))
			}, s.Name, desc)
		})
		switch {
		case !s.Granted:
			kit.Button(i18n.T("settings.ext.grant"), kit.ButtonOpts{Size: kit.SizeSm}).OnClick(func() {
				defer live.Bump()
				e.write("mcp", func(ctx context.Context) error {
					if err := a.svc.GrantMCPServer(ctx, id); err != nil {
						return err
					}
					return a.svc.SetMCPServerEnabled(ctx, id, true)
				}, nil)
			})
		default:
			on := s.Enabled
			kit.Switch(live.Sig(&on)).Label(i18n.T("settings.ext.mcp.enable")).OnChange(func() {
				live.Sync()
				defer live.Bump()
				on = !s.Enabled
				e.write("mcp", func(ctx context.Context) error { return a.svc.SetMCPServerEnabled(ctx, id, on) }, nil)
			})
		}
		chev := ui.Icon(icons.Get("chevron-down")).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Muted), style.NoShrink(true))
		if open {
			chev.Style(style.Rotate(180))
		}
	})
}

// serverRows are an open MCP server's rows after its first: the tools it
// gives Wit, each with its trust switch, and its edit and removal.
func (e *extView) serverRows(s core.MCPServer) []func() {
	c := ui.Current()
	a := e.a
	th := ui.Untrack(c.Theme)
	id := s.ID
	rows := []func(){func() {
		settingRow(i18n.T("settings.ext.mcp.tools.title"), i18n.T("settings.ext.mcp.trust.help"), func() ui.Element {
			rowButton(i18n.T("settings.ext.mcp.refresh"), kit.Outline, !s.Granted).
				OnClick(func() {
					defer live.Bump()
					e.write("mcp", func(ctx context.Context) error { return a.svc.RefreshMCPTools(ctx, id) }, nil)
				})
			return ui.Element{}
		})
	}}
	if len(s.Tools) == 0 {
		rows = append(rows, func() {
			settingBlock(func() {
				ui.Text(i18n.T("settings.ext.mcp.no_tools")).Style(style.TextColor(theme.Of().Muted))
			})
		})
	}
	for _, tool := range s.Tools {
		rows = append(rows, func() {
			desc := tool.Description
			if tool.ReadOnlyHint {
				desc = strings.TrimSuffix(i18n.T("settings.ext.mcp.read_only")+" · "+desc, " · ")
			}
			settingRow(tool.Name, desc, func() ui.Element {
				on, name := tool.Trusted, tool.Name
				kit.Switch(live.Sig(&on)).Label(i18n.T("settings.ext.mcp.trust")).OnChange(func() {
					live.Sync()
					defer live.Bump()
					on = !tool.Trusted
					e.write("mcp", func(ctx context.Context) error { return a.svc.SetMCPToolTrusted(ctx, id, name, on) }, nil)
				})
				return ui.Element{} // the row names the tool, the switch what it does: it keeps its own name
			})
		})
	}
	if s.ManagedBy == "" { // a managed one changes in its gateway's file (ADR 0041)
		rows = append(rows, func() {
			settingBlock(func() {
				ui.Row().Style(style.Gap(th.Space(2))).Children(func() {
					rowButton(i18n.T("settings.ext.mcp.edit"), kit.Outline, false).OnClick(func() { defer live.Bump(); e.editServer(s) })
					kit.Button(i18n.T("settings.ext.mcp.remove"), kit.ButtonOpts{Size: kit.SizeSm, Variant: kit.Ghost, Tone: kit.ToneDanger}).
						OnClick(func() { defer live.Bump(); e.confirm, e.open = "mcp", true })
				})
			})
		})
	}
	return rows
}

// loginPageView asks before a sign-in's page opens, naming its host (AGENTS.md:
// egress goes through a card that names its destination). Only now is it known.
func (e *extView) loginPageView() {
	if e.loginPage == "" {
		return
	}
	answer := func(yes bool) {
		e.loginAnswer <- yes
		e.loginPage, e.loginPageOpen = "", false
	}
	if !e.loginPageOpen { // Escape or a click outside
		answer(false)
		return
	}
	host := e.loginPage
	if u, err := url.Parse(e.loginPage); err == nil {
		host = u.Host
	}
	kit.Dialog(live.Sig(&e.loginPageOpen), i18n.T("settings.ext.login.open.title"), kit.DialogOpts{Size: kit.DialogSm, Alert: true,
		Desc: i18n.Tf("settings.ext.login.open.body", host), Close: i18n.T("common.close")}, nil, func() {
		kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(func() { defer live.Bump(); answer(false) })
		kit.Button(i18n.T("settings.ext.login.open.confirm"), kit.ButtonOpts{}).OnClick(func() { defer live.Bump(); answer(true) })
	})
}

// confirmView asks before an uninstall, a removal or a sign-in.
func (e *extView) confirmView() {
	if e.confirm == "" {
		return
	}
	if !e.open { // Escape or a click outside
		e.confirm = ""
		return
	}
	a := e.a
	var title, body, label string
	var run func()
	switch e.confirm {
	case "login":
		p, ok := e.pluginInfo()
		if !ok {
			e.confirm = ""
			return
		}
		name := p.Name
		body = cmp.Or(e.logins[name].Notice.For(i18n.Language()), i18n.T("settings.ext.login.body"))
		title, label = i18n.Tf("settings.ext.login.title", name), i18n.T("settings.ext.login.confirm")
		run = func() { e.startLogin(name) }
	case "plugin":
		p, ok := e.pluginInfo()
		if !ok {
			e.confirm = ""
			return
		}
		name := p.Name
		title, body, label = i18n.Tf("settings.ext.uninstall.title", name), i18n.T("settings.ext.uninstall.body"), i18n.T("settings.ext.uninstall.confirm")
		run = func() {
			e.write("plugins", func(ctx context.Context) error { return a.svc.UninstallPlugin(ctx, name) }, func(err error) {
				if err == nil && e.plugin == name {
					e.plugin = ""
					delete(e.cfgs, name)
				}
			})
		}
	default:
		s, ok := e.server()
		if !ok {
			e.confirm = ""
			return
		}
		id := s.ID
		title, body, label = i18n.Tf("settings.ext.mcp.remove.title", s.Name), i18n.T("settings.ext.mcp.remove.body"), i18n.T("common.delete")
		run = func() { e.write("mcp", func(ctx context.Context) error { return a.svc.RemoveMCPServer(ctx, id) }, nil) }
	}
	dismiss := func() { e.confirm, e.open = "", false }
	kit.Dialog(live.Sig(&e.open), title, kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: body, Close: i18n.T("common.close")}, nil, func() {
		kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(live.H(dismiss))
		kit.Button(label, kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}).OnClick(func() { defer live.Bump(); dismiss(); run() })
	})
}

func (e *extView) installProgressView() {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	p := e.installProgress
	value, label := float64(-1), i18n.T("settings.ext.installing")
	switch p.Stage {
	case "download":
		if p.Total > 0 {
			value = float64(p.Done) / float64(p.Total)
			label = i18n.Tf("settings.ext.downloading", p.Done*100/p.Total)
		}
	case "verify":
		label = i18n.T("settings.ext.verifying")
	}
	ui.Column().Style(style.Width(th.Space(36)), style.Gap(th.Space(1))).Children(func() {
		kit.Text(label, t.Text.Xs).Style(style.TextColor(t.Muted))
		name := label
		if e.installing != ":folder" {
			name = i18n.Tf("settings.ext.registry.named", label, e.installing)
		}
		kit.Progress(float32(value), 1, name)
	})
}

func unavailable(reason string) string {
	if min, ok := strings.CutPrefix(reason, "godwit:"); ok {
		return i18n.Tf("settings.ext.registry.na.godwit", min)
	}
	if reason == "abi" || reason == "unsupported" {
		return i18n.T("settings.ext.registry.na.abi")
	}
	return i18n.T("settings.ext.registry.na.platform")
}

// installFromRegistry installs or updates a directory plugin and opens its row;
// approved, what the install dialog showed, also grants it and turns it on.
func (e *extView) installFromRegistry(name string, approved *core.RegistryEntry) {
	if e.installing != "" {
		return
	}
	e.installing = name
	e.installProgress = core.PluginInstallProgress{}
	a := e.a
	e.write("plugins", func(ctx context.Context) error {
		lastStage, lastPercent := "", int64(-1)
		info, err := a.svc.InstallPluginFromRegistryWithProgress(ctx, name, func(p core.PluginInstallProgress) {
			percent := int64(-1)
			if p.Total > 0 {
				percent = p.Done * 100 / p.Total
			}
			if p.Stage == lastStage && percent == lastPercent {
				return
			}
			lastStage, lastPercent = p.Stage, percent
			a.onUI(func() { e.installProgress = p })
		})
		// The directory may have refreshed since the dialog: what differs from
		// what the user read stays pending, for its row to ask again.
		if err != nil || approved == nil || !sameConsent(*approved, info) {
			return err
		}
		if err := a.svc.GrantPermission(ctx, name); err != nil {
			return err
		}
		return a.svc.SetPluginEnabled(ctx, name, true)
	}, func(err error) {
		e.installing = ""
		if err == nil {
			e.plugin, e.onDirectory = name, false
		}
	})
}

// sameConsent: the installed plugin is the release, kind and permissions the
// dialog showed. A native release with no permissions is no script's consent.
func sameConsent(en core.RegistryEntry, p core.PluginInfo) bool {
	return en.Native == p.Native && en.Version == p.Version && reflect.DeepEqual(en.Permissions, p.Permissions) && slices.Equal(en.Capabilities, p.Capabilities)
}
