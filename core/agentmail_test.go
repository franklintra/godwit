package core_test

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/agentmail"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The agent mail methods (docs/adr/0063-agent-mail-tools.md) against a real
// Service and a msgvault-shaped fixture database; no test reaches msgvault.

// archive writes a msgvault database holding message 100 from
// sender@example.com to franklin@gmail.com (msgvault source gmail), with
// Message-ID <mid> and raw MIME, and its file invoice.pdf in the store
// beside it; it returns the database's path.
func archive(t *testing.T, mid string) string {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "msgvault.db")
	db, err := sqlite.Open(ctx, path, sqlite.OpenOptions{})
	require.NoError(t, err)
	defer db.Close()
	raw := "From: Original Sender <sender@example.com>\nTo: franklin@gmail.com\nSubject: Facture mai\nMessage-ID: <" + mid + ">\n" +
		"Content-Type: text/plain; charset=utf-8\n\nBonjour,\nla facture est jointe.\n"
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	w.Write([]byte(raw))
	w.Close()
	hash := strings.Repeat("a", 64)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{"CREATE TABLE sources (id INTEGER PRIMARY KEY, source_type TEXT NOT NULL, identifier TEXT NOT NULL)", nil},
		{"CREATE TABLE participants (id INTEGER PRIMARY KEY, email_address TEXT, display_name TEXT)", nil},
		{"CREATE TABLE messages (id INTEGER PRIMARY KEY, source_id INTEGER, rfc822_message_id TEXT, sent_at DATETIME, sender_id INTEGER, subject TEXT)", nil},
		{"CREATE TABLE message_bodies (message_id INTEGER PRIMARY KEY, body_text TEXT)", nil},
		{"CREATE TABLE message_recipients (id INTEGER PRIMARY KEY, message_id INTEGER, participant_id INTEGER, recipient_type TEXT)", nil},
		{"CREATE TABLE message_raw (message_id INTEGER PRIMARY KEY, raw_data BLOB NOT NULL, raw_format TEXT NOT NULL, compression TEXT)", nil},
		{"CREATE TABLE attachments (id INTEGER PRIMARY KEY, message_id INTEGER, filename TEXT, content_hash TEXT, storage_path TEXT NOT NULL)", nil},
		{"INSERT INTO sources VALUES (1, 'gmail', 'franklin@gmail.com')", nil},
		{"INSERT INTO participants VALUES (1, 'sender@example.com', 'Original Sender'), (2, 'franklin@gmail.com', 'Franklin')", nil},
		{"INSERT INTO messages VALUES (100, 1, ?, '2026-05-15 12:00:00', 1, 'Facture mai')", []any{"<" + mid + ">"}},
		{"INSERT INTO message_bodies VALUES (100, 'Bonjour,\nla facture est jointe.')", nil},
		{"INSERT INTO message_recipients VALUES (1, 100, 2, 'to')", nil},
		{"INSERT INTO message_raw VALUES (100, ?, 'mime', 'zlib')", []any{z.Bytes()}},
		{"INSERT INTO attachments VALUES (1, 100, 'invoice.pdf', ?, ?)", []any{hash, hash[:2] + "/" + hash}},
	} {
		_, err := db.Execute(ctx, q.sql, q.args...)
		require.NoError(t, err, q.sql)
	}
	store := filepath.Join(filepath.Dir(path), "attachments", hash[:2])
	require.NoError(t, os.MkdirAll(store, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(store, hash), []byte("%PDF-1.4"), 0o644))
	return path
}

// agentEnv is a test Service whose agent mail tools reach no msgvault:
// the default ssh host is cleared, so no test ever runs ssh.
func agentEnv(t *testing.T, opts ...coretest.Option) *coretest.Env {
	t.Helper()
	e := coretest.New(t, opts...)
	settings(t, e, func(st *core.Settings) { st.MsgvaultHost = "" })
	return e
}

