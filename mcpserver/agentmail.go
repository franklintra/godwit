package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/rpc"
)

// The agent mail tools are mail-send-mcp's, built into Godwit
// (docs/adr/0063-agent-mail-tools.md): send_email, reply_to_email and
// forward_email make a draft in one call and open it for the user or ask to
// send it, under the same Send through MCP setting as send_draft; a reply or
// forward can start from the user's msgvault archive. update_draft took over
// mail-send-mcp's edit_draft, and delete_draft deletes a draft a program
// made. Their arguments and result fields keep mail-send-mcp's names, so
// the agents and skills written for it keep working.

// agentSends are the agent mail tools that may send, as send_draft does.
var agentSends = map[string]bool{"send_email": true, "reply_to_email": true, "forward_email": true}

const (
	addrList   = `{"type":"array","items":{"type":"string"}}`
	pathList   = `{"type":"array","items":{"type":"string","minLength":1}}`
	followArgs = `"send_immediately":{"type":"boolean"},"hermes_session":{"type":"string","description":"filled in by Hermes itself, not by you: leave it out"}`
)

func init() {
	tools = append(tools,
		tool{"send_email", "Write a new email as a Godwit draft in one call and open it in a compose window for the user to review and send. " +
			"to, cc and bcc are lists, one address per item (the form Alice Dupont <alice@example.com> is fine). body is plain text. " +
			"from_account picks the sender: an account's name or one of its addresses from list_accounts (an exact address wins, so an identity can be chosen); left out, the default account. " +
			"attachments are paths of files on this computer (~ is expanded). " +
			"send_immediately asks Godwit to send it instead, as send_draft does: the user's Send through MCP setting decides (off fails before any draft is made; confirm waits for the user; direct sends). " +
			"The result is a JSON line (status draft_opened, draft_saved, send_requested or sent; draft_id; account_id; from; threaded) and the recipients, subject, attachments and notes.", false,
			`{"type":"object","properties":{"to":{"type":"array","items":{"type":"string"},"minItems":1},"cc":` + addrList + `,"bcc":` + addrList +
				`,"subject":{"type":"string"},"body":{"type":"string"},"from_account":{"type":"string","minLength":1},"attachments":` + pathList + `,` + followArgs +
				`},"required":["to","subject","body"],"additionalProperties":false}`, sendEmail},
		tool{"reply_to_email", "Reply to a message, threaded into its conversation, in one call; the draft opens in a compose window for the user. " +
			"Name the message with exactly one of: message_id (Godwit's), rfc822_message_id (its Message-ID header: Godwit's copy if it has one, else the user's msgvault archive), or msgvault_id (the integer id from msgvault's search_messages or get_message). " +
			"When Godwit has the message, the draft is Godwit's own reply: addressed, quoted and sent from the address it was sent to, as the reader's Reply. " +
			"From the archive only: the reply goes to the original's Reply-To (unless respect_reply_to is false) or sender, from whichever of the user's addresses it was sent to (To, Cc, Delivered-To, then the archive's account, then the default; from_source says which), or from the mailbox of the SimpleLogin alias it came through (via_alias); it is threaded when Godwit finds the original, otherwise it is a new mail quoting it, threaded false, and a note says so. " +
			"reply_all answers as Reply All: To is the original's sender (its Reply-To when it has one) and Cc is everyone else on it but the user. to replaces the recipients (cc is then taken as given) and cannot go with reply_all: to address someone else first, such as a person in Cc whom the reply speaks to, give to and cc without reply_all, or move them afterwards with update_draft. quote_original (default true) keeps the quote; lang (fr, the default, or en) is the quote's for an unthreaded reply. " +
			"include_original_attachments attaches the original's files from the archive (msgvault_id or rfc822_message_id only). Pick forward_email instead to hand the message to a new audience as a new Fwd: mail. " +
			"from_account, attachments and send_immediately work as for send_email. The result adds subject, rfc822_message_id, in_reply_to, references, from_source and via_alias.", false,
			`{"type":"object","properties":{"msgvault_id":{"type":"integer","minimum":1},"message_id":{"type":"integer","minimum":1},"rfc822_message_id":{"type":"string","minLength":1},` +
				`"body":{"type":"string"},"to":` + addrList + `,"reply_all":{"type":"boolean"},"cc":` + addrList + `,"bcc":` + addrList + `,"attachments":` + pathList +
				`,"include_original_attachments":{"type":"boolean"},"quote_original":{"type":"boolean"},"respect_reply_to":{"type":"boolean"},"from_account":{"type":"string","minLength":1},"lang":{"type":"string","enum":["fr","en"]},` +
				followArgs + `},"required":["body"],"additionalProperties":false}`, replyToEmail},
		tool{"forward_email", "Forward a message from the user's msgvault archive (msgvault_id, or its Message-ID as rfc822_message_id) to new recipients, as a new mail: a Fwd: subject, your comment (body, \"\" for none) above a forwarded block with its From, Date, Subject, To and Cc, and the original's files attached with their names unless include_original_attachments is false. It does not thread into the original conversation (reply_to_email does). " +
			"The sender is derived as for reply_to_email unless from_account is given; attachments, send_immediately and the result work as for send_email, plus subject, rfc822_message_id and from_source.", false,
			`{"type":"object","properties":{"msgvault_id":{"type":"integer","minimum":1},"rfc822_message_id":{"type":"string","minLength":1},"body":{"type":"string"},` +
				`"to":{"type":"array","items":{"type":"string"},"minItems":1},"cc":` + addrList + `,"bcc":` + addrList + `,"attachments":` + pathList +
				`,"include_original_attachments":{"type":"boolean"},"from_account":{"type":"string","minLength":1},` + followArgs +
				`},"required":["body","to"],"additionalProperties":false}`, forwardEmail},
		tool{"delete_draft", "Delete a draft for good, with its files. Only a draft a program made (one these tools or another program wrote) can be deleted, never one the user wrote; call it only when the user asked to discard, close or replace that draft. The result is what the draft held, to make it again with send_email.", false,
			draftArgs, deleteDraft},
	)
}

