package core

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-smtp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/godwit-email/godwit/core/internal/testmail"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/godwit-email/godwit/internal/i18n"
)

// calFile is a calendar of core/mail's samples, with the people of these
// tests in the place of its own: bob invites alice.
func calFile(t *testing.T, name string, swaps ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("mail", "testdata", "invites", name))
	require.NoError(t, err)
	s := strings.NewReplacer("\r\n ", "", "\n ", "").Replace(string(b)) // unfolded, so that names are whole
	s = strings.NewReplacer(append(swaps, "camille@atelier.example", "bob@example.org", "alice@demo.example", "alice@example.com")...).Replace(s)
	return strings.ReplaceAll(s, "\n", "\r\n")
}

// invitation is a mail as Google Calendar builds it: the calendar as a form of
// the text, and again as a file.
func invitation(id, from, to, cal string, extra ...string) string {
	b64 := base64.StdEncoding.EncodeToString([]byte(cal))
	return "From: " + from + "\r\nTo: " + to + "\r\nSubject: Invitation\r\nDate: Mon, 04 Jan 2027 10:15:00 +0100\r\nMessage-ID: <" + id + ">\r\n" +
		strings.Join(append(extra, ""), "\r\n") + "MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=m\r\n\r\n" +
		"--m\r\nContent-Type: multipart/alternative; boundary=a\r\n\r\n" +
		"--a\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nInvitation\r\n" +
		"--a\r\nContent-Type: text/calendar; charset=utf-8; method=REQUEST\r\nContent-Transfer-Encoding: base64\r\n\r\n" + b64 + "\r\n--a--\r\n" +
		"--m\r\nContent-Type: application/ics; name=invite.ics\r\nContent-Disposition: attachment; filename=invite.ics\r\nContent-Transfer-Encoding: base64\r\n\r\n" + b64 + "\r\n--m--\r\n"
}

const bob = "Bob <bob@example.org>"

// invited is an account with one Google invitation of bob's.
func invited(t *testing.T) (*sendEnv, int64) {
	t.Helper()
	e := newSendEnv(t, true)
	e.put(t, "INBOX", invitation("inv@x", bob, "alice@example.com", calFile(t, "google.ics")))
	e.sync(t)
	return e, e.idOf(t, "inv@x")
}

func (e *syncEnv) invitation(t *testing.T, id int64) Invitation {
	t.Helper()
	v, err := e.s.GetInvitation(bg, id, "fr")
	require.NoError(t, err)
	require.NotNil(t, v)
	return *v
}

// sent is the calendar part of the n mails that left, with the last one parsed.
func (e *sendEnv) sent(t *testing.T, n int) (*gomail.Parsed, *gomail.Invite) {
	t.Helper()
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	got := e.smtp.Messages()
	require.Len(t, got, n)
	p, err := gomail.Parse(got[n-1].Data)
	require.NoError(t, err)
	require.Len(t, p.Attachments, 1)
	v, err := gomail.ParseInvite(p.Attachments[0].Data, time.UTC)
	require.NoError(t, err)
	return p, v
}

func TestInvitation(t *testing.T) {
	e, id := invited(t)
	e.put(t, "INBOX", eml("plain@x", bob, "alice@example.com", "plan", day, "no calendar"))
	e.sync(t)

	// Known in lists without a download.
	assert.Zero(t, e.count(t, "SELECT count(*) FROM attachments WHERE cache_path IS NOT NULL"))
	ts, err := e.s.ListThreads(bg, View{Unified: "inbox"}, "", 10)
	require.NoError(t, err)
	ms, err := e.s.ListMessages(bg, View{Unified: "inbox"}, "", 10)
	require.NoError(t, err)
	require.Len(t, ts.Items, 2)
	for i := range ts.Items {
		assert.Equal(t, ts.Items[i].Subject == "Invitation", ts.Items[i].Invitation)
		assert.Equal(t, ms.Items[i].Subject == "Invitation", ms.Items[i].Invitation)
	}
	assert.Zero(t, e.count(t, "SELECT count(*) FROM attachments WHERE cache_path IS NOT NULL"))

	v := e.invitation(t, id)
	assert.Equal(t, "REQUEST", v.Method)
	assert.Equal(t, "Point maquette", v.Summary)
	assert.Equal(t, "2027-01-14T13:00:00Z", v.Start.UTC().Format(time.RFC3339))
	assert.Equal(t, "Europe/Paris", v.Zone)
	assert.Equal(t, 3600, v.ZoneOffset)
	assert.Equal(t, "meet.google.com", v.LinkHost)
	assert.Equal(t, "alice@example.com", v.Mine)
	assert.Equal(t, gomail.InviteNeedsAction, v.Status)
	assert.Len(t, v.Attendees, 4)
	assert.True(t, v.CanAnswer)
	assert.Empty(t, v.Warning)
	assert.Nil(t, v.Answer)
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM attachments WHERE cache_path IS NOT NULL"), "one of the two copies is enough")

	none, err := e.s.GetInvitation(bg, e.idOf(t, "plain@x"), "fr")
	require.NoError(t, err)
	assert.Nil(t, none)
	_, err = e.s.AnswerInvitation(bg, e.idOf(t, "plain@x"), "accepted", "", "")
	assert.ErrorIs(t, err, ErrNoInvitation)
}

