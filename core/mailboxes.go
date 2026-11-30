package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
)

// This file holds the two ways mail of one place shows as a mailbox of
// another in the sidebar: an account attached to another (ADR 0054), and a
// 发件身份 shown as a mailbox of its account (ADR 0055); and the rule that
// tells the user's own mail from mail a list sent through one of their
// addresses.

// ErrAccountParent refuses an attachment that is not one level deep: an
// account attached to itself, to an account that is attached to another, to
// a local archive, or an account that others are attached to.
var ErrAccountParent = errors.New("an account can only be attached to a top-level mail account, one level deep")

// checkParent is whether acc may be attached to parent (0: detached).
// UpdateAccount calls it under parentMu.
func (s *Service) checkParent(ctx context.Context, acc Account, parent int64) error {
	if parent == 0 {
		return nil
	}
	if parent == acc.ID {
		return fmt.Errorf("%w: not to itself", ErrAccountParent)
	}
	if acc.Kind == KindLocalArchive {
		return fmt.Errorf("%w: a local archive stays on its own", ErrAccountParent)
	}
	p, err := s.account(ctx, parent)
	if err != nil {
		return err
	}
	if p.Kind == KindLocalArchive {
		return fmt.Errorf("%w: not to a local archive", ErrAccountParent)
	}
	if p.ParentID != 0 {
		return fmt.Errorf("%w: account %d is attached to account %d", ErrAccountParent, p.ID, p.ParentID)
	}
	rows, err := s.db.Query(ctx, "SELECT 1 FROM accounts WHERE parent_id = ? LIMIT 1", acc.ID)
	if err != nil {
		return err
	}
	if len(rows.Values) > 0 {
		return fmt.Errorf("%w: other accounts are attached to account %d", ErrAccountParent, acc.ID)
	}
	return nil
}

// An identity's Mailbox (ADR 0055): whether the sidebar shows its mail as a
// mailbox of its account.
const (
	// MailboxOff shows no row: its mail stays in the inbox. The default.
	MailboxOff = "off"
	// MailboxAlso shows a row of its own, and its mail stays in the inbox too.
	MailboxAlso = "also"
	// MailboxOnly shows a row of its own, and its conversations leave the
	// account's inbox and its unread count. The unified inbox keeps them.
	MailboxOnly = "only"
)

// cleanMailbox is m as stored: "" is MailboxOff; another value is
// ErrIdentityInvalid.
func cleanMailbox(m string) (string, error) {
	switch m = strings.ToLower(strings.TrimSpace(m)); m {
	case "":
		return MailboxOff, nil
	case MailboxOff, MailboxAlso, MailboxOnly:
		return m, nil
	}
	return "", fmt.Errorf("%w: mailbox %q is not off, also or only", ErrIdentityInvalid, m)
}

// IdentityView is the view of identity id's mailbox: the conversations of
// its account in the inbox that some message of, in the inbox too, was
// sent to the identity's address (To or Cc) or through the mailing list
// of that address (List-ID, as Google Groups names it).
func IdentityView(id int64) View { return View{Unified: "identity:" + strconv.FormatInt(id, 10)} }

// identityViewOf is the identity whose mailbox v is.
func identityViewOf(v View) (int64, bool) {
	s, ok := strings.CutPrefix(v.Unified, "identity:")
	if !ok || v.FolderID != 0 || v.LabelID != 0 {
		return 0, false
	}
	id, err := strconv.ParseInt(s, 10, 64)
	return id, err == nil && id > 0
}

// listKey is the List-ID a mailing list at addr has, as Google Groups
// names a group: the address with its "@" as a dot (contact@example.com:
// contact.example.com).
func listKey(addr string) string {
	local, domain, ok := strings.Cut(gomail.AddrKey(addr), "@")
	if !ok || local == "" || domain == "" {
		return ""
	}
	return local + "." + domain
}