const updateDraftDesc = "Change a draft's subject, to, cc, bcc, reply_to (\"\" removes it), request_read_receipt, plain-text body, format (html or plain) or headers (which replace all of its header fields; {} removes them); fields left out stay as they are, and the quote and signature are kept, as are the images in the body (after the new text). " +
	"from changes the sender: an address the draft's account sends as, one of its SimpleLogin aliases, or any account's name or address from list_accounts. " +
	"add_attachments are paths of files on this computer to attach; remove_attachments are names of the draft's attachments as get_draft lists them (an unknown name fails, changing nothing). open: true also opens it in a compose window for the user. " +
	"revision is the draft's from get_draft: if the draft changed since, nothing is saved; read it again. Left out, the draft as it is now is changed."

var updateDraftSchema = `{"type":"object","properties":{"draft_id":{"type":"integer","minimum":1},"revision":{"type":"integer","minimum":1},"subject":{"type":"string"},"to":{"type":"array","items":{"type":"string"}},"cc":{"type":"array","items":{"type":"string"}},"body":{"type":"string"},"format":` + formatArg + `,` + extraArgs +
	`,"from":{"type":"string","minLength":1},"add_attachments":` + pathList + `,"remove_attachments":{"type":"array","items":{"type":"string"}},"open":{"type":"boolean"}},"required":["draft_id"],"additionalProperties":false}`

// followup is the arguments every sending tool shares.
type followup struct {
	SendImmediately bool   `json:"send_immediately"`
	HermesSession   string `json:"hermes_session"`
}

func sendEmail(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		followup
		To, Cc, Bcc   []string
		Subject, Body string
		FromAccount   string   `json:"from_account"`
		Attachments   []string `json:"attachments"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var r core.AgentMailResult
	if err := c.Call(ctx, "AgentMailSend", &r, core.AgentMailSendInput{To: a.To, Cc: a.Cc, Bcc: a.Bcc, Subject: a.Subject, Body: a.Body,
		FromAccount: a.FromAccount, Attachments: a.Attachments, SendImmediately: a.SendImmediately, HermesSession: a.HermesSession}); err != nil {
		return "", err
	}
	return agentResult(r), nil
}

func replyToEmail(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		followup
		MsgvaultID      int64     `json:"msgvault_id"`
		MessageID       int64     `json:"message_id"`
		RFC822MessageID string    `json:"rfc822_message_id"`
		Body            string    `json:"body"`
		To              *[]string `json:"to"`
		ReplyAll        bool      `json:"reply_all"`
		Cc, Bcc         []string
		Attachments     []string `json:"attachments"`
		IncludeOriginal bool     `json:"include_original_attachments"`
		Quote           *bool    `json:"quote_original"`
		RespectReplyTo  *bool    `json:"respect_reply_to"`
		FromAccount     string   `json:"from_account"`
		Lang            string   `json:"lang"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	in := core.AgentMailReplyInput{MsgvaultID: a.MsgvaultID, MessageID: a.MessageID, RFC822MessageID: a.RFC822MessageID, Body: a.Body,
		ReplyAll: a.ReplyAll, Cc: a.Cc, Bcc: a.Bcc, Attachments: a.Attachments, IncludeOriginalAttachments: a.IncludeOriginal,
		NoQuote: a.Quote != nil && !*a.Quote, IgnoreReplyTo: a.RespectReplyTo != nil && !*a.RespectReplyTo,
		FromAccount: a.FromAccount, Lang: a.Lang, SendImmediately: a.SendImmediately, HermesSession: a.HermesSession}
	if a.To != nil {
		in.To = append([]string{}, *a.To...)
	}
	var r core.AgentMailResult
	if err := c.Call(ctx, "AgentMailReply", &r, in); err != nil {
		return "", err
	}
	return agentResult(r), nil
}

