package mailsync

import (
	netmail "net/mail"
	"strings"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/mail"
)

// appleRelayMail records that the message just imported at ref in folder
// came through Apple's private relay (ADR 0062): its From is a relay address
// that stands for a sender. It stores the relay address, the sender it
// spells out with the sender's display name, the user's alias the mail
// names and whether the receiver's results show Apple's signature; core
// believes only verified rows. Other mail gets no statement.
func appleRelayMail(folderID int64, ref string, p *mail.Parsed) (sqlite.Statement, bool) {
	sender := mail.AppleRelaySender(p.From)
	if sender == "" {
		return sqlite.Statement{}, false
	}
	relay, name := mail.AddrKey(p.From), ""
	if a, err := netmail.ParseAddress(p.From); err == nil {
		name = strings.TrimSpace(a.Name)
	}
	return sqlite.Statement{
		SQL: `INSERT OR REPLACE INTO apple_relay_mail(message_id, relay, alias, sender_name, sender_email, verified)
			VALUES ((SELECT message_id FROM message_locations WHERE folder_id = ? AND server_ref = ?), ?, ?, ?, ?, ?)`,
		Args: []any{folderID, ref, relay, mail.AppleRelayAlias(p.From, p.To, p.Cc), name, sender, mail.AppleRelayVerified(p.From, p.AuthenticationResults)},
	}, true
}

// appleRelayVerify updates whether Apple's relay sent message id, once late
// authentication results arrive for it (refreshAuthenticationResults). It
// changes a row only when the mail has one.
func appleRelayVerify(id int64, from, authResults string) (sqlite.Statement, bool) {
	if !mail.IsAppleRelayReverse(from) {
		return sqlite.Statement{}, false
	}
	return sqlite.Statement{SQL: "UPDATE apple_relay_mail SET verified = ? WHERE message_id = ?",
		Args: []any{mail.AppleRelayVerified(from, authResults), id}}, true
}
