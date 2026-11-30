package app

import (
	"strings"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/mail"
)

// accountIdentities are the account's 发件身份 (ADR 0048), in the order added.
func (a *App) accountIdentities(id int64) []core.Identity {
	var out []core.Identity
	for _, i := range a.identities {
		if i.AccountID == id {
			out = append(out, i)
		}
	}
	return out
}

// ownAddress reports whether addr is the user's: an account's address or
// one of its identities'.
func (a *App) ownAddress(addr string) bool {
	for _, acc := range a.accounts {
		if strings.EqualFold(acc.Email, addr) {
			return true
		}
	}
	for _, i := range a.identities {
		if strings.EqualFold(i.Email, addr) {
			return true
		}
	}
	return false
}

// identityAddresses are the account's identities' addresses.
func (a *App) identityAddresses(id int64) []string {
	var out []string
	for _, i := range a.accountIdentities(id) {
		out = append(out, i.Email)
	}
	return out
}

// identity is identity id, if loaded.
func (a *App) identity(id int64) (core.Identity, bool) {
	for _, i := range a.identities {
		if i.ID == id {
			return i, true
		}
	}
	return core.Identity{}, false
}

// mailboxIdentities are the account's identities shown as mailboxes
// (ADR 0055), in the order added.
func (a *App) mailboxIdentities(id int64) []core.Identity {
	var out []core.Identity
	for _, i := range a.accountIdentities(id) {
		if i.Mailbox == core.MailboxAlso || i.Mailbox == core.MailboxOnly {
			out = append(out, i)
		}
	}
	return out
}

// mailboxName is how the sidebar names an identity's mailbox: its address's
// local part, as "contact@", which its account's row above completes.
func mailboxName(i core.Identity) string {
	local, _, ok := strings.Cut(mail.AddrKey(i.Email), "@")
	if !ok {
		return i.Email
	}
	return local + "@"
}
