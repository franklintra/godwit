package core

// Calendar invitations (docs/adr/0079-calendar-invitations.md): what the
// calendar part of a mail says, fetched when the mail is opened, and the
// user's answer to it, a mail to the organizer that leaves by the outbox.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/gateway"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
	"github.com/godwit-email/godwit/internal/i18n"
)

var (
	// ErrNoInvitation: the message has no calendar part that can be read.
	ErrNoInvitation = errors.New("the message holds no invitation")
	// ErrInvitationClosed: the invitation takes no answer (Invitation.CanAnswer).
	ErrInvitationClosed = errors.New("the invitation takes no answer")
	// ErrInvitationUnconfirmed: the invitation has a Warning, and the user did
	// not confirm the address his answer goes to.
	ErrInvitationUnconfirmed = errors.New("the address the answer goes to needs the user's confirmation")
)

// MaxInvitationNote is the most characters of a note to the organizer.
const MaxInvitationNote = 2000

// Why an answer is not offered with one tap (Invitation.Warning).
const (
	InvitationJunk      = "junk"      // the mail is in junk: no answer at all
	InvitationAuth      = "auth"      // the mail failed its sender's authentication, or poses as someone
	InvitationOrganizer = "organizer" // the organizer is not who sent the mail
)

// Invitation is what a mail's calendar part says. Times are the sender's:
// Start and End are instants, End exclusive, and both are midnight UTC of
// their days for an AllDay event.
type Invitation struct {
	MessageID int64
	UID       string
	// Method is REQUEST (an invitation), CANCEL, REPLY (someone's answer to
	// the user's event), COUNTER (they ask for another time), PUBLISH or ""
	// (an event to add, which nobody answers), or another of RFC 5546.
	Method                         string
	Summary, Location, Description string // plain text
	Start, End                     time.Time
	AllDay                         bool
	// Zone is the sender's time zone by its IANA name, "" when it has none to
	// show, and ZoneOffset its distance from UTC at Start, in seconds.
	// ZoneUnknown: nobody knows the zone the sender named, so Start is a guess
	// in the user's.
	Zone        string
	ZoneOffset  int
	ZoneUnknown bool
	// Link joins the meeting, LinkHost the host it goes to, to show with it.
	Link, LinkHost string
	Organizer      gomail.Invitee
	Attendees      []gomail.Invitee
	More           int // attendees left out
	// Mine is the attendee that is the user, as the organizer wrote it, ""
	// when none is. Organizing: the user is the organizer; he has a Mine too when
	// he invites another of his addresses.
	Mine       string
	Organizing bool
	// Status is the user's answer as known here (needs-action, accepted,
	// tentative, declined, delegated), "" without Mine; for a REPLY or a
	// COUNTER, that of the one who wrote it, Attendees[0]. Answer is the last
	// one that left from a Godwit of his.
	Status string
	Answer *InvitationAnswer
	// Changed: he answered an earlier version, and this one asks again.
	Changed bool
	// Cancelled by the organizer, here or in a later mail. Outdated: a later
	// mail has a newer version.
	Cancelled, Outdated bool
	// Recurrence says in words how it repeats, "" when it does not. Rule is
	// the same for a calendar, nil when there is none it could take.
	Recurrence string
	Rule       *gomail.InviteRule
	Comment    string // what a REPLY or a COUNTER says
	// Others are more events of the same file (a return flight).
	Others []InvitationEvent
	// Warning is why the answer needs a look first (Invitation… constants), ""
	// for none: AnswerInvitation then asks for Organizer.Email back.
	Warning string
	// CanAnswer: AnswerInvitation takes an answer.
	CanAnswer bool
}

// InvitationEvent is another event of an invitation's file.
type InvitationEvent struct {
	Summary, Location string
	Start, End        time.Time
	AllDay            bool
	ZoneOffset        int
}

// InvitationAnswer is an answer of the user's.
type InvitationAnswer struct {
	Status, Note string
	At           time.Time
	// OutboxID is the outbox item that carries it, for CancelOutbox until
	// SendAfter, in the outbox of AccountID; both 0 for one that another Godwit
	// sent. State is queued, sent, failed or uncertain.
	OutboxID  int64
	AccountID int64
	State     string
	SendAfter time.Time
}

// calendarPart is the SQL test for an attachment a (attachments) that holds a
// calendar. Exchange's and Google's have no file name, and some senders give
// the file no better type than octet-stream.
const calendarPart = `(lower(a.content_type) IN ('text/calendar', 'application/ics', 'text/x-vcalendar') OR a.filename LIKE '%.ics')`

// msgInSent is the SQL test that message m is in the Sent folder.
const msgInSent = `EXISTS (SELECT 1 FROM message_locations l JOIN folders f ON f.id = l.folder_id
	WHERE l.message_id = m.id AND l.shown AND COALESCE(NULLIF(f.role_override, ''), f.role) = 'sent')`

