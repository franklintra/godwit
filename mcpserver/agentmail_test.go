package mcpserver_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// agentEnv is a test Service whose agent mail tools reach no msgvault:
// the default ssh host is cleared, so no test ever runs ssh.
func agentEnv(t *testing.T) *coretest.Env {
	t.Helper()
	e := coretest.New(t, coretest.WithoutAutoSync())
	st, err := e.Svc.GetSettings(t.Context())
	require.NoError(t, err)
	st.MsgvaultHost = ""
	_, err = e.Svc.SetSettings(t.Context(), st)
	require.NoError(t, err)
	return e
}

// agentHead is the JSON line an agent mail tool's result starts with.
type agentHead struct {
	Status     string `json:"status"`
	DraftID    int64  `json:"draft_id"`
	AccountID  int64  `json:"account_id"`
	From       string `json:"from"`
	Threaded   bool   `json:"threaded"`
	FromSource string `json:"from_source"`
}

func head(t *testing.T, text string) agentHead {
	t.Helper()
	line, _, _ := strings.Cut(text, "\n")
	var h agentHead
	require.NoError(t, json.Unmarshal([]byte(line), &h), text)
	return h
}

// send_email makes and opens (here: saves) a draft in one call; the
// recipients and notes come back marked, the head is plain JSON.
func TestMCPSendEmail(t *testing.T) {
	e := agentEnv(t)
	acc := e.AddAccount(t, "alice@example.com")
	cs, _ := bridge(t, e)
	f := filepath.Join(t.TempDir(), "plan.pdf")
	require.NoError(t, os.WriteFile(f, []byte("%PDF"), 0o644))

	text := ok(t, cs, "send_email", map[string]any{"to": []string{"bob@example.com"}, "subject": "Plan", "body": "See attached", "attachments": []string{f}})
	h := head(t, text)
	assert.Equal(t, "draft_saved", h.Status)
	assert.Equal(t, acc.ID, h.AccountID)
	assert.Contains(t, h.From, "alice@example.com")
	assert.Contains(t, text, `field="to">bob@example.com</untrusted_email>`)
	assert.Contains(t, text, `field="subject">Plan</untrusted_email>`)
	d, err := e.Svc.GetDraft(t.Context(), h.DraftID)
	require.NoError(t, err)
	assert.True(t, d.FromProgram)
	require.Len(t, d.Attachments, 1)
	assert.Equal(t, "plan.pdf", d.Attachments[0].Filename)

	// The send setting decides, as for send_draft.
	st, err := e.Svc.GetSettings(t.Context())
	require.NoError(t, err)
	st.MCPSend = core.MCPSendOff
	_, err = e.Svc.SetSettings(t.Context(), st)
	require.NoError(t, err)
	text, isErr := call(t, cs, "send_email", map[string]any{"to": []string{"bob@example.com"}, "subject": "s", "body": "b", "send_immediately": true})
	assert.True(t, isErr)
	assert.Equal(t, "sending through MCP is off; the user can turn it on in Godwit under Settings › Intelligence › AI apps › Send through MCP", text)

	for _, args := range []map[string]any{
		{"to": []string{}, "subject": "s", "body": "b"},
		{"to": []string{"bob@example.com"}, "subject": "s"},
		{"to": []string{"bob@example.com"}, "subject": "s", "body": "b", "from_account": "secret-token-123"},
	} {
		text, isErr := call(t, cs, "send_email", args)
		assert.True(t, isErr, "%v: %s", args, text)
		assert.NotContains(t, text, "secret-token")
	}
}