func settings(t *testing.T, e *coretest.Env, change func(*core.Settings)) {
	t.Helper()
	st, err := e.Svc.GetSettings(t.Context())
	require.NoError(t, err)
	change(&st)
	_, err = e.Svc.SetSettings(t.Context(), st)
	require.NoError(t, err)
}

func body(d core.Draft) string {
	ed, _, _ := mail.SplitDraft(d.HTML)
	return mail.PlainText(ed)
}

func quote(d core.Draft) string {
	_, q, _ := mail.SplitDraft(d.HTML)
	return q
}

func agentErr(t *testing.T, err error, want string) {
	t.Helper()
	var ae *core.AgentMailError
	require.ErrorAs(t, err, &ae)
	assert.Contains(t, ae.Message, want)
}

func file(t *testing.T, name, data string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(p, []byte(data), 0o644))
	return p
}

func TestAgentMailSend(t *testing.T) {
	var shown []string
	e := agentEnv(t, coretest.WithoutAutoSync(), coretest.WithShowUI(func(what string) error { shown = append(shown, what); return nil }))
	ctx := t.Context()
	acc := e.AddAccount(t, "alice@example.com")
	cv := file(t, "cv.pdf", "%PDF")
	r, err := e.Svc.AgentMailSend(ctx, core.AgentMailSendInput{To: []string{"Bob Dupont <bob@example.com>"}, Cc: []string{"carol@example.com"},
		Subject: "Plans", Body: "Line one\nLine two", Attachments: []string{cv}})
	require.NoError(t, err)
	assert.Equal(t, "draft_opened", r.Status)
	assert.Equal(t, acc.ID, r.AccountID)
	assert.False(t, r.Threaded)
	assert.Equal(t, []string{cv}, r.Attachments)
	assert.Len(t, shown, 1)
	d, err := e.Svc.GetDraft(ctx, r.DraftID)
	require.NoError(t, err)
	assert.Equal(t, core.FormatPlain, d.Format)
	assert.Equal(t, "Plans", d.Subject)
	assert.Equal(t, []string{"Bob Dupont <bob@example.com>"}, d.To)
	assert.Equal(t, []string{"carol@example.com"}, d.Cc)
	assert.Contains(t, body(d), "Line one\nLine two")
	require.Len(t, d.Attachments, 1)
	assert.Equal(t, "cv.pdf", d.Attachments[0].Filename)
	assert.Empty(t, d.Attachments[0].ContentID, "a file, not an inline image")
	assert.Contains(t, r.From, "alice@example.com")

	// Refused before any draft is made.
	before, err := e.Svc.ListDrafts(ctx, acc.ID)
	require.NoError(t, err)
	for _, c := range []struct {
		in   core.AgentMailSendInput
		want string
	}{
		{core.AgentMailSendInput{Subject: "s"}, "at least one recipient"},
		{core.AgentMailSendInput{To: []string{"a@c.com, d@e.com"}}, "exactly one address"},
		{core.AgentMailSendInput{To: []string{"missing@tld"}}, "not a valid email address"},
		{core.AgentMailSendInput{To: []string{"bob@example.com"}, Cc: []string{"a b@c.com"}}, "not a valid email address"},
		{core.AgentMailSendInput{To: []string{"bob@example.com"}, FromAccount: "nope@nowhere.example"}, "matches no Godwit account"},
		{core.AgentMailSendInput{To: []string{"bob@example.com"}, Attachments: []string{filepath.Join(t.TempDir(), "gone.pdf")}}, "attachment not found"},
		{core.AgentMailSendInput{To: []string{"bob@example.com"}, Attachments: []string{t.TempDir()}}, "is a directory"},
	} {
		_, err := e.Svc.AgentMailSend(ctx, c.in)
		agentErr(t, err, c.want)
	}
	_, err = e.Svc.AgentMailSend(ctx, core.AgentMailSendInput{To: []string{"bob@example.com"}, FromAccount: "nope@nowhere.example"})
	assert.NotContains(t, err.Error(), "nope@nowhere", "the error never repeats from_account")
	after, err := e.Svc.ListDrafts(ctx, acc.ID)
	require.NoError(t, err)
	assert.Len(t, after, len(before))

	// ~ is expanded, a relative path made absolute.
	home := t.TempDir()
	t.Setenv("HOME", home)
	require.NoError(t, os.WriteFile(filepath.Join(home, "notes.txt"), []byte("x"), 0o644))
	r, err = e.Svc.AgentMailSend(ctx, core.AgentMailSendInput{To: []string{"bob@example.com"}, Attachments: []string{"~/notes.txt"}})
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(home, "notes.txt")}, r.Attachments)
}

