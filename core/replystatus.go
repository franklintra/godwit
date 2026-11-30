package core

import (
	"context"
	"slices"
	"strings"

	gomail "github.com/godwit-email/godwit/core/mail"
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
	listID, listUnsub string // listHeaders: read only where directMail asks
	auto, precedence  string // listHeaders too
	to, cc            []string
	roles             []string
	answered          bool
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
	p := mailPeople{own: map[string]bool{}, known: map[string]bool{}, groups: map[string]bool{}}
	acc, err := s.db.Query(ctx, ownEmails) // accounts' and 发件身份' addresses
	if err != nil {
		return p, err
	}
	for _, r := range acc.Values {
		p.own[ownKey(store.Str(r[0]))] = true
	}
	idents, err := s.db.Query(ctx, "SELECT email FROM identities")
	if err != nil {
		return p, err
	}
	for _, r := range idents.Values {
		if l := listKey(store.Str(r[0])); l != "" {
			p.groups[l] = true
		}
	}
	var sent []int64
	for id, r := range roles {
		if r == "sent" {
			sent = append(sent, id)
		}
	}
	// The newest sent messages, found from their Sent locations
	// (message_locations_list) rather than by walking every message: the IN
	// keeps one row per message however many Sent folders hold it. m.date,
	// not l.date, orders them as before: a merge (mailsync.merge) moves
	// locations onto another message with the dates they had.
	rows, err := s.db.Query(ctx, `SELECT m.from_addr, m.to_addrs, m.cc_addrs, m.reply_to FROM messages m WHERE m.id IN
		(SELECT l.message_id FROM message_locations l WHERE l.folder_id IN (SELECT value FROM json_each(?)) AND l.shown)
		ORDER BY m.date DESC LIMIT ?`, intList(sent), sentMailRead)
	if err != nil {
		return p, err
	}
	for _, r := range rows.Values {
		if _, rewritten := p.fromSelf(store.Str(r[0]), store.Str(r[3])); rewritten {
			continue // a list's mail Gmail filed in Sent: not the user's writing
		}
		p.own[ownKey(store.Str(r[0]))] = true
		for _, a := range append(jsonList(store.Str(r[1])), jsonList(store.Str(r[2]))...) {
			p.known[gomail.AddrKey(a)] = true
		}
	}
	return p, nil
}

// fromSelf is mail.FromSelf on the user's addresses (core's fromSelf):
// own is mail from one of them with no Reply-To or one of them too;
// rewritten is mail from one of them whose Reply-To is someone else's, a
// list's mail sent through the user's address.
func (p mailPeople) fromSelf(from, replyTo string) (own, rewritten bool) {
	if !p.own[ownKey(from)] {
		return false, false
	}
	if strings.TrimSpace(replyTo) == "" || p.own[ownKey(replyTo)] {
		return true, false
	}
	return false, true
}

// mine is whether m is the user's: from them (fromSelf), or in Sent unless
// a list sent it through their address (Gmail files that in Sent too).
func (p mailPeople) mine(m *logicalMail) bool {
	own, rewritten := p.fromSelf(m.from, m.replyTo)
	return own || m.in("sent") && !rewritten
}

// ownList is whether a List-ID is the mailing list at one of the user's
// 发件身份 addresses (a Google Group they answer as): its mail is written
// to them, not to a list they read.
func (p mailPeople) ownList(listID string) bool {
	id := strings.ToLower(strings.TrimSpace(listID))
	if i := strings.LastIndexByte(id, '<'); i >= 0 {
		id = strings.TrimSuffix(id[i+1:], ">")
	}
	return id != "" && p.groups[id]
}

// replyStatuses computes the 回复状态 of every conversation that has any: they
// are read, never stored, so that the passage of time needs no job. Only those
// active in the last replyStatusDays days can have one.
func (s *Service) replyStatuses(ctx context.Context, now int64) (map[int64]replyStatus, error) {
	roles, err := s.folderRoles(ctx)
	if err != nil {
		return nil, err
	}
	people, err := s.mailPeople(ctx, roles)
	if err != nil {
		return nil, err
	}
	return s.replyStatusesWith(ctx, now, roles, people)
}

