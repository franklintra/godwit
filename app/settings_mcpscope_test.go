package app

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/live"
)

// scopeHarness has two accounts, alice and bob, and the mcp role's access
// scope set to sc before the App starts.
func scopeHarness(t *testing.T, sc *core.MCPScope) (*harness, core.Account, core.Account) {
	t.Helper()
	var alice, bob core.Account
	h := newHarness(t, func(e *coretest.Env) {
		alice, bob = e.AddAccount(t, "alice@example.com"), e.AddAccount(t, "bob@example.com")
		if sc != nil {
			s := *sc
			for i := range s.Accounts { // 0 and 1 stand for alice and bob
				s.Accounts[i].AccountID = []int64{alice.ID, bob.ID}[s.Accounts[i].AccountID]
			}
			if err := e.Svc.SetMCPScope(context.Background(), s); err != nil {
				t.Fatal(err)
			}
		}
	})
	h.until("initial load", func() bool { return h.app.loaded })
	return h, alice, bob
}

func (h *harness) scope() core.MCPScope {
	h.t.Helper()
	sc, err := h.env.Svc.MCPScope(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	return sc
}

// untilScope waits for the stored scope to be want.
func (h *harness) untilScope(want core.MCPScope) {
	h.t.Helper()
	h.until("the scope saved", func() bool { return sameScope(h.scope(), want) })
}

func sameScope(x, y core.MCPScope) bool {
	if x.Scoped != y.Scoped || len(x.Accounts) != len(y.Accounts) {
		return false
	}
	for i := range x.Accounts {
		a, b := x.Accounts[i], y.Accounts[i]
		if a.AccountID != b.AccountID || a.Whole != b.Whole || !sameIDs(a.FolderIDs, b.FolderIDs) || !sameIDs(a.LabelIDs, b.LabelIDs) {
			return false
		}
	}
	return true
}

// sameIDs is whether x and y hold the same IDs, in any order.
func sameIDs(x, y []int64) bool {
	return slices.Equal(slices.Sorted(slices.Values(x)), slices.Sorted(slices.Values(y)))
}

func whole(ids ...int64) []core.MCPScopeAccount {
	var out []core.MCPScopeAccount
	for _, id := range ids {
		out = append(out, core.MCPScopeAccount{AccountID: id, Whole: true})
	}
	return out
}

// The Local API page sums the scope up in a row that opens its page; the
// first switch to 选定的邮件 gives every account whole, and unticking them
// all leaves the scope empty, with a warning, rather than everything.
func TestMCPScopeDetailPage(t *testing.T) {
	h, alice, bob := scopeHarness(t, nil)
	h.openSettings("clients")
	h.see("AI 工具能访问的邮件")
	h.see("Claude、ChatGPT 等通过 MCP 接入的 AI 工具能读到哪些邮件。")
	h.see("全部邮件")
	h.see("能读哪些邮件看「AI 工具能访问的邮件」")
	h.click("AI 工具能访问的邮件")
	h.until("the scope page", func() bool { return h.app.route.Settings == "mcpscope" })
	p := h.app.pages[PageSettings].(*settingsPage)
	if parent, cur, ok := p.Breadcrumb(); !ok || parent != "接入 AI 应用" || cur != "AI 工具能访问的邮件" {
		t.Fatalf("breadcrumb %q › %q, %v", parent, cur, ok)
	}
	h.see("能在这台电脑上运行命令的 AI 工具（如 Claude Code、Cursor）和脚本（godwit call）可以绕过这个限制。")
	h.see("AI 工具能读到全部 2 个账户的邮件，之后添加的账户也一样。")

	h.click("选定的邮件")
	h.untilScope(core.MCPScope{Scoped: true, Accounts: whole(alice.ID, bob.ID)})
	h.see("之后添加的账户不会自动加入。删掉的账户、文件夹或标签会随之移出范围。")
	h.click("允许 AI 工具访问 alice@example.com")
	h.untilScope(core.MCPScope{Scoped: true, Accounts: whole(bob.ID)})
	h.see("不给 AI 工具")
	h.click("允许 AI 工具访问 bob@example.com")
	h.untilScope(core.MCPScope{Scoped: true})
	h.see("AI 工具现在看不到任何邮件")
	h.openSettings("clients")
	h.see("没有邮件")
	h.openSettings("mcpscope")
	h.click("允许 AI 工具访问 bob@example.com")
	h.untilScope(core.MCPScope{Scoped: true, Accounts: whole(bob.ID)})
	h.openSettings("clients")
	h.see("1 个账户")
	h.openSettings("mcpscope")
	h.click("全部邮件")
	h.untilScope(core.MCPScope{})
}

// An account page's AI 工具 reads and writes the same scope: turned off
// under 全部邮件, the other accounts stay whole, and 撤销 puts 全部邮件 back.
func TestMCPScopeAccountPage(t *testing.T) {
	h, alice, bob := scopeHarness(t, nil)
	h.openSettings(accountRoute(alice.ID))
	h.see("AI 工具")
	h.see("现在 AI 工具能读到全部邮件。关掉只关这个账户，其他账户照旧。")
	h.see("整个账户")
	h.see("和「接入 AI 应用 › AI 工具能访问的邮件」是同一份设置，两边改哪边都行。能运行命令的 AI 工具（如 Claude Code）和脚本可以绕过。")
	h.click("允许 AI 工具访问")
	h.untilScope(core.MCPScope{Scoped: true, Accounts: whole(bob.ID)})
	h.see("AI 工具改为只能访问选定的账户")
	h.see("bob@example.com 照旧能访问。")
	h.see("关掉后，通过 MCP 接入的 AI 工具看不到这个账户的邮件、草稿和联系人。")
	h.click("撤销")
	h.untilScope(core.MCPScope{})

	h.click("允许 AI 工具访问")
	h.untilScope(core.MCPScope{Scoped: true, Accounts: whole(bob.ID)})
	h.click("允许 AI 工具访问") // on again, under 选定的邮件: whole
	h.untilScope(core.MCPScope{Scoped: true, Accounts: whole(alice.ID, bob.ID)})
	h.see("AI 工具能读到这个账户的全部邮件。")
}

// folderIDs are the account's folders' IDs, less those named in but.
func (h *harness) folderIDs(acc int64, but ...string) []int64 {
	h.t.Helper()
	fs, err := h.env.Svc.ListFolders(context.Background(), acc)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []int64
	for _, f := range fs {
		if !slices.Contains(but, f.Name) {
			out = append(out, f.ID)
		}
	}
	return out
}

// untilFolder waits for the App to have read the account's folder name.
func (h *harness) untilFolder(acc int64, name string) {
	h.t.Helper()
	h.waitMail("folder "+name, func() bool {
		return slices.ContainsFunc(h.app.accountFolders[acc], func(f core.Folder) bool { return f.Name == name })
	})
}

// 部分文件夹和标签 on the scope's page starts from every folder the account
// has, so what the AI tools see stays; the tree under the account ticks
// folders (a parent with the folders under it now) and labels.
func TestMCPScopeFolderTree(t *testing.T) {
	h, alice, bob := scopeHarness(t, &core.MCPScope{Scoped: true, Accounts: whole(0, 1)})
	for _, m := range []string{"Projects", "Projects/Q4", "Clients"} {
		if err := h.env.IMAP(alice.ID).User.Create(m, nil); err != nil {
			t.Fatal(err)
		}
	}
	l, err := h.env.Svc.CreateLabel(context.Background(), core.LabelInput{Name: "Acme 报销", Color: "red", Icon: "bill"})
	if err != nil {
		t.Fatal(err)
	}
	h.syncNow(alice)
	h.openSettings("mcpscope")
	h.untilFolder(alice.ID, "Projects/Q4")
	part := func(folders, labels []int64) {
		t.Helper()
		h.untilScope(core.MCPScope{Scoped: true, Accounts: []core.MCPScopeAccount{{AccountID: alice.ID, FolderIDs: folders, LabelIDs: labels}, whole(bob.ID)[0]}})
	}
	h.click("范围 · alice@example.com")
	h.click("部分文件夹和标签")
	all := h.folderIDs(alice.ID)
	part(all, nil)
	h.see(fmt.Sprintf("%d 个文件夹", len(all)))
	h.see("收件箱")
	h.see("Acme 报销")

	h.click("Q4")
	part(h.folderIDs(alice.ID, "Projects/Q4"), nil)
	h.click("Projects")
	part(h.folderIDs(alice.ID, "Projects/Q4", "Projects"), nil)
	h.click("Projects") // and the folder under it
	part(all, nil)
	h.click("Acme 报销")
	part(all, []int64{l.ID})
	h.see(fmt.Sprintf("%d 个文件夹 · 1 个标签", len(all)))
	h.openSettings("clients")
	h.see("2 个账户的部分邮件")
}

// Unticking an account's last folder and label takes the account out of the
// scope, as unticking the account would.
func TestMCPScopeUntickLast(t *testing.T) {
	h, alice, bob := scopeHarness(t, &core.MCPScope{Scoped: true, Accounts: whole(0, 1)})
	if err := h.env.IMAP(alice.ID).User.Create("Projects", nil); err != nil {
		t.Fatal(err)
	}
	l, err := h.env.Svc.CreateLabel(context.Background(), core.LabelInput{Name: "Acme 报销", Color: "red", Icon: "bill"})
	if err != nil {
		t.Fatal(err)
	}
	h.syncNow(alice)
	h.untilFolder(alice.ID, "Projects")
	projects := slices.DeleteFunc(h.folderIDs(alice.ID), func(id int64) bool { return slices.Contains(h.folderIDs(alice.ID, "Projects"), id) }) // Projects alone
	sc := core.MCPScope{Scoped: true, Accounts: []core.MCPScopeAccount{{AccountID: alice.ID, FolderIDs: projects, LabelIDs: []int64{l.ID}}, whole(bob.ID)[0]}}
	if err := h.env.Svc.SetMCPScope(context.Background(), sc); err != nil {
		t.Fatal(err)
	}
	h.post(func() { h.app.load() })
	h.until("the scope read", func() bool { return sameScope(h.app.mcpScope, sc) })
	h.openSettings("mcpscope")
	h.click("Projects")
	h.untilScope(core.MCPScope{Scoped: true, Accounts: []core.MCPScopeAccount{{AccountID: alice.ID, LabelIDs: []int64{l.ID}}, whole(bob.ID)[0]}})
	h.click("Acme 报销")
	h.untilScope(core.MCPScope{Scoped: true, Accounts: whole(bob.ID)})
	h.see("不给 AI 工具")
}

// An account page's 范围 offers 部分文件夹和标签: chosen under 全部邮件, the
// other accounts stay whole; a row then sums the folders and labels up and
// opens the scope's page, where they are ticked.
func TestMCPScopeAccountPageFolders(t *testing.T) {
	h, alice, bob := scopeHarness(t, nil)
	h.untilFolder(alice.ID, "INBOX")
	h.openSettings(accountRoute(alice.ID))
	h.see("整个账户包括之后新建的文件夹；部分文件夹和标签只包括勾选的那些。")
	h.click("整个账户")
	h.click("部分文件夹和标签")
	all := h.folderIDs(alice.ID)
	h.untilScope(core.MCPScope{Scoped: true, Accounts: []core.MCPScopeAccount{{AccountID: alice.ID, FolderIDs: all}, whole(bob.ID)[0]}})
	h.see("AI 工具改为只能访问选定的账户")
	h.see("这个账户改为只给勾选的文件夹和标签。bob@example.com 照旧能访问。")
	h.see("在「AI 工具能访问的邮件」里勾选。")
	h.see(fmt.Sprintf("%d 个文件夹", len(all)))
	h.click("文件夹和标签")
	h.until("the scope page", func() bool { return h.app.route.Settings == "mcpscope" })
	h.openSettings(accountRoute(alice.ID))
	h.click("部分文件夹和标签")
	h.click("整个账户")
	h.untilScope(core.MCPScope{Scoped: true, Accounts: whole(alice.ID, bob.ID)})
}

// addAccount adds email on the fake servers through the add-account sheet,
// ticking 允许 AI 工具访问这个账户 if allow, and returns its ID.
func (h *harness) addAccount(email string, allow bool) int64 {
	h.t.Helper()
	h.app.openAddAccount()
	live.Bump()
	h.click("其他邮箱")
	h.fill("邮箱地址", email)
	h.manualServers()
	h.fill("密码", "secret")
	h.click("连接")
	h.see("连接成功")
	if allow {
		h.click("允许 AI 工具访问这个账户")
	}
	h.click("完成")
	h.until("the new account's settings", func() bool { return h.app.route.Page == PageSettings && h.app.addAccount == nil })
	accs, err := h.env.Svc.ListAccounts(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	for _, acc := range accs {
		if acc.Email == email {
			return acc.ID
		}
	}
	h.t.Fatalf("no account %s", email)
	return 0
}

// With a scope set, 连接成功 offers 允许 AI 工具访问这个账户, unticked: left
// so, the new account stays out; ticked, it comes in whole.
func TestMCPScopeAddAccount(t *testing.T) {
	plaintext(t)
	h, alice, _ := scopeHarness(t, &core.MCPScope{Scoped: true, Accounts: whole(0)})
	h.addAccount("carol@example.com", false)
	h.untilScope(core.MCPScope{Scoped: true, Accounts: whole(alice.ID)})
	dave := h.addAccount("dave@example.com", true)
	h.untilScope(core.MCPScope{Scoped: true, Accounts: whole(alice.ID, dave)})
	if !sameScope(h.app.mcpScope, core.MCPScope{Scoped: true, Accounts: whole(alice.ID, dave)}) {
		t.Fatalf("the App's scope %+v", h.app.mcpScope)
	}
}

// Unscoped, 连接成功 asks nothing: every account is the AI tools'.
func TestMCPScopeAddAccountUnscoped(t *testing.T) {
	plaintext(t)
	h, _, _ := scopeHarness(t, nil)
	h.app.openAddAccount()
	live.Bump()
	h.click("其他邮箱")
	h.fill("邮箱地址", "carol@example.com")
	h.manualServers()
	h.fill("密码", "secret")
	h.click("连接")
	h.see("连接成功")
	if h.tt.HasText("允许 AI 工具访问这个账户") {
		t.Fatal("the checkbox shows without a scope")
	}
}
