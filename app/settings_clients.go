package app

import (
	"context"
	"errors"
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/mcpclients"
	"github.com/godwit-email/godwit/internal/theme"
)

// clientNames are the AI apps' names, as they name themselves.
var clientNames = map[string]string{
	mcpclients.Claude: "Claude", mcpclients.ClaudeCode: "Claude Code", mcpclients.Codex: "ChatGPT (Codex)",
	mcpclients.Antigravity: "Antigravity", mcpclients.Grok: "Grok",
}

// mcpServer is how an AI app runs godwit mcp on this data directory.
func (a *App) mcpServer() mcpclients.Server {
	args := []string{"mcp"}
	if dir, custom := a.plat.DataDir(); custom {
		args = append(args, "--data-dir", dir)
	}
	v := Version
	if v == "dev" {
		v = "0.0.0" // Claude's extensions take a semver
	}
	return mcpclients.Server{Command: godwitExe(), Args: args, Version: v}
}

// readClients reads how each AI app stands with godwit mcp; an app not
// on this computer is left out.
func (p *settingsPage) readClients() {
	a := p.a
	env, s := a.mcpEnv, a.mcpServer()
	got := map[string]mcpclients.State{}
	a.query(func(context.Context) error {
		e, err := env()
		if err != nil {
			return err
		}
		for _, id := range mcpclients.IDs {
			if st, err := e.State(id, s); err == nil {
				got[id] = st
			} else {
				got[id] = mcpclients.Off // a config it can't read: offered, and Connect says why
			}
		}
		return nil
	}, func(err error) {
		if err == nil {
			p.clients = got
		}
	})
}

// toggleClient connects id to godwit mcp, or disconnects it if it is.
func (p *settingsPage) toggleClient(id string) {
	a := p.a
	env, s, on := a.mcpEnv, a.mcpServer(), p.clients[id] == mcpclients.On
	name := clientNames[id]
	var opened bool // Claude, to install the extension it was opened with
	a.do(func(context.Context) error {
		e, err := env()
		if err != nil {
			return err
		}
		if on {
			return e.Disconnect(id)
		}
		opened = e.OpensExtension(id)
		return e.Connect(id, s)
	}, func(err error) {
		switch {
		case errors.Is(err, mcpclients.ErrRemoveInClaude):
			a.toastAs(kit.ToastWarning, i18n.Tf("settings.local_api.client.remove", name))
		case err != nil:
			a.toastErr(err)
		case opened:
			a.toastAs(kit.ToastSuccess, i18n.Tf("settings.local_api.client.opened", name))
		case on:
			a.toastAs(kit.ToastSuccess, i18n.Tf("settings.local_api.client.off", name))
		case id == mcpclients.ClaudeCode: // a new session reads it
			a.toastAs(kit.ToastSuccess, i18n.Tf("settings.local_api.client.on.session", name))
		default:
			a.toastAs(kit.ToastSuccess, i18n.Tf("settings.local_api.client.on", name))
		}
		p.readClients()
	})
}

// clientsSection is 应用: a row per AI app on this computer, its switch on
// while it runs this Godwit, and the config to copy for any other app.
func (p *settingsPage) clientsSection(copied func(string)) {
	c := ui.Current()
	t, th, a := theme.Of(), ui.Untrack(c.Theme), p.a
	ids := slices.DeleteFunc(slices.Clone(mcpclients.IDs), func(id string) bool { return p.clients[id] == mcpclients.Absent })
	rows := make([]func(), len(ids))
	for i, id := range ids {
		rows[i] = func() {
			st, name := p.clients[id], clientNames[id]
			on := st == mcpclients.On
			row := ui.Row().Key(id).Style(style.Width(style.Fill), style.Gap(th.Space(3)), style.Padding(th.Space(2), th.Space(4)), style.MinHeight(th.Space(12)), style.Align(style.Center))
			var label ui.Element
			row.Children(func() {
				kit.Tile(th.Space(8), th.Space(8), kit.ToneTint).Children(func() {
					ui.Icon(icons.BrandIcon(id+"-mono")).Style(style.Width(theme.Icon), style.Height(theme.Icon)).Style(style.TextColor(t.Foreground))
				})
				ui.Column().Style(style.Grow(1), style.Shrink(1), style.Gap(th.Space(0.5))).Children(func() {
					label = kit.Text(name, t.Text.Sm)
					ui.Row().Style(style.Gap(th.Space(1.5)), style.Align(style.Center)).Children(func() {
						switch st {
						case mcpclients.On:
							kit.Text(i18n.T("settings.local_api.client.connected"), t.Text.Xs).Style(style.TextColor(t.Muted))
						case mcpclients.Other: // another Godwit's, or this one's before it moved
							kit.StatusDot(kit.Attention)
							kit.Text(i18n.T("settings.local_api.client.other"), t.Text.Xs).Style(style.TextColor(t.Muted))
						default:
							kit.Text(i18n.T("settings.local_api.client.not_connected"), t.Text.Xs).Style(style.TextColor(t.Muted))
						}
					})
				})
				was := on
				kit.Switch(live.Sig(&on)).Label(name).LabelledBy(label).OnChange(func() {
					live.Sync()
					defer live.Bump()
					if on != was {
						p.toggleClient(id)
					}
				})
			})
		}
	}
	ui.Column().Style(style.Gap(theme.SectionGap)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(func() {
			sectionTitle(i18n.T("settings.local_api.connect")).Style(style.Grow(1))
			kit.Button(i18n.T("settings.local_api.copy"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Icon: "copy"}).OnClick(func() { defer live.Bump(); copied(a.mcpConfig()) })
		})
		settingsCard(rows...)
		kit.Text(i18n.T("settings.local_api.connect.help"), t.Text.Xs).Style(style.TextColor(t.Muted)).Style(style.PaddingX(th.Space(4)))
	})
}