// DavMail gives the part no charset, no method, no disposition and no name.
func TestInvitationFromDavMail(t *testing.T) {
	e := newSendEnv(t, false)
	cal := calFile(t, "exchange.ics", "hugo.bernard@projet.example", "bob@example.org", "alice@travail.example", "alice@example.com")
	e.put(t, "INBOX", ("From: " + bob + "\r\nTo: alice@example.com\r\nSubject: Point\r\nMessage-ID: <dav@x>\r\nDate: Tue, 05 Jan 2027 15:30:00 +0100\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/alternative; boundary=a\r\n\r\n--a\r\nContent-Type: text/plain\r\n\r\nBonjour\r\n--a\r\nContent-Type: text/calendar\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" + cal + "\r\n--a--\r\n"))
	e.put(t, "INBOX", ("From: " + bob + "\r\nTo: alice@example.com\r\nSubject: Seul\r\nMessage-ID: <alone@x>\r\nDate: Tue, 05 Jan 2027 15:30:00 +0100\r\nMIME-Version: 1.0\r\nContent-Type: text/calendar\r\n\r\n" + cal))
	e.sync(t)
	for _, id := range []string{"dav@x", "alone@x"} {
		v := e.invitation(t, e.idOf(t, id))
		assert.Equal(t, "Point d'équipe", v.Summary)
		assert.Equal(t, "Réunion Microsoft Teams", v.Location)
		assert.Equal(t, "teams.microsoft.com", v.LinkHost)
		assert.Equal(t, "Toutes les 2 semaines, le mardi, jusqu’au 29 juin 2027", v.Recurrence)
		assert.True(t, v.CanAnswer)
	}
}

