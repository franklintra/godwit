package core

import (
	"bytes"
	"context"
	"net"
	netmail "net/mail"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/internal/testclock"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

type sendEnv struct {
	*syncEnv
	smtp  *testmail.Inbox
	clock *testclock.Clock // the Services' clock, reopened ones' too
}

// newSendEnv is newSyncEnv with access to the SMTP inbox. With autoSave the SMTP
// server also files every accepted message into the IMAP Sent folder.
func newSendEnv(t *testing.T, autoSave bool, imapOpts ...testmail.Option) *sendEnv {
	t.Helper()
	keyring.MockInit()
	clock := useTestClock(t)
	dir := t.TempDir()
	s, err := New(bg, Options{DataDir: dir, ImageClient: loopbackImageClient()})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	im := testmail.StartIMAP(t, imapOpts...)
	var opts []testmail.SMTPOption
	if autoSave {
		opts = append(opts, testmail.SaveToSent(im))
	}
	smtpAddr, in := testmail.StartSMTP(t, opts...)
	ai := internalInput(t, im.Addr, smtpAddr, "alice@example.com", true)
	ai.Name, ai.Signature = "Alice", "Alice Liddell\nGodwit"
	acc, err := s.AddAccount(bg, ai)
	require.NoError(t, err)
	return &sendEnv{syncEnv: &syncEnv{s: s, im: im, acc: acc, dir: dir}, smtp: in, clock: clock}
}

// useTestClock gives the Services the test creates a fake clock.
func useTestClock(t *testing.T) *testclock.Clock {
	c := testclock.New(time.Now())
	setFor(t, &testClock, Clock(c))
	return c
}

// sendNew sends a fresh draft to bob, lets its undo window pass and returns
// its Message-ID.
func (e *sendEnv) sendNew(t *testing.T) string {
	t.Helper()
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject, d.HTML = []string{"bob@example.com"}, "hello", "<p>hi</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	return store.Str(e.rows(t, "SELECT message_id_hdr FROM outbox ORDER BY id DESC LIMIT 1")[0][0])
}

func (e *sendEnv) state(t *testing.T) string {
	t.Helper()
	return store.Str(e.rows(t, "SELECT state FROM outbox ORDER BY id DESC LIMIT 1")[0][0])
}

func TestReplyAllDraft(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", eml("o@x", "Bob <bob@example.com>", "alice@example.com, Carol <carol@example.com>", "plan",
		day, "the plan", "Cc: dan@example.com"))
	e.sync(t)
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply_all", e.idOf(t, "o@x"))
	require.NoError(t, err)
	assert.NotZero(t, d.ID)
	assert.Equal(t, []string{"Bob <bob@example.com>"}, d.To)
	assert.Equal(t, []string{"Carol <carol@example.com>", "dan@example.com"}, d.Cc)
	assert.Equal(t, "Re: plan", d.Subject)
	assert.Contains(t, d.HTML, "<blockquote>the plan")
	assert.Contains(t, d.HTML, "Godwit")
	assert.Less(t, strings.Index(d.HTML, "Godwit"), strings.Index(d.HTML, "<blockquote>"), "signature above the quote")
}

// A sent reply has new text, signature, then the quote, in its HTML and text part.
func TestReplySignatureAboveQuote(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", eml("o@x", "Bob <bob@example.com>", "alice@example.com", "plan", day, "the plan"))
	e.sync(t)
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "o@x"))
	require.NoError(t, err)
	_, quote, sig := mail.SplitDraft(d.HTML)
	d.HTML = mail.JoinDraft("<p>Thanks, will do.</p>", quote, sig)
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)

	got := e.smtp.Messages()
	require.Len(t, got, 1)
	p, err := mail.Parse(got[0].Data)
	require.NoError(t, err)
	for part, body := range map[string]string{"html": p.HTML, "text": p.Text} {
		reply, sig, quote := strings.Index(body, "Thanks, will do."), strings.Index(body, "Godwit"), strings.Index(body, "the plan")
		require.True(t, reply >= 0 && sig >= 0 && quote >= 0, "%s: %s", part, body)
		assert.Less(t, reply, sig, part)
		assert.Less(t, sig, quote, "%s: signature above the quote", part)
	}
}