func TestAgentMailSendFrom(t *testing.T) {
	e := agentEnv(t, coretest.WithoutAutoSync())
	ctx := t.Context()
	e.AddAccount(t, "franklin@gmail.com")
	velari := e.AddAccount(t, "franklin@velarihq.com")
	admin, err := e.Svc.AddIdentity(ctx, velari.ID, core.IdentityInput{Email: "admin@velarihq.com"})
	require.NoError(t, err)

	accs, err := e.Svc.AgentMailAccounts(ctx)
	require.NoError(t, err)
	require.Len(t, accs, 2)
	assert.Equal(t, core.AgentMailAccount{Name: "franklin@velarihq.com", EmailAddresses: []string{"franklin@velarihq.com", "admin@velarihq.com"},
		AccountID: velari.ID}, accs[1])
	assert.True(t, accs[0].Default)

	for from, want := range map[string]int64{"admin@velarihq.com": admin.ID, "franklin@velarihq.com": 0, "FRANKLIN@velarihq.com": 0} {
		r, err := e.Svc.AgentMailSend(ctx, core.AgentMailSendInput{To: []string{"bob@example.com"}, FromAccount: from})
		require.NoError(t, err, from)
		assert.Equal(t, "draft_saved", r.Status, "no window here")
		assert.NotEmpty(t, r.Notes)
		d, err := e.Svc.GetDraft(ctx, r.DraftID)
		require.NoError(t, err)
		assert.Equal(t, velari.ID, d.AccountID, from)
		assert.Equal(t, want, d.IdentityID, from)
	}
}

func TestAgentMailSendImmediately(t *testing.T) {
	for _, c := range []struct {
		level, status string
		err           error
	}{
		{core.MCPSendOff, "", core.ErrMCPSendOff},
		{core.MCPSendConfirm, "send_requested", nil},
		{core.MCPSendDirect, "sent", nil},
	} {
		t.Run(c.level, func(t *testing.T) {
			e := agentEnv(t, coretest.WithoutAutoSync(), coretest.WithConfirmWindow())
			ctx := core.WithExternalSource(t.Context(), core.AuditMCP)
			acc := e.AddAccount(t, "alice@example.com")
			settings(t, e, func(st *core.Settings) { st.MCPSend = c.level })
			r, err := e.Svc.AgentMailSend(ctx, core.AgentMailSendInput{To: []string{"bob@example.com"}, Subject: "s", Body: "b", SendImmediately: true})
			if c.err != nil {
				require.ErrorIs(t, err, c.err)
				ds, err := e.Svc.ListDrafts(t.Context(), acc.ID)
				require.NoError(t, err)
				assert.Empty(t, ds, "refused before a draft is made")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.status, r.Status)
			pending, err := e.Svc.PendingMCPSends(t.Context())
			require.NoError(t, err)
			assert.Equal(t, c.level == core.MCPSendConfirm, len(pending) == 1)
		})
	}
}

