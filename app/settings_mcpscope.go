package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/theme"
)

// AI 工具能访问的邮件 (ADR 0045): the mcp role's access scope, summed up on
// the Local API page, chosen on its own subpage ("mcpscope") and per account
// on the account pages: whole accounts, or some of their folders and labels.

// setMCPScope shows sc at once and saves it; a save still waiting is
// replaced. A failure shows and reads the stored scope back.
func (a *App) setMCPScope(sc core.MCPScope) {
	a.mcpScope = sc
	a.scopeVer++
	a.writes.Submit("mcp-scope", a.scopeVer, func(ctx context.Context) error { return a.svc.SetMCPScope(ctx, sc) },
		func(ver uint64, err error) {
			if ver != a.scopeVer {
				return
			}
			a.scopeSavedVer = ver
			if err != nil {
				a.toastErr(err)
				a.load()
			}
		})
}

// scopeState is an account's place in a scope.
type scopeState int

const (
	scopeAll   scopeState = iota // 全部邮件: every account, whole
	scopeOut                     // not in the scope
	scopeWhole                   // in it whole
	scopePart                    // in it with some folders and labels
)

// scopeOf is the account's entry in sc (whole under 全部邮件) and its state.
func scopeOf(sc core.MCPScope, id int64) (core.MCPScopeAccount, scopeState) {
	if !sc.Scoped {
		return core.MCPScopeAccount{AccountID: id, Whole: true}, scopeAll
	}
	i := slices.IndexFunc(sc.Accounts, func(e core.MCPScopeAccount) bool { return e.AccountID == id })
	switch {
	case i < 0:
		return core.MCPScopeAccount{AccountID: id}, scopeOut
	case sc.Accounts[i].Whole:
		return sc.Accounts[i], scopeWhole
	}
	return sc.Accounts[i], scopePart
}

// everyAccount is 选定的邮件 with every account whole: what 全部邮件 gives now.
func everyAccount(accs []core.Account) core.MCPScope {
	out := core.MCPScope{Scoped: true}
	for _, acc := range accs {
		out.Accounts = append(out.Accounts, core.MCPScopeAccount{AccountID: acc.ID, Whole: true})
	}
	return out
}

// scopeWith is sc with the account given whole (on) or taken out. Taken out
// under 全部邮件, the scope becomes the other accounts, whole.
func scopeWith(sc core.MCPScope, accs []core.Account, id int64, on bool) core.MCPScope {
	if !sc.Scoped {
		if on {
			return sc
		}
		sc = everyAccount(accs)
	}
	return scopeSet(sc, core.MCPScopeAccount{AccountID: id, Whole: on})
}

// scopeSet is sc, scoped, with e in place of the account's entry. A partial
// e with no folder or label takes the account out, as core stores it.
func scopeSet(sc core.MCPScope, e core.MCPScopeAccount) core.MCPScope {
	out := core.MCPScope{Scoped: true}
	out.Accounts = slices.DeleteFunc(slices.Clone(sc.Accounts), func(x core.MCPScopeAccount) bool { return x.AccountID == e.AccountID })
	if e.Whole || len(e.FolderIDs)+len(e.LabelIDs) > 0 {
		out.Accounts = append(out.Accounts, e)
	}
	return out
}

// scopePart is sc with the account given only the folders it has now, so
// what the AI tools see stays but folders created later stay out; under
// 全部邮件 the other accounts stay whole.
func (a *App) scopePart(sc core.MCPScope, id int64) core.MCPScope {
	if !sc.Scoped {
		sc = everyAccount(a.accounts)
	}
	e := core.MCPScopeAccount{AccountID: id}
	for _, f := range scopeFolders(id, a.accountFolders[id]) {
		if f.ID != 0 {
			e.FolderIDs = append(e.FolderIDs, f.ID)
		}
	}
	return scopeSet(sc, e)
}

// scopeFolders are the rows of an account's folder tree, as the sidebar
// nests them, less the rows that are no folder (the local drafts, a missing
// 已标星); a parent only named in paths stays for its children.
func scopeFolders(acc int64, fs []core.Folder) []sideFolder {
	return slices.DeleteFunc(sidebarFolders(acc, fs), func(f sideFolder) bool { return f.ID == 0 && !f.kids })
}

// subtree is rows[i] and the rows under it, which follow it.
func subtree(rows []sideFolder, i int) []sideFolder {
	end := i + 1
	for rows[i].key != "" && end < len(rows) && strings.HasPrefix(rows[end].key, rows[i].key+"\x00") {
		end++
	}
	return rows[i:end]
}

