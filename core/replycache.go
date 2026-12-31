package core

import (
	"context"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// The reply cache keeps, per conversation active in the last replyStatusDays
// days, what 回复状态 reads from its mail (replyFact). The views, the summary
// and the reader then compute statuses from it instead of reading every
// recent message on each call. It follows the change journal (ADR 0051): a
// conversation the journal names is read again with the per-conversation
// query, and one deleted since (a thread merge names only the one it keeps)
// is dropped. What the journal cannot name (a Reset, a mail change without
// thread ids, a folder change), a change of folder roles or of the user's own
// addresses, a cutoff older than the cached one, or ten minutes since the last
// full read, reads them all again. Archive marks, queued replies and the time
// are read on each call, as before, so a status never waits for a refresh.
//
// GODWIT_REPLY_CACHE=off computes every status from the mail, as before.
// GODWIT_REPLY_CACHE_CHECK=1 computes it both ways after each cached answer and
// logs how many conversations differ (counts only, never mail).

// replyCacheRebuild is how old the last full read may grow before the next
// call reads everything again: a safety net for a change nobody announced.
const replyCacheRebuild = 10 * time.Minute

// replyCacheChunk is how many conversations one incremental read names.
const replyCacheChunk = 500

func replyCacheOff() bool   { return os.Getenv("GODWIT_REPLY_CACHE") == "off" }
func replyCacheCheck() bool { return os.Getenv("GODWIT_REPLY_CACHE_CHECK") == "1" }

// Memo states of a fact's list headers and body words: once read, a
// message's headers and body do not change.
const (
	memoUnread uint8 = iota
	memoNo
	memoYes
)

// replyFact is what a conversation's mail says for its 回复状态, given the
// folder roles and the user's own addresses (mailPeople.own). Who the user
// wrote to (mailPeople.known), the archive mark and queued replies are
// applied when a status is read.
type replyFact struct {
	last       int64  // threads.last_date
	newest     int64  // the newest counted message
	date       int64  // its date
	mid        string // its Message-ID
	fromKey    string // gomail.AddrKey of its From
	replyToKey string // and of its Reply-To
	mine       bool   // it is the user's (mailPeople.mine)
	elsewhere  bool   // it is archived on another device: in archive, not inbox
	answered   bool
	engagedOwn bool   // a message of the conversation is the user's
	addrs      bool   // directByAddrs holds but for the impersonal-sender part
	impersonal bool   // From or Reply-To is a role's or a mailing service's
	settled    int64  // the newest date of its mail that settles (mailPeople.settles), 0: none
	bulk       uint8  // listHeaders say a list or a machine sent it (bulkHeaders), memo
	machine    bool   // read with bulk: a machine sent it (machineHeaders)
	listID     string // read with bulk: its List-ID, for mailPeople.ownList at eval
	mass       uint8  // its body has massMailWords, memo
}

// isBulk is bulkHeaders of the newest mail as read, but for the user's own
// group (ADR 0052), which mailPeople says at each call: its list headers say
// nothing.
func (f *replyFact) isBulk(p mailPeople) bool {
	return f.bulk == memoYes && (f.machine || !p.ownList(f.listID))
}

// newReplyFact is the fact of a conversation with msgs and threads.last_date
// last; nil when none of its mail counts, or it waits.
func newReplyFact(msgs map[string]*logicalMail, last int64, p mailPeople) *replyFact {
	var newest *logicalMail
	engaged := false
	var settledAt int64
	for _, m := range msgs {
		if m.counted() && (newest == nil || m.date > newest.date || m.date == newest.date && m.id > newest.id) {
			newest = m
		}
		engaged = engaged || p.mine(m)
		if p.settles(m) {
			settledAt = max(settledAt, m.date)
		}
	}
	if newest == nil || waits(msgs) {
		return nil
	}
	isOwn := func(a string) bool { return p.own[ownKey(a)] }
	m := newest
	senders, fromKey := []string{m.from, m.replyTo}, gomail.AddrKey(m.from)
	if _, rewritten := p.fromSelf(m.from, m.replyTo, m.listID); rewritten {
		// From is the user's address the list wrote in (ADR 0052): the
		// sender is the Reply-To, and the user writing to their own group
		// says nothing of them.
		senders, fromKey = []string{m.replyTo}, ""
	}
	addrs := !(len(m.to) == 0 && len(m.cc) > 0 || len(m.to) > 0 && !slices.ContainsFunc(m.to, isOwn)) &&
		!slices.ContainsFunc(senders, automatedSender)
	return &replyFact{last: last, newest: m.id, date: m.date, mid: m.mid, fromKey: fromKey, replyToKey: gomail.AddrKey(m.replyTo),
		mine: p.mine(m), elsewhere: m.in("archive") && !m.in("inbox"), answered: m.answered, engagedOwn: engaged, addrs: addrs,
		impersonal: slices.ContainsFunc(senders, impersonalSender), settled: settledAt}
}

// engaged is whether the user took part in the conversation, or has written
// to the sender of its newest mail.
func (f *replyFact) engaged(p mailPeople) bool {
	return f.engagedOwn || p.known[f.fromKey] || p.known[f.replyToKey]
}

// byAddrs is directByAddrs of the newest mail.
func (f *replyFact) byAddrs(engaged bool) bool { return f.addrs && (engaged || !f.impersonal) }

// decided is the status as far as it goes without the list headers (as
// threadReplyStatus did): decided false leaves it to directMail.
func (f *replyFact) decided(mark archiveMark, repliedAt int64) (st replyStatus, ok, decided bool) {
	if mark.has && (f.mid != "" && mark.mid == f.mid || f.date <= mark.date) {
		return replyStatus{}, false, true
	}
	if f.mine {
		return replyStatus{Kind: ReplyStatusWaiting, Since: max(f.date, repliedAt)}, true, true
	}
	if f.elsewhere {
		return replyStatus{}, false, true
	}
	if repliedAt >= f.date {
		return replyStatus{Kind: ReplyStatusWaiting, Since: repliedAt}, true, true
	}
	if f.answered {
		return replyStatus{}, false, true
	}
	return replyStatus{}, false, false
}

// replyFactsOf reads the facts of the conversations whose thread t meets
// cond, with the roles and own addresses given.
func (s *Service) replyFactsOf(ctx context.Context, roles map[int64]string, people mailPeople, cond string, args ...any) (map[int64]*replyFact, error) {
	threads, last, err := s.logicalMailsLast(ctx, roles, cond, args...)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]*replyFact, len(threads))
	for tid, msgs := range threads {
		if f := newReplyFact(msgs, last[tid], people); f != nil {
			out[tid] = f
		}
	}
	return out, nil
}