func TestAgentMailFollowups(t *testing.T) {
	e := agentEnv(t, coretest.WithoutAutoSync())
	ctx := t.Context()
	e.AddAccount(t, "alice@example.com")
	ledger := filepath.Join(t.TempDir(), "state", "ledger.jsonl")
	settings(t, e, func(st *core.Settings) { st.AgentMailLedger = ledger })

	r, err := e.Svc.AgentMailSend(ctx, core.AgentMailSendInput{To: []string{"bob@example.com"}, Subject: "Devis", HermesSession: " 20260514_101112_ab12 "})
	require.NoError(t, err)
	assert.Equal(t, "20260514_101112_ab12", r.HermesSession)
	d, err := e.Svc.GetDraft(ctx, r.DraftID)
	require.NoError(t, err)
	require.Len(t, d.Headers, 1)
	assert.Equal(t, "X-Ref-Token", d.Headers[0].Name)
	token := d.Headers[0].Value
	assert.Regexp(t, `^[0-9a-f]{16}$`, token)
	assert.NotContains(t, token, "2026", "the header says nothing of the session")
	b, err := os.ReadFile(ledger)
	require.NoError(t, err)
	assert.Regexp(t, regexp.MustCompile(`^\{"ts": "[0-9T:+-]+", "token": "`+token+`", "session": "20260514_101112_ab12", "tool": "send_email", "status": "draft_saved", "from": ".*alice@example\.com.*", "to": \["bob@example.com"\], "cc": \[\], "subject": "Devis", "reply_to_msgvault_id": null, "original_rfc822_id": null\}\n$`), string(b))

	// No session: no header, no line.
	r, err = e.Svc.AgentMailSend(ctx, core.AgentMailSendInput{To: []string{"bob@example.com"}})
	require.NoError(t, err)
	d, _ = e.Svc.GetDraft(ctx, r.DraftID)
	assert.Empty(t, d.Headers)
	// A bad one is a note and nothing else.
	r, err = e.Svc.AgentMailSend(ctx, core.AgentMailSendInput{To: []string{"bob@example.com"}, HermesSession: "x; rm -rf"})
	require.NoError(t, err)
	assert.Empty(t, r.HermesSession)
	assert.Contains(t, strings.Join(r.Notes, " "), "not a valid session id")
	assert.NotContains(t, strings.Join(r.Notes, " "), "rm -rf")
	d, _ = e.Svc.GetDraft(ctx, r.DraftID)
	assert.Empty(t, d.Headers)
	// Off in the settings, likewise.
	settings(t, e, func(st *core.Settings) { st.AgentMailFollowups = false })
	r, err = e.Svc.AgentMailSend(ctx, core.AgentMailSendInput{To: []string{"bob@example.com"}, HermesSession: "s1"})
	require.NoError(t, err)
	assert.Contains(t, strings.Join(r.Notes, " "), "Follow-ups are off")
	d, _ = e.Svc.GetDraft(ctx, r.DraftID)
	assert.Empty(t, d.Headers)
	// A ledger that cannot be written loses the follow-up, not the mail.
	blocker := file(t, "blocker", "")
	settings(t, e, func(st *core.Settings) {
		st.AgentMailFollowups, st.AgentMailLedger = true, filepath.Join(blocker, "ledger.jsonl")
	})
	r, err = e.Svc.AgentMailSend(ctx, core.AgentMailSendInput{To: []string{"bob@example.com"}, HermesSession: "s1"})
	require.NoError(t, err)
	assert.Contains(t, strings.Join(r.Notes, " "), "Follow-up ledger not written")
	d, _ = e.Svc.GetDraft(ctx, r.DraftID)
	assert.Len(t, d.Headers, 1, "the header is still set")
	b2, _ := os.ReadFile(ledger)
	assert.Equal(t, b, b2)
}

