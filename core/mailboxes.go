package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
)

// This file holds a 发件身份 shown as a mailbox of its account (ADR 0052),
// and the rule that tells the user's own mail from mail a list sent through
// one of their addresses.

// An identity's Mailbox (ADR 0052): whether the sidebar shows its mail as a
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

// listIDOf is the list a List-ID header names, lowercased: the part in
// angle brackets ("Contact <contact.example.com>": contact.example.com),
// else the whole value.
func listIDOf(h string) string {
	id := strings.ToLower(strings.TrimSpace(h))
	if i := strings.LastIndexByte(id, '<'); i >= 0 {
		id = strings.TrimSuffix(id[i+1:], ">")
	}
	return strings.TrimSpace(id)
}

// jsonText is s as encoding/json writes it inside a JSON string, without
// the quotes: <, > and & as \u003c, \u003e and \u0026.
func jsonText(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

// mailboxMatch is the condition that messages alias a was sent to one of
// addrs, in To or Cc, or through its mailing list (List-ID): never NULL.
// to_addrs and cc_addrs are JSON lists of header addresses, so the address
// is one whole element ("a@b") or ends one in angle brackets (written
// \u003ca@b\u003e by encoding/json, then the element's closing quote):
// an address in a display name ("Accounts <a@b>" <c@d>) is neither, and
// a@b is not xa@b. The List-ID must end with the list's id in brackets, or
// be it. mailboxKeys is the same test in Go.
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
			args = append(args, `"`+jsonText(k)+`"`, jsonText("<"+k+">")+`"`, "<"+k+`>"`)
		}
		if l := listKey(k); l != "" {
			parts = append(parts, "lower(trim("+a+".list_id)) = ?", "substr(lower(trim("+a+".list_id)), ?) = ?")
			args = append(args, l, -len("<"+l+">"), "<"+l+">")
		}
	}
	if len(parts) == 0 {
		return "0", nil
	}
	return "COALESCE(" + strings.Join(parts, " OR ") + ", 0)", args
}

// mailboxKeys are the AddrKeys of a message's To and Cc (JSON lists) and
// the list its List-ID names: what mailboxMatch tests, parsed.
func mailboxKeys(to, cc, listID string) (map[string]bool, string) {
	keys := map[string]bool{}
	for _, h := range append(jsonList(to), jsonList(cc)...) {
		if k := gomail.AddrKey(h); k != "" {
			keys[k] = true
		}
	}
	return keys, listIDOf(listID)
}

// inMailbox is whether a message with mailboxKeys keys and list belongs to
// the mailbox of identity address addr.
func inMailbox(keys map[string]bool, list, addr string) bool {
	k := gomail.AddrKey(addr)
	return k != "" && keys[k] || list != "" && list == listKey(k)
}

// mailboxThreads selects the conversations of the mailbox of addrs: those
// with a message shown in inboxes that matches mailboxMatch. It is not
// correlated, so a statement reads the inbox's locations for it once,
// however many conversations or messages it then tests.
func mailboxThreads(inboxes string, addrs []string) (string, []any) {
	match, args := mailboxMatch("mb", addrs)
	return "SELECT mb.thread_id FROM message_locations lmb JOIN messages mb ON mb.id = lmb.message_id WHERE lmb.folder_id IN " + inboxes +
		" AND lmb.shown AND mb.thread_id IS NOT NULL AND " + match, args
}

// mailboxThread is the condition that the conversation of messages alias m
// belongs to the mailbox of addrs, m standing alone when it has none: never
// NULL. m is in inboxes already. It is for a statement's top level, where
// SQLite reads mailboxThreads once; inside a correlated subquery it would
// read it again for each outer row, so mailboxThreadOf is the one there.
func mailboxThread(inboxes string, addrs []string) (string, []any) {
	self, args := mailboxMatch("m", addrs)
	threads, targs := mailboxThreads(inboxes, addrs)
	return "(" + self + " OR COALESCE(m.thread_id IN (" + threads + "), 0))", append(args, targs...)
}