// evalReplyFacts is the 回复状态 of the conversations of facts at now (in nil:
// all of them, else those of in): replyStatuses as it was computed from the
// mail. It reads the archive marks, queued replies, and the list headers and
// bodies it still needs, which it keeps in the facts.
func (s *Service) evalReplyFacts(ctx context.Context, now int64, people mailPeople, facts map[int64]*replyFact, in []int64) (map[int64]replyStatus, error) {
	cutoff := now - replyStatusDays*86400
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
		f       *replyFact
		engaged bool
	}
	var convs []active
	var unread []*replyFact // newest mail only its headers can decide on, not read yet
	visit := func(tid int64, f *replyFact) {
		if f.last < cutoff || f.date < cutoff {
			return
		}
		engaged := f.engaged(people)
		convs = append(convs, active{tid, f, engaged})
		if _, _, decided := f.decided(marks[tid], repliedAt[tid]); !decided && f.byAddrs(engaged) && f.bulk == memoUnread {
			unread = append(unread, f)
		}
	}
	if in == nil {
		for tid, f := range facts {
			visit(tid, f)
		}
	} else {
		seen := make(map[int64]bool, len(in))
		for _, tid := range in {
			if f := facts[tid]; f != nil && !seen[tid] {
				seen[tid] = true
				visit(tid, f)
			}
		}
	}
	if err := s.readBulkHeaders(ctx, unread); err != nil {
		return nil, err
	}
	out := map[int64]replyStatus{}
	strangers := map[int64]*replyFact{} // unreplied mail from who the user never wrote to, by conversation
	for _, c := range convs {
		mark, replied := marks[c.tid], repliedAt[c.tid]
		st, ok, decided := c.f.decided(mark, replied)
		if !decided {
			// directMail: unread headers are a row gone since; it reads as no headers.
			ok = c.f.byAddrs(c.engaged) && !c.f.isBulk(people)
			st = replyStatus{}
			if ok {
				st = replyStatus{Kind: ReplyStatusUnreplied, NewReply: mark.has}
			}
		}
		if !ok {
			continue
		}
		st.Settled, st.Newest = max(replied, c.f.settled), c.f.newest
		if mark.has {
			st.Settled = max(st.Settled, mark.date)
		}
		out[c.tid] = st
		// Mail through the user's own group carries its footer's
		// "unsubscribe": it is no mass mail for that (ADR 0052).
		if st.Kind == ReplyStatusUnreplied && !c.engaged && !people.ownList(c.f.listID) {
			strangers[c.tid] = c.f
		}
	}
	if err := s.readMassMail(ctx, strangers); err != nil {
		return nil, err
	}
	for tid, f := range strangers {
		if f.mass == memoYes {
			delete(out, tid)
		}
	}
	return out, nil
}

