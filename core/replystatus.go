package core

import (
	"context"
	"maps"
	"slices"
	"strings"

	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
)

// 回复状态 (ADR 0031), as a thread's status in a view.
const (
	ReplyStatusUnreplied = "unreplied" // the newest mail is direct, from someone else, and has no reply
	ReplyStatusWaiting   = "waiting"   // the newest mail is the user's, or a reply queued after it
)

// replyStatusDays is how far back 回复状态 reads: a new view for a long-time
// customer must not count years of old conversations as needing a reply.
const replyStatusDays = 30

// replyStatus is a conversation's state now. NewReply marks mail newer than
// the conversation's last archive; Since is when the user's last mail or reply
// was sent, for ReplyStatusWaiting. Settled is the date of the latest reply
// (here, synced or flagged elsewhere) or archive (here or elsewhere): mail of
// that date or older has been dealt with, so its 期限 is no longer in effect.
// Newest is the conversation's newest counted message.
type replyStatus struct {
	Kind     string
	NewReply bool
	Since    int64
	Settled  int64
	Newest   int64
}

// logicalMail is one message of a conversation, however many folders hold it.
type logicalMail struct {
	mid               string
	id, date          int64
	from, replyTo     string
	listID, listUnsub string // listHeadersRead: read only where directMail asks
	auto, precedence  string // listHeadersRead too
	to, cc            []string
	roles             []string
	answered          bool
}

// waits is whether the conversation of msgs is put away until a time (ADR
// 0076) and none of it is in the inbox: it asks nothing of the user until then.
func waits(msgs map[string]*logicalMail) bool {
	away := false
	for _, m := range msgs {
		if m.in("inbox") {
			return false
		}
		away = away || m.in(mailsync.RoleSnoozed)
	}
	return away
}

func (m *logicalMail) in(role string) bool { return slices.Contains(m.roles, role) }

// counted is whether the message counts in a conversation: it has a copy
// outside trash, junk and drafts.
func (m *logicalMail) counted() bool {
	return slices.ContainsFunc(m.roles, func(r string) bool { return r != "trash" && r != "junk" && r != "drafts" })
}

// folderRow is a folder as folderRoleSQL reads it.
type folderRow struct {
	id, account    int64
	role, override string
}

// folderRows reads every folder's detected role and the role the user gave it.
func (s *Service) folderRows(ctx context.Context) ([]folderRow, error) {
	rows, err := s.db.Query(ctx, "SELECT id, account_id, role, role_override FROM folders")
	if err != nil {
		return nil, err
	}
	out := make([]folderRow, len(rows.Values))
	for i, r := range rows.Values {
		out[i] = folderRow{id: store.Int(r[0]), account: store.Int(r[1]), role: store.Str(r[2]), override: store.Str(r[3])}
	}
	return out, nil
}

// withArchive is the accounts that have an archive folder of their own, so
// that All Mail never stands in for it.
func withArchive(folders []folderRow) map[int64]bool {
	out := map[int64]bool{}
	for _, f := range folders {
		if f.override == "archive" || f.override == "" && f.role == "archive" {
			out[f.account] = true
		}
	}
	return out
}

// rolesOf is each folder's role as folderRoleSQL gives it, All Mail
// standing in for archive with no regard to the copies a message has.
func rolesOf(folders []folderRow) map[int64]string {
	hasArchive := withArchive(folders)
	out := make(map[int64]string, len(folders))
	for _, f := range folders {
		role := f.role
		switch {
		case f.override != "":
			role = f.override
		case role == "all" && !hasArchive[f.account]:
			role = "archive"
		}
		out[f.id] = role
	}
	return out
}

// folderRoles is rolesOf every folder.
func (s *Service) folderRoles(ctx context.Context) (map[int64]string, error) {
	folders, err := s.folderRows(ctx)
	if err != nil {
		return nil, err
	}
	return rolesOf(folders), nil
}

// sentMailRead is how much of the newest sent mail mailPeople reads.
const sentMailRead = 5000

// mailPeople is who the user is and who they write to, as their mail shows.
type mailPeople struct {
	own    map[string]bool // by ownKey: the accounts' addresses, and the aliases their sent mail came from
	known  map[string]bool // by gomail.AddrKey: who their sent mail went to
	groups map[string]bool // by listKey: the mailing lists at their 发件身份' addresses (a Google Group's List-ID)
}