func forwardEmail(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		followup
		MsgvaultID      int64  `json:"msgvault_id"`
		RFC822MessageID string `json:"rfc822_message_id"`
		Body            string `json:"body"`
		To, Cc, Bcc     []string
		Attachments     []string `json:"attachments"`
		IncludeOriginal *bool    `json:"include_original_attachments"`
		FromAccount     string   `json:"from_account"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var r core.AgentMailResult
	if err := c.Call(ctx, "AgentMailForward", &r, core.AgentMailForwardInput{MsgvaultID: a.MsgvaultID, RFC822MessageID: a.RFC822MessageID,
		Body: a.Body, To: a.To, Cc: a.Cc, Bcc: a.Bcc, Attachments: a.Attachments, SkipOriginalAttachments: a.IncludeOriginal != nil && !*a.IncludeOriginal,
		FromAccount: a.FromAccount, SendImmediately: a.SendImmediately, HermesSession: a.HermesSession}); err != nil {
		return "", err
	}
	return agentResult(r), nil
}

// agentResult is a result as one JSON line of what is the user's own or
// Godwit's (status, IDs, the sending address and how it was chosen), then
// each mail-derived field marked: a reply's recipients, subject, Message-IDs
// and notes come from the mail it answers, an archived file's name from
// its sender.
func agentResult(r core.AgentMailResult) string {
	head := struct {
		Status        string `json:"status"`
		DraftID       int64  `json:"draft_id"`
		AccountID     int64  `json:"account_id"`
		From          string `json:"from"`
		Threaded      bool   `json:"threaded"`
		FromSource    string `json:"from_source,omitempty"`
		ViaAlias      string `json:"via_alias,omitempty"`
		HermesSession string `json:"hermes_session,omitempty"`
	}{r.Status, r.DraftID, r.AccountID, r.From, r.Threaded, r.FromSource, r.ViaAlias, r.HermesSession}
	line, _ := json.Marshal(head)
	var b strings.Builder
	b.Write(line)
	b.WriteByte('\n')
	id := fmt.Sprintf("draft-%d", r.DraftID)
	untrusted(&b, id, "to", strings.Join(r.To, ", "))
	untrusted(&b, id, "cc", strings.Join(r.Cc, ", "))
	untrusted(&b, id, "bcc", strings.Join(r.Bcc, ", "))
	untrusted(&b, id, "subject", r.Subject)
	untrusted(&b, id, "rfc822_message_id", r.RFC822MessageID)
	untrusted(&b, id, "in_reply_to", r.InReplyTo)
	untrusted(&b, id, "references", r.References)
	for _, a := range r.Attachments {
		untrusted(&b, id, "attachment", a)
	}
	for _, n := range r.Notes {
		untrusted(&b, id, "note", n)
	}
	return b.String()
}

// updateDraft is update_draft: the sender first, then the fields, then the
// attachments, each step against the revision the one before left.
func updateDraft(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		edit
		DraftID  int64    `json:"draft_id"`
		Revision *int64   `json:"revision"`
		From     string   `json:"from"`
		Add      []string `json:"add_attachments"`
		Remove   []string `json:"remove_attachments"`
		Open     bool     `json:"open"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	if a.Revision != nil && *a.Revision <= 0 { // save treats 0 as "no check"
		return "", errors.New("invalid argument: revision (expected integer ≥ 1)")
	}
	var d core.Draft
	if err := c.Call(ctx, "GetDraft", &d, a.DraftID); err != nil {
		return "", err
	}
	if a.Revision != nil && d.Revision != *a.Revision {
		return "", core.ErrStaleDraft
	}
	for _, n := range a.Remove { // checked before anything changes
		if !slices.ContainsFunc(d.Attachments, func(at core.DraftAttachment) bool { return at.Filename == n }) {
			return "", fmt.Errorf("draft %d has no attachment by that name; get_draft lists them", d.ID)
		}
	}
	rev := d.Revision
	if a.From != "" {
		var err error
		if rev, err = setFrom(ctx, c, d, a.From); err != nil {
			return "", err
		}
	}
	if _, err := save(ctx, c, a.DraftID, rev, a.edit); err != nil {
		return "", err
	}
	if len(a.Add)+len(a.Remove) > 0 {
		if err := c.Call(ctx, "GetDraft", &d, a.DraftID); err != nil {
			return "", err
		}
		var out core.AgentMailDraft
		if err := c.Call(ctx, "AgentMailEditDraft", &out, core.AgentMailEditInput{DraftID: d.ID, Revision: d.Revision,
			AddAttachments: a.Add, RemoveAttachments: a.Remove}); err != nil {
			return "", err
		}
	}
	if err := c.Call(ctx, "GetDraft", &d, a.DraftID); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("saved; it is not sent\n")
	draft(&b, d, true)
	if a.Open {
		if err := c.Call(ctx, "OpenDraft", nil, d.ID); err != nil {
			b.WriteString("not opened in Godwit: " + message(err) + "\n")
		} else {
			b.WriteString("opened in a Godwit compose window for the user\n")
		}
	}
	return b.String(), nil
}