// readBulkHeaders reads the list and automation headers of the newest mail of
// facts (listHeaders), and keeps bulkHeaders' answer.
func (s *Service) readBulkHeaders(ctx context.Context, facts []*replyFact) error {
	if len(facts) == 0 {
		return nil
	}
	msgs := make([]*logicalMail, len(facts))
	for i, f := range facts {
		msgs[i] = &logicalMail{id: f.newest}
	}
	read, err := s.listHeadersRead(ctx, msgs)
	if err != nil {
		return err
	}
	for i, f := range facts {
		if !read[msgs[i].id] {
			continue // gone: no headers now, read again next time
		}
		f.bulk, f.machine, f.listID = memoNo, machineHeaders(msgs[i]), msgs[i].listID
		if bulkHeaders(msgs[i]) {
			f.bulk = memoYes
		}
	}
	return nil
}

// readMassMail reads whether the newest mail of each stranger's conversation
// is mass mail (dropMassMail) where that is not known yet. A body not there
// yet says no now, and is read again next time.
func (s *Service) readMassMail(ctx context.Context, strangers map[int64]*replyFact) error {
	var ids []int64
	byID := map[int64]*replyFact{}
	for _, f := range strangers {
		if f.mass == memoUnread {
			ids = append(ids, f.newest)
			byID[f.newest] = f
		}
	}
	if len(ids) == 0 {
		return nil
	}
	slices.Sort(ids)
	args := []any{intList(ids)}
	has := make([]string, len(massMailWords))
	for i, w := range massMailWords {
		has[i] = "instr(t, ?) > 0"
		args = append(args, w)
	}
	// MATERIALIZED: each body is read and lowered once, not once per word.
	rows, err := s.db.Query(ctx, "WITH b AS MATERIALIZED (SELECT id, lower(COALESCE("+bodyText("messages")+", '')) AS t FROM messages WHERE id IN (SELECT value FROM json_each(?))) SELECT id, t != '', "+
		strings.Join(has, " OR ")+" FROM b", args...)
	if err != nil {
		return err
	}
	for _, r := range rows.Values {
		f := byID[store.Int(r[0])]
		if f == nil {
			continue
		}
		switch {
		case store.Int(r[2]) != 0:
			f.mass = memoYes
		case store.Int(r[1]) != 0:
			f.mass = memoNo
		}
	}
	return nil
}

// replyCache is the Service's cache of replyFact (see the top of this file).
// Its maps are replaced, never changed, once handed out: roles and people go
// to the callers.
type replyCache struct {
	mu     sync.Mutex
	built  bool
	gen    uint64    // the journal generation the facts are current to
	cutoff int64     // the facts hold every conversation with last_date >= cutoff
	at     time.Time // the last full read
	roles  map[int64]string
	sent   sentPeople      // what Sent mail said at gen
	own    map[string]bool // the mailPeople.own the facts were computed with
	facts  map[int64]*replyFact
	fulls  int // full reads so far, for tests
}

