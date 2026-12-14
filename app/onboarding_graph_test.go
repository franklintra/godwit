package app

import (
	"slices"
	"testing"

	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/internal/live"
)

// Outlook offers Microsoft Graph and IMAP before opening the browser, Graph
// first (Outlook's IMAP refuses sessions now and then, #981), fixing both
// slots to auth.Graph; other providers do not offer it.
func TestOnboardingGraph(t *testing.T) {
	h := newHarness(t)
	fo := &fakeOAuth{flows: map[string]chan flowResult{}}
	h.app.oauth = fo
	live.Bump()
	o := h.firstRun()

	// Non-Outlook providers never offer Microsoft Graph.
	h.click("其他邮箱")
	if _, open := h.tt.Find("IMAP 服务器"); !open {
		h.click("手动设置服务器")
	}
	if h.tt.HasText("Microsoft Graph") {
		t.Fatal("Microsoft Graph offered on manual server form")
	}
	h.click("← 换一个邮箱")

	h.click("Outlook / Hotmail")
	h.see("Microsoft Graph")
	in := o.input()
	if in.Receiving.Protocol != auth.Graph || in.Sending.Protocol != auth.Graph || in.Receiving.Host != "graph.microsoft.com" {
		t.Fatalf("default Outlook input = %+v, want Graph", in)
	}
	if steps := o.checkSteps(); len(steps) != 2 || steps[1].Name != auth.Graph {
		t.Fatalf("Graph checkSteps = %+v, want [settings graph]", steps)
	}

	// IMAP stays a tab away.
	h.click("IMAP")
	if in := o.input(); in.Receiving.Protocol != "" {
		t.Fatalf("IMAP Outlook protocol = %q, want IMAP (\"\")", in.Receiving.Protocol)
	}
	h.click("Microsoft Graph")

	h.click("在浏览器中登录")
	h.see("已在浏览器中打开登录页")
	h.until("OpenURL of the sign-in page", func() bool {
		return slices.Contains(h.plat.Calls(), "OpenURL https://login.example/authorize?n=1")
	})
}

// Labs no longer lists Microsoft Graph: it is offered to every Outlook account.
func TestSettingsLabsHasNoGraph(t *testing.T) {
	h, _ := withAccount(t)
	h.openSettings("labs")
	h.see("JMAP 账户")
	if h.tt.HasText("Microsoft Graph") {
		t.Fatal("Labs still lists Microsoft Graph")
	}
}