// mailboxMatch is the condition that messages alias a was sent to one of
// addrs, in To or Cc, or through its mailing list (List-ID): never NULL.
// to_addrs and cc_addrs are JSON lists of header addresses, so a bare
// address is a JSON string of its own and a named one ends with it in angle
// brackets, which encoding/json writes as \u003c and \u003e.
func mailboxMatch(a string, addrs []string) (string, []any) {
	var parts []string
	var args []any
	for _, addr := range addrs {
		k := gomail.AddrKey(addr)
		if k == "" {
			continue
		}
		for _, col := range []string{"to_addrs", "cc_addrs"} {
			parts = append(parts, "instr(lower("+a+"."+col+"), ?) > 0", "instr(lower("+a+"."+col+"), ?) > 0", "instr(lower("+a+"."+col+"), ?) > 0")
			args = append(args, `"`+k+`"`, `\u003c`+k+`\u003e`, "<"+k+">")
		}
		if l := listKey(k); l != "" {
			parts = append(parts, "lower(trim("+a+".list_id)) = ?", "instr(lower("+a+".list_id), ?) > 0")
			args = append(args, l, "<"+l+">")
		}
	}
	if len(parts) == 0 {
		return "0", nil
	}
	return "COALESCE(" + strings.Join(parts, " OR ") + ", 0)", args
}

// shownInAs is shownIn on messages alias a.
func shownInAs(a, folders string) string {
	l := "l" + a
	return "EXISTS (SELECT 1 FROM message_locations " + l + " WHERE " + l + ".message_id = " + a + ".id AND " + l + ".shown AND " + l + ".folder_id IN " + folders + ")"
}

// mailboxThread is the condition that the conversation of messages alias m
// belongs to the mailbox of addrs: m, or another of its messages shown in
// inboxes, matches mailboxMatch. m is in inboxes already.
func mailboxThread(inboxes string, addrs []string) (string, []any) {
	self, args := mailboxMatch("m", addrs)
	other, oargs := mailboxMatch("mb", addrs)
	return "(" + self + " OR EXISTS (SELECT 1 FROM messages mb WHERE mb.thread_id = m.thread_id AND mb.id != m.id AND " +
		shownInAs("mb", inboxes) + " AND " + other + "))", append(args, oargs...)
}

// idList is ids as a parenthesized SQL list; (-1) matches no folder.
func idList(ids []int64) string {
	if len(ids) == 0 {
		return "(-1)"
	}
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = strconv.FormatInt(id, 10)
	}
	return "(" + strings.Join(s, ",") + ")"
}

// inboxFolders are the account's inbox folders, as the unified inbox
// finds them (role inbox).
func (s *Service) inboxFolders(ctx context.Context, accountID int64) ([]int64, error) {
	rows, err := s.db.Query(ctx, "SELECT id FROM folders WHERE account_id = ? AND role = 'inbox' ORDER BY id", accountID)
	if err != nil {
		return nil, err
	}
	out := make([]int64, len(rows.Values))
	for i, r := range rows.Values {
		out[i] = store.Int(r[0])
	}
	return out, nil
}

// mailboxAddrs are the addresses of the account's identities whose
// Mailbox is one of modes.
func (s *Service) mailboxAddrs(ctx context.Context, accountID int64, modes ...string) ([]string, error) {
	if len(modes) == 0 {
		return nil, nil
	}
	args := []any{accountID}
	for _, m := range modes {
		args = append(args, m)
	}
	rows, err := s.db.Query(ctx, "SELECT email FROM identities WHERE account_id = ? AND mailbox IN ("+placeholders(len(modes))+") ORDER BY id", args...)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(rows.Values))
	for i, r := range rows.Values {
		out[i] = store.Str(r[0])
	}
	return out, nil
}

// identityViewCond is the condition on messages alias m of identity id's
// mailbox (IdentityView), without notPurgedCond, and the identity's
// account, whose threads alone it can list.
func (s *Service) identityViewCond(ctx context.Context, id int64) (string, []any, int64, error) {
	i, err := s.identity(ctx, id, 0)
	if err != nil {
		return "", nil, 0, err
	}
	inboxes, err := s.inboxFolders(ctx, i.AccountID)
	if err != nil {
		return "", nil, 0, err
	}
	in := idList(inboxes)
	thread, args := mailboxThread(in, []string{i.Email})
	return "m.account_id = ? AND " + shownIn(in) + " AND " + thread, append([]any{i.AccountID}, args...), i.AccountID, nil
}

