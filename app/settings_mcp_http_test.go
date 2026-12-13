package app

import (
	"context"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/mcptoken"
)

// MCP over HTTP (ADR 0057) on the AI apps page: its switch saves, and once
// on the page shows the port (saved only when it is one), the listener's
// state, and the token to copy and replace.
func TestMCPHTTPSettings(t *testing.T) {
	h := localAPIHarness(t, func(st *core.Settings) { st.LocalAPI = true })
	h.aiTab(aiApps)
	h.see("通过 HTTP 提供 MCP")
	if h.tt.HasText("复制令牌") {
		t.Fatal("the token shows while it is off")
	}
	h.click("通过 HTTP 提供 MCP")
	h.until("saved on", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.MCPHTTP
	})
	h.see("端口")
	h.see("当前模式下不可用") // the harness's core runs no listener

	h.click("复制令牌")
	h.until("copied", func() bool { return h.tt.Clipboard() != "" })
	tok, err := mcptoken.Read(mcptoken.Path(h.env.DataDir))
	if err != nil || h.tt.Clipboard() != tok {
		t.Fatalf("clipboard %q, token file %q (%v)", h.tt.Clipboard(), tok, err)
	}
	h.click("更换令牌")
	h.see("令牌已更换")
	if again, _ := mcptoken.Read(mcptoken.Path(h.env.DataDir)); again == tok {
		t.Error("更换令牌 kept the token")
	}

	h.fillRow("端口", "80")
	h.see("请输入 1024 到 65535 之间的端口")
	if h.app.settings.MCPHTTPPort != core.DefaultMCPHTTPPort {
		t.Fatalf("an invalid port saved: %d", h.app.settings.MCPHTTPPort)
	}
	h.fillRow("端口", "47700")
	h.until("port saved", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.MCPHTTPPort == 47700
	})
}