// inviteMail is what the engine knows of a message with a calendar part.
type inviteMail struct {
	id, account, thread         int64
	from, replyTo, auth, status string
	reason                      string
	junk, sent                  bool
}

func (s *Service) inviteMail(ctx context.Context, id int64) (inviteMail, error) {
	rows, err := s.db.Query(ctx, `SELECT m.account_id, COALESCE(m.thread_id, 0), m.from_addr, COALESCE(m.auth_results, ''), COALESCE(m.security_status, ''),
		COALESCE(m.security_reason, ''), `+msgInJunk+`, `+msgInSent+` FROM messages m WHERE m.id = ?`, id)
	if err != nil {
		return inviteMail{}, err
	}
	if len(rows.Values) == 0 {
		return inviteMail{}, fmt.Errorf("message %d not found", id)
	}
	r := rows.Values[0]
	return inviteMail{id: id, account: store.Int(r[0]), thread: store.Int(r[1]), from: store.Str(r[2]), auth: store.Str(r[3]), status: store.Str(r[4]),
		reason: store.Str(r[5]), junk: store.Int(r[6]) != 0, sent: store.Int(r[7]) != 0}, nil
}

// readInvite is the calendar of message id, downloaded if it is not here yet;
// ErrNoInvitation for a message without one.
func (s *Service) readInvite(ctx context.Context, f *attachmentFetcher, id int64) (*gomail.Invite, error) {
	// Google sends it twice: as a form of the text, and as a file.
	rows, err := s.db.Query(ctx, "SELECT a.id FROM attachments a WHERE a.message_id = ? AND "+calendarPart+" ORDER BY lower(a.content_type) = 'text/calendar' DESC, a.id LIMIT 4", id)
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Values {
		path, _, err := f.get(store.Int(r[0]))
		if errors.Is(err, ErrTooLarge) {
			continue
		} else if err != nil {
			return nil, err
		}
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(file, gomail.MaxInviteBytes+1))
		file.Close()
		if err != nil {
			return nil, err
		}
		if v, err := gomail.ParseInvite(data, s.userNow(ctx).Location()); err == nil {
			return v, nil
		}
	}
	return nil, ErrNoInvitation
}

// openInvite is an invitation as read for one call.
type openInvite struct {
	mail inviteMail
	cal  *gomail.Invite
	inv  Invitation
	from *Draft // who the answer leaves from, and to whom; nil when it cannot
}

// GetInvitation reads the calendar part of a message, in the words of lang;
// nil for a message without one. The first call downloads the part, and those
// of the same conversation that could say more of the event.
func (s *Service) GetInvitation(ctx context.Context, messageID int64, lang string) (*Invitation, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	defer end()
	o, err := s.openInvite(ctx, messageID)
	if errors.Is(err, ErrNoInvitation) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	o.inv.Recurrence = recurrenceWords(o.cal.Event, i18n.Match(lang))
	return &o.inv, nil
}

func (s *Service) openInvite(ctx context.Context, messageID int64) (*openInvite, error) {
	messageID, err := s.resolveID(ctx, messageID)
	if err != nil {
		return nil, err
	}
	m, err := s.inviteMail(ctx, messageID)
	if err != nil {
		return nil, err
	}
	if err := s.bind(ctx, m.account); err != nil {
		return nil, err
	}
	f := &attachmentFetcher{s: s, ctx: ctx, limit: gomail.MaxInviteBytes}
	defer f.close()
	cal, err := s.readInvite(ctx, f, messageID)
	if err != nil {
		return nil, err
	}
	o := &openInvite{mail: m, cal: cal}
	e := cal.Event
	_, offset := e.Start.Zone()
	o.inv = Invitation{MessageID: messageID, UID: e.UID, Method: cal.Method, Summary: e.Summary, Location: e.Location, Description: e.Description,
		Start: e.Start, End: e.End, AllDay: e.AllDay, Zone: e.Zone, ZoneOffset: offset, ZoneUnknown: e.ZoneUnknown, Link: e.Link, LinkHost: gomail.MeetingHost(e.Link),
		Organizer: e.Organizer, Attendees: e.Attendees, More: len(e.Rest), Cancelled: e.Cancelled, Rule: e.Rule, Comment: e.Comment}
	for _, x := range cal.Others {
		_, off := x.Start.Zone()
		o.inv.Others = append(o.inv.Others, InvitationEvent{x.Summary, x.Location, x.Start, x.End, x.AllDay, off})
	}
	me, err := s.userAddresses(ctx, m)
	if err != nil {
		return nil, err
	}
	o.inv.Organizing = me.is(e.Organizer.Email)
	if o.inv.Warning, err = s.inviteWarning(ctx, m, writerOf(cal)); err != nil {
		return nil, err
	}
	if (cal.Method == "" || cal.Method == "PUBLISH") && o.inv.Warning == InvitationOrganizer {
		o.inv.Warning = "" // nothing is answered: a newsletter sends the events of others
	}
	if cal.Method == "REPLY" || cal.Method == "COUNTER" {
		if len(e.Attendees) > 0 {
			o.inv.Status = e.Attendees[0].Status
		}
		return o, s.keepInvite(ctx, m, cal, me)
	}
	if err := s.keepInvite(ctx, m, cal, me); err != nil {
		return nil, err
	}
	mine, ok := me.invited(e)
	if !ok || o.inv.Organizing && m.sent {
		return o, s.laterVersion(ctx, o)
	}
	o.inv.Mine, o.inv.Status = mine.Email, mine.Status
	s.readSiblings(ctx, f, m, me)
	if err := s.laterVersion(ctx, o); err != nil {
		return nil, err
	}
	last, err := s.lastAnswer(ctx, e, mine.Email)
	if err != nil {
		return nil, err
	}
	if last != nil {
		o.inv.Answer = &last.InvitationAnswer
		switch {
		case !last.before(e):
			o.inv.Status = last.Status
		case mine.Status == gomail.InviteNeedsAction:
			o.inv.Changed = true
		}
	}
	if cal.Method == "REQUEST" && e.UID != "" && e.Organizer.Email != "" && !o.inv.Cancelled && !o.inv.Outdated && o.inv.Warning != InvitationJunk {
		if o.from, err = s.answerFrom(ctx, me, m, mine.Email, e.Organizer); err != nil {
			return nil, err
		}
		o.inv.CanAnswer = o.from != nil
	}
	return o, nil
}