// folderCond is what a folder's view leaves out beyond its locations, ""
// for nothing: the inbox, the conversations of its account's identities
// whose Mailbox is only (they show under the identity); Sent, the mail a
// list sent through one of the account's addresses that is in the inbox
// too (Gmail files mail From a send-as address in Sent).
func (s *Service) folderCond(ctx context.Context, folderID int64) (string, []any, error) {
	if folderID == 0 {
		return "", nil, nil
	}
	rows, err := s.db.Query(ctx, "SELECT account_id, role FROM folders WHERE id = ?", folderID)
	if err != nil || len(rows.Values) == 0 {
		return "", nil, err
	}
	acc, role := store.Int(rows.Values[0][0]), store.Str(rows.Values[0][1])
	if role == "inbox" {
		only, err := s.mailboxAddrs(ctx, acc, MailboxOnly)
		if err != nil || len(only) == 0 {
			return "", nil, err
		}
		inboxes, err := s.inboxFolders(ctx, acc)
		if err != nil {
			return "", nil, err
		}
		thread, args := mailboxThread(idList(inboxes), only)
		return "NOT " + thread, args, nil
	}
	sent, _, err := mailsync.RoleFolder(ctx, s.db, acc, "sent")
	if err != nil || sent != folderID {
		return "", nil, err
	}
	addrs, err := s.accountAddresses(ctx, acc)
	if err != nil {
		return "", nil, err
	}
	inboxes, err := s.inboxFolders(ctx, acc)
	if err != nil {
		return "", nil, err
	}
	rewritten, args := rewrittenSQL("m", addrs)
	return "NOT (" + rewritten + " AND " + shownIn(idList(inboxes)) + ")", args, nil
}

// listCond is the condition on messages alias m of the mail view v lists,
// and the account whose threads alone hold it (0: any). It is viewCond,
// plus a folder's folderCond, or an identity's mailbox (IdentityView).
func (s *Service) listCond(ctx context.Context, v View) (string, []any, int64, error) {
	if id, ok := identityViewOf(v); ok {
		cond, args, acc, err := s.identityViewCond(ctx, id)
		if err != nil {
			return "", nil, 0, err
		}
		return cond + " AND " + notPurgedCond, args, acc, nil
	}
	cond, args, err := viewCond(v)
	if err != nil {
		return "", nil, 0, err
	}
	extra, eargs, err := s.folderCond(ctx, v.FolderID)
	if err != nil {
		return "", nil, 0, err
	}
	if extra != "" {
		cond, args = cond+" AND "+extra, append(args, eargs...)
	}
	return cond, args, 0, nil
}

// mailboxUnread counts the account's unread mail shown in inbox folder
// folderID whose conversation belongs to the mailbox of addrs.
func (s *Service) mailboxUnread(ctx context.Context, accountID int64, inboxes []int64, folderID int64, addrs []string) (int, error) {
	thread, args := mailboxThread(idList(inboxes), addrs)
	rows, err := s.db.Query(ctx, `SELECT count(*) FROM messages m WHERE m.account_id = ? AND instr(m.flags, '\Seen') = 0 AND `+
		shownIn(idList([]int64{folderID}))+" AND "+notPurgedCond+" AND "+thread, append([]any{accountID}, args...)...)
	if err != nil {
		return 0, err
	}
	return int(store.Int(rows.Values[0][0])), nil
}

// hideMailboxUnread moves, in the account's inbox counts in fs, the unread
// mail of its identities whose Mailbox is only from Unread to
// MailboxUnread: their row counts it. It reads nothing for an account
// without one.
func (s *Service) hideMailboxUnread(ctx context.Context, accountID int64, fs []Folder) error {
	only, err := s.mailboxAddrs(ctx, accountID, MailboxOnly)
	if err != nil || len(only) == 0 {
		return err
	}
	inboxes, err := s.inboxFolders(ctx, accountID)
	if err != nil {
		return err
	}
	for i := range fs {
		if fs[i].Role != "inbox" || fs[i].Unread == 0 {
			continue
		}
		n, err := s.mailboxUnread(ctx, accountID, inboxes, fs[i].ID, only)
		if err != nil {
			return err
		}
		n = min(n, fs[i].Unread)
		fs[i].Unread, fs[i].MailboxUnread = fs[i].Unread-n, n
	}
	return nil
}