// replyStatusesWith is replyStatuses with the folder roles and mailPeople the
// caller has already read.
func (s *Service) replyStatusesWith(ctx context.Context, now int64, roles map[int64]string, people mailPeople) (map[int64]replyStatus, error) {
	return s.replyStatusesOf(ctx, now, roles, people, nil)
}

// threadReplyStatuses is replyStatuses of threadIDs only, as replyStatuses
// has them: a conversation's status reads its own mail, archive mark and
// replies, and mailPeople. The reader asks it for every message it opens,
// so it must not read the whole mailbox.
func (s *Service) threadReplyStatuses(ctx context.Context, now int64, threadIDs ...int64) (map[int64]replyStatus, error) {
	if len(threadIDs) == 0 {
		return map[int64]replyStatus{}, nil
	}
	roles, err := s.folderRoles(ctx)
	if err != nil {
		return nil, err
	}
	people, err := s.mailPeople(ctx, roles)
	if err != nil {
		return nil, err
	}
	return s.replyStatusesOf(ctx, now, roles, people, threadIDs)
}

// replyStatusesOf is replyStatusesWith of the conversations in (nil: every
// one).
func (s *Service) replyStatusesOf(ctx context.Context, now int64, roles map[int64]string, people mailPeople, in []int64) (map[int64]replyStatus, error) {
	cutoff := now - replyStatusDays*86400
	cond, args := "t.last_date >= ?", []any{cutoff}
	if in != nil {
		// Driven from the threads by id, then messages_thread: the date
		// condition holds for all of a conversation's mail or none, as in
		// the full read.
		cond, args = "t.id IN (SELECT value FROM json_each(?)) AND "+cond, []any{intList(in), cutoff}
	}
	threads, err := s.logicalMails(ctx, roles, cond, args...)
	if err != nil {
		return nil, err
	}
	marks, err := s.archiveMarks(ctx, in)
	if err != nil {
		return nil, err
	}
	repliedAt, err := s.repliedAt(ctx, in)
	if err != nil {
		return nil, err
	}
	type active struct {
		tid     int64
		newest  *logicalMail
		engaged bool // the user took part in it, or has written to its sender
	}
	var convs []active
	var undecided []*logicalMail // newest mail only directMail's headers can decide on: it needs listHeaders
	for tid, msgs := range threads {
		var newest *logicalMail
		engaged := false
		for _, m := range msgs {
			if m.counted() && (newest == nil || m.date > newest.date || m.date == newest.date && m.id > newest.id) {
				newest = m
			}
			engaged = engaged || people.mine(m)
		}
		if newest == nil || newest.date < cutoff {
			continue
		}
		engaged = engaged || people.known[gomail.AddrKey(newest.from)] || people.known[gomail.AddrKey(newest.replyTo)]
		convs = append(convs, active{tid, newest, engaged})
		// Mail its addresses already rule out as direct needs no headers:
		// directMail is false whatever they say.
		if _, _, decided := settledReplyStatus(newest, people, marks[tid], repliedAt[tid]); !decided && directByAddrs(newest, people, engaged) {
			undecided = append(undecided, newest)
		}
	}
	if err := s.listHeaders(ctx, undecided); err != nil {
		return nil, err
	}
	out := map[int64]replyStatus{}
	strangers := map[int64]int64{} // unreplied mail from who the user never wrote to: its row, to its conversation
	for _, c := range convs {
		tid, msgs, newest, engaged := c.tid, threads[c.tid], c.newest, c.engaged
		if st, ok := threadReplyStatus(newest, people, engaged, marks[tid], repliedAt[tid]); ok {
			st.Settled, st.Newest = settled(msgs, people, marks[tid], repliedAt[tid]), newest.id
			out[tid] = st
			if st.Kind == ReplyStatusUnreplied && !engaged {
				strangers[newest.id] = tid
			}
		}
	}
	return out, s.dropMassMail(ctx, out, strangers)
}

