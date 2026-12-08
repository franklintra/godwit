package app

import (
	"context"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/theme"
)

// The section's rows, for the sidebar search (settingsIndex).
func init() {
	settingsIndex["clients"] = append(settingsIndex["clients"], "settings.mcp_http.on", "settings.mcp_http.help",
		"settings.mcp_http.port", "settings.mcp_http.token", "settings.mcp_http.token.help", "settings.mcp_http.status")
}

// MCP over HTTP (ADR 0062) on the 接入 AI 应用 page, under 通过 MCP 发送:
// its switch, then while it is on the port, what the backend's listener is
// doing and the bearer token to copy or replace.

// mcpHTTPState is the endpoint as the interface last read it, and the port
// field's text.
type mcpHTTPState struct {
	status           core.MCPHTTPStatus
	loaded, loading  bool
	port             string // the port field's text
	from             int    // the port setting the text was taken from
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
		if err == nil {
			m.status, m.loaded = st, true
		}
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

// mcpHTTPRows are the endpoint's rows of the Local API section.
func (p *settingsPage) mcpHTTPRows(c *ui.Context, copied func(string)) []func() {
	a, m := p.a, &p.a.mcpHTTP
	if !m.loaded && !m.loading {
		a.loadMCPHTTP()
	}
	if m.clip != "" {
		copied(m.clip)
		m.clip = ""
	}
	rows := []func(){func() {
		kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: &p.st.MCPHTTP}, i18n.T("settings.mcp_http.on"), i18n.T("settings.mcp_http.help"), "", nil)
	}}
	if !p.st.MCPHTTP {
		return rows
	}
	port := p.st.MCPHTTPPortOrDefault()
	if m.from != port || m.port == "" && m.portErr == "" {
		m.from, m.port, m.portErr = port, strconv.Itoa(port), ""
	}
	return append(rows, func() {
		settingRow(c, i18n.T("settings.mcp_http.port"), m.portErr, func() ui.Element {
			el := kit.Input(c, &m.port, kit.InputOpts{Invalid: m.portErr != "", Placeholder: strconv.Itoa(core.DefaultMCPHTTPPort)}).
				Width(theme.SettingsControlWidth).Label(i18n.T("settings.mcp_http.port"))
			// what the field says goes to the settings once it is a port
			n, err := strconv.Atoi(strings.TrimSpace(m.port))
			switch {
			case strings.TrimSpace(m.port) == "":
				m.portErr = ""
			case err != nil || n < core.MinMCPHTTPPort || n > 65535:
				m.portErr = i18n.Tf("settings.mcp_http.port.invalid", strconv.Itoa(core.MinMCPHTTPPort))
			default:
				m.portErr = ""
				if n != port {
					p.st.MCPHTTPPort = n
					m.from = n
				}
			}
			return el
		})
	}, func() {
		p.mcpHTTPStatusRow(c, copied)
	}, func() {
		settingRow(c, i18n.T("settings.mcp_http.token"), i18n.T("settings.mcp_http.token.help"), func() ui.Element {
			ui.Row(c).Gap(c.Theme().Space(2)).AlignItems(ui.Center).Children(func() {
				if rowButton(c, i18n.T("settings.mcp_http.token.copy"), kit.Outline, false).Clicked() {
					a.copyMCPHTTPToken()
				}
				if rowButton(c, i18n.T("settings.mcp_http.token.rotate"), kit.Outline, m.rotating).Clicked() {
					a.rotateMCPHTTPToken()
				}
			})
			return ui.Element{}
		})
	})
}

// mcpHTTPStatusRow says what the listener does: a dot and a line, and the
// endpoint's address to copy while it listens.
func (p *settingsPage) mcpHTTPStatusRow(c *ui.Context, copied func(string)) {
	t, th := theme.Of(c), c.Theme()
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
	settingRow(c, i18n.T("settings.mcp_http.status"), "", func() ui.Element {
		ui.Row(c).Gap(th.Space(2)).AlignItems(ui.Center).Children(func() {
			kit.StatusDot(c, dot)
			kit.Text(c, line, t.Text.Xs).TextColor(t.Muted)
			if st.State == core.MCPHTTPListening && st.URL != "" {
				if rowButton(c, i18n.T("settings.mcp_http.copy_url"), kit.Outline, false).Clicked() {
					copied(st.URL)
				}
			}
		})
		return ui.Element{}
	})
}