func TestAnswerInvitation(t *testing.T) {
	e, id := invited(t)
	a, err := e.s.AnswerInvitation(bg, id, "accepted", "  Avec plaisir & à jeudi <b>\r\nAlice ", "")
	require.NoError(t, err)
	assert.Equal(t, "queued", a.State)
	assert.Equal(t, e.clock.Now().Add(UndoSendWindow).UnixMilli(), a.SendAfter.UnixMilli())
	it := e.onlyItem(t)
	assert.Equal(t, a.OutboxID, it.ID)
	assert.True(t, it.Invitation)
	assert.Zero(t, it.DraftID)
	assert.Equal(t, []string{"bob@example.org"}, it.To)
	e.sync(t)
	assert.Empty(t, e.smtp.Messages(), "the undo window is his")
	v := e.invitation(t, id)
	assert.Equal(t, "accepted", v.Status)
	assert.Equal(t, a.OutboxID, v.Answer.OutboxID)
	assert.Equal(t, e.acc.ID, a.AccountID)
	assert.Equal(t, a.AccountID, v.Answer.AccountID)

	p, cal := e.sent(t, 1)
	got := e.smtp.Messages()[0]
	assert.Equal(t, []string{"bob@example.org"}, got.To, "nobody but the organizer")
	assert.Equal(t, "Alice <alice@example.com>", p.From)
	assert.Equal(t, []string{"bob@example.org"}, p.To)
	assert.Empty(t, p.Cc)
	assert.Equal(t, "Accepted: Point maquette", p.Subject)
	assert.Equal(t, "inv@x", p.InReplyTo)
	assert.Equal(t, "Avec plaisir & à jeudi <b>\nAlice\nalice@example.com accepted this invitation.", strings.ReplaceAll(p.Text, "\r\n", "\n"))
	raw := string(got.Data)
	assert.Contains(t, raw, "Content-Type: multipart/alternative;")
	assert.Regexp(t, `(?i)Content-Type: text/calendar; charset=utf-8; method=REPLY\r\n`, raw)
	assert.Equal(t, "text/calendar", p.Attachments[0].ContentType)
	assert.Equal(t, len(p.Attachments[0].Data), len(bytes.ReplaceAll(bytes.ReplaceAll(p.Attachments[0].Data, []byte("\r\n"), []byte("\n")), []byte("\n"), []byte("\r\n"))), "CRLF, and only that")
	assert.Equal(t, "REPLY", cal.Method)
	assert.Equal(t, "4kq0f2u8example@google.com", cal.Event.UID)
	assert.Equal(t, []gomail.Invitee{{Email: "alice@example.com", Status: gomail.InviteAccepted}}, cal.Event.Attendees)
	assert.Equal(t, "bob@example.org", cal.Event.Organizer.Email)
	assert.Equal(t, "Avec plaisir & à jeudi <b>\nAlice", cal.Event.Comment)
	assert.Equal(t, a.At.Unix(), cal.Event.Stamp.Unix())
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM audit_log WHERE tool = 'AnswerInvitation' AND source = ? AND target_id = ?", AuditUI, id))

	// The same again is the same mail; another one goes after it, and is newer.
	same, err := e.s.AnswerInvitation(bg, id, "accepted", "", "")
	require.NoError(t, err)
	assert.Equal(t, "sent", same.State)
	e.sent(t, 1)
	_, err = e.s.AnswerInvitation(bg, id, "declined", "", "")
	require.NoError(t, err)
	_, cal2 := e.sent(t, 2)
	assert.Equal(t, gomail.InviteDeclined, cal2.Event.Attendees[0].Status)
	assert.True(t, cal2.Event.Stamp.After(cal.Event.Stamp))
	assert.Equal(t, "declined", e.invitation(t, id).Status)

	for _, bad := range []string{"", "ACCEPTED", "needs-action", "delegated"} {
		_, err := e.s.AnswerInvitation(bg, id, bad, "", "")
		assert.Error(t, err, bad)
	}
	_, err = e.s.AnswerInvitation(bg, id, "accepted", strings.Repeat("é", MaxInvitationNote+1), "")
	assert.ErrorIs(t, err, ErrTooLarge)
}

func TestAnswerInvitationTakenBack(t *testing.T) {
	e, id := invited(t)
	a, err := e.s.AnswerInvitation(bg, id, "accepted", "", "")
	require.NoError(t, err)
	require.NoError(t, e.s.CancelOutbox(bg, a.OutboxID))
	v := e.invitation(t, id)
	assert.Nil(t, v.Answer)
	assert.Equal(t, gomail.InviteNeedsAction, v.Status)
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	assert.Empty(t, e.smtp.Messages())
	assert.Zero(t, e.count(t, "SELECT count(*) FROM reply_records"))
	left, err := os.ReadDir(filepath.Join(e.dir, "outbox"))
	require.NoError(t, err)
	assert.Empty(t, left)

	// Taking back a second answer leaves the first, which was sent.
	_, err = e.s.AnswerInvitation(bg, id, "accepted", "", "")
	require.NoError(t, err)
	e.sent(t, 1)
	a, err = e.s.AnswerInvitation(bg, id, "declined", "", "")
	require.NoError(t, err)
	require.NoError(t, e.s.CancelOutbox(bg, a.OutboxID))
	assert.Equal(t, "accepted", e.invitation(t, id).Status)
	_, err = e.s.AnswerInvitation(bg, id, "tentative", "", "")
	require.NoError(t, err)
	late := e.onlyItem(t).ID
	e.sent(t, 2)
	assert.ErrorIs(t, e.s.CancelOutbox(bg, late), ErrInvalidState, "gone: too late")
	assert.Equal(t, "tentative", e.invitation(t, id).Status)
}

// Two answers at once: one mail leaves, and it is the one the card shows.
func TestAnswerInvitationRaces(t *testing.T) {
	e, id := invited(t)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			_, err := e.s.AnswerInvitation(bg, id, []string{"accepted", "declined", "tentative"}[i%3], "", "")
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	e.onlyItem(t)
	v := e.invitation(t, id)
	_, cal := e.sent(t, 1)
	assert.Equal(t, v.Status, cal.Event.Attendees[0].Status)
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM invitation_answers"))
	left, err := os.ReadDir(filepath.Join(e.dir, "outbox"))
	require.NoError(t, err)
	assert.Empty(t, left)
}