// toggled is ids with each folder of rows in (on) or out.
func toggled(ids []int64, rows []sideFolder, on bool) []int64 {
	ids = slices.DeleteFunc(slices.Clone(ids), func(id int64) bool {
		return slices.ContainsFunc(rows, func(f sideFolder) bool { return f.ID == id })
	})
	for _, f := range rows {
		if on && f.ID != 0 {
			ids = append(ids, f.ID)
		}
	}
	return ids
}

// partSummary sums a partial account up: "4 个文件夹 · 1 个标签".
func partSummary(e core.MCPScopeAccount) string {
	var parts []string
	if n := len(e.FolderIDs); n > 0 {
		parts = append(parts, i18n.Tf("settings.mcp_scope.folders", n))
	}
	if n := len(e.LabelIDs); n > 0 {
		parts = append(parts, i18n.Tf("settings.mcp_scope.labels", n))
	}
	return strings.Join(parts, " · ")
}

// scopeSummary is the Local API row's word for sc.
func scopeSummary(sc core.MCPScope) string {
	switch {
	case !sc.Scoped:
		return i18n.T("settings.mcp_scope.all")
	case len(sc.Accounts) == 0:
		return i18n.T("settings.mcp_scope.none")
	case slices.ContainsFunc(sc.Accounts, func(e core.MCPScopeAccount) bool { return !e.Whole }):
		return i18n.Tf("settings.mcp_scope.partial", len(sc.Accounts))
	}
	return i18n.Tf("settings.mcp_scope.accounts", len(sc.Accounts))
}

// scopeLink is a row into the scope's page: the Local API page's, and an
// account page's 文件夹和标签.
func (p *settingsPage) scopeLink(c *ui.Context, title, help, summary string) {
	t, th, a := theme.Of(c), c.Theme(), p.a
	b := kit.Pressable(c, kit.PressableOpts{OnClick: func() { a.navigate(Route{Page: PageSettings, Settings: "mcpscope"}) }}).
		FillWidth().MinHeight(th.Space(12)).Padding(th.Space(2), th.Space(4)).Gap(th.Space(6)).AlignItems(ui.Center).Radius(0).Label(title)
	b.Children(func() {
		ui.Column(c).Grow(1).Shrink(1).Gap(th.Space(0.5)).Children(func() {
			kit.Text(c, title, t.Text.Sm)
			kit.Text(c, help, t.Text.Xs).TextColor(t.Muted)
		})
		ui.Row(c).Gap(th.Space(1)).AlignItems(ui.Center).Children(func() {
			kit.Text(c, summary, t.Text.Sm).TextColor(t.Muted)
			ui.Icon(c, icons.Get("chevron-right")).Size(theme.Icon, theme.Icon).TextColor(t.Muted)
		})
	})
}

// scopeChoice is an account's 范围 select, named name: 整个账户, or 部分文件夹和标签
// starting from the folders it has now. Chosen under 全部邮件 (an account
// page), the scope narrows to the accounts, with scopeNarrowed's toast.
func (p *settingsPage) scopeChoice(c *ui.Context, name string, e core.MCPScopeAccount, st scopeState) ui.Element {
	a := p.a
	sel := "whole"
	if st == scopePart {
		sel = "part"
	}
	was := sel
	el := settingSelect(c, name, &sel, []kit.Option[string]{
		{Value: "whole", Label: i18n.T("settings.mcp_scope.whole")},
		{Value: "part", Label: i18n.T("settings.mcp_scope.part")},
	}).Disabled(st == scopeOut)
	switch {
	case sel == was:
	case sel == "whole":
		a.setMCPScope(scopeWith(a.mcpScope, a.accounts, e.AccountID, true))
	case st == scopeAll:
		a.setMCPScope(a.scopePart(a.mcpScope, e.AccountID))
		p.scopeNarrowed(e.AccountID, true)
	default:
		a.setMCPScope(a.scopePart(a.mcpScope, e.AccountID))
	}
	return el
}