// ownKey is an address as its mailbox knows it: without a +tag, and without
// the dots Gmail ignores.
func ownKey(addr string) string {
	local, domain, ok := strings.Cut(gomail.AddrKey(addr), "@")
	if !ok {
		return local
	}
	local, _, _ = strings.Cut(local, "+")
	if domain == "gmail.com" || domain == "googlemail.com" {
		local, domain = strings.ReplaceAll(local, ".", ""), "gmail.com"
	}
	return local + "@" + domain
}

func (s *Service) mailPeople(ctx context.Context, roles map[int64]string) (mailPeople, error) {
	own, err := s.ownAddresses(ctx)
	if err != nil {
		return mailPeople{}, err
	}
	sent, err := s.sentMailPeople(ctx, roles)
	if err != nil {
		return mailPeople{}, err
	}
	p := sent.with(own)
	p.groups, err = s.ownGroups(ctx)
	return p, err
}

// sentPeople is what the newest Sent mail says of mailPeople: the addresses
// it came from (own) and went to (known).
type sentPeople struct {
	own, known map[string]bool
}

// with is mailPeople of the accounts' addresses own (by
// ownKey) and the Sent mail of p. It makes new maps: the reply cache hands
// them out.
func (p sentPeople) with(own map[string]bool) mailPeople {
	out := mailPeople{own: maps.Clone(own), known: p.known}
	if out.own == nil {
		out.own = map[string]bool{}
	}
	if out.known == nil {
		out.known = map[string]bool{}
	}
	maps.Copy(out.own, p.own)
	return out
}

// ownAddresses is the accounts' and their 发件身份' addresses, by ownKey.
func (s *Service) ownAddresses(ctx context.Context) (map[string]bool, error) {
	acc, err := s.db.Query(ctx, ownEmails)
	if err != nil {
		return nil, err
	}
	own := make(map[string]bool, len(acc.Values))
	for _, r := range acc.Values {
		own[ownKey(store.Str(r[0]))] = true
	}
	return own, nil
}

// ownGroups is the mailing lists at the 发件身份' addresses, by listKey (a
// Google Group's List-ID, ADR 0052). Read on each call: it only decides at
// eval time, so a change needs no new facts.
func (s *Service) ownGroups(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.Query(ctx, "SELECT email FROM identities")
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range rows.Values {
		if l := listKey(store.Str(r[0])); l != "" {
			out[l] = true
		}
	}
	return out, nil
}

// listIDIfReplyTo is the List-ID of messages m where it has a Reply-To, else
// none: all fromSelf needs, and list_id, after the bodies in a messages row, is
// read only for the mail that has one.
const listIDIfReplyTo = "CASE WHEN COALESCE(m.reply_to, '') != '' THEN COALESCE(m.list_id, '') ELSE '' END"

// sentMailPeople reads the newest sentMailRead messages of the Sent folders
// of roles.
func (s *Service) sentMailPeople(ctx context.Context, roles map[int64]string) (sentPeople, error) {
	p := sentPeople{own: map[string]bool{}, known: map[string]bool{}}
	var sent []int64
	for id, r := range roles {
		if r == "sent" {
			sent = append(sent, id)
		}
	}
	if len(sent) == 0 {
		return p, nil
	}
	// To the mcp role, only the sent mail in its scope says who the user wrote to.
	rows, err := s.db.Query(ctx, `SELECT m.from_addr, m.to_addrs, m.cc_addrs, m.reply_to, `+listIDIfReplyTo+`
		FROM message_locations l JOIN messages m ON m.id = l.message_id
		WHERE l.folder_id IN (SELECT value FROM json_each(?)) AND l.shown = 1 AND `+s.accessScope(ctx).messages("m")+`
		ORDER BY l.date DESC LIMIT ?`, intList(sent), sentMailRead)
	if err != nil {
		return p, err
	}
	for _, r := range rows.Values {
		// A list's mail Gmail filed in Sent (fromSelf's rewritten: a List-ID,
		// and a Reply-To that is not the From, which Sent mail is the user's):
		// not the user's writing.
		if replyTo := store.Str(r[3]); gomail.ListRewrote(replyTo, store.Str(r[4])) && strings.TrimSpace(replyTo) != "" && ownKey(replyTo) != ownKey(store.Str(r[0])) {
			continue
		}
		p.own[ownKey(store.Str(r[0]))] = true
		for _, a := range append(jsonList(store.Str(r[1])), jsonList(store.Str(r[2]))...) {
			p.known[gomail.AddrKey(a)] = true
		}
	}
	return p, nil
}