// An answer given as the one before is about to leave takes its place, and one
// that was being sent then, and that the server put off, never leaves after it.
func TestAnswerInvitationReplacedWhileSending(t *testing.T) {
	e, id := invited(t)
	_, err := e.s.AnswerInvitation(bg, id, "accepted", "", "")
	require.NoError(t, err)
	e.smtp.Reply("", testmail.AtData, &smtp.SMTPError{Code: 451, Message: "later"}, true)
	done := make(chan error, 1)
	var once sync.Once
	setFor(t, &beforeOutboxItem, func(int64) {
		once.Do(func() {
			go func() { // it waits for nothing the sender holds
				_, err := e.s.AnswerInvitation(bg, id, "declined", "", "")
				done <- err
			}()
			require.NoError(t, <-done)
		})
	})
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	e.clock.Advance(2 * time.Hour)
	e.sync(t)
	got := e.smtp.Messages()
	require.Len(t, got, 1)
	p, err := gomail.Parse(got[0].Data)
	require.NoError(t, err)
	assert.Equal(t, "Declined: Point maquette", p.Subject)

	// The same with the item back in the queue: the user's later word counts.
	_, err = e.s.AnswerInvitation(bg, id, "accepted", "", "")
	require.NoError(t, err)
	first := e.onlyItem(t).ID
	_, err = e.s.db.Execute(bg, "UPDATE outbox SET state = 'sending' WHERE id = ?", first)
	require.NoError(t, err)
	_, err = e.s.AnswerInvitation(bg, id, "tentative", "", "")
	require.NoError(t, err)
	_, err = e.s.db.Execute(bg, "UPDATE outbox SET state = 'queued' WHERE id = ?", first)
	require.NoError(t, err)
	_, cal := e.sent(t, 2)
	assert.Equal(t, gomail.InviteTentative, cal.Event.Attendees[0].Status)
}

func TestInvitationWarnings(t *testing.T) {
	e := newSendEnv(t, false)
	cal := calFile(t, "google.ics")
	e.put(t, "INBOX", invitation("other@x", "Eve <eve@elsewhere.example>", "alice@example.com", cal))
	e.put(t, "INBOX", "Authentication-Results: mx.example.com; dmarc=fail header.from=example.org\r\n"+invitation("fail@x", bob, "alice@example.com", cal))
	e.put(t, "INBOX", invitation("assistant@x", "Carol <carol@mail.example.org>", "alice@example.com", cal))
	e.im.User.Create("Junk", nil)
	e.put(t, "Junk", invitation("junk@x", bob, "alice@example.com", strings.ReplaceAll(cal, "4kq0f2u8", "junk")))
	e.sync(t)

	v := e.invitation(t, e.idOf(t, "other@x"))
	assert.Equal(t, InvitationOrganizer, v.Warning)
	assert.True(t, v.CanAnswer)
	assert.Equal(t, InvitationAuth, e.invitation(t, e.idOf(t, "fail@x")).Warning)
	assert.Empty(t, e.invitation(t, e.idOf(t, "assistant@x")).Warning, "one company")
	for _, id := range []string{"other@x", "fail@x"} {
		for _, said := range []string{"", "eve@elsewhere.example"} {
			_, err := e.s.AnswerInvitation(bg, e.idOf(t, id), "accepted", "", said)
			assert.ErrorIs(t, err, ErrInvitationUnconfirmed)
		}
	}
	assert.Zero(t, e.count(t, "SELECT count(*) FROM outbox"))
	_, err := e.s.AnswerInvitation(bg, e.idOf(t, "other@x"), "accepted", "", "Bob@example.org")
	require.NoError(t, err)
	e.sent(t, 1)
	assert.Equal(t, []string{"bob@example.org"}, e.smtp.Messages()[0].To, "the organizer, not who wrote")

	v = e.invitation(t, e.idOf(t, "junk@x"))
	assert.Equal(t, InvitationJunk, v.Warning)
	assert.False(t, v.CanAnswer)
	_, err = e.s.AnswerInvitation(bg, e.idOf(t, "junk@x"), "accepted", "", "bob@example.org")
	assert.ErrorIs(t, err, ErrInvitationClosed)
}