// mailboxThreadOf is mailboxThread as a correlated test of m's own
// conversation: m, or another of its messages shown in inboxes, matches.
// It reads m's conversation only, so it suits a test made for each of
// many rows (a folder view's candidates).
func mailboxThreadOf(inboxes string, addrs []string) (string, []any) {
	self, args := mailboxMatch("m", addrs)
	other, oargs := mailboxMatch("mb", addrs)
	return "(" + self + " OR EXISTS (SELECT 1 FROM messages mb WHERE mb.thread_id = m.thread_id AND mb.id != m.id AND EXISTS (SELECT 1 FROM message_locations lmb WHERE lmb.message_id = mb.id AND lmb.shown AND lmb.folder_id IN " +
		inboxes + ") AND " + other + "))", append(args, oargs...)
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

// listQuery is what a view lists: cond on messages alias m (with args),
// and threads, "" or a condition on threads alias t (with threadArgs) that
// ListThreads starts from instead of walking every conversation; with it,
// inThread (inArgs) is what a message of such a conversation must meet to
// list it, cond without what threads already holds.
// inbox, when not 0, is the one inbox folder all of the view's mail is in:
// ListMessages pages by its locations.
type listQuery struct {
	cond, threads, inThread  string
	args, threadArgs, inArgs []any
	inbox                    int64
}

// identityViewCond is the listQuery of identity id's mailbox (IdentityView),
// without notPurgedCond: its account's conversations in mailboxThreads.
func (s *Service) identityViewCond(ctx context.Context, id int64) (listQuery, error) {
	i, err := s.identity(ctx, id, 0)
	if err != nil {
		return listQuery{}, err
	}
	inboxes, err := s.inboxFolders(ctx, i.AccountID)
	if err != nil {
		return listQuery{}, err
	}
	in := idList(inboxes)
	thread, args := mailboxThread(in, []string{i.Email})
	threads, targs := mailboxThreads(in, []string{i.Email})
	var inbox int64
	if len(inboxes) == 1 {
		inbox = inboxes[0]
	}
	return listQuery{
		cond: "m.account_id = ? AND " + shownIn(in) + " AND " + thread, args: append([]any{i.AccountID}, args...),
		threads: "t.account_id = ? AND t.id IN (" + threads + ")", threadArgs: append([]any{i.AccountID}, targs...),
		inThread: "m.account_id = ? AND " + shownIn(in), inArgs: []any{i.AccountID},
		inbox: inbox,
	}, nil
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
		hidden, args, err := s.inboxHidden(ctx, acc)
		if err != nil || hidden == "" {
			return "", nil, err
		}
		return "NOT " + hidden, args, nil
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

// inboxHidden is the condition on messages alias m, shown in the account's
// inbox, of the mail its inbox view leaves out, "" for none: the
// conversations of its identities whose Mailbox is only, and those of the
// SimpleLogin mailbox when it is only (ADR 0053). A folder view tests it on
// each candidate, so it reads each candidate's conversation only
// (mailboxThreadOf, slThreadOf).
func (s *Service) inboxHidden(ctx context.Context, acc int64) (string, []any, error) {
	only, err := s.mailboxAddrs(ctx, acc, MailboxOnly)
	if err != nil {
		return "", nil, err
	}
	slMode, domains, err := s.simpleLoginBox(ctx)
	if err != nil {
		return "", nil, err
	}
	arMode, err := s.appleRelayMode(ctx)
	if err != nil || len(only) == 0 && slMode != MailboxOnly && arMode != MailboxOnly {
		return "", nil, err // reads no folder for an account with none
	}
	inboxes, err := s.inboxFolders(ctx, acc)
	if err != nil {
		return "", nil, err
	}
	in := idList(inboxes)
	var parts []string
	var args []any
	if len(only) > 0 {
		thread, targs := mailboxThreadOf(in, only)
		parts, args = append(parts, thread), append(args, targs...)
	}
	if slMode == MailboxOnly {
		thread, targs := slThreadOf(in, domains)
		parts, args = append(parts, thread), append(args, targs...)
	}
	if arMode == MailboxOnly { // the Apple relay mailbox (ADR 0062)
		thread, targs := arThreadOf(in)
		parts, args = append(parts, thread), append(args, targs...)
	}
	return "(" + strings.Join(parts, " OR ") + ")", args, nil
}

// listCond is the listQuery of view v: viewCond, plus a folder's
// folderCond, an identity's mailbox (IdentityView) or the SimpleLogin
// mailbox (SimpleLoginView, ADR 0053).
func (s *Service) listCond(ctx context.Context, v View) (listQuery, error) {
	if acc, alias, ok := simpleLoginViewOf(v); ok {
		q, err := s.simpleLoginViewCond(ctx, acc, alias)
		q.cond += " AND " + notPurgedCond
		q.inThread += " AND " + notPurgedCond
		return q, err
	}
	if acc, alias, ok := appleRelayViewOf(v); ok { // ADR 0062
		q, err := s.appleRelayViewCond(ctx, acc, alias)
		q.cond += " AND " + notPurgedCond
		q.inThread += " AND " + notPurgedCond
		return q, err
	}
	if id, ok := identityViewOf(v); ok {
		q, err := s.identityViewCond(ctx, id)
		q.cond += " AND " + notPurgedCond
		q.inThread += " AND " + notPurgedCond
		return q, err
	}
	cond, args, err := viewCond(v)
	if err != nil {
		return listQuery{}, err
	}
	extra, eargs, err := s.folderCond(ctx, v.FolderID)
	if err != nil {
		return listQuery{}, err
	}
	if extra != "" {
		cond, args = cond+" AND "+extra, append(args, eargs...)
	}
	return listQuery{cond: cond, args: args}, nil
}

// mailboxSL is the SimpleLogin mailbox as mailboxCounts counts it (ADR
// 0053): its mode (MailboxOff: not counted) and the domains a believed
// forward comes from.
type mailboxSL struct {
	mode    string
	domains []string
	// apple is the Apple relay mailbox's mode (ADR 0062); "" and MailboxOff
	// do not count it.
	apple string
}

// mailboxCount is what mailboxCounts reads of an account's unread inbox
// mail: by identity shown as a mailbox, by inbox folder what it leaves to
// identities whose Mailbox is only and to the SimpleLogin mailbox when it
// is only, and by SimpleLogin alias.
type mailboxCount struct {
	perID     map[int64]int
	perFolder map[int64]int
	perAlias  map[string]int
	// perRelay is by Apple relay alias, appleRelayUnknown for relayed mail
	// that names none (ADR 0062).
	perRelay map[string]int
}

// mailboxCounts reads, in one pass over the account's unread mail in its
// inbox, the unread of each identity of ids shown as a mailbox, of each
// alias of the SimpleLogin mailbox sl, and the unread each inbox folder
// leaves to only mailboxes: what MailboxUnread, SimpleLoginMailboxes and
// ListFolders report. It reads the unread inbox mail,
// then once each the inbox mail of their conversations, so its cost follows
// unread mail, not the account's history. A conversation belongs to an
// alias when one of its inbox messages is a believed forward through it.
func (s *Service) mailboxCounts(ctx context.Context, accountID int64, ids []Identity, sl mailboxSL) (mailboxCount, error) {
	var boxes []Identity
	for _, i := range ids {
		if i.AccountID == accountID && i.Mailbox != MailboxOff {
			boxes = append(boxes, i)
		}
	}
	out := mailboxCount{perID: map[int64]int{}, perFolder: map[int64]int{}, perAlias: map[string]int{}, perRelay: map[string]int{}}
	slOn := sl.mode != MailboxOff && len(sl.domains) > 0
	arOn := sl.apple != "" && sl.apple != MailboxOff
	if len(boxes) == 0 && !slOn && !arOn {
		return out, nil
	}
	inboxes, err := s.inboxFolders(ctx, accountID)
	if err != nil || len(inboxes) == 0 {
		return out, err
	}
	in := idList(inboxes)
	slCol, slArgs := "NULL", []any(nil)
	if slOn {
		trust, targs := slTrusted("f", sl.domains)
		slCol, slArgs = "(SELECT f.alias FROM simplelogin_mail f WHERE f.message_id = m.id AND "+trust+" LIMIT 1)", targs
	}
	arCol := "NULL"
	if arOn {
		arCol = arAliasCol
	}
	unread, err := s.db.Query(ctx, `SELECT m.id, COALESCE(m.thread_id, 0), m.to_addrs, m.cc_addrs, m.list_id,
		(SELECT group_concat(l.folder_id) FROM message_locations l WHERE l.message_id = m.id AND l.shown AND l.folder_id IN `+in+`), `+slCol+`, `+arCol+`
		FROM messages m WHERE m.account_id = ? AND instr(m.flags, '\Seen') = 0 AND `+shownIn(in)+" AND "+notPurgedCond, append(slArgs, accountID)...)
	if err != nil {
		return out, err
	}
	// The identities each conversation belongs to: any of its inbox messages
	// sent to them. A message with no conversation stands alone.
	matched := func(to, cc, list string) map[int64]bool {
		keys, l := mailboxKeys(to, cc, list)
		got := map[int64]bool{}
		for _, i := range boxes {
			if inMailbox(keys, l, i.Email) {
				got[i.ID] = true
			}
		}
		return got
	}
	byThread := map[int64]map[int64]bool{}
	aliasOf := map[int64]string{} // a conversation's SimpleLogin alias, "" none
	relayOf := map[int64]string{} // its Apple relay alias, "" none
	var threads []int64
	for _, r := range unread.Values {
		if t := store.Int(r[1]); t != 0 && byThread[t] == nil {
			byThread[t] = map[int64]bool{}
			threads = append(threads, t)
		}
	}
	if len(threads) > 0 {
		rows, err := s.db.Query(ctx, "SELECT m.thread_id, m.to_addrs, m.cc_addrs, m.list_id, "+slCol+", "+arCol+" FROM messages m WHERE m.thread_id IN (SELECT value FROM json_each(?)) AND "+
			shownIn(in), append(slArgs, intList(threads))...)
		if err != nil {
			return out, err
		}
		for _, r := range rows.Values {
			t := store.Int(r[0])
			for id := range matched(store.Str(r[1]), store.Str(r[2]), store.Str(r[3])) {
				byThread[t][id] = true
			}
			if a := store.Str(r[4]); a != "" && aliasOf[t] == "" {
				aliasOf[t] = a
			}
			if a := store.Str(r[5]); a != "" && relayOf[t] == "" {
				relayOf[t] = a
			}
		}
	}
	only := map[int64]bool{}
	for _, i := range boxes {
		only[i.ID] = i.Mailbox == MailboxOnly
	}
	for _, r := range unread.Values {
		t := store.Int(r[1])
		got := byThread[t]
		alias, relay := aliasOf[t], relayOf[t]
		if t == 0 {
			got, alias, relay = matched(store.Str(r[2]), store.Str(r[3]), store.Str(r[4])), store.Str(r[6]), store.Str(r[7])
		}
		folders := scanFolderIDs(r[5])
		hidden := false
		for id := range got {
			out.perID[id] += len(folders)
			hidden = hidden || only[id]
		}
		if alias != "" && slOn {
			out.perAlias[alias] += len(folders)
			hidden = hidden || sl.mode == MailboxOnly
		}
		if relay != "" && arOn {
			out.perRelay[relay] += len(folders)
			hidden = hidden || sl.apple == MailboxOnly
		}
		if hidden {
			for _, f := range folders {
				out.perFolder[f]++
			}
		}
	}
	return out, nil
}

// hideMailboxUnread moves, in the account's inbox counts in fs, the unread
// mail of its identities whose Mailbox is only, and of the SimpleLogin
// mailbox when it is only (ADR 0053), from Unread to MailboxUnread: their
// rows count it. It reads no mail for an account without one.
func (s *Service) hideMailboxUnread(ctx context.Context, accountID int64, fs []Folder) error {
	ids, err := s.ListIdentities(ctx, accountID)
	if err != nil {
		return err
	}
	mode, domains, err := s.simpleLoginBox(ctx)
	if err != nil {
		return err
	}
	apple, err := s.appleRelayMode(ctx)
	if err != nil || mode != MailboxOnly && apple != MailboxOnly && !slices.ContainsFunc(ids, func(i Identity) bool { return i.Mailbox == MailboxOnly }) {
		return err
	}
	c, err := s.mailboxCounts(ctx, accountID, ids, mailboxSL{mode: mode, domains: domains, apple: apple})
	if err != nil {
		return err
	}
	for i := range fs {
		if fs[i].Role == "inbox" {
			n := min(c.perFolder[fs[i].ID], fs[i].Unread)
			fs[i].Unread, fs[i].MailboxUnread = fs[i].Unread-n, n
		}
	}
	return nil
}

// hideListMailFromSent takes out of the account's Sent count in fs the
// unread mail a list sent through one of its addresses that is in the
// inbox too: Sent does not list it (folderCond). Only an account with
// identities can have such mail; it reads its unread mail only.
func (s *Service) hideListMailFromSent(ctx context.Context, accountID int64, fs []Folder) error {
	sent, _, err := mailsync.RoleFolder(ctx, s.db, accountID, "sent")
	if err != nil || sent == 0 {
		return err
	}
	i := slices.IndexFunc(fs, func(f Folder) bool { return f.ID == sent })
	if i < 0 || fs[i].Unread == 0 {
		return nil
	}
	addrs, err := s.accountAddresses(ctx, accountID)
	if err != nil || len(addrs) < 2 { // the account's own address alone: no identity
		return err
	}
	inboxes, err := s.inboxFolders(ctx, accountID)
	if err != nil {
		return err
	}
	rewritten, args := rewrittenSQL("m", addrs)
	rows, err := s.db.Query(ctx, `SELECT count(*) FROM messages m WHERE m.account_id = ? AND instr(m.flags, '\Seen') = 0 AND `+
		shownIn(idList([]int64{sent}))+" AND "+shownIn(idList(inboxes))+" AND "+notPurgedCond+" AND "+rewritten, append([]any{accountID}, args...)...)
	if err != nil {
		return err
	}
	fs[i].Unread = max(fs[i].Unread-int(store.Int(rows.Values[0][0])), 0)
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
	done := map[int64]bool{}
	for _, i := range ids {
		if i.Mailbox == MailboxOff || done[i.AccountID] {
			continue
		}
		done[i.AccountID] = true
		c, err := s.mailboxCounts(ctx, i.AccountID, ids, mailboxSL{mode: MailboxOff})
		if err != nil {
			return nil, err
		}
		for _, j := range ids {
			if j.AccountID == i.AccountID && j.Mailbox != MailboxOff {
				out[j.ID] = c.perID[j.ID]
			}
		}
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
// addrs but has a List-ID and a Reply-To that is none of them: mail a list
// sent through the user's address (fromSelf's rewritten), never NULL.
func rewrittenSQL(a string, addrs []string) (string, []any) {
	from, args := ownAddrSQL(a, "from_addr", addrs)
	reply, rargs := ownAddrSQL(a, "reply_to", addrs)
	return "(" + from + " AND COALESCE(trim(" + a + ".reply_to), '') != '' AND " + listRewroteSQL(a) + " AND NOT " + reply + ")", append(args, rargs...)
}

// listRewroteSQL is mail.ListRewrote on messages alias a: a List-ID, and a
// Reply-To that is not the list's own address. Never NULL.
func listRewroteSQL(a string) string {
	l := "lower(trim(COALESCE(" + a + ".list_id, '')))"
	id := "trim(rtrim(CASE WHEN instr(" + l + ", '<') > 0 THEN substr(" + l + ", instr(" + l + ", '<') + 1) ELSE " + l + " END, '>'))"
	return "(" + id + " != '' AND replace(lower(" + bareAddr("COALESCE("+a+".reply_to, '')") + "), '@', '.') != " + id + ")"
}

// fromSelf reports whether mail from from with Reply-To replyTo and
// List-ID listID ("" none) is the user's own at the addresses whose
// AddrKeys are keys: From one of them. rewritten is such mail that a list
// (Google Groups rewriting the sender for DMARC) sent through the user's
// address: it has a List-ID and a Reply-To someone else's, the real sender,
// so it is the other person's mail, though Gmail files it in Sent. Without
// a List-ID a Reply-To elsewhere is the user's choice (an identity's, or
// one typed in compose), and the mail stays theirs.
func fromSelf(keys map[string]bool, from, replyTo, listID string) (own, rewritten bool) {
	if !keys[gomail.AddrKey(from)] {
		return false, false
	}
	if !gomail.ListRewrote(replyTo, listID) || strings.TrimSpace(replyTo) == "" || keys[gomail.AddrKey(replyTo)] {
		return true, false
	}
	return false, true
}

// addrKeys is the AddrKeys of addrs, as fromSelf takes them.
func addrKeys(addrs []string) map[string]bool {
	out := make(map[string]bool, len(addrs))
	for _, a := range addrs {
		if k := gomail.AddrKey(a); k != "" {
			out[k] = true
		}
	}
	return out
}

// isReply is whether a draft of mode answers a message.
func isReply(mode string) bool { return mode == "reply" || mode == "reply_all" }

// groupCc is the Cc of a reply sent as id (nil: as the account's own
// address): cc with the identity's address added when the identity is shown
// as a mailbox, so the others who read its group see the answer (ADR 0052),
// unless to or cc has it already. added is the address it put there, ""
// for none: the draft records it (drafts.group_cc), so a From switch takes
// out only what it added.
func groupCc(to, cc []string, id *Identity) (out []string, added string) {
	if id == nil || id.Mailbox == MailboxOff || isOneOf(id.Email, to) || isOneOf(id.Email, cc) {
		return cc, ""
	}
	return append(slices.Clone(cc), id.Email), id.Email
}

// switchGroupCc is a reply's Cc when it is sent as now (nil: the account's
// own address), auto being the address groupCc put in it before ("":
// none): auto leaves Cc unless now still asks for it, and now's comes in
// (groupCc). A Cc the user typed stays.
func switchGroupCc(to, cc []string, auto string, now *Identity) (out []string, added string) {
	k := gomail.AddrKey(auto)
	if k != "" {
		if now != nil && now.Mailbox != MailboxOff && gomail.AddrKey(now.Email) == k && isOneOf(auto, cc) {
			return cc, auto // still the group's: it stays, still recorded
		}
		cc = slices.DeleteFunc(slices.Clone(cc), func(a string) bool { return gomail.AddrKey(a) == k })
	}
	return groupCc(to, cc, now)
}
