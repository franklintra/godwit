package core

import (
	"context"
	"fmt"

	"github.com/godwit-email/godwit/core/gateway"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// MessageText is a message as stored: its text as a model reads it (modelBody)
// and metadata, with the attachments listed but never fetched.
type MessageText struct {
	MessageSummary
	AccountID   int64
	ReplyTo     string
	Text        string
	Truncated   bool
	Attachments []AttachmentInfo
}

// GetMessageText reads the message's text and metadata from the database: the
// text a model reads, without what the reader never shows. Unlike GetMessage it
// sanitizes no HTML and reads or downloads no attachment or inline image.
func (s *Service) GetMessageText(ctx context.Context, id int64) (MessageText, error) {
	id, err := s.resolveID(ctx, id)
	if err != nil {
		return MessageText{}, err
	}
	rows, err := s.db.Query(ctx, "SELECT "+msgCols+", m.account_id, m.reply_to, "+bodyText("m")+", m.body_truncated, "+bodyHTML("m")+" FROM messages m WHERE m.id = ? AND "+s.accessScope(ctx).messages("m"), id)
	if err != nil {
		return MessageText{}, err
	}
	if len(rows.Values) == 0 {
		return MessageText{}, fmt.Errorf("message %d not found", id)
	}
	r := rows.Values[0]
	summary := []MessageSummary{scanSummary(r)}
	if err := s.clearBlockedUnsubscribe(ctx, summary); err != nil {
		return MessageText{}, err
	}
	m := MessageText{MessageSummary: summary[0], AccountID: store.Int(r[msgColCount]), ReplyTo: store.Str(r[msgColCount+1]),
		Truncated: store.Int(r[msgColCount+3]) != 0}
	body := Message{Text: store.BodyString(r[msgColCount+2])}
	if raw := store.BodyString(r[msgColCount+4]); raw != "" {
		body.HTML, _, _ = mail.Sanitize(raw, nil, false) // as mailForModel: the HTML the reader shows
	}
	m.Text = modelBody(body)
	ar, err := s.db.Query(ctx, "SELECT id, filename, content_type, size, "+shownInline+" FROM attachments WHERE message_id = ? ORDER BY id", id)
	if err != nil {
		return MessageText{}, err
	}
	for _, a := range ar.Values {
		m.Attachments = append(m.Attachments, AttachmentInfo{ID: store.Int(a[0]), Filename: store.Str(a[1]),
			ContentType: store.Str(a[2]), Size: int(store.Int(a[3])), Inline: store.Int(a[4]) != 0})
	}
	return m, nil
}

// External audit sources: the Local API's full role, and its mcp role (the
// godwit mcp bridge; "local_mcp", unlike the "mcp" of MCP-server tools).
const (
	AuditLocalAPI = "local_api"
	AuditMCP      = "local_mcp"
)

// AuditUI is the audit source of Godwit's interface (the Local API's ui role):
// a same-user program can present ui-token (ADR 0002), so its sends and grants
// are audited, though not gated as external (no WithExternalSource).
const AuditUI = "ui"

// AuditRule is the audit source of what a rule sends off the machine: a
// forward (target: the rule; destination: the recipient's domain) and a Wit
// action, draft_reply or key_points (target: the message; destination: the
// model service's host).
const AuditRule = "rule"

type externalSourceKey struct{}

// WithExternalSource marks ctx as coming from an external API source
// (AuditLocalAPI or AuditMCP): such a call is audited as that source and
// gated as external (needUI).
func WithExternalSource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, externalSourceKey{}, source)
}

// apiAudit is the audit_log row of a call over the Local API (ADR 0003), made
// by the method that does what is audited: ctx's source (AuditUI,
// AuditLocalAPI or AuditMCP), the method as action, the target's ID (0 =
// none) and the destinations the call reaches or sets up, stored as their
// hosts; no content. ok is false for a call with no source, such as the
// engine's own, which is not audited.
func apiAudit(ctx context.Context, action string, target int64, dests ...string) (e gateway.Entry, ok bool) {
	src, _ := ctx.Value(externalSourceKey{}).(string)
	if uiSessionFromContext(ctx) != nil {
		src = AuditUI
	}
	return gateway.Entry{Source: src, Tool: action, TargetID: target, Destinations: dests, Decision: "allow"}, src != ""
}

// auditAPI writes apiAudit's row now, for a call that reaches a host as it
// runs: a row it cannot write stops the call before anything leaves.
func (s *Service) auditAPI(ctx context.Context, action string, target int64, dests ...string) error {
	if e, ok := apiAudit(ctx, action, target, dests...); ok {
		return s.gateway().Record(ctx, e)
	}
	return nil
}