// MailboxUnread is the unread mail of each identity shown as a mailbox
// (Identity.Mailbox also or only), by identity ID: what its sidebar row
// counts. An identity with Mailbox off has no entry.
func (s *Service) MailboxUnread(ctx context.Context) (map[int64]int, error) {
	ids, err := s.ListIdentities(ctx, 0)
	if err != nil {
		return nil, err
	}
	out := map[int64]int{}
	inboxes := map[int64][]int64{}
	for _, i := range ids {
		if i.Mailbox == MailboxOff {
			continue
		}
		in, ok := inboxes[i.AccountID]
		if !ok {
			if in, err = s.inboxFolders(ctx, i.AccountID); err != nil {
				return nil, err
			}
			inboxes[i.AccountID] = in
		}
		n := 0
		for _, f := range in {
			k, err := s.mailboxUnread(ctx, i.AccountID, in, f, []string{i.Email})
			if err != nil {
				return nil, err
			}
			n += k
		}
		out[i.ID] = n
	}
	return out, nil
}

// ownAddrSQL is the condition that column col of messages alias a holds
// one of addrs: a bare address, or one in angle brackets. Never NULL.
func ownAddrSQL(a, col string, addrs []string) (string, []any) {
	var parts []string
	var args []any
	for _, addr := range addrs {
		if k := gomail.AddrKey(addr); k != "" {
			parts = append(parts, "instr(lower("+a+"."+col+"), ?) > 0", "lower(trim("+a+"."+col+")) = ?")
			args = append(args, "<"+k+">", k)
		}
	}
	if len(parts) == 0 {
		return "0", nil
	}
	return "COALESCE(" + strings.Join(parts, " OR ") + ", 0)", args
}

// rewrittenSQL is the condition that messages alias a is From one of
// addrs but has a Reply-To that is none of them: mail a list sent through
// the user's address (fromSelf's rewritten), never NULL.
func rewrittenSQL(a string, addrs []string) (string, []any) {
	from, args := ownAddrSQL(a, "from_addr", addrs)
	reply, rargs := ownAddrSQL(a, "reply_to", addrs)
	return "(" + from + " AND COALESCE(trim(" + a + ".reply_to), '') != '' AND NOT " + reply + ")", append(args, rargs...)
}

// fromSelf reports whether mail from from with Reply-To replyTo ("" none)
// is the user's own at the addresses whose AddrKeys are keys, as
// mail.FromSelf decides it: From one of them, with no Reply-To or one of
// them too. rewritten is mail From one of them whose Reply-To is someone
// else's: a list (Google Groups rewriting the sender for DMARC) sent it
// through the user's address, so it is the other person's mail, though
// Gmail files it in Sent.
func fromSelf(keys map[string]bool, from, replyTo string) (own, rewritten bool) {
	if !keys[gomail.AddrKey(from)] {
		return false, false
	}
	if strings.TrimSpace(replyTo) == "" || keys[gomail.AddrKey(replyTo)] {
		return true, false
	}
	return false, true
}

// isReply is whether a draft of mode answers a message.
func isReply(mode string) bool { return mode == "reply" || mode == "reply_all" }

// groupCc is the Cc of a reply sent as id (nil: as the account's own
// address): cc with the identity's address added when the identity is shown
// as a mailbox, so the others who read its group see the answer (ADR 0055),
// unless to or cc has it already.
func groupCc(to, cc []string, id *Identity) []string {
	if id == nil || id.Mailbox == MailboxOff || isOneOf(id.Email, to) || isOneOf(id.Email, cc) {
		return cc
	}
	return append(slices.Clone(cc), id.Email)
}

// switchGroupCc is a reply's Cc when it changes from identity was to now
// (nil: the account's own address): was's group address leaves it, as
// groupCc put it there, and now's comes in (groupCc).
func switchGroupCc(to, cc []string, was, now *Identity) []string {
	if was != nil && was.Mailbox != MailboxOff && (now == nil || gomail.AddrKey(now.Email) != gomail.AddrKey(was.Email)) {
		k := gomail.AddrKey(was.Email)
		cc = slices.DeleteFunc(slices.Clone(cc), func(a string) bool { return gomail.AddrKey(a) == k })
	}
	return groupCc(to, cc, now)
}