// logicalMails is the mail of the conversations whose messages m (joined to
// their thread t) meet cond, by conversation, without listHeaders.
func (s *Service) logicalMails(ctx context.Context, roles map[int64]string, cond string, args ...any) (map[int64]map[string]*logicalMail, error) {
	rows, err := s.db.Query(ctx, logicalMailsSQL(cond), args...)
	if err != nil {
		return nil, err
	}
	threads := map[int64]map[string]*logicalMail{}
	for _, r := range rows.Values {
		tid, id, mid := store.Int(r[0]), store.Int(r[1]), store.Str(r[2])
		key := "\x00" + store.Str(r[1])
		if threads[tid] == nil {
			threads[tid] = map[string]*logicalMail{}
		}
		m := threads[tid][key]
		if m == nil {
			m = &logicalMail{mid: mid, id: id, date: store.Int(r[3]), from: store.Str(r[4]), to: jsonList(store.Str(r[5])), cc: jsonList(store.Str(r[6])),
				replyTo: store.Str(r[7])}
			threads[tid][key] = m
		}
		for _, folder := range scanFolderIDs(r[9]) {
			m.roles = append(m.roles, roles[folder])
		}
		m.answered = m.answered || strings.Contains(store.Str(r[8]), `\Answered`)
	}
	return threads, nil
}

// logicalMailsSQL is the query logicalMails runs with cond. Its columns all
// come before the bodies in a messages row (CREATE TABLE messages), so a
// row's body overflow pages are never read; listHeaders reads the columns
// added after them. CROSS JOIN keeps threads outer: the date condition reads
// threads_last_date, then messages_thread gives each conversation's mail.
// With a plain JOIN, ORDER BY m.id made SQLite scan every message row in id
// order, a read of the whole table that the page cache does not hold.
func logicalMailsSQL(cond string) string {
	return `SELECT m.thread_id, m.id, COALESCE(m.message_id, ''), COALESCE(m.date, 0), m.from_addr, m.to_addrs, m.cc_addrs, m.reply_to,
		m.flags, ` + shownFolders + ` FROM threads t CROSS JOIN messages m ON m.thread_id = t.id
		WHERE ` + cond + ` AND ` + notPurgedCond + ` ORDER BY m.id`
}