// fromSelf is core's fromSelf on the user's addresses: own is mail from one
// of them; rewritten is such mail that a list sent through the user's
// address (a List-ID, and a Reply-To someone else's).
func (p mailPeople) fromSelf(from, replyTo, listID string) (own, rewritten bool) {
	if !p.own[ownKey(from)] {
		return false, false
	}
	if !gomail.ListRewrote(replyTo, listID) || strings.TrimSpace(replyTo) == "" || p.own[ownKey(replyTo)] {
		return true, false
	}
	return false, true
}

// mine is whether m is the user's: from them (fromSelf), or in Sent unless
// a list sent it through their address (Gmail files that in Sent too).
func (p mailPeople) mine(m *logicalMail) bool {
	own, rewritten := p.fromSelf(m.from, m.replyTo, m.listID)
	return own || m.in("sent") && !rewritten
}

// ownList is whether a List-ID is the mailing list at one of the user's
// 发件身份 addresses (a Google Group they answer as): its mail is written
// to them, not to a list they read.
func (p mailPeople) ownList(listID string) bool {
	id := listIDOf(listID)
	return id != "" && p.groups[id]
}

// replyStatuses computes the 回复状态 of every conversation that has any: they
// are read, never stored, so that the passage of time needs no job. Only those
// active in the last replyStatusDays days can have one. The reply cache
// (replycache.go) keeps what they read from the mail.
func (s *Service) replyStatuses(ctx context.Context, now int64) (map[int64]replyStatus, error) {
	statuses, _, _, err := s.replyStatusesCached(ctx, now, nil, true)
	return statuses, err
}

// threadReplyStatuses is replyStatuses of threadIDs only, as replyStatuses
// has them: a conversation's status reads its own mail, archive mark and
// replies, and mailPeople. The reader asks it for every message it opens,
// so it must not read the whole mailbox: a cache that needs a full read
// leaves it to read these conversations alone.
func (s *Service) threadReplyStatuses(ctx context.Context, now int64, threadIDs ...int64) (map[int64]replyStatus, error) {
	if len(threadIDs) == 0 {
		return map[int64]replyStatus{}, nil
	}
	statuses, _, _, err := s.replyStatusesCached(ctx, now, threadIDs, false)
	return statuses, err
}

// replyStatusesOf is replyStatuses of the conversations in (nil: every
// one) read from the mail, with the folder roles and mailPeople given.
func (s *Service) replyStatusesOf(ctx context.Context, now int64, roles map[int64]string, people mailPeople, in []int64) (map[int64]replyStatus, error) {
	cutoff := now - replyStatusDays*86400
	// To the mcp role a conversation is its mail in the scope: a reply outside it never shows in its status.
	cond, args := "t.last_date >= ? AND "+s.accessScope(ctx).messages("m"), []any{cutoff}
	if in != nil {
		// Driven from the threads by id, then messages_thread: the date
		// condition holds for all of a conversation's mail or none, as in
		// the full read.
		cond, args = "t.id IN (SELECT value FROM json_each(?)) AND "+cond, []any{intList(in), cutoff}
	}
	facts, err := s.replyFactsOf(ctx, roles, people, cond, args...)
	if err != nil {
		return nil, err
	}
	return s.evalReplyFacts(ctx, now, people, facts, in)
}

// logicalMails is the mail of the conversations whose messages m (joined to
// their thread t) meet cond, by conversation, without listHeadersRead.
func (s *Service) logicalMails(ctx context.Context, roles map[int64]string, cond string, args ...any) (map[int64]map[string]*logicalMail, error) {
	threads, _, err := s.logicalMailsLast(ctx, roles, cond, args...)
	return threads, err
}