func TestAgentMailReplyFromGodwit(t *testing.T) {
	e := agentEnv(t, coretest.WithoutAutoSync())
	ctx := t.Context()
	acc := e.AddAccount(t, "alice@example.com")
	e.Deliver(t, acc.ID, "INBOX", coretest.Msg("Bob <bob@example.com>", "alice@example.com", "Lunch", "Tuesday?",
		coretest.MessageID("lunch@example.com"), coretest.Header("Cc: carol@example.com")))
	refs, err := e.Svc.FindMessagesByMessageID(ctx, "lunch@example.com")
	require.NoError(t, err)
	require.Len(t, refs, 1)
	m := refs[0]

	for _, in := range []core.AgentMailReplyInput{{MessageID: m.ID, Body: "Yes!"}, {RFC822MessageID: "<lunch@example.com>", Body: "Yes!"}} {
		r, err := e.Svc.AgentMailReply(ctx, in)
		require.NoError(t, err)
		assert.True(t, r.Threaded)
		assert.Equal(t, "godwit-reply", r.FromSource)
		assert.Equal(t, "<lunch@example.com>", r.RFC822MessageID)
		d, err := e.Svc.GetDraft(ctx, r.DraftID)
		require.NoError(t, err)
		assert.Equal(t, "reply", d.Mode)
		assert.Equal(t, m.ID, d.SourceMessageID)
		assert.Equal(t, "Re: Lunch", d.Subject)
		require.Len(t, d.To, 1)
		assert.Contains(t, d.To[0], "bob@example.com")
		assert.Empty(t, d.Cc)
		assert.Equal(t, "Yes!", strings.TrimSpace(body(d)))
		assert.Contains(t, quote(d), "Tuesday?")
	}
	r, err := e.Svc.AgentMailReply(ctx, core.AgentMailReplyInput{MessageID: m.ID, ReplyAll: true, Cc: []string{"dave@example.com"}, NoQuote: true})
	require.NoError(t, err)
	d, _ := e.Svc.GetDraft(ctx, r.DraftID)
	assert.Equal(t, "reply_all", d.Mode)
	assert.ElementsMatch(t, []string{"carol@example.com", "dave@example.com"}, addrs(d.Cc))
	assert.Empty(t, quote(d))
	r, err = e.Svc.AgentMailReply(ctx, core.AgentMailReplyInput{MessageID: m.ID, To: []string{"dimitri@example.com"}, Cc: []string{"laura@example.com"}})
	require.NoError(t, err)
	d, _ = e.Svc.GetDraft(ctx, r.DraftID)
	assert.Equal(t, []string{"dimitri@example.com"}, d.To)
	assert.Equal(t, []string{"laura@example.com"}, d.Cc)
	assert.Equal(t, m.ID, d.SourceMessageID, "still threaded")

	_, err = e.Svc.AgentMailReply(ctx, core.AgentMailReplyInput{MessageID: m.ID, To: []string{"x@example.com"}, ReplyAll: true})
	agentErr(t, err, "not both")
	_, err = e.Svc.AgentMailReply(ctx, core.AgentMailReplyInput{MessageID: m.ID, MsgvaultID: 1})
	agentErr(t, err, "exactly one")
	_, err = e.Svc.AgentMailReply(ctx, core.AgentMailReplyInput{RFC822MessageID: "gone@example.com"})
	agentErr(t, err, "not set up")
}

func addrs(l []string) []string {
	out := make([]string, len(l))
	for i, a := range l {
		out[i] = mail.AddrKey(a)
	}
	return out
}

