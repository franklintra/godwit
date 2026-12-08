package app

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/agentmail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/theme"
)

// The section's rows, for the sidebar search (settingsIndex).
func init() {
	settingsIndex["clients"] = append(settingsIndex["clients"], "settings.agent_mail", "settings.agent_mail.foot",
		"settings.agent_mail.db", "settings.agent_mail.db.help", "settings.agent_mail.host", "settings.agent_mail.host.help",
		"settings.agent_mail.followups", "settings.agent_mail.followups.help", "settings.agent_mail.ledger", "settings.agent_mail.ledger.help")
}

// agentMailDraft is the agent mail section as shown (ADR 0063): a path or
// host saves once it is valid, so a half-typed one never reaches the
// settings, and erasing one turns that source off.
type agentMailDraft struct {
	db, host, ledger          string
	dbErr, hostErr, ledgerErr bool
	from                      string // the settings the draft last matched (agentMailKey)
}

func agentMailKey(st *core.Settings) string {
	return st.MsgvaultDB + "\n" + st.MsgvaultHost + "\n" + st.AgentMailLedger
}

// agentMailView is the agent mail tools' section of 接入 AI 应用: where
// they read the msgvault archive, and Hermes' follow-ups.
func (p *settingsPage) agentMailView(c *ui.Context) {
	st, d := &p.st, &p.agentMail
	if key := agentMailKey(st); key != d.from {
		d.from, d.db, d.host, d.ledger = key, st.MsgvaultDB, st.MsgvaultHost, st.AgentMailLedger
	}
	input := func(label, help, bad string, invalid bool, v *string, placeholder string) func() {
		return func() {
			msg := help
			if invalid {
				msg = bad
			}
			settingRow(c, label, msg, func() ui.Element {
				return kit.Input(c, v, kit.InputOpts{Invalid: invalid, Placeholder: placeholder, Mono: true}).Width(theme.SettingsControlWidth).Label(label)
			})
		}
	}
	badPath := i18n.T("settings.agent_mail.path.invalid")
	rows := []func(){
		input(i18n.T("settings.agent_mail.db"), i18n.T("settings.agent_mail.db.help"), badPath, d.dbErr, &d.db, "~/.msgvault/msgvault.db"),
		input(i18n.T("settings.agent_mail.host"), i18n.T("settings.agent_mail.host.help"), i18n.T("settings.agent_mail.host.invalid"), d.hostErr, &d.host, "personal"),
		func() {
			kit.FieldWith(c, kit.FieldOpts{Horizontal: true, Switch: &st.AgentMailFollowups}, i18n.T("settings.agent_mail.followups"), i18n.T("settings.agent_mail.followups.help"), "", nil)
		},
	}
	if st.AgentMailFollowups {
		rows = append(rows, input(i18n.T("settings.agent_mail.ledger"), i18n.T("settings.agent_mail.ledger.help"), badPath, d.ledgerErr, &d.ledger, agentmail.DefaultLedger))
	}
	settingsSection(c, i18n.T("settings.agent_mail"), i18n.T("settings.agent_mail.foot"), rows...)

	// what the fields hold goes to the settings once it can be saved
	db, host, ledger := strings.TrimSpace(d.db), strings.TrimSpace(d.host), strings.TrimSpace(d.ledger)
	d.dbErr, d.hostErr, d.ledgerErr = !agentmail.ValidPath(db), host != "" && !agentmail.ValidHost(host), !agentmail.ValidPath(ledger)
	if !d.dbErr {
		st.MsgvaultDB = db
	}
	if !d.hostErr {
		st.MsgvaultHost = host
	}
	if !d.ledgerErr {
		st.AgentMailLedger = ledger
	}
	d.from = agentMailKey(st)
}
