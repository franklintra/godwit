package app

import (
	"context"
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/theme"
)

// The section's rows, for the sidebar search (settingsIndex).
func init() {
	settingsIndex["clients"] = append(settingsIndex["clients"], "settings.mcp_http.on", "settings.mcp_http.help",
		"settings.mcp_http.port", "settings.mcp_http.token", "settings.mcp_http.token.help", "settings.mcp_http.status")
}

// MCP over HTTP (ADR 0057) on the 接入 AI 应用 page, under 通过 MCP 发送:
// its switch, then while it is on the port, what the backend's listener is
// doing and the bearer token to copy or replace.

// mcpHTTPState is the endpoint as the interface last read it, and the port
// field's text.
type mcpHTTPState struct {
	status           core.MCPHTTPStatus
	loaded, loading  bool
	port             string // the port field's text
	from             int    // the port setting the text follows (syncMCPHTTPPort)
	portErr          string
	rotating         bool
	reloadAfterApply bool
	clip             string // the token to copy in the next frame
}

// loadMCPHTTP reads the endpoint's status: when the page first shows it and
// at each mcp_http.changed.
func (a *App) loadMCPHTTP() {
	m := &a.mcpHTTP
	if m.loading {
		m.reloadAfterApply = true
		return
	}
	m.loading = true
	var st core.MCPHTTPStatus
	a.do(func(ctx context.Context) (err error) {
		st, err = a.svc.MCPHTTPStatus(ctx)
		return err
	}, func(err error) {
		m.loading = false
		if err != nil { // marked loaded anyway: a rebuild would read again, and fail again, in a loop
			st = core.MCPHTTPStatus{State: core.MCPHTTPFailed, Error: err.Error()}
		}
		m.status, m.loaded = st, true
		if m.reloadAfterApply {
			m.reloadAfterApply = false
			a.loadMCPHTTP()
		}
	})
}

// copyMCPHTTPToken reads the token, made first if there is none, for the
// next frame to copy.
func (a *App) copyMCPHTTPToken() {
	var tok string
	a.do(func(ctx context.Context) (err error) {
		tok, err = a.svc.MCPHTTPToken(ctx)
		return err
	}, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		a.mcpHTTP.clip = tok
	})
}

// rotateMCPHTTPToken replaces the token: clients holding the old one are
// refused from their next request.
func (a *App) rotateMCPHTTPToken() {
	m := &a.mcpHTTP
	if m.rotating {
		return
	}
	m.rotating = true
	a.do(func(ctx context.Context) error {
		_, err := a.svc.RotateMCPHTTPToken(ctx)
		return err
	}, func(err error) {
		m.rotating = false
		if err != nil {
			a.toastErr(err)
			return
		}
		a.toastAs(kit.ToastSuccess, i18n.T("settings.mcp_http.rotated"))
	})
}

// syncMCPHTTPPort follows the port field with the setting where it changed,
// and puts in the setting what the field says once it is a port; it runs
// before syncSettings in the page's Prepare, so typing saves.
func (p *settingsPage) syncMCPHTTPPort() {
	m := &p.a.mcpHTTP
	port := p.st.MCPHTTPPortOrDefault()
	if m.from != port {
		m.from, m.port = port, strconv.Itoa(port)
	}
	text := strings.TrimSpace(m.port)
	n, err := strconv.Atoi(text)
	m.portErr = ""
	switch {
	case text == "": // nothing to save yet
	case err != nil || n < core.MinMCPHTTPPort || n > 65535:
		m.portErr = i18n.Tf("settings.mcp_http.port.invalid", strconv.Itoa(core.MinMCPHTTPPort))
	case n != port:
		p.st.MCPHTTPPort, m.from = n, n
	}
}

// mcpHTTPRows are the endpoint's rows of the Local API section.
func (p *settingsPage) mcpHTTPRows(copied func(string)) []func() {
	a, m := p.a, &p.a.mcpHTTP
	if !m.loaded && !m.loading {
		a.loadMCPHTTP()
	}
	if m.clip != "" { // the clipboard needs a frame
		copied(m.clip)
		m.clip = ""
	}
	rows := []func(){func() {
		kit.FieldWith(kit.FieldOpts{Horizontal: true, Switch: live.Sig(&p.st.MCPHTTP)}, i18n.T("settings.mcp_http.on"), i18n.T("settings.mcp_http.help"), "", nil)
	}}
	if !p.st.MCPHTTP {
		return rows
	}
	return append(rows, func() {
		label := i18n.T("settings.mcp_http.port")
		kit.LabelledRow(label, "", live.F(func() string { return m.portErr }), func() ui.Element {
			return kit.Input(live.Sig(&m.port), kit.InputOpts{InvalidIf: live.F(func() bool { return m.portErr != "" }), Placeholder: strconv.Itoa(core.DefaultMCPHTTPPort)}).
				Style(style.Width(theme.SettingsControlWidth)).Label(label)
		})
	}, func() {
		p.mcpHTTPStatusRow(copied)
	}, func() {
		th := ui.Untrack(ui.Current().Theme)
		settingRow(i18n.T("settings.mcp_http.token"), i18n.T("settings.mcp_http.token.help"), func() ui.Element {
			ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
				rowButton(i18n.T("settings.mcp_http.token.copy"), kit.Outline, false).OnClick(live.H(a.copyMCPHTTPToken))
				rowButton(i18n.T("settings.mcp_http.token.rotate"), kit.Outline, m.rotating).OnClick(live.H(a.rotateMCPHTTPToken))
			})
			return ui.Element{}
		})
	})
}

// mcpHTTPStatusRow says what the listener does: a dot and a line, and the
// endpoint's address to copy while it listens.
func (p *settingsPage) mcpHTTPStatusRow(copied func(string)) {
	t, th := theme.Of(), ui.Untrack(ui.Current().Theme)
	st := p.a.mcpHTTP.status
	dot, line := kit.Idle, i18n.T("settings.mcp_http.status.starting")
	switch {
	case !p.a.mcpHTTP.loaded:
	case st.State == core.MCPHTTPListening:
		dot, line = kit.OK, i18n.Tf("settings.mcp_http.status.listening", st.URL)
	case st.State == core.MCPHTTPPortInUse:
		dot, line = kit.Error, i18n.Tf("settings.mcp_http.status.port_in_use", strconv.Itoa(st.Port))
	case st.State == core.MCPHTTPLocalAPIOff:
		dot, line = kit.Attention, i18n.T("settings.mcp_http.status.local_api_off")
	case st.State == core.MCPHTTPFailed:
		dot, line = kit.Error, i18n.T("settings.mcp_http.status.failed")
	case st.State == core.MCPHTTPUnavailable:
		dot, line = kit.Attention, i18n.T("settings.mcp_http.status.unavailable")
	}
	settingRow(i18n.T("settings.mcp_http.status"), "", func() ui.Element {
		ui.Row().Style(style.Gap(th.Space(2)), style.Align(style.Center)).Children(func() {
			kit.StatusDot(dot)
			kit.Text(line, t.Text.Xs).Style(style.TextColor(t.Muted))
			if st.State == core.MCPHTTPListening && st.URL != "" {
				rowButton(i18n.T("settings.mcp_http.copy_url"), kit.Outline, false).OnClick(func() {
					defer live.Bump()
					copied(st.URL)
				})
			}
		})
		return ui.Element{}
	})
}