// logicalMailsLast is logicalMails, and each conversation's last_date.
func (s *Service) logicalMailsLast(ctx context.Context, roles map[int64]string, cond string, args ...any) (map[int64]map[string]*logicalMail, map[int64]int64, error) {
	rows, err := s.db.Query(ctx, logicalMailsSQL(cond), args...)
	if err != nil {
		return nil, nil, err
	}
	threads := map[int64]map[string]*logicalMail{}
	last := map[int64]int64{}
	for _, r := range rows.Values {
		tid, id, mid := store.Int(r[0]), store.Int(r[1]), store.Str(r[2])
		key := "\x00" + store.Str(r[1])
		if threads[tid] == nil {
			threads[tid] = map[string]*logicalMail{}
			last[tid] = store.Int(r[10])
		}
		m := threads[tid][key]
		if m == nil {
			m = &logicalMail{mid: mid, id: id, date: store.Int(r[3]), from: store.Str(r[4]), to: jsonList(store.Str(r[5])), cc: jsonList(store.Str(r[6])),
				replyTo: store.Str(r[7]), listID: store.Str(r[11])}
			threads[tid][key] = m
		}
		for _, folder := range scanFolderIDs(r[9]) {
			m.roles = append(m.roles, roles[folder])
		}
		m.answered = m.answered || strings.Contains(store.Str(r[8]), `\Answered`)
	}
	return threads, last, nil
}

// logicalMailsSQL is the query logicalMails runs with cond. Its columns all
// come before the bodies in a messages row (CREATE TABLE messages), so a
// row's body overflow pages are never read; listHeadersRead reads the columns
// added after them. CROSS JOIN keeps threads outer: the date condition reads
// the threads, then messages_thread gives each conversation's mail.
// With a plain JOIN, ORDER BY m.id made SQLite scan every message row in id
// order, a read of the whole table that the page cache does not hold.
func logicalMailsSQL(cond string) string {
	return `SELECT m.thread_id, m.id, COALESCE(m.message_id, ''), COALESCE(m.date, 0), m.from_addr, m.to_addrs, m.cc_addrs, m.reply_to,
		m.flags, ` + shownFolders + `, COALESCE(t.last_date, 0), ` + listIDIfReplyTo + ` FROM threads t CROSS JOIN messages m ON m.thread_id = t.id
		WHERE ` + cond + ` AND ` + notPurgedCond + ` ORDER BY m.id`
}

// listHeadersRead reads the list and automation headers of msgs, which
// directMail asks: these columns come after the bodies in a messages row, so
// reading them walks each body's overflow pages. Only the newest mail of a
// conversation that nothing else has decided on, and that directByAddrs
// leaves to the headers, needs them. It returns the ids it found.
func (s *Service) listHeadersRead(ctx context.Context, msgs []*logicalMail) (map[int64]bool, error) {
	read := make(map[int64]bool, len(msgs))
	if len(msgs) == 0 {
		return read, nil
	}
	byID := make(map[int64]*logicalMail, len(msgs))
	ids := make([]int64, len(msgs))
	for i, m := range msgs {
		byID[m.id], ids[i] = m, m.id
	}
	rows, err := s.db.Query(ctx, `SELECT id, list_id, list_unsubscribe, auto_submitted, precedence FROM messages
		WHERE id IN (SELECT value FROM json_each(?))`, intList(ids))
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Values {
		m := byID[store.Int(r[0])]
		m.listID, m.listUnsub, m.auto, m.precedence = store.Str(r[1]), store.Str(r[2]), store.Str(r[3]), store.Str(r[4])
		read[m.id] = true
	}
	return read, nil
}

// threadsIn is the condition that column col is one of threads (nil: no
// condition, "1"), and its arguments.
func threadsIn(col string, threads []int64) (string, []any) {
	if threads == nil {
		return "1", nil
	}
	return col + " IN (SELECT value FROM json_each(?))", []any{intList(threads)}
}