// listHeaders reads the list and automation headers of msgs, which
// directMail asks: these columns come after the bodies in a messages row, so
// reading them walks each body's overflow pages. Only the newest mail of a
// conversation that nothing else has decided on, and that directByAddrs
// leaves to the headers, needs them.
func (s *Service) listHeaders(ctx context.Context, msgs []*logicalMail) error {
	if len(msgs) == 0 {
		return nil
	}
	byID := make(map[int64]*logicalMail, len(msgs))
	ids := make([]int64, len(msgs))
	for i, m := range msgs {
		byID[m.id], ids[i] = m, m.id
	}
	rows, err := s.db.Query(ctx, `SELECT id, list_id, list_unsubscribe, auto_submitted, precedence FROM messages
		WHERE id IN (SELECT value FROM json_each(?))`, intList(ids))
	if err != nil {
		return err
	}
	for _, r := range rows.Values {
		m := byID[store.Int(r[0])]
		m.listID, m.listUnsub, m.auto, m.precedence = store.Str(r[1]), store.Str(r[2]), store.Str(r[3]), store.Str(r[4])
	}
	return nil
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
// last queued here (not failed).
func (s *Service) repliedAt(ctx context.Context, threads []int64) (map[int64]int64, error) {
	in, args := threadsIn("r.thread_id", threads)
	replied, err := s.db.Query(ctx, `SELECT r.thread_id, max(r.at) FROM reply_records r LEFT JOIN outbox o ON o.id = r.outbox_id
		WHERE `+in+` AND COALESCE(o.state, '') != 'failed' GROUP BY r.thread_id`, args...)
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
	return m.counted() && (p.mine(m) || m.answered || m.in("archive") && !m.in("inbox"))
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

// threadReplyStatus is the status of a conversation whose newest counted mail
// is m, with its archive mark, and repliedAt the latest reply queued (0: none).
// Unless settledReplyStatus decides, m needs its listHeaders.
func threadReplyStatus(m *logicalMail, p mailPeople, engaged bool, mark archiveMark, repliedAt int64) (replyStatus, bool) {
	if st, ok, decided := settledReplyStatus(m, p, mark, repliedAt); decided {
		return st, ok
	}
	if !directMail(m, p, engaged) {
		return replyStatus{}, false
	}
	return replyStatus{Kind: ReplyStatusUnreplied, NewReply: mark.has}, true
}

// settledReplyStatus is threadReplyStatus as far as it goes without asking
// directMail: decided is false when only that is left, so m is 未回复 if it
// is direct mail and has no status otherwise.
func settledReplyStatus(m *logicalMail, p mailPeople, mark archiveMark, repliedAt int64) (st replyStatus, ok, decided bool) {
	marked := mark.has && (m.mid != "" && mark.mid == m.mid || m.date <= mark.date)
	if marked {
		return replyStatus{}, false, true
	}
	if p.mine(m) {
		return replyStatus{Kind: ReplyStatusWaiting, Since: max(m.date, repliedAt)}, true, true
	}
	if m.in("archive") && !m.in("inbox") { // archived on another device
		return replyStatus{}, false, true
	}
	if repliedAt >= m.date {
		return replyStatus{Kind: ReplyStatusWaiting, Since: repliedAt}, true, true
	}
	if m.answered {
		return replyStatus{}, false, true
	}
	return replyStatus{}, false, false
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
// their 发件身份 addresses is theirs, ADR 0055) and not automated. With
// engaged false, the user has had nothing to do with its sender yet, so a
// role's or a mailing service's address doesn't count either.
func directMail(m *logicalMail, p mailPeople, engaged bool) bool {
	return directByAddrs(m, p, engaged) && !bulkHeaders(m, p)
}

// directByAddrs is directMail without the list and automation headers: false
// rules m out, true leaves the headers to decide (bulkHeaders).
func directByAddrs(m *logicalMail, p mailPeople, engaged bool) bool {
	isOwn := func(a string) bool { return p.own[ownKey(a)] }
	if len(m.to) == 0 && len(m.cc) > 0 || len(m.to) > 0 && !slices.ContainsFunc(m.to, isOwn) {
		return false
	}
	senders := []string{m.from, m.replyTo}
	if _, rewritten := p.fromSelf(m.from, m.replyTo); rewritten {
		senders = []string{m.replyTo} // From is the user's address the list wrote in
	}
	if slices.ContainsFunc(senders, automatedSender) {
		return false
	}
	return engaged || !slices.ContainsFunc(senders, impersonalSender)
}

// bulkHeaders is whether m's headers (listHeaders) say a list or a machine
// sent it. A group at one of the user's 发件身份 addresses is no list to
// them (ADR 0055): its list headers say nothing.
func bulkHeaders(m *logicalMail, p mailPeople) bool {
	group := p.ownList(m.listID)
	if !group && (m.listID != "" || m.listUnsub != "") {
		return true
	}
	auto, _, _ := strings.Cut(m.auto, ";")
	if auto = strings.ToLower(strings.TrimSpace(auto)); auto != "" && auto != "no" {
		return true
	}
	pr := strings.ToLower(strings.TrimSpace(m.precedence))
	return pr == "junk" || !group && (pr == "bulk" || pr == "list")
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