func TestAgentMailReplyFromArchive(t *testing.T) {
	e := agentEnv(t, coretest.WithoutAutoSync())
	ctx := t.Context()
	gmail := e.AddAccount(t, "alice@example.com")
	franklin := e.AddAccount(t, "franklin@gmail.com")
	settings(t, e, func(st *core.Settings) { st.MsgvaultDB = archive(t, "facture@example.com") })

	// Godwit lacks the original: a new mail quoting it, from the address it was sent to.
	r, err := e.Svc.AgentMailReply(ctx, core.AgentMailReplyInput{MsgvaultID: 100, Body: "Merci !", IncludeOriginalAttachments: true})
	require.NoError(t, err)
	assert.False(t, r.Threaded)
	assert.Equal(t, "addressed-to", r.FromSource)
	assert.Equal(t, "Re: Facture mai", r.Subject)
	assert.Equal(t, "<facture@example.com>", r.InReplyTo)
	assert.Equal(t, "<facture@example.com>", r.References)
	assert.Contains(t, strings.Join(r.Notes, " "), "NOT threaded")
	d, err := e.Svc.GetDraft(ctx, r.DraftID)
	require.NoError(t, err)
	assert.Equal(t, franklin.ID, d.AccountID)
	assert.Equal(t, "new", d.Mode)
	assert.Equal(t, []string{"sender@example.com"}, d.To)
	assert.Equal(t, "Re: Facture mai", d.Subject)
	text := body(d)
	assert.Contains(t, text, "Merci !")
	assert.Contains(t, text, "Le 15 mai 2026 à 12:00, Original Sender <sender@example.com> a écrit :")
	assert.Contains(t, text, "> la facture est jointe.")
	require.Len(t, d.Attachments, 1)
	assert.Equal(t, "invoice.pdf", d.Attachments[0].Filename)

	// Godwit has it: its own reply, threaded.
	e.Deliver(t, franklin.ID, "INBOX", coretest.Msg("Original Sender <sender@example.com>", "franklin@gmail.com", "Facture mai", "Bonjour",
		coretest.MessageID("facture@example.com")))
	r, err = e.Svc.AgentMailReply(ctx, core.AgentMailReplyInput{MsgvaultID: 100, Body: "Merci !", Lang: "en"})
	require.NoError(t, err)
	assert.True(t, r.Threaded)
	assert.NotContains(t, strings.Join(r.Notes, " "), "NOT threaded")
	d, err = e.Svc.GetDraft(ctx, r.DraftID)
	require.NoError(t, err)
	assert.Equal(t, "reply", d.Mode)
	assert.NotZero(t, d.SourceMessageID)
	assert.Equal(t, franklin.ID, d.AccountID)
	assert.Equal(t, "Merci !", strings.TrimSpace(body(d)))
	assert.NotEmpty(t, quote(d), "Godwit's own quote")
	_ = gmail

	// From the archive by Message-ID, when Godwit has no copy to answer.
	r, err = e.Svc.AgentMailReply(ctx, core.AgentMailReplyInput{RFC822MessageID: "facture@example.com", Body: "b", FromAccount: "alice@example.com"})
	require.NoError(t, err)
	assert.True(t, r.Threaded, "Godwit has it now: found by Message-ID")
	assert.Equal(t, "explicit", r.FromSource)
	_, err = e.Svc.AgentMailReply(ctx, core.AgentMailReplyInput{MsgvaultID: 999, Body: "b"})
	agentErr(t, err, "no message with msgvault id 999")

	// A scoped mcp call never reaches the archive.
	require.NoError(t, e.Svc.SetMCPScope(ctx, core.MCPScope{Scoped: true, Accounts: []core.MCPScopeAccount{{AccountID: franklin.ID, Whole: true}}}))
	_, err = e.Svc.AgentMailReply(core.WithExternalSource(ctx, core.AuditMCP), core.AgentMailReplyInput{MsgvaultID: 100, Body: "b"})
	require.ErrorIs(t, err, core.ErrAgentMailScoped)
}