// replyChanges is what the journal's entries after since say about the mail
// 回复状态 reads: the conversations to read again, or full when it cannot
// name them. Label and view events (labels.changed) and SimpleLogin's
// (simplelogin.changed) change nothing it reads.
// Account and sync-round entries name no mail: the user's
// addresses and the folders are read on each call.
func (j *journal) replyChanges(since uint64) (gen uint64, threads []int64, full bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if since < j.floor || since > j.gen {
		return j.gen, nil, true
	}
	set := idSet{}
	for i := j.n - 1; i >= 0; i-- {
		e := &j.buf[(j.head+i)%len(j.buf)]
		if e.gen <= since {
			break
		}
		switch {
		case e.topics&tReset != 0:
			return j.gen, nil, true
		case e.topics&(tLabels|tSimpleLogin) != 0:
			continue
		case e.topics&tAllThreads != 0:
			return j.gen, nil, true
		}
		set.add(e.threads...)
	}
	return j.gen, set.list(), false
}

// cachedReplyStatuses is replyStatuses at now of in (nil: every
// conversation) from the cache, with the folder roles and mailPeople they
// were computed with. ok false: the cache needs a full read and allowFull is
// false; the caller computes the statuses from the mail, with the roles and
// people returned. busy: allowFull is false and another call holds the
// cache (a view's full read can take a while); nothing is returned and the
// caller computes everything from the mail, so the reader never waits.
func (s *Service) cachedReplyStatuses(ctx context.Context, now int64, in []int64, allowFull bool) (statuses map[int64]replyStatus, roles map[int64]string, people mailPeople, ok, busy bool, err error) {
	c := &s.replies
	if allowFull {
		c.mu.Lock()
	} else if !c.mu.TryLock() {
		return nil, nil, mailPeople{}, false, true, nil
	}
	defer c.mu.Unlock()
	// The generation first: a commit published after it is read again next
	// time (ADR 0051, publish after commit).
	gen, dirty, full := s.journal.replyChanges(c.gen)
	folders, err := s.folderRows(ctx)
	if err != nil {
		return nil, nil, mailPeople{}, false, false, err
	}
	roles = rolesOf(folders)
	cutoff := now - replyStatusDays*86400
	full = full || !c.built || !maps.Equal(roles, c.roles) || cutoff < c.cutoff || time.Since(c.at) > replyCacheRebuild
	sent := c.sent
	if full || len(dirty) > 0 {
		if sent, err = s.sentMailPeople(ctx, roles); err != nil {
			return nil, nil, mailPeople{}, false, false, err
		}
	}
	own, err := s.ownAddresses(ctx)
	if err != nil {
		return nil, nil, mailPeople{}, false, false, err
	}
	people = sent.with(own)
	if people.groups, err = s.ownGroups(ctx); err != nil { // applied at eval: no new facts
		return nil, nil, mailPeople{}, false, false, err
	}
	full = full || !maps.Equal(people.own, c.own) // the facts hold what is the user's
	if full && !allowFull {
		return nil, roles, people, false, false, nil
	}
	if full {
		facts, err := s.replyFactsOf(ctx, roles, people, "t.last_date >= ?", cutoff)
		if err != nil {
			return nil, nil, mailPeople{}, false, false, err
		}
		carryMemo(facts, c.facts)
		c.facts, c.built, c.cutoff, c.at = facts, true, cutoff, time.Now()
		c.fulls++
	} else {
		// In place: a read that fails half way leaves fresher facts, and gen
		// unmoved reads them all again next time.
		for chunk := range slices.Chunk(dirty, replyCacheChunk) {
			got, err := s.replyFactsOf(ctx, roles, people, "t.id IN (SELECT value FROM json_each(?)) AND t.last_date >= ?", intList(chunk), c.cutoff)
			if err != nil {
				return nil, nil, mailPeople{}, false, false, err
			}
			carryMemo(got, c.facts)
			for _, tid := range chunk {
				if f := got[tid]; f != nil {
					c.facts[tid] = f
				} else {
					delete(c.facts, tid)
				}
			}
		}
		if len(dirty) > 0 {
			// A thread merge deletes the merged-away conversations, and its
			// event names only the one it keeps (mailsync never names a
			// deleted thread): drop the facts of conversations gone since.
			gone, err := s.goneThreads(ctx, slices.Collect(maps.Keys(c.facts)))
			if err != nil {
				return nil, nil, mailPeople{}, false, false, err
			}
			for _, tid := range gone {
				delete(c.facts, tid)
			}
		}
		if cutoff > c.cutoff+86400 { // the cutoff moved a day: drop what it left behind
			maps.DeleteFunc(c.facts, func(_ int64, f *replyFact) bool { return f.last < cutoff })
			c.cutoff = cutoff
		}
	}
	c.gen, c.roles, c.sent, c.own = gen, roles, sent, people.own
	if statuses, err = s.evalReplyFacts(ctx, now, people, c.facts, in); err != nil {
		return nil, nil, mailPeople{}, false, false, err
	}
	if replyCacheCheck() {
		s.checkReplyCache(ctx, now, roles, people, in, statuses)
	}
	return statuses, roles, people, true, false, nil
}