// scopeTree is a partial account's folders, nested as in the sidebar, and
// the labels, each ticked in or out. Ticking a parent ticks the folders
// under it now, not those created later.
func (p *settingsPage) scopeTree(c *ui.Context, e core.MCPScopeAccount) {
	t, th, a := theme.Of(c), c.Theme(), p.a
	rows := scopeFolders(e.AccountID, a.accountFolders[e.AccountID])
	head := func(s string) { kit.Text(c, s, t.Text.Xs).TextColor(t.Muted).PaddingY(th.Space(1)) }
	// Under the account's address: past the row's padding, checkbox and mark, with their gaps of 3.
	ui.Column(c).FillWidth().Gap(th.Space(1)).Padding(0, th.Space(4), th.Space(3), 0).PaddingStart(th.Space(4) + theme.Control + theme.MarkSm + th.Space(6)).Children(func() {
		if len(rows) > 0 {
			head(i18n.T("settings.mcp_scope.folder_list"))
		}
		for i, f := range rows {
			sub := subtree(rows, i)
			on := f.ID != 0 && slices.Contains(e.FolderIDs, f.ID)
			if f.ID == 0 { // a parent only named in paths: ticked while every folder under it is
				on = !slices.ContainsFunc(sub[1:], func(s sideFolder) bool { return s.ID != 0 && !slices.Contains(e.FolderIDs, s.ID) })
			}
			was := on
			indent := th.Space(6) * float32(f.depth-1) // a step per level
			ui.Row(c.Key(fmt.Sprint("scope-folder-", e.AccountID, "-", f.key, "-", f.ID))).Gap(th.Space(2)).AlignItems(ui.Center).PaddingStart(indent).Children(func() {
				if kit.Checkbox(c, &on, "").Label(f.name).Changed() && on != was {
					e.FolderIDs = toggled(e.FolderIDs, sub, on)
					a.setMCPScope(scopeSet(a.mcpScope, e))
				}
				ui.Icon(c, icons.Get(cmp.Or(folderIcons[f.Role], "folder"))).Size(theme.Icon, theme.Icon).Shrink(0).TextColor(t.Muted)
				kit.Text(c, f.name, t.Text.Sm).SingleLine()
			})
		}
		if len(a.labels) > 0 {
			head(i18n.T("mail.labels"))
		}
		for _, l := range a.labels {
			on := slices.Contains(e.LabelIDs, l.ID)
			was := on
			ui.Row(c.Key(fmt.Sprint("scope-label-", e.AccountID, "-", l.ID))).Gap(th.Space(2)).AlignItems(ui.Center).Children(func() {
				if kit.Checkbox(c, &on, "").Label(l.Name).Changed() && on != was {
					e.LabelIDs = slices.DeleteFunc(slices.Clone(e.LabelIDs), func(id int64) bool { return id == l.ID })
					if on {
						e.LabelIDs = append(e.LabelIDs, l.ID)
					}
					a.setMCPScope(scopeSet(a.mcpScope, e))
				}
				kit.LabelChip(c, kit.LabelChipOpts{Text: l.Name, Icon: l.Icon, Display: a.settings.LabelDisplay, Color: t.Label(l.Color)})
			})
		}
	})
}

// scopePage is AI 工具能访问的邮件, a subpage of 接入 AI 应用: 全部邮件, or
// the accounts ticked; changes save at once.
func (p *settingsPage) scopePage(c *ui.Context) {
	t, th, a := theme.Of(c), c.Theme(), p.a
	sc := a.mcpScope
	pageHeading(c, i18n.T("settings.mcp_scope"), i18n.T("settings.mcp_scope.sub"))
	kit.Alert(c, kit.ToneInfo, i18n.T("settings.mcp_scope.bypass"), nil)
	mode := 0
	if sc.Scoped {
		mode = 1
	}
	kit.Tabs(c, &mode, kit.TabsOpts{Look: kit.TabsSegmented}, kit.TabLabels(i18n.T("settings.mcp_scope.all"), i18n.T("settings.mcp_scope.selected"))).AlignSelf(ui.Start)
	switch {
	case mode == 0 && sc.Scoped:
		a.setMCPScope(core.MCPScope{})
	case mode == 1 && !sc.Scoped: // what the AI tools see stays as it was
		a.setMCPScope(everyAccount(a.accounts))
	}
	if !a.mcpScope.Scoped {
		kit.Text(c, i18n.Tf("settings.mcp_scope.all.desc", len(a.accounts)), t.Text.Sm).TextColor(t.Muted).PaddingX(th.Space(4))
		return
	}
	if len(a.mcpScope.Accounts) == 0 {
		kit.TitledAlert(c, kit.ToneWarning, i18n.T("settings.mcp_scope.empty"), i18n.T("settings.mcp_scope.empty.help"), nil)
	}
	rows := make([]func(), len(a.accounts))
	for i, acc := range a.accounts {
		rows[i] = func() {
			e, st := scopeOf(a.mcpScope, acc.ID)
			in := st != scopeOut
			desc := map[scopeState]string{scopeOut: i18n.T("settings.mcp_scope.off"), scopeWhole: i18n.T("settings.mcp_scope.whole"), scopePart: partSummary(e)}[st]
			ui.Row(c.Key(fmt.Sprint("scope-", acc.ID))).FillWidth().Gap(th.Space(3)).Padding(th.Space(2), th.Space(4)).MinHeight(th.Space(12)).AlignItems(ui.Center).Children(func() {
				on := in
				if kit.Checkbox(c, &on, "").Label(i18n.Tf("settings.mcp_scope.account.allow", accountAddr(acc))).Changed() && on != in {
					a.setMCPScope(scopeWith(a.mcpScope, a.accounts, acc.ID, on))
				}
				ui.Box(c).Size(theme.MarkSm, theme.MarkSm).Shrink(0).Children(func() { a.accountIcon(c, acc, theme.MarkSm) })
				ui.Column(c).Grow(1).Shrink(1).Gap(th.Space(0.5)).Children(func() {
					kit.Text(c, accountAddr(acc), t.Text.Sm).SingleLine()
					kit.Text(c, desc, t.Text.Xs).TextColor(t.Muted).SingleLine()
				})
				p.scopeChoice(c, i18n.T("settings.account.mcp.range")+" · "+accountAddr(acc), e, st)
			})
			if st == scopePart {
				p.scopeTree(c, e)
			}
		}
	}
	settingsSection(c, i18n.T("settings.accounts"), i18n.T("settings.mcp_scope.foot"), rows...)
}