// readSiblings reads the calendar parts of the conversation not read yet: a
// later version, a cancellation, or the answer that another Godwit of the
// user's sent, also when its copy was read before it was in Sent. What it
// cannot read is left for the next time.
func (s *Service) readSiblings(ctx context.Context, f *attachmentFetcher, m inviteMail, me userAddresses) {
	if m.thread == 0 {
		return
	}
	rows, err := s.db.Query(ctx, `SELECT m.id FROM messages m WHERE m.thread_id = ? AND m.id != ? AND m.has_attachments = 1
		AND EXISTS (SELECT 1 FROM attachments a WHERE a.message_id = m.id AND `+calendarPart+`)
		AND NOT EXISTS (SELECT 1 FROM invitation_mail i WHERE i.message_id = m.id
			AND NOT (i.method = 'REPLY' AND i.trusted = 0 AND `+msgInSent+`)) ORDER BY m.date DESC LIMIT 6`, m.thread, m.id)
	if err != nil {
		return
	}
	for _, r := range rows.Values {
		other, err := s.inviteMail(ctx, store.Int(r[0]))
		if err != nil {
			return
		}
		cal, err := s.readInvite(ctx, f, other.id)
		if errors.Is(err, ErrNoInvitation) {
			cal, err = &gomail.Invite{}, nil // known to hold none: not asked again
		}
		if err == nil {
			err = s.keepInvite(ctx, other, cal, me)
		}
		if err != nil {
			slog.Info("an invitation's other mail was not read", "message", other.id, "err", err)
			return
		}
	}
}

// writerOf is who a calendar says it is from: the attendee that answers, else
// the organizer.
func writerOf(cal *gomail.Invite) gomail.Invitee {
	if (cal.Method == "REPLY" || cal.Method == "COUNTER") && len(cal.Event.Attendees) > 0 {
		return cal.Event.Attendees[0]
	}
	return cal.Event.Organizer
}

// keepInvite stores what message m says of its event.
func (s *Service) keepInvite(ctx context.Context, m inviteMail, cal *gomail.Invite, me userAddresses) error {
	e := cal.Event
	attendee, status, trusted := "", "", false
	if cal.Method == "REPLY" {
		// Only the copy of his own in Sent is the user's answer: anyone can
		// write him a mail that says he gave one.
		if len(e.Attendees) == 1 && m.sent && me.is(e.Attendees[0].Email) {
			attendee, status, trusted = strings.ToLower(e.Attendees[0].Email), e.Attendees[0].Status, true
		}
	} else if e.UID != "" {
		if mine, ok := me.invited(e); ok { // two of his addresses may be invited, by a mail each
			attendee = strings.ToLower(mine.Email)
		}
		w, err := s.inviteWarning(ctx, m, e.Organizer)
		if err != nil {
			return err
		}
		trusted = w == ""
	}
	_, err := s.db.Execute(ctx, `INSERT OR REPLACE INTO invitation_mail(message_id, uid, recurrence, organizer, method, sequence, stamp, starts, ends, attendee, status, trusted)
		SELECT id, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ? FROM messages WHERE id = ?`, e.UID, e.Recurrence, strings.ToLower(e.Organizer.Email), cal.Method,
		e.Sequence, max(0, e.Stamp.Unix()), e.Start.Unix(), e.End.Unix(), attendee, status, b2i(trusted), m.id)
	return err
}