func TestAgentMailForward(t *testing.T) {
	e := agentEnv(t, coretest.WithoutAutoSync())
	ctx := t.Context()
	acc := e.AddAccount(t, "franklin@gmail.com")
	_, err := e.Svc.AgentMailForward(ctx, core.AgentMailForwardInput{MsgvaultID: 100, To: []string{"x@y.com"}})
	agentErr(t, err, "not set up")
	settings(t, e, func(st *core.Settings) { st.MsgvaultDB = archive(t, "facture@example.com") })

	r, err := e.Svc.AgentMailForward(ctx, core.AgentMailForwardInput{MsgvaultID: 100, Body: "FYI", To: []string{"x@y.com"}, Cc: []string{"z@y.com"}})
	require.NoError(t, err)
	assert.Equal(t, "Fwd: Facture mai", r.Subject)
	assert.Equal(t, "<facture@example.com>", r.RFC822MessageID)
	assert.Equal(t, "addressed-to", r.FromSource)
	assert.False(t, r.Threaded)
	d, err := e.Svc.GetDraft(ctx, r.DraftID)
	require.NoError(t, err)
	assert.Equal(t, acc.ID, d.AccountID)
	assert.Equal(t, []string{"x@y.com"}, d.To)
	assert.Equal(t, []string{"z@y.com"}, d.Cc)
	text := body(d)
	assert.True(t, strings.HasPrefix(strings.TrimSpace(text), "FYI"), text)
	assert.Contains(t, text, "---------- Forwarded message ----------\nFrom: Original Sender <sender@example.com>\nDate: Fri, 15 May 2026 12:00:00\nSubject: Facture mai\nTo: franklin@gmail.com")
	require.Len(t, d.Attachments, 1)
	assert.Equal(t, "invoice.pdf", d.Attachments[0].Filename)

	r, err = e.Svc.AgentMailForward(ctx, core.AgentMailForwardInput{RFC822MessageID: "<facture@example.com>", To: []string{"x@y.com"}, SkipOriginalAttachments: true})
	require.NoError(t, err)
	d, _ = e.Svc.GetDraft(ctx, r.DraftID)
	assert.Empty(t, d.Attachments)
	_, err = e.Svc.AgentMailForward(ctx, core.AgentMailForwardInput{MsgvaultID: 100})
	agentErr(t, err, "at least one recipient")
}

func TestAgentMailEditAndDelete(t *testing.T) {
	e := agentEnv(t, coretest.WithoutAutoSync())
	ctx := core.WithExternalSource(t.Context(), core.AuditMCP)
	acc := e.AddAccount(t, "alice@example.com")
	r, err := e.Svc.AgentMailSend(ctx, core.AgentMailSendInput{To: []string{"bob@example.com"}, Subject: "s", Body: "first",
		Attachments: []string{file(t, "a.pdf", "A"), file(t, "b.pdf", "B")}})
	require.NoError(t, err)
	d, err := e.Svc.GetDraft(ctx, r.DraftID)
	require.NoError(t, err)
	assert.True(t, d.FromProgram)

	_, err = e.Svc.AgentMailEditDraft(ctx, core.AgentMailEditInput{DraftID: d.ID, RemoveAttachments: []string{"zzz.pdf"}, Subject: new("changed")})
	agentErr(t, err, "no attachment named zzz.pdf")
	_, err = e.Svc.AgentMailEditDraft(ctx, core.AgentMailEditInput{DraftID: d.ID, Revision: d.Revision + 5, Subject: new("changed")})
	require.ErrorIs(t, err, core.ErrStaleDraft)
	_, err = e.Svc.AgentMailEditDraft(ctx, core.AgentMailEditInput{DraftID: d.ID, To: &[]string{}})
	agentErr(t, err, "at least one recipient")
	now, _ := e.Svc.GetDraft(ctx, d.ID)
	assert.Equal(t, d.Revision, now.Revision, "nothing changed")

	out, err := e.Svc.AgentMailEditDraft(ctx, core.AgentMailEditInput{DraftID: d.ID, Revision: d.Revision, Body: new("second"), Subject: new("changed"),
		Cc: &[]string{"carol@example.com"}, RemoveAttachments: []string{"a.pdf"}, AddAttachments: []string{file(t, "c.pdf", "C")}})
	require.NoError(t, err)
	assert.Equal(t, "draft_edited", out.Status)
	assert.Equal(t, "second", out.Body)
	assert.Equal(t, "changed", out.Subject)
	assert.Equal(t, []string{"bob@example.com"}, out.To)
	assert.Equal(t, []string{"carol@example.com"}, out.Cc)
	assert.Equal(t, []string{"b.pdf", "c.pdf"}, out.Attachments)

	gone, err := e.Svc.AgentMailDeleteDraft(ctx, d.ID)
	require.NoError(t, err)
	assert.Equal(t, "draft_deleted", gone.Status)
	assert.Equal(t, "second", gone.Body)
	_, err = e.Svc.GetDraft(ctx, d.ID)
	require.Error(t, err)

	// The user's own draft stays.
	mine, err := e.Svc.NewDraft(t.Context(), acc.ID, "new", 0)
	require.NoError(t, err)
	_, err = e.Svc.AgentMailDeleteDraft(ctx, mine.ID)
	require.ErrorIs(t, err, core.ErrNotProgramDraft)
	_, err = e.Svc.GetDraft(ctx, mine.ID)
	require.NoError(t, err)
}