// repliedAt is, by conversation of threads (nil: every one), when a reply was
// last queued here (not failed). To the mcp role, only of the accounts given
// whole: of one given in part, the reply shows once its copy in a chosen
// folder does.
func (s *Service) repliedAt(ctx context.Context, threads []int64) (map[int64]int64, error) {
	in, args := threadsIn("r.thread_id", threads)
	replied, err := s.db.Query(ctx, `SELECT r.thread_id, max(r.at) FROM reply_records r LEFT JOIN outbox o ON o.id = r.outbox_id
		WHERE `+in+` AND COALESCE(o.state, '') != 'failed' AND EXISTS (SELECT 1 FROM threads t WHERE t.id = r.thread_id AND `+s.accessScope(ctx).in("t.account_id")+`)
		GROUP BY r.thread_id`, args...)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(replied.Values))
	for _, r := range replied.Values {
		out[store.Int(r[0])] = store.Int(r[1])
	}
	return out, nil
}

// settles is whether m ends the 期限 of the mail up to its date: counted mail
// that is the user's, answered, or archived elsewhere. A draft settles nothing.
func (p mailPeople) settles(m *logicalMail) bool {
	return m.counted() && (p.mine(m) || m.answered || m.in("archive") && !m.in("inbox") && !m.in(mailsync.RoleSnoozed))
}

// settled is replyStatus.Settled of a conversation with msgs, its archive
// mark and repliedAt the latest reply queued (0: none).
func settled(msgs map[string]*logicalMail, p mailPeople, mark archiveMark, repliedAt int64) int64 {
	out := repliedAt
	if mark.has {
		out = max(out, mark.date)
	}
	for _, m := range msgs {
		if p.settles(m) {
			out = max(out, m.date)
		}
	}
	return out
}

// massMailWords in the text of a stranger's mail say it went to many: the law
// asks for them. Only mail synced since list headers are kept has those.
var massMailWords = []string{"unsubscribe", "退订", "退訂", "取消订阅", "取消訂閱", "配信停止", "구독 취소", "opt out", "opt-out", "manage preferences", "email preferences", "notification settings"}

// dropMassMail takes out the conversations whose mail in strangers is mass mail.
func (s *Service) dropMassMail(ctx context.Context, out map[int64]replyStatus, strangers map[int64]int64) error {
	if len(strangers) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(strangers))
	for id := range strangers {
		ids = append(ids, id)
	}
	args := []any{intList(ids)}
	has := make([]string, len(massMailWords))
	for i, w := range massMailWords {
		has[i] = "instr(t, ?) > 0"
		args = append(args, w)
	}
	// MATERIALIZED: each body is read and lowered once, not once per word.
	rows, err := s.db.Query(ctx, "WITH b AS MATERIALIZED (SELECT id, lower(COALESCE("+bodyText("messages")+", '')) AS t FROM messages WHERE id IN (SELECT value FROM json_each(?))) SELECT id FROM b WHERE "+strings.Join(has, " OR "), args...)
	if err != nil {
		return err
	}
	for _, r := range rows.Values {
		delete(out, strangers[store.Int(r[0])])
	}
	return nil
}

// Sender addresses nobody waits for an answer from, by the words of their
// local part, split at - _ . +.
// shortcut: lists of words catch what headers don't; a model can judge the rest once AI conditions come.
var (
	// automatedWords never need a reply, whoever they are from.
	automatedWords = []string{"notification", "notifications", "notify", "alert", "alerts", "news", "newsletter", "newsletters", "update", "updates",
		"announcement", "announcements", "marketing", "promo", "promotions", "receipt", "receipts", "invoice", "invoices", "statement", "statements",
		"digest", "mailer", "daemon", "postmaster", "bounce", "bounces"}
	// roleWords can be a person, but only in answer to the user: first contact from one is a notice.
	roleWords = []string{"info", "hello", "hi", "support", "help", "service", "services", "customerservice", "accounts", "account", "billing",
		"orders", "order", "sales", "contact", "team", "admin", "security", "care", "feedback", "community"}
	// bulkSubdomains are where services send from, as the first label of an
	// address's domain. Not "mail": universities give people those.
	bulkSubdomains = []string{"email", "emails", "e-mails", "em", "mails", "news", "newsletter", "marketing", "update", "updates",
		"notification", "notifications", "notify", "message", "messages", "service"}
)