// Display names with commas, quotes and backslashes survive sync, reply and Send.
func TestReplyToQuotedDisplayNames(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", eml("q@x", `"Doe, Jane \"JD\" \\ x" <jane@example.com>`, "alice@example.com", "plan", day, "the plan",
		`Cc: "Smith, Bob" <bob@example.com>`))
	e.sync(t)
	m, err := e.s.GetMessage(bg, e.idOf(t, "q@x"), false)
	require.NoError(t, err)
	from, err := netmail.ParseAddress(m.From)
	require.NoError(t, err, m.From)
	assert.Equal(t, `Doe, Jane "JD" \ x`, from.Name)
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply_all", e.idOf(t, "q@x"))
	require.NoError(t, err)
	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	got := e.smtp.Messages()
	require.Len(t, got, 1)
	assert.ElementsMatch(t, []string{"jane@example.com", "bob@example.com"}, got[0].To)
	h, err := netmail.ReadMessage(bytes.NewReader(got[0].Data))
	require.NoError(t, err)
	to, err := h.Header.AddressList("To")
	require.NoError(t, err)
	assert.Equal(t, []*netmail.Address{{Name: `Doe, Jane "JD" \ x`, Address: "jane@example.com"}}, to)
	cc, err := h.Header.AddressList("Cc")
	require.NoError(t, err)
	assert.Equal(t, []*netmail.Address{{Name: "Smith, Bob", Address: "bob@example.com"}}, cc)
}

func TestForwardCarriesAttachments(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", withAttachments("f@x", "hi", 1))
	e.sync(t)
	d, err := e.s.NewDraft(bg, e.acc.ID, "forward", e.idOf(t, "f@x"))
	require.NoError(t, err)
	assert.Equal(t, "Fwd: files f@x", d.Subject)
	assert.Empty(t, d.To)
	require.Len(t, d.Attachments, 1)
	assert.Equal(t, "f0.pdf", d.Attachments[0].Filename)
	path := store.Str(e.rows(t, "SELECT path FROM draft_attachments")[0][0])
	assert.Equal(t, filepath.Join(e.dir, "drafts", strconv.FormatInt(d.ID, 10)), filepath.Dir(path))
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "%PDF-1.4\n", string(b))
}

func TestForwardDownloadsAttachmentsOverOneLogin(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", withAttachments("f@x", "hi", 3))
	e.sync(t)
	before := e.im.Logins()
	d, err := e.s.NewDraft(bg, e.acc.ID, "forward", e.idOf(t, "f@x"))
	require.NoError(t, err)
	assert.Len(t, d.Attachments, 3)
	assert.Equal(t, before+1, e.im.Logins())
}

func TestSendHTMLWithBcc(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", eml("o@x", "Bob <bob@example.com>", "alice@example.com", "plan", day, "the plan"))
	e.sync(t)
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "o@x"))
	require.NoError(t, err)
	d.HTML = "<p>Hi <b>Bob</b></p>" + d.HTML
	d.Bcc = []string{"dave@example.com"}
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	src := filepath.Join(t.TempDir(), "notes.txt")
	require.NoError(t, os.WriteFile(src, []byte("notes"), 0o600))
	_, err = e.s.AddAttachment(bg, d.ID, src, false)
	require.NoError(t, err)
	draftDir := filepath.Join(e.dir, "drafts", strconv.FormatInt(d.ID, 10))
	require.DirExists(t, draftDir)

	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)

	got := e.smtp.Messages()
	require.Len(t, got, 1)
	assert.ElementsMatch(t, []string{"bob@example.com", "dave@example.com"}, got[0].To)
	assert.Equal(t, "alice@example.com", got[0].From)
	hdr, err := netmail.ReadMessage(bytes.NewReader(got[0].Data))
	require.NoError(t, err)
	assert.NotContains(t, hdr.Header, "Bcc", "no Bcc: header line")
	assert.NotContains(t, string(got[0].Data), "dave@example.com")
	assert.Contains(t, string(got[0].Data), "multipart/alternative")
	p, err := mail.Parse(got[0].Data)
	require.NoError(t, err)
	assert.Equal(t, "o@x", p.InReplyTo)
	assert.Equal(t, []string{"o@x"}, p.References)
	assert.Contains(t, p.HTML, "<b>Bob</b>")
	assert.Contains(t, p.Text, "Hi Bob")
	require.Len(t, p.Attachments, 1)
	assert.Equal(t, "notes", string(p.Attachments[0].Data))

	sent := e.onServer(t, "Sent")
	require.Len(t, sent, 1)
	assert.Equal(t, p.MessageID+` \Seen`, sent[0])
	out, err := e.s.ListOutbox(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Empty(t, out)
	assert.Equal(t, "done", e.state(t))
	assert.NoDirExists(t, draftDir)
	assert.Zero(t, e.count(t, "SELECT count(*) FROM drafts"))
	assert.Zero(t, e.count(t, "SELECT count(*) FROM draft_attachments"))
	entries, _ := os.ReadDir(filepath.Join(e.dir, "outbox"))
	assert.Empty(t, entries, "raw file removed once archived")
}

func TestForwardJoinsOriginalThread(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", eml("o@x", "Bob <bob@example.com>", "alice@example.com", "plan", day, "the plan", "References: <earlier@x>"))
	e.sync(t)
	orig := e.idOf(t, "o@x")
	d, err := e.s.NewDraft(bg, e.acc.ID, "forward", orig)
	require.NoError(t, err)
	d.To = []string{"carol@example.com"} // no participant shared with the original
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)

	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)

	got := e.smtp.Messages()
	require.Len(t, got, 1)
	p, err := mail.Parse(got[0].Data)
	require.NoError(t, err)
	assert.Empty(t, p.InReplyTo, "a forward is not a reply")
	assert.Equal(t, []string{"o@x"}, p.References, "the earlier mail's IDs stay out of it")
	e.sync(t) // the sent copy lands in Sent
	assert.Equal(t, e.count(t, "SELECT thread_id FROM messages WHERE id = ?", orig),
		e.count(t, "SELECT thread_id FROM messages WHERE message_id = ?", p.MessageID))

	th, err := e.s.GetThread(bg, int64(e.count(t, "SELECT thread_id FROM messages WHERE id = ?", orig)))
	require.NoError(t, err)
	require.Len(t, th.Messages, 2)
	assert.Equal(t, orig, th.ReplyTarget, "a reply answers Bob, not the forward's recipient")
}

func TestProviderAutoSavedSentNotDuplicated(t *testing.T) {
	e := newSendEnv(t, true)
	e.sendNew(t)
	e.sync(t)
	assert.Len(t, e.onServer(t, "Sent"), 1)
	assert.Equal(t, "done", e.state(t))
}

func TestArchiveUncertainNotDuplicated(t *testing.T) {
	e := newSendEnv(t, false)
	e.sendNew(t)
	e.im.DropAfterNextAppend()
	require.NoError(t, e.s.SyncNow(bg, e.acc.ID)) // the connection dies mid-append; Fetch reconnects
	assert.Equal(t, "archive_uncertain", e.state(t))
	e.sync(t)
	assert.Len(t, e.onServer(t, "Sent"), 1)
	assert.Equal(t, "done", e.state(t))
	assert.Len(t, e.smtp.Messages(), 1)
}

// A sync sends before it pushes local changes: queued ops never hold the outbox.
func TestOutboxBeforePush(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", eml("m1@x", "bob@example.com", "alice@example.com", "t", "Mon, 05 Oct 2026 09:00:00 +0000", "1"))
	e.sync(t)
	msg := e.rows(t, "SELECT id FROM messages")[0][0].(int64)
	e.sendNew(t)
	require.NoError(t, e.s.SetFlags(bg, []int64{msg}, []string{`\Flagged`}, nil))
	pending := -1
	beforeOutboxItem = func(int64) { pending = int(e.count(t, "SELECT count(*) FROM ops WHERE state = 'pending'")) }
	t.Cleanup(func() { beforeOutboxItem = nil })
	e.sync(t)
	assert.Equal(t, 1, pending, "the flag change was still queued when the mail went")
	assert.Len(t, e.smtp.Messages(), 1)
}

// Rows written under another spelling of the data dir keep their files.
func TestCleanOrphansOtherDataDirSpelling(t *testing.T) {
	e := newSendEnv(t, false)
	e.sendNew(t) // queued: its .eml is live
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(e.dir, link); err != nil {
		t.Skip(err)
	}
	// Its own Service: e.s's background sweeps read dataDir.
	moved := &Service{db: e.s.db, dataDir: link}
	require.NoError(t, moved.cleanOrphans(bg))
	entries, _ := os.ReadDir(filepath.Join(e.dir, "outbox"))
	assert.Len(t, entries, 1)
}

func TestResolveOnlyUncertainOrFailed(t *testing.T) {
	e := newSendEnv(t, false)
	for _, st := range []string{"queued", "sending", "sent", "archiving", "done", "archive_uncertain"} {
		r, err := e.s.db.Execute(bg, "INSERT INTO outbox(account_id, state) VALUES (?, ?)", e.acc.ID, st)
		require.NoError(t, err)
		for _, a := range []string{"confirm_sent", "resend", "discard", "edit"} {
			if st == "archive_uncertain" && a != "resend" {
				continue // decidable, but never sent again
			}
			assert.ErrorIs(t, e.s.ResolveOutbox(bg, r.LastInsertID, a), ErrInvalidState, st+" "+a)
		}
	}
	assert.Error(t, e.s.ResolveOutbox(bg, 999, "discard"))
	r, err := e.s.db.Execute(bg, "INSERT INTO outbox(account_id, state) VALUES (?, 'failed')", e.acc.ID)
	require.NoError(t, err)
	assert.Error(t, e.s.ResolveOutbox(bg, r.LastInsertID, "bogus"))
	require.NoError(t, e.s.ResolveOutbox(bg, r.LastInsertID, "confirm_sent"))
	assert.Equal(t, "sent", e.state(t))
}

func TestUncertainSendIsNotResent(t *testing.T) {
	e := newSendEnv(t, false)
	e.smtp.FailAfterData(1)
	mid := e.sendNew(t)
	e.sync(t)
	assert.Equal(t, "send_uncertain", e.state(t))
	e.sync(t)
	assert.Len(t, e.smtp.Messages(), 1)
	assert.Equal(t, "send_uncertain", e.state(t))

	e.put(t, "Sent", eml("x"+mid, "alice@example.com", "bob@example.com", "hello", day, "near miss"))
	e.sync(t)
	assert.Equal(t, "send_uncertain", e.state(t))

	e.put(t, "Sent", eml(mid, "alice@example.com", "bob@example.com", "hello", day, "the one"))
	e.sync(t)
	assert.Equal(t, "done", e.state(t))
	assert.Len(t, e.onServer(t, "Sent"), 2, "found, so not appended")
	assert.Len(t, e.smtp.Messages(), 1)
}

func TestCrashDuringSendingBecomesUncertain(t *testing.T) {
	e := newSendEnv(t, false)
	e.sendNew(t)
	e.sendNew(t)
	_, err := e.s.db.Execute(bg, "UPDATE outbox SET state = CASE WHEN id = 1 THEN 'sending' ELSE 'archiving' END")
	require.NoError(t, err)
	e.reopen(t)
	var states []string
	for _, r := range e.rows(t, "SELECT state FROM outbox ORDER BY id") {
		states = append(states, store.Str(r[0]))
	}
	assert.Equal(t, []string{"send_uncertain", "archive_uncertain"}, states)
	out, err := e.s.ListOutbox(bg, e.acc.ID)
	require.NoError(t, err)
	require.Len(t, out, 2)
	assert.Equal(t, "hello", out[0].Subject)
}

func TestResolveOutboxResend(t *testing.T) {
	e := newSendEnv(t, false)
	e.smtp.FailAfterData(1)
	e.sendNew(t)
	e.sync(t)
	require.Equal(t, "send_uncertain", e.state(t))
	out, err := e.s.ListOutbox(bg, e.acc.ID)
	require.NoError(t, err)
	require.NoError(t, e.s.ResolveOutbox(bg, out[0].ID, "resend"))
	e.sync(t)
	assert.Len(t, e.smtp.Messages(), 2)
	assert.Equal(t, "done", e.state(t))
	assert.Len(t, e.onServer(t, "Sent"), 1)
}

// A server that cannot be reached is tried again later, with no limit on tries.
func TestSendRetriesAfterNetworkError(t *testing.T) {
	e := newSendEnv(t, false)
	e.sendNew(t)
	_, err := e.s.db.Execute(bg, "UPDATE accounts SET send_port = 1")
	require.NoError(t, err)
	for range 7 {
		e.sync(t)
		e.clock.Advance(time.Hour)
	}
	out, _ := e.s.ListOutbox(bg, e.acc.ID)
	require.Len(t, out, 1)
	assert.Equal(t, "queued", out[0].State)
	assert.Equal(t, 7, out[0].Attempts)
	assert.NotEmpty(t, out[0].LastError)
	_, err = e.s.db.Execute(bg, "UPDATE accounts SET send_port = ?", e.acc.Sending.Port)
	require.NoError(t, err)
	e.sync(t)
	assert.Len(t, e.smtp.Messages(), 1)
}

// A sync stopped while it submits (quitting, the worker stopping) puts the
// item back as it was: not a try, and no wait before the next.
func TestStoppedSendIsNotATry(t *testing.T) {
	e := newSendEnv(t, false)
	e.sendNew(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0") // accepts, never greets
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			if _, err := ln.Accept(); err != nil {
				return
			}
		}
	}()
	_, err = e.s.db.Execute(bg, "UPDATE accounts SET send_port = ?", ln.Addr().(*net.TCPAddr).Port)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(bg)
	done := make(chan error, 1)
	go func() { done <- e.s.SyncNow(ctx, e.acc.ID) }()
	require.Eventually(t, func() bool { return e.state(t) == "sending" }, 5*time.Second, 10*time.Millisecond)
	cancel()
	<-done

	it := e.onlyItem(t)
	assert.Equal(t, "queued", it.State)
	assert.Zero(t, it.Attempts)
	assert.True(t, it.NextAttempt.IsZero(), "no backoff")
	_, err = e.s.db.Execute(bg, "UPDATE accounts SET send_port = ?", e.acc.Sending.Port)
	require.NoError(t, err)
	e.sync(t)
	assert.Len(t, e.smtp.Messages(), 1, "sent on the next round")
}

func TestSendValidates(t *testing.T) {
	e := newSendEnv(t, false)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	check := func() {
		t.Helper()
		assert.Error(t, e.s.Send(bg, d.ID))
		assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM drafts"))
		assert.Zero(t, e.count(t, "SELECT count(*) FROM outbox"))
	}
	check() // no recipients
	d.Cc = []string{"not an address"}
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	check()

	d.Cc = []string{"bob@example.com"}
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	old := attachLimit
	attachLimit = 150
	t.Cleanup(func() { attachLimit = old })
	src := filepath.Join(t.TempDir(), "a.bin")
	require.NoError(t, os.WriteFile(src, make([]byte, 200), 0o600))
	_, err = e.s.AddAttachment(bg, d.ID, src, false)
	assert.ErrorIs(t, err, ErrTooLarge)
	require.NoError(t, os.WriteFile(src, make([]byte, 100), 0o600))
	a1, err := e.s.AddAttachment(bg, d.ID, src, false)
	require.NoError(t, err)
	_, err = e.s.AddAttachment(bg, d.ID, src, false)
	require.NoError(t, err)
	assert.ErrorIs(t, e.s.Send(bg, d.ID), ErrTooLarge)
	check()

	require.NoError(t, e.s.RemoveAttachment(bg, d.ID, a1.ID))
	_, err = e.s.SaveDraft(bg, d)
	require.ErrorIs(t, err, ErrStaleDraft, "an attachment change is a new revision")
	d, err = e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	assert.Len(t, d.Attachments, 1)
	attachLimit = old // the encoded message is bigger than 150 bytes; TestSendRejectsOversizeEncodedMessage covers that
	require.NoError(t, e.s.Send(bg, d.ID))
	assert.Error(t, e.s.Send(bg, d.ID), "a draft is sent once")
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM outbox"))
}

func TestSendRejectsOversizeEncodedMessage(t *testing.T) {
	e := newSendEnv(t, false)
	old := attachLimit
	attachLimit = 1000
	t.Cleanup(func() { attachLimit = old })
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To = []string{"bob@example.com"}
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	src := filepath.Join(t.TempDir(), "a.bin")
	require.NoError(t, os.WriteFile(src, make([]byte, 900), 0o600)) // under the limit; base64 and headers push it over
	_, err = e.s.AddAttachment(bg, d.ID, src, false)
	require.NoError(t, err)
	assert.ErrorIs(t, e.s.Send(bg, d.ID), ErrTooLarge)
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM drafts"))
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM draft_attachments"))
	assert.Zero(t, e.count(t, "SELECT count(*) FROM outbox"))
	entries, _ := os.ReadDir(filepath.Join(e.dir, "outbox"))
	assert.Empty(t, entries)
}

// The user's decision taken while a sync is under way is applied after it, not lost.
func TestResolveWaitsForSync(t *testing.T) {
	e := newSendEnv(t, false)
	e.smtp.FailAfterData(1)
	e.sendNew(t)
	e.sync(t)
	require.Equal(t, "send_uncertain", e.state(t))
	id := store.Int(e.rows(t, "SELECT id FROM outbox")[0][0])
	done := make(chan error, 1)
	beforeOutboxItem = func(int64) {
		beforeOutboxItem = nil
		go func() { done <- e.s.ResolveOutbox(bg, id, "confirm_sent") }()
		select {
		case err := <-done:
			t.Errorf("ResolveOutbox ran during the sync: %v", err)
			done <- err
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Cleanup(func() { beforeOutboxItem = nil })
	e.sync(t)
	require.NoError(t, <-done)
	assert.Equal(t, "sent", e.state(t))
}

// A row changed after processOutbox read it is left alone.
func TestOutboxSkipsChangedItem(t *testing.T) {
	e := newSendEnv(t, false)
	e.sendNew(t)
	e.im.DropAfterNextAppend()
	_ = e.s.SyncNow(bg, e.acc.ID)
	require.Equal(t, "archive_uncertain", e.state(t))
	_, err := e.s.db.Execute(bg, "UPDATE outbox SET attempts = 0, next_attempt_at = NULL") // due now
	require.NoError(t, err)
	beforeOutboxItem = func(id int64) {
		beforeOutboxItem = nil
		_, err := e.s.db.Execute(bg, "UPDATE outbox SET state = 'queued' WHERE id = ?", id) // as if resolved meanwhile
		require.NoError(t, err)
	}
	t.Cleanup(func() { beforeOutboxItem = nil })
	e.sync(t)
	assert.Equal(t, "queued", e.state(t), "the stale archive_uncertain snapshot must not overwrite it")
}

// SaveDraft overlapping Send either lands before Send reads the draft or fails;
// it never succeeds only to have the older content queued.
func TestSaveDraftDuringSend(t *testing.T) {
	e := newSendEnv(t, false)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject = []string{"bob@example.com"}, "old"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	saved := make(chan error, 1)
	afterDraftLoad = func() {
		afterDraftLoad = nil
		nd := d
		nd.Subject = "new"
		go func() { _, err := e.s.SaveDraft(bg, nd); saved <- err }()
		select {
		case err := <-saved:
			t.Error("SaveDraft ran while Send was building the message")
			saved <- err
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Cleanup(func() { afterDraftLoad = nil })
	require.NoError(t, e.s.Send(bg, d.ID))
	assert.ErrorIs(t, <-saved, ErrStaleDraft, "the draft is read-only once sent")
	out, err := e.s.ListOutbox(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Equal(t, "old", out[0].Subject)
}

func TestResolveDiscard(t *testing.T) {
	e := newSendEnv(t, false)
	e.smtp.FailAfterData(1)
	e.sendNew(t)
	e.sync(t)
	raw := store.Str(e.rows(t, "SELECT raw_path FROM outbox")[0][0])
	require.FileExists(t, raw)
	require.NoError(t, e.s.ResolveOutbox(bg, 1, "discard"))
	assert.Zero(t, e.count(t, "SELECT count(*) FROM outbox"))
	assert.NoFileExists(t, raw)
	e.sync(t)
	assert.Len(t, e.smtp.Messages(), 1)
	assert.Empty(t, e.onServer(t, "Sent"))
}

func TestResolveConfirmSent(t *testing.T) {
	e := newSendEnv(t, false)
	e.smtp.FailAfterData(1)
	mid := e.sendNew(t)
	e.sync(t)
	raw := store.Str(e.rows(t, "SELECT raw_path FROM outbox")[0][0])
	require.NoError(t, e.s.ResolveOutbox(bg, 1, "confirm_sent"))
	e.sync(t)
	assert.Equal(t, "done", e.state(t))
	assert.Equal(t, []string{mid + ` \Seen`}, e.onServer(t, "Sent"))
	assert.NoFileExists(t, raw)
	assert.Len(t, e.smtp.Messages(), 1, "confirm_sent does not resend")
}

// sendBlocked queues a message and starts an explicit SyncNow that is held by
// the SMTP server after DATA. It returns the SyncNow result channel.
func (e *sendEnv) sendBlocked(t *testing.T) <-chan error {
	t.Helper()
	entered, release := e.smtp.BlockData()
	t.Cleanup(release)
	e.sendNew(t)
	done := make(chan error, 1)
	go func() { done <- e.s.SyncNow(bg, e.acc.ID) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("SyncNow did not reach SMTP DATA")
	}
	return done
}

// returned waits briefly for SyncNow's result. The call's work ended before the
// shutdown returned (the registry waits for it); only handing the result back to
// this goroutine may still be pending. A SyncNow still blocked in SMTP never
// returns here, because the server is held until the test ends.
func returned(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("the explicit SyncNow was not stopped")
		return nil
	}
}

func TestRemoveAccountWaitsForExplicitSync(t *testing.T) {
	e := newSendEnv(t, false)
	done := e.sendBlocked(t)
	require.NoError(t, e.s.RemoveAccount(bg, e.acc.ID))
	assert.ErrorIs(t, returned(t, done), context.Canceled)
	assert.Zero(t, e.count(t, "SELECT count(*) FROM outbox"))
	assert.Zero(t, e.count(t, "SELECT count(*) FROM accounts"))
}

func TestCloseWaitsForExplicitSync(t *testing.T) {
	e := newSendEnv(t, false)
	done := e.sendBlocked(t)
	require.NoError(t, e.s.Close())
	assert.ErrorIs(t, returned(t, done), context.Canceled)
	assert.ErrorIs(t, e.s.SyncNow(bg, e.acc.ID), ErrClosed)
	e.reopen(t)
	r := e.rows(t, "SELECT state, last_error FROM outbox")
	assert.Equal(t, "send_uncertain", store.Str(r[0][0]))
	assert.NotEmpty(t, store.Str(r[0][1]), "the sync recorded its result before the database closed")
}

// Every explicit call refuses to run after Close.
func TestExplicitCallsAfterClose(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", withAttachments("c@x", "hi", 1))
	e.sync(t)
	mid := e.idOf(t, "c@x")
	att := store.Int(e.rows(t, "SELECT id FROM attachments")[0][0])
	in := internalInput(t, e.im.Addr, "127.0.0.1:1", "x@example.com", false)
	require.NoError(t, e.s.Close())
	_, _, err := e.s.GetAttachment(bg, att)
	assert.ErrorIs(t, err, ErrClosed, "GetAttachment")
	_, err = e.s.GetRawMessage(bg, mid)
	assert.ErrorIs(t, err, ErrClosed, "GetRawMessage")
	assert.ErrorIs(t, e.s.ResolveOutbox(bg, 1, "discard"), ErrClosed, "ResolveOutbox")
	assert.ErrorIs(t, e.s.TestAccount(bg, in), ErrClosed, "TestAccount")
	assert.ErrorIs(t, e.s.SyncNow(bg, e.acc.ID), ErrClosed, "SyncNow")
}

// Drafts are sanitized on read too (rows written before sanitizing on save),
// and saving what was read changes nothing.
func TestDraftReadSanitizedAndStable(t *testing.T) {
	e := newSendEnv(t, false)
	_, err := e.s.db.Execute(bg, `INSERT INTO drafts(account_id, mode, to_addrs, cc_addrs, bcc_addrs, subject, body_html, updated_at)
		VALUES (?, 'new', '[]', '[]', '[]', 'old', ?, 0)`, e.acc.ID, `<p onclick="x()">hi</p><script>alert(1)</script><img src="https://t.example/p.png">`)
	require.NoError(t, err)
	list, err := e.s.ListDrafts(bg, e.acc.ID)
	require.NoError(t, err)
	require.Len(t, list, 1)
	got, err := e.s.GetDraft(bg, list[0].ID)
	require.NoError(t, err)
	for _, h := range []string{list[0].HTML, got.HTML} {
		for _, bad := range []string{"<script", "onclick", "t.example"} {
			assert.NotContains(t, h, bad)
		}
		assert.Contains(t, h, "hi")
	}

	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.HTML = `<div style="color: red; font-size: 14px"><b>bold</b> <a href="https://example.com/a?b=1&amp;c=2">link</a> &lt;tag&gt; 中文</div>` +
		`<table><tr><td colspan="2">cell</td></tr></table><blockquote><p>quoted</p></blockquote>`
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	first := d.HTML
	for range 3 {
		d, err = e.s.GetDraft(bg, d.ID)
		require.NoError(t, err)
		assert.Equal(t, first, d.HTML, "load is stable")
		d, err = e.s.SaveDraft(bg, d)
		require.NoError(t, err)
		assert.Equal(t, first, d.HTML, "save of a loaded draft is stable")
	}
}

func TestSignatureHTMLPlainEscapes(t *testing.T) {
	assert.Equal(t, `<div data-godwit="signature"><p>Bob &lt;bob@x.com&gt;<br>line2</p></div>`,
		signatureHTML("Bob <bob@x.com>\nline2", nil, false), "no delimiter by default")
	assert.Equal(t, `<div data-godwit="signature"><p>-- <br>Bob &lt;bob@x.com&gt;<br>line2</p></div>`,
		signatureHTML("Bob <bob@x.com>\nline2", nil, true))
	assert.Equal(t, "", signatureHTML("", nil, true))
}

func TestSignatureHTMLMarked(t *testing.T) {
	sig := SignatureHTMLPrefix + `<p><b>Bob</b> <a href="https://x.com">site</a><script>alert(1)</script>` +
		`<img src="https://x.com/t.png" onerror="alert(2)"></p><div data-godwit="quote">q</div>`
	got := signatureHTML(sig, nil, true)
	assert.True(t, strings.HasPrefix(got, `<div data-godwit="signature"><p>-- </p><p><b>Bob</b>`), got)
	assert.True(t, strings.HasPrefix(signatureHTML(sig, nil, false), `<div data-godwit="signature"><p><b>Bob</b>`), "no delimiter by default")
	assert.Equal(t, 1, strings.Count(got, "data-godwit"), got)
	assert.Contains(t, got, "<b>Bob</b>")
	assert.Contains(t, got, `href="https://x.com"`)
	for _, bad := range []string{"<script", "alert", "onerror", "t.png"} {
		assert.NotContains(t, got, bad)
	}
	assert.Equal(t, "", signatureHTML(SignatureHTMLPrefix, nil, true))
}

// Settings.SignatureDelimiter: off (the default) a new draft's signature has
// no "-- " line in the HTML or the text part; on, both have it.
func TestSignatureDelimiterSetting(t *testing.T) {
	e := newSendEnv(t, false)
	sig := SignatureHTMLPrefix + "<p>Alice</p>"
	_, err := e.s.UpdateAccount(bg, e.acc.ID, AccountPatch{Signature: &sig})
	require.NoError(t, err)
	st, err := e.s.GetSettings(bg)
	require.NoError(t, err)
	assert.False(t, st.SignatureDelimiter, "off by default")

	send := func(delim bool) string {
		t.Helper()
		st.SignatureDelimiter = delim
		_, err := e.s.SetSettings(bg, st)
		require.NoError(t, err)
		d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
		require.NoError(t, err)
		_, _, block := mail.SplitDraft(d.HTML)
		assert.Equal(t, delim, strings.Contains(block, "-- "), "the HTML, delim %v", delim)
		d.To, d.HTML = []string{"bob@example.com"}, "<p>hi</p>"+d.HTML
		d, err = e.s.SaveDraft(bg, d)
		require.NoError(t, err)
		require.NoError(t, e.s.Send(bg, d.ID))
		e.clock.Advance(UndoSendWindow)
		e.sync(t)
		got := e.smtp.Messages()
		p, err := mail.Parse(got[len(got)-1].Data)
		require.NoError(t, err)
		return p.Text
	}
	assert.NotContains(t, send(false), "-- ", "the text part follows the HTML")
	assert.Regexp(t, `(?m)^-- \r?$`, send(true), "a line of its own")
}

func TestSignatureEditorHTMLLegacy(t *testing.T) {
	assert.Equal(t, "<p>a &amp; b<br>c</p>", SignatureEditorHTML("a & b\nc", nil))
	assert.Equal(t, "", SignatureEditorHTML("", nil))
}

func TestSentArchivedToOverriddenFolder(t *testing.T) {
	e := newSendEnv(t, false)
	require.NoError(t, e.im.User.Create("Sent Messages", nil))
	e.sync(t)
	require.NoError(t, e.s.SetRoleFolder(bg, e.acc.ID, "sent", e.folderID(t, "Sent Messages")))
	e.sendNew(t)
	e.sync(t)
	assert.Len(t, e.onServer(t, "Sent Messages"), 1)
	assert.Empty(t, e.onServer(t, "Sent"))
	assert.Equal(t, "done", e.state(t))
}

func TestSendRefusesLinkReference(t *testing.T) {
	e := newSendEnv(t, false)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.HTML = []string{"bob@example.com"}, "<p>Join: "+linkRefPrefix+"zoom.us/j?m=999&h=0000000000000000</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.ErrorIs(t, e.s.Send(bg, d.ID), ErrLinkRef)
	assert.Zero(t, e.count(t, "SELECT count(*) FROM outbox"))
}

// A placeholder that names no value, in any address, the subject or the
// body (an href's braces percent-encoded too), is never mailed.
func TestSendRefusesAPlaceholder(t *testing.T) {
	const p = "{{BANK_CARD_aaaaaaaaaaaa}}"
	for name, set := range map[string]func(*Draft){
		"to":       func(d *Draft) { d.To = []string{p} },
		"cc":       func(d *Draft) { d.Cc = []string{p + " <carol@example.com>"} },
		"bcc":      func(d *Draft) { d.Bcc = []string{p} },
		"reply-to": func(d *Draft) { d.ReplyTo = p },
		"subject":  func(d *Draft) { d.Subject = "Card " + p },
		"body":     func(d *Draft) { d.HTML = "<p>Card " + p + "</p>" },
		"href":     func(d *Draft) { d.HTML = `<p><a href="https://pay.example/` + p + `">pay</a></p>` },
	} {
		t.Run(name, func(t *testing.T) {
			e := newSendEnv(t, false)
			d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
			require.NoError(t, err)
			d.To, d.HTML = []string{"bob@example.com"}, "<p>hi</p>"
			set(&d)
			d, err = e.s.SaveDraft(bg, d)
			require.NoError(t, err)
			require.ErrorIs(t, e.s.Send(bg, d.ID), ErrPlaceholder)
			assert.Zero(t, e.count(t, "SELECT count(*) FROM outbox"))
		})
	}
}

// When archiving to Sent drops the IMAP connection (and the server's SMTP copy
// lands in Sent asynchronously while APPEND keeps failing), the same sync round
// reconnects to fetch mail and the synced Sent copy resolves archive_uncertain
// without another APPEND (#894).
func TestArchiveDropStillSyncsAndResolvesFromLocalSent(t *testing.T) {
	e := newSendEnv(t, false)
	e.sync(t)
	e.im.DropBeforeAppend(true)
	mid := e.sendNew(t)
	e.put(t, "INBOX", eml("in1@x", "bob@example.com", "alice@example.com", "incoming", day, "hello"))

	// Round 1: APPEND drops the IMAP connection; SyncNow reconnects and still imports INBOX.
	require.NoError(t, e.s.SyncNow(bg, e.acc.ID))
	assert.Equal(t, "archive_uncertain", e.state(t))
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'in1@x'"))

	// Provider asynchronously saves the sent copy to Sent while APPEND still fails;
	// a narrowed background round fetches Sent too because an item is uncertain.
	e.put(t, "Sent", eml(mid, "alice@example.com", "bob@example.com", "hello", day, "provider copy"))
	require.NoError(t, e.s.syncNow(bg, e.acc.ID, false, []backend.FolderRef{"INBOX"}))
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM messages WHERE message_id = ?", mid))

	// Next background round resolves archive_uncertain from local Sent immediately,
	// even during the backoff window and with APPEND still broken.
	require.NoError(t, e.s.syncNow(bg, e.acc.ID, false, []backend.FolderRef{"INBOX"}))
	assert.Equal(t, "done", e.state(t))
	assert.Len(t, e.smtp.Messages(), 1)
}

// A persistently failing archive backs off on background rounds without blocking
// mail sync, and confirm_sent finishes archive_uncertain while keeping reply_records.
func TestArchiveUncertainBackoffAndConfirmSent(t *testing.T) {
	e := newSendEnv(t, false)
	e.put(t, "INBOX", eml("orig@x", "bob@example.com", "alice@example.com", "question", day, "ping"))
	e.sync(t)

	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "orig@x"))
	require.NoError(t, err)
	d.HTML = "<p>pong</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)

	e.im.DropBeforeAppend(true)
	require.NoError(t, e.s.syncNow(bg, e.acc.ID, false, nil))
	it := e.onlyItem(t)
	assert.Equal(t, "archive_uncertain", it.State)
	assert.Equal(t, 1, it.Attempts)
	assert.False(t, it.NextAttempt.IsZero())
	raw := store.Str(e.rows(t, "SELECT raw_path FROM outbox WHERE id = ?", it.ID)[0][0])
	require.FileExists(t, raw)

	// Background round before NextAttempt skips archiveItem and still syncs new mail.
	e.put(t, "INBOX", eml("in2@x", "bob@example.com", "alice@example.com", "followup", day, "still working"))
	require.NoError(t, e.s.syncNow(bg, e.acc.ID, false, nil))
	assert.Equal(t, 1, e.onlyItem(t).Attempts, "skipped during backoff")
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'in2@x'"))

	// Once backoff elapses, a background round retries once and doubles the wait.
	e.clock.Advance(retryMin)
	require.NoError(t, e.s.syncNow(bg, e.acc.ID, false, nil))
	assert.Equal(t, 2, e.onlyItem(t).Attempts)

	// Confirming sent on archive_uncertain finishes it instead of looping back to sent.
	require.NoError(t, e.s.ResolveOutbox(bg, it.ID, "confirm_sent"))
	assert.Equal(t, "done", e.state(t))
	assert.NoFileExists(t, raw)
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM reply_records WHERE outbox_id = ?", it.ID))
}

// A placeholder the masker made is mailed as its value.
func TestSendRestoresAPlaceholder(t *testing.T) {
	const card = "4111 1111 1111 1111"
	e := newSendEnv(t, false)
	m, err := e.s.masker()
	require.NoError(t, err)
	p, err := m.Text(card)
	require.NoError(t, err)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject, d.HTML = []string{"Card " + p + " <bob@example.com>"}, "Card "+p, `<p><a href="https://pay.example/`+p+`">`+p+`</a></p>`
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.NoError(t, e.s.Send(bg, d.ID))
	raw, err := os.ReadFile(store.Str(e.rows(t, "SELECT raw_path FROM outbox")[0][0]))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "BANK_CARD")
	assert.Equal(t, `["bob@example.com"]`, store.Str(e.rows(t, "SELECT rcpts FROM outbox")[0][0]))
	assert.Equal(t, "Card "+card, store.Str(e.rows(t, "SELECT subject FROM outbox")[0][0]))
}

// A program's draft is shown to the user as 批准并发送 would send it, its
// placeholders restored (ADR 0043); the program still gets the placeholders.
func TestProgramDraftShownRestored(t *testing.T) {
	const card = "4111 1111 1111 1111"
	e := newSendEnv(t, false)
	m, err := e.s.masker()
	require.NoError(t, err)
	p, err := m.Text(card)
	require.NoError(t, err)
	api := WithExternalSource(bg, AuditMCP)
	d, err := e.s.NewDraft(api, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Bcc, d.Subject = []string{"bob@example.com"}, []string{"Card " + p + " <hidden@example.net>"}, "Card "+p
	_, err = e.s.SaveDraft(api, d)
	require.NoError(t, err)

	shown, err := e.s.ListDrafts(WithUISession(bg, e.s), e.acc.ID)
	require.NoError(t, err)
	require.Len(t, shown, 1)
	assert.Equal(t, []string{"Card " + card + " <hidden@example.net>"}, shown[0].Bcc)
	assert.Equal(t, "Card "+card, shown[0].Subject)

	back, err := e.s.ListDrafts(api, e.acc.ID)
	require.NoError(t, err)
	assert.Equal(t, "Card "+p, back[0].Subject, "the program never gets the value back")
	assert.Equal(t, []string{"Card " + p + " <hidden@example.net>"}, back[0].Bcc)
}

// An outbox item names who it is to as its To header does, names kept and Bcc
// left out; with its raw copy gone, the envelope's addresses stand in.
func TestOutboxItemTo(t *testing.T) {
	e := newSendEnv(t, false)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Bcc, d.Subject, d.HTML = []string{"李雷 <lei@example.com>", "bob@example.com"}, []string{"dave@example.com"}, "hello", "<p>hi</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	require.NoError(t, e.s.Send(bg, d.ID))
	out, err := e.s.ListOutbox(bg, e.acc.ID)
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, []string{"李雷 <lei@example.com>", "bob@example.com"}, out[0].To)

	require.NoError(t, os.Remove(store.Str(e.rows(t, "SELECT raw_path FROM outbox")[0][0])))
	out, err = e.s.ListOutbox(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"lei@example.com", "bob@example.com", "dave@example.com"}, out[0].To)
}

func TestDraftAttachmentFiles(t *testing.T) {
	e := newSendEnv(t, false)
	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	other, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	src := filepath.Join(t.TempDir(), "Facture mars.pdf")
	require.NoError(t, os.WriteFile(src, []byte("%PDF-1.7"), 0o600))
	a, err := e.s.AddAttachment(bg, d.ID, src, false)
	require.NoError(t, err)
	b, err := e.s.AddAttachment(bg, other.ID, src, false)
	require.NoError(t, err)

	files, err := e.s.DraftAttachmentFiles(bg, d.ID, []int64{a.ID, b.ID})
	require.NoError(t, err)
	require.Len(t, files, 1, "another draft's attachment is left out")
	assert.Equal(t, a.ID, files[0].ID)
	assert.Equal(t, "Facture mars.pdf", files[0].Filename)
	assert.Equal(t, "application/pdf", files[0].ContentType)
	got, err := os.ReadFile(files[0].Path)
	require.NoError(t, err)
	assert.Equal(t, "%PDF-1.7", string(got))

	require.NoError(t, e.s.RemoveAttachment(bg, d.ID, a.ID))
	files, err = e.s.DraftAttachmentFiles(bg, d.ID, []int64{a.ID})
	require.NoError(t, err)
	assert.Empty(t, files)
}