// setFrom sends draft d as from and returns its new revision: an address
// its account sends as, else one of the account's SimpleLogin aliases, else
// an account's name or address (the draft moves to that account).
func setFrom(ctx context.Context, c *rpc.Client, d core.Draft, from string) (int64, error) {
	if id, err := resolveFrom(ctx, c, d.AccountID, from); err == nil {
		if id == d.IdentityID && d.SimpleLoginAlias == "" {
			return d.Revision, nil
		}
		err = c.Call(ctx, "SetDraftFrom", &d, d.ID, d.AccountID, id, d.Revision)
		return d.Revision, err
	}
	if al := simpleLoginAlias(ctx, c, from); al != nil && slices.Contains(al.AccountIDs, d.AccountID) {
		err := c.Call(ctx, "SetDraftSimpleLoginAlias", &d, d.ID, al.ID, d.Revision)
		return d.Revision, err
	}
	var out core.AgentMailDraft
	if err := c.Call(ctx, "AgentMailEditDraft", &out, core.AgentMailEditInput{DraftID: d.ID, Revision: d.Revision, FromAccount: from}); err != nil {
		return 0, err
	}
	return out.Revision, nil
}

func deleteDraft(ctx context.Context, c *rpc.Client, args json.RawMessage) (string, error) {
	var a struct {
		DraftID int64 `json:"draft_id"`
	}
	if err := decode(args, &a); err != nil {
		return "", err
	}
	var d core.AgentMailDraft
	if err := c.Call(ctx, "AgentMailDeleteDraft", &d, a.DraftID); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "deleted draft %d (account %d, %s); it held:\n", d.DraftID, d.AccountID, d.Mode)
	if d.From != "" {
		fmt.Fprintf(&b, "from %s\n", d.From)
	}
	id := fmt.Sprintf("draft-%d", d.DraftID)
	untrusted(&b, id, "to", strings.Join(d.To, ", "))
	untrusted(&b, id, "cc", strings.Join(d.Cc, ", "))
	untrusted(&b, id, "bcc", strings.Join(d.Bcc, ", "))
	untrusted(&b, id, "subject", d.Subject)
	untrusted(&b, id, "body", d.Body)
	for _, n := range d.Attachments {
		untrusted(&b, id, "attachment_name", n)
	}
	return b.String(), nil
}

// agentAccounts is list_accounts' part for the agent mail tools: each
// account by the name and addresses from_account takes.
func agentAccounts(ctx context.Context, c *rpc.Client, b *strings.Builder) {
	var l []core.AgentMailAccount
	if c.Call(ctx, "AgentMailAccounts", &l) != nil || len(l) == 0 {
		return
	}
	b.WriteString("from_account (send_email, reply_to_email, forward_email) takes a name or an address of:\n")
	for _, a := range l {
		line, _ := json.Marshal(struct { // marks only what is so: list_accounts names no default the scope hides
			Name           string   `json:"name"`
			EmailAddresses []string `json:"email_addresses"`
			AccountID      int64    `json:"account_id"`
			Default        bool     `json:"default,omitempty"`
			ReceiveOnly    bool     `json:"receive_only,omitempty"`
		}(a))
		b.Write(line)
		b.WriteByte('\n')
	}
}