// laterVersion marks the invitation that a later mail of its organizer
// replaced or cancelled.
func (s *Service) laterVersion(ctx context.Context, o *openInvite) error {
	e := o.cal.Event
	if e.UID == "" || o.inv.Cancelled {
		return nil
	}
	rows, err := s.db.Query(ctx, `SELECT method FROM invitation_mail WHERE uid = ? AND organizer = ? AND trusted = 1 AND message_id != ?
		AND attendee IN ('', ?) AND (method = 'REQUEST' AND recurrence = ? OR method = 'CANCEL' AND recurrence IN ('', ?))
		AND (sequence > ? OR sequence = ? AND stamp > ?) ORDER BY sequence DESC, stamp DESC LIMIT 1`,
		e.UID, strings.ToLower(e.Organizer.Email), o.mail.id, strings.ToLower(o.inv.Mine), e.Recurrence, e.Recurrence, e.Sequence, e.Sequence, max(0, e.Stamp.Unix()))
	if err != nil {
		return err
	}
	for _, r := range rows.Values {
		o.inv.Cancelled = store.Str(r[0]) == "CANCEL"
		o.inv.Outdated = !o.inv.Cancelled
	}
	return nil
}

// givenAnswer is an answer with the version of the invitation it was for.
type givenAnswer struct {
	InvitationAnswer
	sequence     int
	starts, ends int64
	stamp        int64
}

// before: e is newer than what was answered, or its time changed, so the
// answer no longer says anything of it.
func (a givenAnswer) before(e gomail.InviteEvent) bool {
	return e.Sequence > a.sequence || e.Sequence == a.sequence && e.Stamp.Unix() > a.stamp && (e.Start.Unix() != a.starts || e.End.Unix() != a.ends)
}

// lastAnswer is the user's last answer to e as attendee: one given here, or
// one of another Godwit whose copy in Sent was read. nil for none.
func (s *Service) lastAnswer(ctx context.Context, e gomail.InviteEvent, attendee string) (*givenAnswer, error) {
	key := []any{e.UID, e.Recurrence, strings.ToLower(e.Organizer.Email), strings.ToLower(attendee)}
	rows, err := s.db.Query(ctx, `SELECT a.status, a.note, a.stamp, a.outbox_id, COALESCE(o.state, 'done'), o.send_after, a.sequence, a.starts, a.ends, a.account_id
		FROM invitation_answers a LEFT JOIN outbox o ON o.id = a.outbox_id
		WHERE a.uid = ? AND a.recurrence = ? AND a.organizer = ? AND a.attendee = ? ORDER BY a.id DESC LIMIT 1`, key...)
	if err != nil {
		return nil, err
	}
	var last *givenAnswer
	for _, r := range rows.Values {
		last = &givenAnswer{InvitationAnswer: InvitationAnswer{Status: store.Str(r[0]), Note: store.Str(r[1]), At: time.Unix(store.Int(r[2]), 0),
			OutboxID: store.Int(r[3]), AccountID: store.Int(r[9]), State: answerState(store.Str(r[4])), SendAfter: unixMilli(r[5])},
			sequence: int(store.Int(r[6])), starts: store.Int(r[7]), ends: store.Int(r[8]), stamp: store.Int(r[2])}
	}
	rows, err = s.db.Query(ctx, `SELECT status, stamp, sequence, starts, ends FROM invitation_mail WHERE uid = ? AND recurrence = ? AND organizer = ? AND attendee = ?
		AND method = 'REPLY' AND trusted = 1 ORDER BY stamp DESC LIMIT 1`, key...)
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Values {
		if at := store.Int(r[1]); last == nil || at > last.stamp {
			last = &givenAnswer{InvitationAnswer: InvitationAnswer{Status: store.Str(r[0]), At: time.Unix(at, 0), State: "sent"},
				sequence: int(store.Int(r[2])), starts: store.Int(r[3]), ends: store.Int(r[4]), stamp: at}
		}
	}
	return last, nil
}

func answerState(outbox string) string {
	switch outbox {
	case "queued", "sending":
		return "queued"
	case "failed":
		return "failed"
	case "send_uncertain":
		return "uncertain"
	}
	return "sent"
}

// userAddresses are the addresses that are the user's, each with the drafts
// that can leave from it, the message's own account first.
type userAddresses struct {
	known map[string]bool   // by AddrKey, also those that cannot send
	boxes map[string]string // the first of known in each mailboxOf
	from  map[string][]Draft
}

// is reports whether addr is the user: one of the addresses, or the same box
// written otherwise (a tag after a plus, Gmail's dots).
func (u userAddresses) is(addr string) bool { _, ok := u.find(addr); return ok }

func (u userAddresses) find(addr string) (string, bool) {
	k := gomail.AddrKey(addr)
	if u.known[k] {
		return k, true
	}
	have, ok := u.boxes[mailboxOf(k)]
	return have, ok
}

// mailboxOf is the box that mail to an address reaches: without the tag after
// its plus, and on Gmail without dots.
func mailboxOf(k string) string {
	local, domain, ok := strings.Cut(k, "@")
	if !ok {
		return ""
	}
	local, _, _ = strings.Cut(local, "+")
	if domain == "gmail.com" || domain == "googlemail.com" {
		local, domain = strings.ReplaceAll(local, ".", ""), "gmail.com"
	}
	if local == "" {
		return ""
	}
	return local + "@" + domain
}

