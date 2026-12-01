package app

import (
	"slices"
	"strings"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/mail"
)

// accountIdentities are the account's 发件身份 (ADR 0045), in the order added.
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
// (ADR 0052), in the order added.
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

// goneMailbox is whether r shows the mailbox of an identity no longer
// there (ADR 0052), once the identities have loaded.
func (a *App) goneMailbox(r Route) bool {
	id, ok := identityOf(r.View)
	if !ok || r.Page != PageMail || !a.loaded {
		return false
	}
	_, ok = a.identity(id)
	return !ok
}

// identitiesLoaded leaves the mailbox of an identity that was removed, as
// labelsLoaded does a label: history forgets it, and a shown one goes to
// the inbox.
func (a *App) identitiesLoaded() {
	gone := func(r Route) bool { return a.goneMailbox(r) }
	a.history, a.ahead = slices.DeleteFunc(a.history, gone), slices.DeleteFunc(a.ahead, gone)
	if a.goneMailbox(a.route) {
		a.setRoute(a.route) // to the inbox
	}
}