func TestAgentMailSettings(t *testing.T) {
	e := coretest.New(t, coretest.WithoutAutoSync())
	st, err := e.Svc.GetSettings(t.Context())
	require.NoError(t, err)
	assert.True(t, st.AgentMailFollowups, "on by default")
	assert.Equal(t, "personal", st.MsgvaultHost, "this fork's VPS")
	assert.Empty(t, st.MsgvaultDB+st.AgentMailLedger)
	for _, bad := range []func(*core.Settings){
		func(s *core.Settings) { s.MsgvaultHost = "-oProxyCommand=evil" },
		func(s *core.Settings) { s.MsgvaultHost = "host; rm -rf /" },
		func(s *core.Settings) { s.MsgvaultDB = "relative/msgvault.db" },
		func(s *core.Settings) { s.AgentMailLedger = "~/ledger\n.jsonl" },
	} {
		s := st
		bad(&s)
		_, err := e.Svc.SetSettings(t.Context(), s)
		assert.Error(t, err)
	}
	for _, good := range []func(*core.Settings){
		func(s *core.Settings) { s.MsgvaultHost = "personal" },
		func(s *core.Settings) { s.MsgvaultHost = "dev@100.64.0.1" },
		func(s *core.Settings) { s.MsgvaultDB = "~/.msgvault/msgvault.db" },
		func(s *core.Settings) { s.AgentMailLedger = "/tmp/ledger.jsonl" },
	} {
		s := st
		good(&s)
		_, err := e.Svc.SetSettings(t.Context(), s)
		assert.NoError(t, err)
	}
	assert.False(t, errors.Is(nil, core.ErrAgentMailScoped))
}

// Reading the archive over ssh leaves an audit row naming the host before
// ssh runs, so a program pointed at an archive is on record even when the
// host does not answer. The ssh here is a script that refuses every login.
func TestAgentMailRemoteArchiveAudited(t *testing.T) {
	e := agentEnv(t, coretest.WithoutAutoSync())
	ctx := t.Context()
	e.AddAccount(t, "alice@example.com")
	ssh := filepath.Join(t.TempDir(), "ssh")
	require.NoError(t, os.WriteFile(ssh, []byte("#!/bin/sh\necho 'Permission denied (publickey).' >&2\nexit 255\n"), 0o755))
	oldSSH, oldDelay := agentmail.SSHCommand, agentmail.AuthRetryDelay
	agentmail.SSHCommand, agentmail.AuthRetryDelay = ssh, 0
	t.Cleanup(func() { agentmail.SSHCommand, agentmail.AuthRetryDelay = oldSSH, oldDelay })
	settings(t, e, func(st *core.Settings) { st.MsgvaultHost = "archive-host" })

	_, err := e.Svc.AgentMailReply(core.WithExternalSource(ctx, core.AuditMCP), core.AgentMailReplyInput{MsgvaultID: 5, Body: "b"})
	agentErr(t, err, "unreachable over ssh")
	db, err := store.Open(ctx, filepath.Join(e.DataDir, "godwit.db"))
	require.NoError(t, err)
	defer db.Close()
	r, err := db.Query(ctx, "SELECT source, tool, COALESCE(destination, '') FROM audit_log WHERE source = 'local_mcp'")
	require.NoError(t, err)
	assert.Equal(t, [][]any{{"local_mcp", "AgentMailReply", "archive-host"}}, r.Values)
}