// invited is the attendee that is the user: one that can answer before one
// that cannot, one written as his address is before a variant of it. Never the
// organizer's own line, who may invite himself at another of his addresses.
func (u userAddresses) invited(e gomail.InviteEvent) (gomail.Invitee, bool) {
	best, rank := gomail.Invitee{}, 0
	organizer := mailboxOf(gomail.AddrKey(e.Organizer.Email))
	for _, a := range slices.Concat(e.Attendees, e.Rest) {
		k, ok := u.find(a.Email)
		if !ok || organizer != "" && mailboxOf(k) == organizer {
			continue
		}
		n := 1
		if len(u.from[k]) > 0 {
			n += 2
			if u.from[k][0].Mode != "" { // the account the mail came to
				n += 2
			}
		}
		if k == gomail.AddrKey(a.Email) {
			n++
		}
		if n > rank {
			best, rank = a, n
		}
	}
	return best, rank > 0
}

// userAddresses gathers the addresses for a mail m: every account's and its
// identities' (a shared mailbox or a group is one of these), and the masked
// addresses of SimpleLogin and Apple. A draft of m's own account has the Mode
// "reply".
func (s *Service) userAddresses(ctx context.Context, m inviteMail) (userAddresses, error) {
	u := userAddresses{known: map[string]bool{}, boxes: map[string]string{}, from: map[string][]Draft{}}
	rows, err := s.db.Query(ctx, `SELECT a.id, a.name, a.email, 0, '', '', a.receive_only FROM accounts a WHERE a.kind IS NOT ?1
		UNION ALL SELECT a.id, a.name, a.email, i.id, i.name, i.email, a.receive_only FROM identities i JOIN accounts a ON a.id = i.account_id WHERE a.kind IS NOT ?1`, KindLocalArchive)
	if err != nil {
		return u, err
	}
	sends := map[int64]bool{}
	add := func(addr string, d Draft) {
		k := gomail.AddrKey(addr)
		u.known[k] = true
		if b := mailboxOf(k); b != "" && u.boxes[b] == "" {
			u.boxes[b] = k
		}
		if !sends[d.AccountID] {
			return
		}
		at := len(u.from[k])
		if d.AccountID == m.account {
			d.Mode = "reply"
			if i := slices.IndexFunc(u.from[k], func(x Draft) bool { return x.Mode == "" }); i >= 0 {
				at = i
			}
		}
		u.from[k] = slices.Insert(u.from[k], at, d)
	}
	for _, r := range rows.Values {
		d := Draft{AccountID: store.Int(r[0]), IdentityID: store.Int(r[3]), From: fromHeader(store.Str(r[1]), store.Str(r[2]), store.Str(r[4]), store.Str(r[5]))}
		if store.Int(r[6]) == 0 {
			sends[d.AccountID] = true
		}
		add(cmp.Or(store.Str(r[5]), store.Str(r[2])), d)
	}
	sl, err := s.simpleLoginRow(ctx)
	if err != nil {
		return u, err
	}
	if sl.Enabled {
		aliases, err := s.simpleLoginAliases(ctx, "enabled != 0")
		if err != nil {
			return u, err
		}
		for _, a := range aliases {
			for _, id := range a.AccountIDs {
				add(a.Email, Draft{AccountID: id, From: a.Email, SimpleLoginAlias: a.Email})
			}
		}
	}
	if f, err := s.appleRelayForward(ctx, m.id); err != nil {
		return u, err
	} else if f.Verified && f.Alias != "" {
		add(f.Alias, Draft{AccountID: m.account, From: f.Alias, AppleRelay: true, AppleRelayAlias: f.Alias})
	}
	return u, nil
}

// answerFrom is the mail that answers as mine, without its text: to the
// organizer and nobody else. nil when nothing here can send it.
func (s *Service) answerFrom(ctx context.Context, me userAddresses, m inviteMail, mine string, organizer gomail.Invitee) (*Draft, error) {
	k, _ := me.find(mine)
	if len(me.from[k]) == 0 {
		return nil, nil
	}
	d := me.from[k][0]
	d.Mode, d.SourceMessageID, d.To, d.Format = "reply", m.id, []string{organizer.Email}, FormatHTML
	switch {
	case d.SimpleLoginAlias != "":
		// The mail's own reverse alias is the organizer's: no need to ask SimpleLogin for one.
		f, err := s.simpleLoginForward(ctx, m.id)
		if err != nil {
			return nil, err
		}
		if f.Trusted && f.Alias == d.SimpleLoginAlias && gomail.AddrKey(f.SenderEmail) == gomail.AddrKey(organizer.Email) {
			d.To = []string{f.ReverseAlias}
		}
	case d.AppleRelay:
		// Apple forwards answers to who wrote, and to nobody else.
		f, err := s.appleRelayForward(ctx, m.id)
		if err != nil || gomail.AddrKey(f.SenderEmail) != gomail.AddrKey(organizer.Email) {
			return nil, err
		}
		d.To = []string{f.Relay}
	}
	return &d, nil
}