func addrWords(addr string) []string {
	local, _, _ := strings.Cut(gomail.AddrKey(addr), "@")
	return strings.FieldsFunc(local, func(r rune) bool { return r == '-' || r == '_' || r == '.' || r == '+' })
}

// automatedSender is whether addr is a machine's.
func automatedSender(addr string) bool {
	words := addrWords(addr)
	joined := strings.Join(words, "")
	return strings.Contains(joined, "noreply") || strings.Contains(joined, "donotreply") ||
		slices.ContainsFunc(words, func(w string) bool { return slices.Contains(automatedWords, w) })
}

// impersonalSender is whether addr is a role's or a mailing service's, not a person's.
func impersonalSender(addr string) bool {
	if slices.ContainsFunc(addrWords(addr), func(w string) bool { return slices.Contains(roleWords, w) }) {
		return true
	}
	_, domain, _ := strings.Cut(gomail.AddrKey(addr), "@")
	labels := strings.Split(domain, ".")
	return len(labels) >= 3 && slices.Contains(bulkSubdomains, labels[0])
}

// directMail is whether m was written to the user: to one of their addresses
// (or Bcc, with both To and Cc empty), not to a list (a group at one of
// their 发件身份 addresses is theirs, ADR 0052) and not automated. With
// engaged false, the user has had nothing to do with its sender yet, so a
// role's or a mailing service's address doesn't count either.
func directMail(m *logicalMail, p mailPeople, engaged bool) bool {
	return directByAddrs(m, p, engaged) && !(bulkHeaders(m) && !(p.ownList(m.listID) && !machineHeaders(m)))
}

// directByAddrs is directMail without the list and automation headers: false
// rules m out, true leaves the headers to decide (bulkHeaders).
func directByAddrs(m *logicalMail, p mailPeople, engaged bool) bool {
	isOwn := func(a string) bool { return p.own[ownKey(a)] }
	if len(m.to) == 0 && len(m.cc) > 0 || len(m.to) > 0 && !slices.ContainsFunc(m.to, isOwn) {
		return false
	}
	senders := []string{m.from, m.replyTo}
	if _, rewritten := p.fromSelf(m.from, m.replyTo, m.listID); rewritten {
		senders = []string{m.replyTo} // From is the user's address the list wrote in
	}
	if slices.ContainsFunc(senders, automatedSender) {
		return false
	}
	return engaged || !slices.ContainsFunc(senders, impersonalSender)
}

// bulkHeaders is whether m's headers (listHeadersRead) say a list or a machine
// sent it.
func bulkHeaders(m *logicalMail) bool {
	if m.listID != "" || m.listUnsub != "" || machineHeaders(m) {
		return true
	}
	p := strings.ToLower(strings.TrimSpace(m.precedence))
	return p == "bulk" || p == "list"
}

// machineHeaders is the part of bulkHeaders that the user's own group
// (mailPeople.ownList) does not lift: Auto-Submitted, or Precedence junk.
func machineHeaders(m *logicalMail) bool {
	auto, _, _ := strings.Cut(m.auto, ";")
	if auto = strings.ToLower(strings.TrimSpace(auto)); auto != "" && auto != "no" {
		return true
	}
	return strings.ToLower(strings.TrimSpace(m.precedence)) == "junk"
}

// archiveMark is what a conversation's newest message was when it was archived.
type archiveMark struct {
	has  bool
	mid  string
	date int64
	at   int64 // when it was archived (Unix seconds), 0 for marks older than that
	ver  int64 // the 期限's version the archive moved to, 0 for marks older than that
}

// archiveMarks is the archive mark of each conversation of threads (nil:
// every one) that has one.
func (s *Service) archiveMarks(ctx context.Context, threads []int64) (map[int64]archiveMark, error) {
	in, args := threadsIn("thread_id", threads)
	rows, err := s.db.Query(ctx, "SELECT thread_id, message_id_hdr, date, archived_at, archived_version FROM archive_marks WHERE "+in, args...)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]archiveMark, len(rows.Values))
	for _, r := range rows.Values {
		out[store.Int(r[0])] = archiveMark{has: true, mid: store.Str(r[1]), date: store.Int(r[2]), at: store.Int(r[3]), ver: store.Int(r[4])}
	}
	return out, nil
}