func TestSpeaksFor(t *testing.T) {
	google := "mx.example.com; dkim=pass header.d=google.com"
	for _, c := range []struct {
		from, organizer, auth string
		want                  bool
	}{
		{"bob@example.org", "BOB@example.org", "", true},
		{"b.ob@gmail.com", "bob+cal@googlemail.com", "", true},
		{"ann@gmail.com", "bob@gmail.com", "", false},
		{"ann@orange.fr", "bob@orange.fr", "", false},
		{"no-reply@cal.com", "bob@example.org", "", false},
		{"bob@example.org", "c_123@group.calendar.google.com", google, true},
		{"bob@example.org", "c_123@group.calendar.google.com", "", false},
		{"calendar-notification@google.com", "bob@example.org", google, true},
		{"calendar-notification@google.com", "bob@example.org", "", false},
		{"noreply@email.apple.com", "2_x@imip.me.com", "mx.example.com; dkim=pass header.d=email.apple.com", true},
		{"eve@elsewhere.example", "2_x@imip.me.com", "", false},
	} {
		assert.Equal(t, c.want, speaksFor(c.from, gomail.Invitee{Email: c.organizer}, c.auth), c.from+" for "+c.organizer)
	}
}

func TestInvitationVersions(t *testing.T) {
	e, id := invited(t)
	_, err := e.s.AnswerInvitation(bg, id, "accepted", "", "")
	require.NoError(t, err)
	e.sent(t, 1)
	moved := calFile(t, "google.ics", "SEQUENCE:0", "SEQUENCE:1", "20270114T140000", "20270115T140000", "20270114T150000", "20270115T150000", "20270104T091500Z", "20270106T091500Z")
	e.put(t, "INBOX", invitation("moved@x", bob, "alice@example.com", moved))
	// Another version of it, from someone who is not the organizer, counts for nothing.
	e.put(t, "INBOX", invitation("fake@x", "Eve <eve@elsewhere.example>", "alice@example.com", strings.ReplaceAll(calFile(t, "cancel.ics"), "SEQUENCE:1", "SEQUENCE:9")))
	e.sync(t)

	assert.Equal(t, InvitationOrganizer, e.invitation(t, e.idOf(t, "fake@x")).Warning)
	v := e.invitation(t, e.idOf(t, "moved@x"))
	assert.True(t, v.Changed, "a newer version asks again")
	assert.Equal(t, gomail.InviteNeedsAction, v.Status)
	assert.Equal(t, "accepted", v.Answer.Status)
	assert.True(t, v.CanAnswer)

	v = e.invitation(t, id)
	assert.True(t, v.Outdated)
	assert.False(t, v.CanAnswer || v.Cancelled)
	_, err = e.s.AnswerInvitation(bg, id, "declined", "", "")
	assert.ErrorIs(t, err, ErrInvitationClosed)

	_, err = e.s.AnswerInvitation(bg, e.idOf(t, "moved@x"), "accepted", "", "")
	require.NoError(t, err)
	_, cal := e.sent(t, 2)
	assert.Equal(t, 1, cal.Event.Sequence)
	v = e.invitation(t, e.idOf(t, "moved@x"))
	assert.False(t, v.Changed)
	assert.Equal(t, "accepted", v.Status)

	e.put(t, "INBOX", invitation("cancel@x", bob, "alice@example.com", calFile(t, "cancel.ics", "SEQUENCE:1", "SEQUENCE:2")))
	e.sync(t)
	v = e.invitation(t, e.idOf(t, "cancel@x"))
	assert.True(t, v.Cancelled)
	assert.False(t, v.CanAnswer)
	v = e.invitation(t, e.idOf(t, "moved@x"))
	assert.True(t, v.Cancelled, "the older mail knows too")
	assert.False(t, v.CanAnswer)
}

// An answer given on one device shows on the other, from its copy in Sent; a
// mail in the inbox that only claims to be his answer does not.
func TestInvitationAnsweredElsewhere(t *testing.T) {
	im, ds := newDevices(t, 2)
	mac, phone := ds[0], ds[1]
	cal := calFile(t, "google.ics", "alice@demo.example", "alice@example.org", "bob@example.org", "bob@example.net", "camille@atelier.example", "bob@example.net")
	mac.put(t, "INBOX", invitation("inv@x", "Bob <bob@example.net>", "alice@example.org", cal))
	mac.sync(t)
	phone.sync(t)
	v := phone.invitation(t, phone.idOf(t, "inv@x"))
	require.True(t, v.CanAnswer)
	_, err := phone.s.AnswerInvitation(bg, v.MessageID, "tentative", "", "")
	require.NoError(t, err)
	phone.later(t, UndoSendWindow)
	_ = im
	mac.later(t, UndoSendWindow)
	v = mac.invitation(t, mac.idOf(t, "inv@x"))
	assert.Equal(t, "tentative", v.Status)
	require.NotNil(t, v.Answer)
	assert.Equal(t, "sent", v.Answer.State)
	assert.Zero(t, v.Answer.OutboxID)

	reply := strings.NewReplacer("louis@projet.example", "alice@example.org", "alice@demo.example", "bob@example.net", "reunion-alice-1@demo.example", "4kq0f2u8example@google.com",
		"20270108T101500Z", "29990108T101500Z").Replace(calFile(t, "reply.ics", "alice@demo.example", "bob@example.net"))
	mac.put(t, "INBOX", invitation("forged@x", "Alice <alice@example.org>", "alice@example.org", reply, "In-Reply-To: <inv@x>", "References: <inv@x>"))
	mac.sync(t)
	assert.Equal(t, "tentative", mac.invitation(t, mac.idOf(t, "inv@x")).Status)
}