// goneThreads is the conversations of tids that no longer exist.
func (s *Service) goneThreads(ctx context.Context, tids []int64) ([]int64, error) {
	if len(tids) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, "SELECT value FROM json_each(?) WHERE NOT EXISTS (SELECT 1 FROM threads WHERE threads.id = value)", intList(tids))
	if err != nil {
		return nil, err
	}
	gone := make([]int64, 0, len(rows.Values))
	for _, r := range rows.Values {
		gone = append(gone, store.Int(r[0]))
	}
	return gone, nil
}

// carryMemo keeps what old knew of a conversation's newest mail in facts,
// where it is still the same message.
func carryMemo(facts, old map[int64]*replyFact) {
	for tid, f := range facts {
		if o := old[tid]; o != nil && o.newest == f.newest {
			f.bulk, f.machine, f.listID, f.mass = o.bulk, o.machine, o.listID, o.mass
		}
	}
}

// checkReplyCache computes statuses from the mail and logs how many
// conversations differ from got: GODWIT_REPLY_CACHE_CHECK, a debug aid.
func (s *Service) checkReplyCache(ctx context.Context, now int64, roles map[int64]string, people mailPeople, in []int64, got map[int64]replyStatus) {
	want, err := s.replyStatusesOf(ctx, now, roles, people, in)
	if err != nil {
		slog.Warn("reply cache check failed", "err", err)
		return
	}
	differ := 0
	for tid, st := range want {
		if g, ok := got[tid]; !ok || g != st {
			differ++
		}
	}
	for tid := range got {
		if _, ok := want[tid]; !ok {
			differ++
		}
	}
	if differ > 0 {
		slog.Warn("reply cache differs from the mail", "conversations", differ, "of", len(want))
	}
}

// replyStatusesCached is replyStatuses of in (nil: all) through the cache,
// unless GODWIT_REPLY_CACHE=off or the caller has an access scope. allowFull false: a cache that needs a full
// read, or that another call holds, is left alone, and these few are
// computed from the mail.
func (s *Service) replyStatusesCached(ctx context.Context, now int64, in []int64, allowFull bool) (map[int64]replyStatus, map[int64]string, mailPeople, error) {
	// The cache holds every conversation as the user sees it. To an mcp
	// caller with an access scope a conversation is its mail in the scope
	// (ADR 0045), so its statuses are computed from that mail, as before.
	if !replyCacheOff() && s.accessScope(ctx) == nil {
		statuses, roles, people, ok, busy, err := s.cachedReplyStatuses(ctx, now, in, allowFull)
		if err != nil || ok {
			return statuses, roles, people, err
		}
		if !busy {
			statuses, err = s.replyStatusesOf(ctx, now, roles, people, in)
			return statuses, roles, people, err
		}
	}
	roles, err := s.folderRoles(ctx)
	if err != nil {
		return nil, nil, mailPeople{}, err
	}
	people, err := s.mailPeople(ctx, roles)
	if err != nil {
		return nil, nil, mailPeople{}, err
	}
	statuses, err := s.replyStatusesOf(ctx, now, roles, people, in)
	return statuses, roles, people, err
}