// inviteWarning is why mail m, which says it is from organizer, needs a look
// before it is believed or answered, "" for no reason. Anyone can write any
// organizer in a file, and an answer tells that address that the user reads
// his mail.
func (s *Service) inviteWarning(ctx context.Context, m inviteMail, organizer gomail.Invitee) (string, error) {
	if m.junk {
		return InvitationJunk, nil
	}
	sec := gomail.EvaluateSecurity(m.from, m.auth)
	if m.status != "" {
		sec = gomail.DBToSecurityReport(m.from, m.auth, m.status, m.reason)
	}
	if sec.Status == gomail.SecurityFraud {
		return InvitationAuth, nil
	}
	senders := []string{gomail.AddrKey(m.from)}
	if f, err := s.simpleLoginForward(ctx, m.id); err != nil {
		return "", err
	} else if f.Trusted && f.SenderEmail != "" {
		senders = []string{gomail.AddrKey(f.SenderEmail)} // the real sender, behind the reverse alias
	}
	if f, err := s.appleRelayForward(ctx, m.id); err != nil {
		return "", err
	} else if f.Verified && f.SenderEmail != "" {
		senders = []string{gomail.AddrKey(f.SenderEmail)}
	}
	if organizer.Email == "" || slices.ContainsFunc(senders, func(from string) bool { return speaksFor(from, organizer, m.auth) }) {
		return "", nil
	}
	return InvitationOrganizer, nil
}

// speaksFor reports whether mail from the address from may invite for
// organizer: it is theirs, or of their company, as an assistant's is, or of
// the calendar service that keeps the organizer's answers.
func speaksFor(from string, organizer gomail.Invitee, auth string) bool {
	org := gomail.AddrKey(organizer.Email)
	if b := mailboxOf(org); b != "" && b == mailboxOf(from) {
		return true
	}
	root := rootDomain(addrDomain(org))
	if siteOfDomain(root) != "" && root == rootDomain(addrDomain(from)) {
		return true
	}
	// signed: the mail bears the signature of domain, whatever its From says.
	signed := func(domain string) bool {
		r := gomail.EvaluateSecurity("x@"+domain, auth)
		return r.DKIMPass || r.DMARCPass
	}
	switch addrDomain(org) {
	case "group.calendar.google.com": // a shared calendar of Google's: only Google reads its answers
		return signed("google.com")
	case "imip.me.com": // iCloud's address for answers
		return gomail.AddrKey(organizer.Contact) == from || slices.Contains([]string{"icloud.com", "me.com", "mac.com", "apple.com"}, rootDomain(addrDomain(from))) && signed(addrDomain(from))
	}
	// Google's own robot writes for whoever it checked is the organizer.
	return (from == "calendar-notification@google.com" || from == "calendar-server@google.com") && signed("google.com")
}

// answerWords are the i18n keys of an answer's subject and text.
var answerWords = map[string]string{gomail.InviteAccepted: "accepted", gomail.InviteTentative: "tentative", gomail.InviteDeclined: "declined"}

// AnswerInvitation sends the user's answer to the organizer of message's
// invitation, and to nobody else: answer is "accepted", "tentative" or
// "declined", note a word with it ("" none). It leaves by the outbox after
// UndoSendWindow; CancelOutbox takes it back until then, and the invitation
// asks again. The same answer twice is one mail, and another one replaces
// what has not left yet. With a Warning, organizer must be the address that
// the user confirmed (ErrInvitationUnconfirmed); it is ignored otherwise.
func (s *Service) AnswerInvitation(ctx context.Context, messageID int64, answer, note, organizer string) (InvitationAnswer, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return InvitationAnswer{}, err
	}
	defer end()
	word := answerWords[answer]
	if word == "" {
		return InvitationAnswer{}, fmt.Errorf("unknown answer %q", answer)
	}
	note = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(note, "\uFFFD"), "\r\n", "\n"))
	if utf8.RuneCountInString(note) > MaxInvitationNote {
		return InvitationAnswer{}, ErrTooLarge
	}
	s.inviteMu.Lock() // what was answered is read, then written
	defer s.inviteMu.Unlock()
	o, err := s.openInvite(ctx, messageID)
	if err != nil {
		return InvitationAnswer{}, err
	}
	if !o.inv.CanAnswer {
		return InvitationAnswer{}, ErrInvitationClosed
	}
	e := o.cal.Event
	if o.inv.Warning != "" && !strings.EqualFold(strings.TrimSpace(organizer), e.Organizer.Email) {
		return InvitationAnswer{}, ErrInvitationUnconfirmed
	}
	if a := o.inv.Answer; a != nil && !o.inv.Changed && o.inv.Status == answer && a.Status == answer && (a.Note == note || note == "") && a.State != "failed" {
		return *a, nil // tapped twice, or given on another device
	}
	d := *o.from
	if err := s.bind(ctx, d.AccountID); err != nil {
		return InvitationAnswer{}, err
	}
	st, err := s.loadSettings(ctx)
	if err != nil {
		return InvitationAnswer{}, err
	}
	lang := i18n.Match(cmp.Or(st.UILanguage, s.opts.SystemLanguage))
	// The name is the one the organizer knows him by: a masked address must not give another.
	name := o.inv.Mine
	for _, a := range slices.Concat(e.Attendees, e.Rest) {
		if a.Email == o.inv.Mine {
			name = cmp.Or(a.Name, name)
		}
	}
	d.Subject = i18n.TfIn(lang, "invite.reply.subject_"+word, cmp.Or(e.Summary, i18n.TIn(lang, "invite.untitled")))
	if note != "" {
		d.HTML = "<p>" + escapeLines(note) + "</p>"
	}
	d.HTML += "<p>" + html.EscapeString(i18n.TfIn(lang, "invite.reply.text_"+word, name)) + "</p>"
	if cs := s.sendCheckers(); len(cs) > 0 { // a plugin may stop any mail; its warnings have no window to show in
		if _, err := s.runSendChecks(ctx, d, cs); err != nil {
			return InvitationAnswer{}, err
		}
	}
	return s.queueAnswer(ctx, o, d, answer, note)
}