// The copy of his answer can be read before its folder is known as Sent: the
// user chooses it later, or Gmail's All Mail came first.
func TestInvitationAnswerSeenBeforeSent(t *testing.T) {
	e, id := invited(t)
	reply := strings.NewReplacer("louis@projet.example", "alice@example.com", "alice@demo.example", "bob@example.org", "reunion-alice-1@demo.example", "4kq0f2u8example@google.com").
		Replace(calFile(t, "reply.ics", "alice@demo.example", "bob@example.org"))
	mail := invitation("answer@x", "Alice <alice@example.com>", "bob@example.org", reply, "In-Reply-To: <inv@x>", "References: <inv@x>")
	require.NoError(t, e.im.User.Create("Envois", nil))
	e.put(t, "Envois", mail)
	e.sync(t)
	assert.Equal(t, gomail.InviteNeedsAction, e.invitation(t, id).Status)
	require.NoError(t, e.s.SetRoleFolder(bg, e.acc.ID, "sent", e.rows(t, "SELECT id FROM folders WHERE name = 'Envois'")[0][0].(int64)))
	assert.Equal(t, gomail.InviteDeclined, e.invitation(t, id).Status)
}

// Two of his addresses are invited, by a mail each: neither mail is an older
// version of the other, and each has its own answer.
func TestInvitationOfTwoAddresses(t *testing.T) {
	e := newSendEnv(t, true)
	_, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Email: "team@example.com"})
	require.NoError(t, err)
	e.put(t, "INBOX", invitation("one@x", bob, "alice@example.com", calFile(t, "google.ics")))
	e.put(t, "INBOX", invitation("two@x", bob, "team@example.com", calFile(t, "google.ics", "alice@demo.example", "team@example.com", "20270104T091500Z", "20270104T091501Z")))
	e.sync(t)
	two := e.invitation(t, e.idOf(t, "two@x"))
	one := e.invitation(t, e.idOf(t, "one@x"))
	assert.False(t, one.Outdated || two.Outdated)
	_, err = e.s.AnswerInvitation(bg, one.MessageID, "accepted", "", "")
	require.NoError(t, err)
	assert.Equal(t, gomail.InviteNeedsAction, e.invitation(t, two.MessageID).Status)
}