// accountScopeSection is an account page's AI 工具: whether the AI tools
// read the account, and how much of it. Turned off under 全部邮件, the scope
// becomes the other accounts, with a toast whose 撤销 puts 全部邮件 back.
func (p *settingsPage) accountScopeSection(c *ui.Context, acc core.Account) {
	a := p.a
	sc := a.mcpScope
	e, st := scopeOf(sc, acc.ID)
	on := st != scopeOut // the AI tools read some of its mail
	help := map[scopeState]string{scopeAll: i18n.T("settings.account.mcp.allow.all"), scopeOut: i18n.T("settings.account.mcp.allow.off"),
		scopeWhole: i18n.T("settings.account.mcp.allow.whole"), scopePart: i18n.T("settings.account.mcp.allow.part")}[st]
	rows := []func(){
		func() {
			was := on
			if kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: &on}, i18n.T("settings.account.mcp.allow"), help, "", nil).Changed() && on != was {
				a.setMCPScope(scopeWith(sc, a.accounts, acc.ID, on))
				if st == scopeAll {
					p.scopeNarrowed(acc.ID, false)
				}
			}
		},
		func() {
			settingRow(c, i18n.T("settings.account.mcp.range"), i18n.T("settings.account.mcp.range.help"), func() ui.Element {
				return p.scopeChoice(c, i18n.T("settings.account.mcp.range"), e, st)
			})
		}}
	if st == scopePart {
		rows = append(rows, func() {
			p.scopeLink(c, i18n.T("settings.account.mcp.folders"), i18n.T("settings.account.mcp.folders.help"), partSummary(e))
		})
	}
	settingsSection(c, i18n.T("settings.account.mcp"), i18n.T("settings.account.mcp.foot"), rows...)
}

// scopeNarrowed is the toast after an account page turned the account off,
// or to some of its folders and labels (part), under 全部邮件: who still
// reads, and 撤销 back to 全部邮件.
func (p *settingsPage) scopeNarrowed(id int64, part bool) {
	a := p.a
	var others []string
	for _, acc := range a.accounts {
		if acc.ID != id {
			others = append(others, accountAddr(acc))
		}
	}
	desc := ""
	switch len(others) {
	case 0:
	case 1:
		desc = i18n.Tf("settings.account.mcp.narrowed.one", others[0])
	default:
		desc = i18n.Tf("settings.account.mcp.narrowed.many", len(others))
	}
	if part {
		desc = strings.TrimSpace(i18n.Tf("settings.account.mcp.narrowed.part", desc))
	}
	title := i18n.T("settings.account.mcp.narrowed")
	a.toasts = append(a.toasts, ui.Toast{ID: title, Title: title, Description: desc, Action: i18n.T("compose.undo"),
		Timeout: actionToastTime, OnAction: func() { a.setMCPScope(core.MCPScope{}) }})
}