// queueAnswer builds the answer d and puts it in the outbox with its row, in
// one transaction, in place of one that has not left.
func (s *Service) queueAnswer(ctx context.Context, o *openInvite, d Draft, answer, note string) (InvitationAnswer, error) {
	e := o.cal.Event
	if d.SimpleLoginAlias != "" { // its network comes first, as in enqueue
		p, err := s.planSimpleLogin(ctx, d)
		if err != nil {
			return InvitationAnswer{}, err
		}
		if len(p.missing) > 0 { // the organizer's address goes to SimpleLogin: audited first (prepareSimpleLoginSend)
			r, err := s.simpleLoginRow(ctx)
			if err != nil {
				return InvitationAnswer{}, err
			}
			if err := s.auditAPI(ctx, "SimpleLoginContacts", o.mail.id, simpleLoginHost(r.BaseURL)); err != nil {
				return InvitationAnswer{}, err
			}
		}
		for _, a := range p.missing {
			if _, err := s.createSimpleLoginContact(ctx, p.alias, a); err != nil {
				return InvitationAnswer{}, fmt.Errorf("%w: %s: %w", ErrSimpleLoginRecipient, a.Address, err)
			}
		}
	}
	slSent, err := s.simpleLoginOutgoing(ctx, &d)
	if err != nil {
		return InvitationAnswer{}, err
	}
	if err := s.appleRelayOutgoing(ctx, &d); err != nil {
		return InvitationAnswer{}, err
	}
	rcpts, err := recipients(d)
	if err != nil {
		return InvitationAnswer{}, err
	}
	now := s.clk().Now()
	stamp := now.Truncate(time.Second)
	if a := o.inv.Answer; a != nil && !stamp.After(a.At) {
		stamp = a.At.Add(time.Second) // calendars keep the answer with the latest stamp
	}
	out := gomail.Outgoing{From: d.From, To: d.To, Subject: d.Subject, HTML: d.HTML,
		Reply: o.cal.Reply(gomail.InviteAnswer{Attendee: o.inv.Mine, Status: answer, Note: note, Stamp: stamp})}
	if _, err := s.threadHeaders(ctx, d, &out); err != nil {
		return InvitationAnswer{}, err
	}
	raw, hdr, err := gomail.Build(out, now)
	if err != nil {
		return InvitationAnswer{}, err
	}
	path := filepath.Join(s.dataDir, "outbox", "invitation-"+strconv.FormatUint(rand.Uint64(), 36)+".eml")
	if err := store.WriteFileAtomic(path, raw); err != nil {
		return InvitationAnswer{}, err
	}
	organizer, attendee := strings.ToLower(e.Organizer.Email), strings.ToLower(o.inv.Mine)
	key := []any{e.UID, e.Recurrence, organizer, attendee}
	// What the new answer replaces: one that is not on its way yet, or may not have left.
	const unsent = `(SELECT o.id FROM outbox o JOIN invitation_answers a ON a.outbox_id = o.id WHERE a.uid = ? AND a.recurrence = ? AND a.organizer = ? AND a.attendee = ?
		AND o.state IN ('queued', 'failed', 'send_uncertain'))`
	old, err := s.db.Query(ctx, "SELECT raw_path, account_id, id FROM outbox WHERE id IN "+unsent, key...)
	if err != nil {
		os.Remove(path)
		return InvitationAnswer{}, err
	}
	sendAfter := now.Add(UndoSendWindow)
	stmts := []sqlite.Statement{
		{SQL: "DELETE FROM reply_records WHERE outbox_id IN " + unsent, Args: key},
		{SQL: "DELETE FROM outbox WHERE id IN " + unsent, Args: key},
		{SQL: "DELETE FROM invitation_answers WHERE uid = ? AND recurrence = ? AND organizer = ? AND attendee = ? AND outbox_id IN (SELECT value FROM json_each(?)) AND outbox_id NOT IN (SELECT id FROM outbox)",
			Args: append(slices.Clone(key), rowIDs(old, 2))},
		{SQL: `INSERT INTO outbox(account_id, message_id_hdr, raw_path, rcpts, state, subject, created_at, send_after) VALUES (?, ?, ?, ?, 'queued', ?, ?, ?)`,
			Args: []any{d.AccountID, hdr, path, encodeList(rcpts), d.Subject, now.Unix(), sendAfter.UnixMilli()}},
		{SQL: `INSERT INTO reply_records(thread_id, outbox_id, at) SELECT thread_id, last_insert_rowid(), max(?, COALESCE(date, 0)) FROM messages WHERE id = ? AND thread_id IS NOT NULL`,
			Args: []any{now.Unix(), o.mail.id}},
		{SQL: `INSERT INTO invitation_answers(account_id, uid, recurrence, organizer, attendee, status, note, sequence, starts, ends, stamp, outbox_id)
			SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, id FROM outbox WHERE raw_path = ?`,
			Args: append(append([]any{d.AccountID}, key...), answer, note, e.Sequence, e.Start.Unix(), e.End.Unix(), stamp.Unix(), path)},
		gateway.Audit(gateway.Entry{Source: AuditUI, Tool: "AnswerInvitation", TargetKind: "message", TargetID: o.mail.id, Destinations: []string{organizer}, Decision: "allow"}, s.secrets.Redact),
	}
	rs, err := s.db.DurableTransaction(ctx, append(stmts, slSent...))
	if err != nil {
		os.Remove(path)
		return InvitationAnswer{}, err
	}
	for _, r := range old.Values {
		if gone, err := s.db.Query(ctx, "SELECT 1 FROM outbox WHERE id = ?", store.Int(r[2])); err == nil && len(gone.Values) == 0 {
			os.Remove(store.Str(r[0]))
		}
		if acc := store.Int(r[1]); acc != d.AccountID {
			s.bus.Publish(events.Event{Type: events.OutboxChanged, AccountID: acc})
		}
	}
	s.bus.Publish(events.Event{Type: events.OutboxChanged, AccountID: d.AccountID})
	s.wakeSender(d.AccountID)
	s.wakeWorker(d.AccountID)
	return InvitationAnswer{Status: answer, Note: note, At: stamp, OutboxID: rs[3].LastInsertID, AccountID: d.AccountID, State: "queued", SendAfter: sendAfter}, nil
}