// The answer leaves from the address that was invited, whichever of the
// user's it is.
func TestInvitationOfAnotherAddress(t *testing.T) {
	e := newSendEnv(t, false)
	_, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Name: "Équipe", Email: "team@example.com"})
	require.NoError(t, err)
	e.put(t, "INBOX", invitation("team@x", bob, "team@example.com", calFile(t, "google.ics", "alice@demo.example", "Team@example.com")))
	e.put(t, "INBOX", invitation("tag@x", bob, "alice+cal@example.com", calFile(t, "google.ics", "alice@demo.example", "alice+cal@example.com", "4kq0f2u8", "tag")))
	e.put(t, "INBOX", invitation("none@x", bob, "list@example.net", calFile(t, "google.ics", "alice@demo.example", "list@example.net", "4kq0f2u8", "none")))
	e.put(t, "INBOX", invitation("mine@x", "Alice <alice@example.com>", "bob@example.org", calFile(t, "google.ics", "camille@atelier.example", "alice@example.com", "alice@demo.example", "bob@example.org", "4kq0f2u8", "mine")))
	e.put(t, "INBOX", invitation("reply@x", "Louis <louis@projet.example>", "alice@example.com", calFile(t, "reply.ics")))
	e.put(t, "INBOX", invitation("air@x", "Compagnie <resa@compagnie.example>", "alice@example.com", calFile(t, "airline.ics")))
	e.sync(t)

	_, err = e.s.AnswerInvitation(bg, e.idOf(t, "team@x"), "accepted", "", "")
	require.NoError(t, err)
	p, cal := e.sent(t, 1)
	assert.Equal(t, `"Équipe" <team@example.com>`, strings.ReplaceAll(`"`+strings.Trim(p.From[:strings.Index(p.From, " <")], `"`)+`"`+p.From[strings.Index(p.From, " <"):], `""`, `"`))
	assert.Equal(t, "Team@example.com", cal.Event.Attendees[0].Email, "as the organizer wrote it")
	_, err = e.s.AnswerInvitation(bg, e.idOf(t, "tag@x"), "accepted", "", "")
	require.NoError(t, err)
	p, cal = e.sent(t, 2)
	assert.Equal(t, "Alice <alice@example.com>", p.From)
	assert.Equal(t, "alice+cal@example.com", cal.Event.Attendees[0].Email)

	v := e.invitation(t, e.idOf(t, "none@x"))
	assert.Empty(t, v.Mine+v.Status)
	assert.False(t, v.CanAnswer)
	v = e.invitation(t, e.idOf(t, "mine@x"))
	assert.True(t, v.Organizing)
	assert.False(t, v.CanAnswer)
	v = e.invitation(t, e.idOf(t, "reply@x"))
	assert.Equal(t, "declined", v.Status)
	assert.Empty(t, v.Warning)
	assert.Equal(t, "Désolé, je suis en congé.", v.Comment)
	v = e.invitation(t, e.idOf(t, "air@x"))
	assert.Empty(t, v.Method+v.Warning)
	assert.False(t, v.CanAnswer)
	require.Len(t, v.Others, 1)
	assert.Equal(t, -5*3600, v.Others[0].ZoneOffset)

	_, err = e.s.db.Execute(bg, "UPDATE accounts SET receive_only = 1")
	require.NoError(t, err)
	v = e.invitation(t, e.idOf(t, "team@x"))
	assert.Equal(t, "Team@example.com", v.Mine)
	assert.False(t, v.CanAnswer, "it cannot send")
}

// He invites himself, from one of his accounts to another: the one invited
// answers, and the copy in Sent asks for nothing.
func TestInvitationFromHisOtherAddress(t *testing.T) {
	e := newSendEnv(t, true)
	_, err := e.s.AddIdentity(bg, e.acc.ID, IdentityInput{Email: "team@example.com"})
	require.NoError(t, err)
	cal := calFile(t, "google.ics", "camille@atelier.example", "team@example.com")
	e.put(t, "INBOX", invitation("self@x", "Team <team@example.com>", "alice@example.com", cal))
	e.put(t, "Sent", invitation("selfsent@x", "Team <team@example.com>", "alice@example.com", strings.ReplaceAll(cal, "4kq0f2u8", "sent")))
	e.sync(t)
	v := e.invitation(t, e.idOf(t, "self@x"))
	assert.True(t, v.Organizing)
	assert.Equal(t, "alice@example.com", v.Mine, "not the organizer's own line")
	require.True(t, v.CanAnswer)
	assert.False(t, e.invitation(t, e.idOf(t, "selfsent@x")).CanAnswer)
	_, err = e.s.AnswerInvitation(bg, v.MessageID, "accepted", "", "")
	require.NoError(t, err)
	p, got := e.sent(t, 1)
	assert.Equal(t, "Alice <alice@example.com>", p.From)
	assert.Equal(t, []string{"team@example.com"}, p.To)
	assert.Equal(t, "alice@example.com", got.Event.Attendees[0].Email)
}

// A meeting of a whole company: he can answer wherever he is in its list.
func TestInvitationToManyPeople(t *testing.T) {
	e := newSendEnv(t, false)
	var crowd strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&crowd, "ATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:p%d@example.org\n", i)
	}
	cal := strings.Replace(calFile(t, "google.ics"), "ATTENDEE", strings.ReplaceAll(crowd.String(), "\n", "\r\n")+"ATTENDEE", 1)
	e.put(t, "INBOX", invitation("all@x", bob, "alice@example.com", cal))
	e.sync(t)
	v := e.invitation(t, e.idOf(t, "all@x"))
	assert.Equal(t, "alice@example.com", v.Mine)
	assert.True(t, v.CanAnswer)
	assert.Equal(t, 2004, len(v.Attendees)+v.More)
	assert.LessOrEqual(t, len(v.Attendees), 300)
}

