package mailsync

import (
	netmail "net/mail"
	"strings"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/mail"
)

// simpleLoginMail records that the message just imported at ref in folder
// was forwarded by SimpleLogin from the alias p.SimpleLoginAlias: the alias,
// the sender SimpleLogin claims and the reverse alias (its From address).
// Only what the headers say is stored; core decides whether to believe it
// (the alias must be one of the user's, the reverse alias at a domain their
// SimpleLogin uses) each time it reads the row.
func simpleLoginMail(folderID int64, ref string, p *mail.Parsed) sqlite.Statement {
	name, addr := mail.SimpleLoginSender(p.From, p.SimpleLoginOriginalFrom)
	reverse := ""
	if a, err := netmail.ParseAddress(p.From); err == nil {
		reverse = strings.ToLower(a.Address)
	}
	return sqlite.Statement{
		SQL: `INSERT OR REPLACE INTO simplelogin_mail(message_id, alias, sender_name, sender_email, reverse_alias, auth_failed)
			VALUES ((SELECT message_id FROM message_locations WHERE folder_id = ? AND server_ref = ?), ?, ?, ?, ?, ?)`,
		Args: []any{folderID, ref, p.SimpleLoginAlias, name, addr, reverse, mail.AuthFailed(p.From, p.AuthenticationResults)},
	}
}