// rowIDs is column i of rows as a JSON list.
func rowIDs(rows sqlite.Rows, i int) string {
	ids := make([]int64, 0, len(rows.Values))
	for _, r := range rows.Values {
		ids = append(ids, store.Int(r[i]))
	}
	return intList(ids)
}

// answerReplaced reports whether outbox item id is an answer to an invitation
// that the user has since answered otherwise: it was being sent when he did,
// and came back to the queue. Sent now, it would undo the later one.
func (s *Service) answerReplaced(ctx context.Context, id int64) (bool, error) {
	rows, err := s.db.Query(ctx, `SELECT 1 FROM invitation_answers a JOIN invitation_answers b ON b.uid = a.uid AND b.recurrence = a.recurrence
		AND b.organizer = a.organizer AND b.attendee = a.attendee AND b.id > a.id WHERE a.outbox_id = ? LIMIT 1`, id)
	return err == nil && len(rows.Values) > 0, err
}

// InvitationFile is the invitation of a message as a file for a calendar app:
// what the sender wrote, with the user's answer in it, and without the alarms
// and attachments, which such an app would play or fetch.
func (s *Service) InvitationFile(ctx context.Context, messageID int64) (string, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return "", err
	}
	defer end()
	o, err := s.openInvite(ctx, messageID)
	if err != nil {
		return "", err
	}
	status := ""
	if answerWords[o.inv.Status] != "" {
		status = o.inv.Status
	}
	path, err := filepath.Abs(filepath.Join(s.cacheDir(o.mail.account), "invitation-"+strconv.FormatInt(o.mail.id, 10), FileName(string([]rune(o.inv.Summary)[:min(60, utf8.RuneCountInString(o.inv.Summary))]), "invitation")+".ics"))
	if err != nil {
		return "", err
	}
	return path, store.WriteFileAtomic(path, o.cal.File(o.inv.Mine, status))
}

// calendarMail are the messages among ids with a calendar part, known without
// a download: lists mark them.
func (s *Service) calendarMail(ctx context.Context, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.db.Query(ctx, "SELECT DISTINCT a.message_id FROM attachments a WHERE a.message_id IN (SELECT value FROM json_each(?)) AND "+calendarPart, intList(ids))
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Values {
		out[store.Int(r[0])] = true
	}
	return out, nil
}