// An invitation to a masked address is answered from it, and nothing in the
// answer names the account.
func TestInvitationToMaskedAddress(t *testing.T) {
	e, sl, _ := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	reverse := "bob_at_example_org_x1@" + simplelogintest.ReverseDomain
	e.put(t, "INBOX", invitation("sl@x", slForward, "shop.cat@sl.example", calFile(t, "google.ics", "alice@demo.example", "shop.cat@sl.example"),
		"X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: shop.cat@sl.example", "X-SimpleLogin-Original-From: Bob Smith <bob@example.org>"))
	e.sync(t)
	v := e.invitation(t, e.idOf(t, "sl@x"))
	assert.Equal(t, "shop.cat@sl.example", v.Mine)
	assert.Empty(t, v.Warning, "the sender is who SimpleLogin says, not its reverse alias")
	require.True(t, v.CanAnswer)
	_, err := e.s.AnswerInvitation(bg, v.MessageID, "accepted", "", "")
	require.NoError(t, err)
	p, cal := e.sent(t, 1)
	assert.Equal(t, []string{reverse}, e.smtp.Messages()[0].To)
	assert.Equal(t, "shop.cat@sl.example", cal.Event.Attendees[0].Email)
	assert.NotContains(t, string(p.Attachments[0].Data), "alice@example.com")
	assert.NotContains(t, p.Text+p.HTML+p.Subject, "Alice")
}

func TestInvitationFile(t *testing.T) {
	e, id := invited(t)
	_, err := e.s.AnswerInvitation(bg, id, "accepted", "", "")
	require.NoError(t, err)
	path, err := e.s.InvitationFile(bg, id)
	require.NoError(t, err)
	assert.Equal(t, "Point maquette.ics", filepath.Base(path))
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(b), "VALARM")
	v, err := gomail.ParseInvite(b, time.UTC)
	require.NoError(t, err)
	assert.Equal(t, gomail.InviteAccepted, v.Event.Attendees[1].Status)
}

func TestInvitationOffline(t *testing.T) {
	e, id := invited(t)
	e.im.Stop()
	_, err := e.s.GetInvitation(bg, id, "fr")
	assert.Error(t, err, "the card says it could not be read, and asks again")
	e.im.Restart()
	e.invitation(t, id)
	e.im.Stop()
	e.invitation(t, id) // kept
}

func TestRecurrenceWords(t *testing.T) {
	start := time.Date(2027, 1, 12, 10, 0, 0, 0, time.UTC) // a Tuesday
	for rule, want := range map[string]string{
		"FREQ=DAILY":                          "Tous les jours",
		"FREQ=DAILY;INTERVAL=3;COUNT=5":       "Tous les 3 jours, 5 fois",
		"FREQ=WEEKLY":                         "Toutes les semaines, le mardi",
		"FREQ=WEEKLY;BYDAY=TH,TU":             "Toutes les semaines, le mardi et jeudi",
		"FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR":    "Du lundi au vendredi",
		"FREQ=MONTHLY":                        "Tous les mois, le 12",
		"FREQ=MONTHLY;BYDAY=2TU":              "Tous les mois, le deuxième mardi",
		"FREQ=MONTHLY;BYDAY=-1FR":             "Tous les mois, le dernier vendredi",
		"FREQ=YEARLY;UNTIL=20300112":          "Tous les ans, le 12 janvier, jusqu’au 12 janvier 2030",
		"FREQ=YEARLY;BYMONTH=1,7":             "Se répète",
		"FREQ=MONTHLY;BYDAY=MO,TU;BYSETPOS=1": "Se répète",
		"FREQ=DAILY;BYHOUR=9,15":              "Se répète",
		"FREQ=HOURLY":                         "Se répète",
	} {
		cal := "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:u\nDTSTART:" + start.Format("20060102T150405Z") + "\nRRULE:" + rule + "\nEND:VEVENT\nEND:VCALENDAR\n"
		v, err := gomail.ParseInvite([]byte(cal), time.UTC)
		require.NoError(t, err)
		assert.Equal(t, want, recurrenceWords(v.Event, "fr"), rule)
		for _, lang := range i18n.Catalog.Languages() {
			got := recurrenceWords(v.Event, lang)
			assert.NotEmpty(t, got)
			assert.NotContains(t, got, "invite.", lang+" "+rule)
			assert.NotContains(t, got, "{", lang+" "+rule)
		}
	}
}