// reply_to_email answers mail Godwit has as its own reply; the archive is
// not needed for it, and without one a msgvault id fails plainly.
func TestMCPReplyToEmail(t *testing.T) {
	e := agentEnv(t)
	acc := e.AddAccount(t, "alice@example.com")
	e.Deliver(t, acc.ID, "INBOX", coretest.Msg("Bob <bob@example.com>", "alice@example.com", "Lunch", "Tuesday?", coretest.MessageID("lunch@example.com")))
	cs, _ := bridge(t, e)
	refs, err := e.Svc.FindMessagesByMessageID(t.Context(), "lunch@example.com")
	require.NoError(t, err)
	require.Len(t, refs, 1)

	text := ok(t, cs, "reply_to_email", map[string]any{"message_id": refs[0].ID, "body": "Yes"})
	h := head(t, text)
	assert.True(t, h.Threaded)
	assert.Equal(t, "godwit-reply", h.FromSource)
	assert.Contains(t, text, `field="subject">Re: Lunch</untrusted_email>`)
	d, err := e.Svc.GetDraft(t.Context(), h.DraftID)
	require.NoError(t, err)
	assert.Equal(t, "reply", d.Mode)

	text = ok(t, cs, "reply_to_email", map[string]any{"rfc822_message_id": "<lunch@example.com>", "body": "Yes", "quote_original": false})
	assert.True(t, head(t, text).Threaded)

	text, isErr := call(t, cs, "reply_to_email", map[string]any{"msgvault_id": 7, "body": "Yes"})
	assert.True(t, isErr)
	assert.Contains(t, text, "msgvault is not set up")
	text, isErr = call(t, cs, "reply_to_email", map[string]any{"body": "Yes"})
	assert.True(t, isErr, text)
}

// update_draft took over edit_draft: revision may be left out, the sender
// and the attachments change, and an unknown attachment name changes
// nothing. delete_draft deletes a program's draft, never the user's.
func TestMCPUpdateAndDeleteDraft(t *testing.T) {
	e := agentEnv(t)
	ctx := t.Context()
	acc := e.AddAccount(t, "alice@example.com")
	other := e.AddAccount(t, "alice@work.example")
	cs, _ := bridge(t, e)
	dir := t.TempDir()
	for _, n := range []string{"a.pdf", "b.pdf"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, n), []byte(n), 0o644))
	}
	h := head(t, ok(t, cs, "send_email", map[string]any{"to": []string{"bob@example.com"}, "subject": "s", "body": "b",
		"attachments": []string{filepath.Join(dir, "a.pdf")}}))

	text, isErr := call(t, cs, "update_draft", map[string]any{"draft_id": h.DraftID, "remove_attachments": []string{"zzz.pdf"}, "subject": "changed"})
	assert.True(t, isErr, text)
	d, err := e.Svc.GetDraft(ctx, h.DraftID)
	require.NoError(t, err)
	assert.Equal(t, "s", d.Subject)

	text = ok(t, cs, "update_draft", map[string]any{"draft_id": h.DraftID, "subject": "changed", "from": "alice@work.example",
		"remove_attachments": []string{"a.pdf"}, "add_attachments": []string{filepath.Join(dir, "b.pdf")}})
	assert.True(t, strings.HasPrefix(text, "saved; it is not sent\n"), text)
	d, err = e.Svc.GetDraft(ctx, h.DraftID)
	require.NoError(t, err)
	assert.Equal(t, "changed", d.Subject)
	assert.Equal(t, other.ID, d.AccountID)
	require.Len(t, d.Attachments, 1)
	assert.Equal(t, "b.pdf", d.Attachments[0].Filename)

	text = ok(t, cs, "delete_draft", map[string]any{"draft_id": h.DraftID})
	assert.Contains(t, text, "deleted draft")
	assert.Contains(t, text, `field="subject">changed</untrusted_email>`)
	_, err = e.Svc.GetDraft(ctx, h.DraftID)
	require.Error(t, err)

	mine, err := e.Svc.NewDraft(ctx, acc.ID, "new", 0)
	require.NoError(t, err)
	_, isErr = call(t, cs, "delete_draft", map[string]any{"draft_id": mine.ID})
	assert.True(t, isErr)
	_, err = e.Svc.GetDraft(ctx, mine.ID)
	require.NoError(t, err)
}

// list_accounts names what from_account takes.
func TestMCPListAccountsFromAccount(t *testing.T) {
	e := agentEnv(t)
	acc := e.AddAccount(t, "alice@example.com")
	cs, _ := bridge(t, e)
	text := ok(t, cs, "list_accounts", map[string]any{})
	assert.True(t, strings.HasPrefix(text, "account "), text)
	assert.Contains(t, text, "from_account (send_email, reply_to_email, forward_email) takes a name or an address of:\n")
	assert.Contains(t, text, `"email_addresses":["alice@example.com"]`)
	assert.Contains(t, text, `"account_id":`+jsonInt(acc.ID))
}

func jsonInt(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
