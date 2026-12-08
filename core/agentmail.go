package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/godwit-email/godwit/core/agentmail"
	"github.com/godwit-email/godwit/core/mail"
)

// The agent mail methods are mail-send-mcp's tools inside Godwit
// (docs/adr/0063-agent-mail-tools.md): a mail an agent asks for in one call
// (AgentMailSend), a reply to mail Godwit or the user's msgvault archive
// holds (AgentMailReply), a forward of archived mail with its files
// (AgentMailForward), and the edit and deletion of a draft a program made.
// Each builds on the public methods with the caller's context, so the mcp
// role's access scope (ADR 0045), its audit and its send setting apply as to
// any draft it writes; the archive is out of reach while the scope limits
// the accounts, since msgvault knows nothing of it.

// AgentMailError is an agent mail call refused for a reason its message
// says, fit to show the agent as it is.
type AgentMailError struct{ Message string }

func (e *AgentMailError) Error() string { return e.Message }

func agentErr(format string, args ...any) error {
	return &AgentMailError{Message: fmt.Sprintf(format, args...)}
}

// asAgentErr is err as an AgentMailError when it is the archive's or the
// planner's own (its message says what is wrong); core's errors stay
// themselves, so what is outside the scope still answers as missing.
func asAgentErr(err error) error {
	var ae *AgentMailError
	if err == nil || errors.As(err, &ae) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return &AgentMailError{Message: err.Error()}
}

// ErrAgentMailScoped: a msgvault read while the mcp role's access scope
// limits the accounts (ADR 0045); the archive holds every account's mail.
var ErrAgentMailScoped = errors.New("the user limited which accounts these tools reach, so the msgvault archive is out of reach; reply to mail Godwit has (message_id or rfc822_message_id)")

// AgentMailAccount is an account as list_accounts gave it in mail-send-mcp:
// Name is its alias (else its address), EmailAddresses its own address and
// then its identities'. A local archive is left out: it sends nothing.
type AgentMailAccount struct {
	Name           string   `json:"name"`
	EmailAddresses []string `json:"email_addresses"`
	AccountID      int64    `json:"account_id"`
	Default        bool     `json:"default"`
	ReceiveOnly    bool     `json:"receive_only"`
}

// AgentMailAccounts lists the accounts the caller reaches, as the agent mail
// tools name them in from_account.
func (s *Service) AgentMailAccounts(ctx context.Context) ([]AgentMailAccount, error) {
	accs, err := s.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	ids, err := s.ListIdentities(ctx, 0)
	if err != nil {
		return nil, err
	}
	out := []AgentMailAccount{}
	for _, a := range accs {
		if a.Kind == KindLocalArchive {
			continue
		}
		addrs := []string{a.Email}
		for _, i := range ids {
			if i.AccountID == a.ID && !slices.ContainsFunc(addrs, func(x string) bool { return strings.EqualFold(x, i.Email) }) {
				addrs = append(addrs, i.Email)
			}
		}
		out = append(out, AgentMailAccount{Name: cmp.Or(a.Alias, a.Email), EmailAddresses: addrs, AccountID: a.ID, Default: a.IsDefault, ReceiveOnly: a.ReceiveOnly})
	}
	return out, nil
}

func (s *Service) agentAccounts(ctx context.Context) ([]agentmail.Account, error) {
	l, err := s.AgentMailAccounts(ctx)
	if err != nil {
		return nil, err
	}
	accs, err := s.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	for _, a := range accs {
		names[a.ID] = a.Name
	}
	out := make([]agentmail.Account, len(l))
	for i, a := range l {
		out[i] = agentmail.Account{ID: a.AccountID, Name: a.Name, DisplayName: names[a.AccountID], Addresses: a.EmailAddresses, Default: a.Default, ReceiveOnly: a.ReceiveOnly}
	}
	return out, nil
}

// sendAs is the account and identity (0: the account's own address) that
// send as addr: an account's own address first, then the default identity,
// then the first; a receive-only account sends nothing.
func (s *Service) sendAs(ctx context.Context, addr string) (account, identity int64, err error) {
	key := mail.AddrKey(addr)
	accs, err := s.ListAccounts(ctx)
	if err != nil {
		return 0, 0, err
	}
	for _, a := range accs {
		if !a.ReceiveOnly && a.Kind != KindLocalArchive && mail.AddrKey(a.Email) == key {
			return a.ID, 0, nil
		}
	}
	ids, err := s.ListIdentities(ctx, 0)
	if err != nil {
		return 0, 0, err
	}
	sends := map[int64]bool{}
	for _, a := range accs {
		sends[a.ID] = !a.ReceiveOnly && a.Kind != KindLocalArchive
	}
	found := -1
	for i, id := range ids {
		if sends[id.AccountID] && mail.AddrKey(id.Email) == key && (found < 0 || id.IsDefault && !ids[found].IsDefault) {
			found = i
		}
	}
	if found < 0 {
		return 0, 0, agentErr("no Godwit account or identity sends as that address")
	}
	return ids[found].AccountID, ids[found].ID, nil
}

func (s *Service) defaultAccount(ctx context.Context) (int64, error) {
	accs, err := s.ListAccounts(ctx)
	if err != nil {
		return 0, err
	}
	for _, a := range accs {
		if a.IsDefault {
			return a.ID, nil
		}
	}
	return 0, agentErr("Godwit has no default account; pass from_account")
}

// AgentMailResult is what send_email, reply_to_email and forward_email
// return, with mail-send-mcp's field names (its Hermes skill reads them).
// Status is draft_opened (in a compose window for the user), draft_saved
// (saved, but no window could open), send_requested (waiting for the user
// to confirm the send in Godwit) or sent.
type AgentMailResult struct {
	Status      string   `json:"status"`
	DraftID     int64    `json:"draft_id"`
	AccountID   int64    `json:"account_id"`
	From        string   `json:"from"`
	To          []string `json:"to"`
	Cc          []string `json:"cc"`
	Bcc         []string `json:"bcc"`
	Attachments []string `json:"attachments"`
	Threaded    bool     `json:"threaded"`
	// Replies and forwards.
	Subject         string `json:"subject,omitempty"`
	RFC822MessageID string `json:"rfc822_message_id,omitempty"`
	FromSource      string `json:"from_source,omitempty"`
	// Replies.
	InReplyTo  string `json:"in_reply_to,omitempty"`
	References string `json:"references,omitempty"`
	ViaAlias   string `json:"via_alias,omitempty"`
	// HermesSession is the session the mail is followed up for, if any.
	HermesSession string   `json:"hermes_session,omitempty"`
	Notes         []string `json:"notes,omitempty"`
}

// AgentMailSendInput is send_email's arguments. Attachments are paths of
// files on this computer, ~ expanded; SendImmediately asks Godwit to send
// as RequestMCPSend does (Settings.MCPSend decides); HermesSession tags the
// mail for Hermes' follow-ups.
type AgentMailSendInput struct {
	To, Cc, Bcc     []string
	Subject, Body   string
	FromAccount     string
	Attachments     []string
	SendImmediately bool
	HermesSession   string
}

// AgentMailSend makes a new mail as a draft from FromAccount (an account's
// name or one of its addresses; "" for the default account), opens it for
// the user or asks to send it.
func (s *Service) AgentMailSend(ctx context.Context, in AgentMailSendInput) (AgentMailResult, error) {
	var from string
	if in.FromAccount != "" {
		accs, err := s.agentAccounts(ctx)
		if err != nil {
			return AgentMailResult{}, err
		}
		if from, err = agentmail.ResolveSender(in.FromAccount, accs); err != nil {
			return AgentMailResult{}, asAgentErr(err)
		}
	}
	var notes []string
	tag, err := s.followupTag(ctx, in.HermesSession, &notes)
	if err != nil {
		return AgentMailResult{}, err
	}
	r, err := s.agentCompose(ctx, agentCompose{to: in.To, cc: in.Cc, bcc: in.Bcc, subject: &in.Subject, body: in.Body, from: from,
		attachments: in.Attachments, tag: tag, send: in.SendImmediately}, &notes)
	if err != nil {
		return AgentMailResult{}, err
	}
	s.recordFollowup(ctx, &r, tag, "send_email", in.Subject, 0, "", &notes)
	r.Notes = notes
	return r, nil
}

// AgentMailReplyInput is reply_to_email's arguments. The mail it answers is
// one of MsgvaultID (in the user's msgvault archive), MessageID (Godwit's)
// or RFC822MessageID (its Message-ID: Godwit's copy when it has one, else
// the archive's). To set replaces the recipients and Cc is taken as given;
// left out, the reply goes to the original's Reply-To (unless
// IgnoreReplyTo) or sender, and ReplyAll adds everyone else to Cc. Quote
// (NoQuote off) quotes the original; IncludeOriginalAttachments attaches
// its files from the archive; Lang is the quote's language for a reply
// Godwit cannot thread ("fr", the default, or "en").
type AgentMailReplyInput struct {
	MsgvaultID                 int64
	MessageID                  int64
	RFC822MessageID            string
	Body                       string
	To                         []string
	ReplyAll                   bool
	Cc, Bcc                    []string
	Attachments                []string
	IncludeOriginalAttachments bool
	NoQuote, IgnoreReplyTo     bool
	FromAccount                string
	Lang                       string
	SendImmediately            bool
	HermesSession              string
}

// AgentMailReply answers a message. When Godwit has it, the draft is
// Godwit's own reply: threaded, quoted and addressed as the reader's Reply
// does, from the address the message was sent to (or the SimpleLogin alias
// it came through). When only the archive has it, the draft follows
// mail-send-mcp's rules (agentmail.PlanReply) and is threaded if Godwit
// finds the original by its Message-ID; otherwise it is a new mail quoting
// it, Threaded false and a note saying so.
func (s *Service) AgentMailReply(ctx context.Context, in AgentMailReplyInput) (AgentMailResult, error) {
	n := 0
	for _, set := range []bool{in.MsgvaultID != 0, in.MessageID != 0, in.RFC822MessageID != ""} {
		if set {
			n++
		}
	}
	if n != 1 {
		return AgentMailResult{}, agentErr("give exactly one of msgvault_id, message_id and rfc822_message_id")
	}
	if in.To != nil && in.ReplyAll {
		return AgentMailResult{}, agentErr("give either to or reply_all, not both; with to, give cc too")
	}
	if in.Lang == "" {
		in.Lang = "fr"
	}
	switch {
	case in.MessageID != 0:
		return s.godwitReply(ctx, in, in.MessageID)
	case in.RFC822MessageID != "":
		refs, err := s.FindMessagesByMessageID(ctx, in.RFC822MessageID)
		if err != nil {
			return AgentMailResult{}, err
		}
		if len(refs) > 0 {
			return s.godwitReply(ctx, in, refs[0].ID)
		}
		a, err := s.archive(ctx, "AgentMailReply")
		if err != nil {
			return AgentMailResult{}, err
		}
		id, err := a.FindByMessageID(ctx, in.RFC822MessageID)
		if err != nil {
			return AgentMailResult{}, asAgentErr(err)
		}
		if id == 0 {
			return AgentMailResult{}, agentErr("neither Godwit nor msgvault has a message with that Message-ID")
		}
		return s.archiveReply(ctx, in, a, id)
	}
	a, err := s.archive(ctx, "AgentMailReply")
	if err != nil {
		return AgentMailResult{}, err
	}
	return s.archiveReply(ctx, in, a, in.MsgvaultID)
}

// godwitReply is NewDraft's reply to message id, changed as in asks.
func (s *Service) godwitReply(ctx context.Context, in AgentMailReplyInput, id int64) (AgentMailResult, error) {
	src, err := s.GetMessageText(ctx, id)
	if err != nil {
		return AgentMailResult{}, err
	}
	var notes []string
	from, fromSource := "", "godwit-reply"
	if in.FromAccount != "" {
		accs, err := s.agentAccounts(ctx)
		if err != nil {
			return AgentMailResult{}, err
		}
		if from, err = agentmail.ResolveSender(in.FromAccount, accs); err != nil {
			return AgentMailResult{}, asAgentErr(err)
		}
		fromSource = "explicit"
	}
	to := in.To
	if to == nil && in.IgnoreReplyTo && src.ReplyTo != "" && src.From != "" {
		to = []string{src.From}
	}
	var rfc string
	if refs, err := s.messageIDOf(ctx, id); err == nil {
		rfc = refs
	}
	if in.IncludeOriginalAttachments {
		notes = append(notes, "The original's files were not attached: Godwit attaches them only to a reply by msgvault_id.")
	}
	tag, err := s.followupTag(ctx, in.HermesSession, &notes)
	if err != nil {
		return AgentMailResult{}, err
	}
	mode := "reply"
	if in.ReplyAll {
		mode = "reply_all"
	}
	r, err := s.agentCompose(ctx, agentCompose{to: to, cc: in.Cc, bcc: in.Bcc, body: in.Body, from: from, attachments: in.Attachments,
		tag: tag, send: in.SendImmediately, source: id, mode: mode, keepQuote: !in.NoQuote}, &notes)
	if err != nil {
		return AgentMailResult{}, err
	}
	r.FromSource = fromSource
	if rfc != "" {
		r.RFC822MessageID, r.InReplyTo = "<"+rfc+">", "<"+rfc+">"
	}
	s.recordFollowup(ctx, &r, tag, "reply_to_email", r.Subject, 0, r.RFC822MessageID, &notes)
	r.Notes = notes
	return r, nil
}

// messageIDOf is message id's Message-ID, without angle brackets.
func (s *Service) messageIDOf(ctx context.Context, id int64) (string, error) {
	rows, err := s.db.Query(ctx, "SELECT COALESCE(m.message_id, '') FROM messages m WHERE m.id = ? AND "+s.accessScope(ctx).messages("m"), id)
	if err != nil || len(rows.Values) == 0 {
		return "", err
	}
	mid, _ := rows.Values[0][0].(string)
	return mid, nil
}

// archive is the user's msgvault archive by the settings, refused to a
// scoped mcp call; reaching it over ssh is audited as action, to the host,
// before anything leaves.
func (s *Service) archive(ctx context.Context, action string) (agentmail.Archive, error) {
	if s.accessScope(ctx) != nil {
		return agentmail.Archive{}, ErrAgentMailScoped
	}
	st, err := s.GetSettings(ctx)
	if err != nil {
		return agentmail.Archive{}, err
	}
	a := agentmail.Archive{DB: expandHome(st.MsgvaultDB)}
	if a.DB == "" {
		a.Host = st.MsgvaultHost
	}
	if !a.Configured() {
		return a, asAgentErr(agentmail.ErrNoArchive)
	}
	if a.Remote() {
		if err := s.auditAPI(ctx, action, 0, a.Host); err != nil {
			return a, err
		}
	}
	return a, nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// simpleLogin is Godwit's SimpleLogin as a reply from the archive reads it:
// the cached aliases, read only when the mail looks forwarded by it.
func (s *Service) simpleLogin(ctx context.Context) agentmail.SimpleLogin {
	sl := agentmail.SimpleLogin{Aliases: func() (map[string]agentmail.Alias, error) {
		l, err := s.ListSimpleLoginAliases(ctx, 0)
		if errors.Is(err, ErrSimpleLoginOff) {
			return nil, agentmail.ErrAliasesOff
		}
		if err != nil {
			return nil, err
		}
		m := map[string]agentmail.Alias{}
		for _, a := range l {
			al := agentmail.Alias{Email: a.Email, Enabled: a.Enabled}
			for _, mb := range a.Mailboxes {
				al.Mailboxes = append(al.Mailboxes, mb.Email)
			}
			m[strings.ToLower(a.Email)] = al
		}
		return m, nil
	}}
	if r, err := s.simpleLoginRow(ctx); err == nil && r.Enabled {
		if u, err := url.Parse(r.BaseURL); err == nil {
			sl.Host = u.Hostname()
		}
		sl.Domains, _ = s.simpleLoginDomains(ctx)
	}
	return sl
}

// archiveReply is the reply to archived message id.
func (s *Service) archiveReply(ctx context.Context, in AgentMailReplyInput, a agentmail.Archive, id int64) (AgentMailResult, error) {
	o, err := a.Lookup(ctx, id)
	if err != nil {
		return AgentMailResult{}, asAgentErr(err)
	}
	accs, err := s.agentAccounts(ctx)
	if err != nil {
		return AgentMailResult{}, err
	}
	p, err := agentmail.PlanReply(o, agentmail.ReplyRequest{Body: in.Body, To: in.To, Cc: in.Cc, Bcc: in.Bcc, ReplyAll: in.ReplyAll,
		Quote: !in.NoQuote, RespectReplyTo: !in.IgnoreReplyTo, FromAccount: in.FromAccount, Lang: in.Lang}, accs, s.simpleLogin(ctx))
	if err != nil {
		return AgentMailResult{}, asAgentErr(err)
	}
	notes := p.Notes
	files := slices.Clone(in.Attachments)
	if in.IncludeOriginalAttachments {
		paths, cleanup, err := a.Attachments(ctx, id)
		if err != nil {
			return AgentMailResult{}, asAgentErr(err)
		}
		defer cleanup()
		files = append(files, paths...)
	}
	tag, err := s.followupTag(ctx, in.HermesSession, &notes)
	if err != nil {
		return AgentMailResult{}, err
	}
	r, err := s.agentCompose(ctx, agentCompose{to: p.To, cc: p.Cc, bcc: p.Bcc, subject: &p.Subject, body: p.Body, from: p.From,
		attachments: files, tag: tag, send: in.SendImmediately, replyTo: o.RFC822ID, unthreaded: &p.Unthreaded, keepQuote: !in.NoQuote,
		alias: p.ViaAlias}, &notes)
	if err != nil {
		return AgentMailResult{}, err
	}
	if !r.Threaded {
		notes = append(notes, "Godwit does not have the original (older than the account's sync window, or not synced yet), so this draft is a new message with the original quoted: it is NOT threaded into the conversation.")
	}
	r.Subject, r.RFC822MessageID, r.InReplyTo, r.References = p.Subject, o.RFC822ID, o.RFC822ID, p.References
	r.FromSource, r.ViaAlias = p.FromSource, p.ViaAlias
	s.recordFollowup(ctx, &r, tag, "reply_to_email", p.Subject, id, o.RFC822ID, &notes)
	r.Notes = notes
	return r, nil
}

// AgentMailForwardInput is forward_email's arguments: the archived message
// (MsgvaultID, or RFC822MessageID found in the archive), a comment above it
// (Body) and the new recipients. Its files come along unless
// SkipOriginalAttachments, named as they were sent.
type AgentMailForwardInput struct {
	MsgvaultID              int64
	RFC822MessageID         string
	Body                    string
	To, Cc, Bcc             []string
	Attachments             []string
	SkipOriginalAttachments bool
	FromAccount             string
	SendImmediately         bool
	HermesSession           string
}

// AgentMailForward forwards an archived message to a new audience, as a new
// mail: a "Fwd:" subject, a forwarded block and the message's files.
func (s *Service) AgentMailForward(ctx context.Context, in AgentMailForwardInput) (AgentMailResult, error) {
	if (in.MsgvaultID != 0) == (in.RFC822MessageID != "") {
		return AgentMailResult{}, agentErr("give exactly one of msgvault_id and rfc822_message_id")
	}
	if len(in.To) == 0 {
		return AgentMailResult{}, agentErr("to must hold at least one recipient")
	}
	a, err := s.archive(ctx, "AgentMailForward")
	if err != nil {
		return AgentMailResult{}, err
	}
	id := in.MsgvaultID
	if id == 0 {
		if id, err = a.FindByMessageID(ctx, in.RFC822MessageID); err != nil {
			return AgentMailResult{}, asAgentErr(err)
		}
		if id == 0 {
			return AgentMailResult{}, agentErr("msgvault has no message with that Message-ID")
		}
	}
	o, err := a.Lookup(ctx, id)
	if err != nil {
		return AgentMailResult{}, asAgentErr(err)
	}
	accs, err := s.agentAccounts(ctx)
	if err != nil {
		return AgentMailResult{}, err
	}
	p, err := agentmail.PlanForward(o, agentmail.ForwardRequest{Body: in.Body, To: in.To, Cc: in.Cc, Bcc: in.Bcc, FromAccount: in.FromAccount}, accs)
	if err != nil {
		return AgentMailResult{}, asAgentErr(err)
	}
	notes := p.Notes
	files := slices.Clone(in.Attachments)
	if !in.SkipOriginalAttachments {
		paths, cleanup, err := a.Attachments(ctx, id)
		if err != nil {
			return AgentMailResult{}, asAgentErr(err)
		}
		defer cleanup()
		files = append(files, paths...)
	}
	tag, err := s.followupTag(ctx, in.HermesSession, &notes)
	if err != nil {
		return AgentMailResult{}, err
	}
	r, err := s.agentCompose(ctx, agentCompose{to: p.To, cc: p.Cc, bcc: p.Bcc, subject: &p.Subject, body: p.Body, from: p.From,
		attachments: files, tag: tag, send: in.SendImmediately}, &notes)
	if err != nil {
		return AgentMailResult{}, err
	}
	r.Subject, r.RFC822MessageID, r.FromSource = p.Subject, o.RFC822ID, p.FromSource
	// A forward starts a thread of its own: the watcher finds a reply by its Sent copy.
	s.recordFollowup(ctx, &r, tag, "forward_email", p.Subject, 0, "", &notes)
	r.Notes = notes
	return r, nil
}

// agentCompose is a draft as the agent mail tools make it.
type agentCompose struct {
	to, cc, bcc []string
	subject     *string // nil keeps a Godwit reply's
	body        string
	from        string // the address it is sent as; "" for the default (or, for a reply, Godwit's choice)
	attachments []string
	tag         *followupTag
	send        bool
	// A Godwit reply to message source (mode reply or reply_all) keeps the
	// recipients Godwit gives it unless to is set; cc then adds to its own.
	source int64
	mode   string
	// replyTo is the Message-ID of the archived mail a reply answers: Godwit
	// threads the reply when it has that mail, else the body is unthreaded.
	replyTo    string
	unthreaded *string
	keepQuote  bool
	alias      string // the SimpleLogin alias a reply from the archive came through
}

// agentCompose checks c, makes the draft, attaches the files and opens it
// for the user or asks to send it. A draft it cannot finish is deleted, so
// none is left half made in the drafts.
func (s *Service) agentCompose(ctx context.Context, c agentCompose, notes *[]string) (AgentMailResult, error) {
	if c.send {
		st, err := s.GetSettings(ctx)
		if err != nil {
			return AgentMailResult{}, err
		}
		if st.MCPSend == MCPSendOff {
			return AgentMailResult{}, ErrMCPSendOff
		}
	}
	if c.source == 0 && len(c.to) == 0 {
		return AgentMailResult{}, agentErr("to must hold at least one recipient")
	}
	if c.to != nil && len(c.to) == 0 {
		return AgentMailResult{}, agentErr("to must hold at least one recipient")
	}
	files, err := attachmentPaths(c.attachments)
	if err != nil {
		return AgentMailResult{}, err
	}
	for _, l := range [][]string{c.to, c.cc, c.bcc} {
		for _, a := range l {
			if err := agentmail.ValidateAddress(a); err != nil {
				return AgentMailResult{}, asAgentErr(err)
			}
		}
	}
	account, identity := int64(0), int64(-1)
	if c.from != "" {
		if account, identity, err = s.sendAs(ctx, c.from); err != nil {
			return AgentMailResult{}, err
		}
	}
	source, mode := c.source, c.mode
	if c.replyTo != "" {
		if account == 0 {
			if account, err = s.defaultAccount(ctx); err != nil {
				return AgentMailResult{}, err
			}
		}
		refs, err := s.FindMessagesByMessageID(ctx, c.replyTo)
		if err != nil {
			return AgentMailResult{}, err
		}
		if len(refs) > 0 {
			i := max(0, slices.IndexFunc(refs, func(r MessageRef) bool { return r.AccountID == account }))
			source, mode = refs[i].ID, "reply"
		}
	}
	var d Draft
	switch {
	case source != 0:
		src, err := s.GetMessageText(ctx, source)
		if err != nil {
			return AgentMailResult{}, err
		}
		d, err = s.NewDraft(ctx, src.AccountID, mode, source)
		if err != nil {
			return AgentMailResult{}, err
		}
	default:
		if account == 0 {
			if account, err = s.defaultAccount(ctx); err != nil {
				return AgentMailResult{}, err
			}
		}
		if d, err = s.NewDraft(ctx, account, "new", 0); err != nil {
			return AgentMailResult{}, err
		}
	}
	r, err := s.fillAgentDraft(ctx, d, c, source != 0, account, identity, files, notes)
	if err != nil {
		return AgentMailResult{}, errors.Join(err, s.deleteDraft(context.WithoutCancel(ctx), d.ID))
	}
	return r, nil
}

func (s *Service) fillAgentDraft(ctx context.Context, d Draft, c agentCompose, threaded bool, account, identity int64, files []string, notes *[]string) (AgentMailResult, error) {
	var err error
	if identity >= 0 && (d.AccountID != account || d.IdentityID != identity) {
		if d, err = s.SetDraftFrom(ctx, d.ID, account, identity, d.Revision); err != nil {
			return AgentMailResult{}, err
		}
	}
	if c.alias != "" && d.SimpleLoginAlias != strings.ToLower(c.alias) {
		// Godwit itself sends from the alias the reply goes out as, when
		// the draft's account is one of its mailboxes.
		if l, err := s.ListSimpleLoginAliases(ctx, d.AccountID); err == nil {
			if i := slices.IndexFunc(l, func(a SimpleLoginAlias) bool { return strings.EqualFold(a.Email, c.alias) }); i >= 0 {
				if nd, err := s.SetDraftSimpleLoginAlias(ctx, d.ID, l[i].ID, d.Revision); err == nil {
					d = nd
				}
			}
		}
	}
	_, quote, sig := mail.SplitDraft(d.HTML)
	if threaded && !c.keepQuote {
		quote = ""
	}
	body := c.body
	if !threaded && c.unthreaded != nil {
		body = *c.unthreaded
	}
	d.Format = FormatPlain
	d.HTML = mail.JoinDraft(mail.PlainHTML(body), quote, sig)
	if c.to != nil || !threaded {
		d.To = agentNonEmpty(c.to)
		d.Cc = agentNonEmpty(c.cc)
	} else {
		for _, a := range c.cc {
			if a != "" && !slices.ContainsFunc(d.Cc, func(x string) bool { return mail.AddrKey(x) == mail.AddrKey(a) }) {
				d.Cc = append(d.Cc, a)
			}
		}
	}
	d.Bcc = agentNonEmpty(c.bcc)
	if c.subject != nil {
		d.Subject = *c.subject
	}
	d.Headers = []mail.Header{}
	if c.tag != nil {
		d.Headers = append(d.Headers, mail.Header{Name: agentmail.FollowupHeader, Value: c.tag.token})
	}
	if d, err = s.SaveDraft(ctx, d); err != nil {
		return AgentMailResult{}, err
	}
	for _, f := range files {
		if _, d.Revision, err = s.AddAttachmentAt(ctx, d.ID, d.Revision, f, false); err != nil {
			return AgentMailResult{}, err
		}
	}
	r := AgentMailResult{DraftID: d.ID, To: d.To, Cc: d.Cc, Bcc: d.Bcc, Attachments: files, Threaded: threaded, Subject: d.Subject}
	switch {
	case c.send:
		sent, err := s.RequestMCPSend(ctx, d.ID, d.Revision)
		switch {
		case err != nil && !errors.Is(err, ErrMCPSendNoUI) && !errors.Is(err, ErrMCPSendComposing) && !errors.Is(err, ErrMCPSendBusy):
			return AgentMailResult{}, err
		case err != nil:
			r.Status = s.openForUser(ctx, d.ID, notes)
			*notes = append(*notes, "Not sent: "+err.Error())
		case sent:
			r.Status = "sent"
		default:
			r.Status = "send_requested"
		}
	default:
		r.Status = s.openForUser(ctx, d.ID, notes)
	}
	if final, err := s.GetDraft(ctx, d.ID); err == nil {
		r.From, r.AccountID = final.From, final.AccountID
		r.To, r.Cc, r.Bcc, r.Subject = final.To, final.Cc, final.Bcc, final.Subject
	} else {
		r.From, r.AccountID = d.From, d.AccountID
	}
	r.To, r.Cc, r.Bcc = orEmpty(r.To), orEmpty(r.Cc), orEmpty(r.Bcc)
	if r.Attachments == nil {
		r.Attachments = []string{}
	}
	return r, nil
}

// openForUser opens the draft in a compose window: draft_opened, or
// draft_saved with a note when no window can open.
func (s *Service) openForUser(ctx context.Context, id int64, notes *[]string) string {
	if err := s.OpenDraft(ctx, id); err != nil {
		*notes = append(*notes, "The draft is saved in Godwit's drafts but could not open in a window: "+err.Error())
		return "draft_saved"
	}
	return "draft_opened"
}

// orEmpty is l, or an empty list for nil: JSON [] rather than null.
func orEmpty(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func agentNonEmpty(l []string) []string {
	out := []string{}
	for _, a := range l {
		if a != "" {
			out = append(out, a)
		}
	}
	return out
}

// attachmentPaths are paths as absolute paths, ~ expanded; a missing file
// or a directory is refused before any draft is made. A file the system
// will not let Godwit stat (a folder behind macOS privacy controls) passes:
// attaching it says what is wrong.
func attachmentPaths(paths []string) ([]string, error) {
	out := []string{}
	for _, p := range paths {
		abs, err := filepath.Abs(expandHome(p))
		if err != nil {
			return nil, agentErr("attachment path %q: %v", p, err)
		}
		st, err := os.Stat(abs)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return nil, agentErr("attachment not found: %s", abs)
		case err == nil && st.IsDir():
			return nil, agentErr("attachment is a directory: %s", abs)
		}
		out = append(out, abs)
	}
	return out, nil
}

// followupTag is a mail's follow-up token, for a well-formed Hermes session
// while follow-ups are on.
type followupTag struct{ session, token string }

func (s *Service) followupTag(ctx context.Context, session string, notes *[]string) (*followupTag, error) {
	if session == "" {
		return nil, nil
	}
	valid := agentmail.ValidSession(session)
	if valid == "" {
		*notes = append(*notes, "hermes_session is not a valid session id and was ignored; this mail will not be followed up.")
		return nil, nil
	}
	st, err := s.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	if !st.AgentMailFollowups {
		*notes = append(*notes, "Follow-ups are off in Godwit (Settings › AI apps › Agent mail); this mail will not be followed up.")
		return nil, nil
	}
	return &followupTag{session: valid, token: agentmail.NewToken()}, nil
}

// recordFollowup writes the ledger line once Godwit has the draft. A failed
// write only loses the follow-up, so it becomes a note rather than failing
// a mail already made.
func (s *Service) recordFollowup(ctx context.Context, r *AgentMailResult, tag *followupTag, tool, subject string, msgvaultID int64, original string, notes *[]string) {
	if tag == nil {
		return
	}
	r.HermesSession = tag.session
	path := ""
	if st, err := s.GetSettings(ctx); err == nil {
		path = st.AgentMailLedger
	}
	if _, err := agentmail.Record(expandHome(path), agentmail.LedgerEntry{Token: tag.token, Session: tag.session, Tool: tool, Status: r.Status,
		From: r.From, To: r.To, Cc: r.Cc, Subject: subject, ReplyToMsgvaultID: msgvaultID, OriginalRFC822ID: original}); err != nil {
		*notes = append(*notes, fmt.Sprintf("Follow-up ledger not written (%v); the header is still set.", err))
	}
}

// AgentMailDraft is a draft as the agent mail tools show it: its fields and
// the text the user writes (quote and signature left out).
type AgentMailDraft struct {
	Status      string   `json:"status"`
	DraftID     int64    `json:"draft_id"`
	AccountID   int64    `json:"account_id"`
	Revision    int64    `json:"revision"`
	From        string   `json:"from"`
	To          []string `json:"to"`
	Cc          []string `json:"cc"`
	Bcc         []string `json:"bcc"`
	Subject     string   `json:"subject"`
	Body        string   `json:"body"`
	Attachments []string `json:"attachments"`
	Mode        string   `json:"mode"`
	Notes       []string `json:"notes,omitempty"`
}

func agentDraft(status string, d Draft) AgentMailDraft {
	ed, _, _ := mail.SplitDraft(d.HTML)
	text := mail.HTMLToText
	if d.Format == FormatPlain {
		text = mail.PlainText
	}
	out := AgentMailDraft{Status: status, DraftID: d.ID, AccountID: d.AccountID, Revision: d.Revision, From: d.From,
		To: orEmpty(d.To), Cc: orEmpty(d.Cc), Bcc: orEmpty(d.Bcc), Subject: d.Subject,
		Body: strings.TrimSpace(text(ed)), Attachments: []string{}, Mode: d.Mode}
	for _, a := range d.Attachments {
		out.Attachments = append(out.Attachments, a.Filename)
	}
	return out
}

// AgentMailEditInput changes a draft: Revision (0: the one read now) is the
// draft's, and a write fails with ErrStaleDraft once the user changed it
// since. A nil field stays as it is; a list replaces the whole field. Body
// replaces what the user writes and keeps the quote and the signature,
// making the draft plain text; FromAccount is a name or address as for
// AgentMailSend; RemoveAttachments are file names as the draft lists them,
// checked before anything changes. Open shows it in a compose window.
type AgentMailEditInput struct {
	DraftID, Revision int64
	Body, Subject     *string
	To, Cc, Bcc       *[]string
	FromAccount       string
	AddAttachments    []string
	RemoveAttachments []string
	Open              bool
}

// AgentMailEditDraft changes a draft and returns it as it is now.
func (s *Service) AgentMailEditDraft(ctx context.Context, in AgentMailEditInput) (AgentMailDraft, error) {
	d, err := s.GetDraft(ctx, in.DraftID)
	if err != nil {
		return AgentMailDraft{}, err
	}
	if in.Revision != 0 && d.Revision != in.Revision {
		return AgentMailDraft{}, ErrStaleDraft
	}
	var names, missing []string
	for _, a := range d.Attachments {
		names = append(names, a.Filename)
	}
	for _, n := range in.RemoveAttachments {
		if !slices.Contains(names, n) {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return AgentMailDraft{}, agentErr("draft %d has no attachment named %s; it has: %s", d.ID, strings.Join(missing, ", "), cmp.Or(strings.Join(names, ", "), "none"))
	}
	if in.To != nil && len(*in.To) == 0 {
		return AgentMailDraft{}, agentErr("to must hold at least one recipient")
	}
	for _, l := range []*[]string{in.To, in.Cc, in.Bcc} {
		if l != nil {
			for _, a := range *l {
				if err := agentmail.ValidateAddress(a); err != nil {
					return AgentMailDraft{}, asAgentErr(err)
				}
			}
		}
	}
	files, err := attachmentPaths(in.AddAttachments)
	if err != nil {
		return AgentMailDraft{}, err
	}
	if in.FromAccount != "" {
		accs, err := s.agentAccounts(ctx)
		if err != nil {
			return AgentMailDraft{}, err
		}
		from, err := agentmail.ResolveSender(in.FromAccount, accs)
		if err != nil {
			return AgentMailDraft{}, asAgentErr(err)
		}
		account, identity, err := s.sendAs(ctx, from)
		if err != nil {
			return AgentMailDraft{}, err
		}
		if d.AccountID != account || d.IdentityID != identity {
			if d, err = s.SetDraftFrom(ctx, d.ID, account, identity, d.Revision); err != nil {
				return AgentMailDraft{}, err
			}
		}
	}
	changed := false
	if in.Body != nil {
		_, quote, sig := mail.SplitDraft(d.HTML)
		d.Format, d.HTML, changed = FormatPlain, mail.JoinDraft(mail.PlainHTML(*in.Body), quote, sig), true
	}
	if in.Subject != nil {
		d.Subject, changed = *in.Subject, true
	}
	for _, f := range []struct {
		in  *[]string
		out *[]string
	}{{in.To, &d.To}, {in.Cc, &d.Cc}, {in.Bcc, &d.Bcc}} {
		if f.in != nil {
			*f.out, changed = agentNonEmpty(*f.in), true
		}
	}
	if changed {
		if d, err = s.SaveDraft(ctx, d); err != nil {
			return AgentMailDraft{}, err
		}
	}
	rev := d.Revision
	for _, a := range d.Attachments {
		if slices.Contains(in.RemoveAttachments, a.Filename) {
			if err := s.auditMCPDraft(ctx, "RemoveAttachmentAt", d.ID, s.draftFound(ctx), d.ID); err != nil {
				return AgentMailDraft{}, err
			}
			if rev, err = s.RemoveAttachmentAt(ctx, d.ID, a.ID, rev); err != nil {
				return AgentMailDraft{}, err
			}
		}
	}
	for _, f := range files {
		if _, rev, err = s.AddAttachmentAt(ctx, d.ID, rev, f, false); err != nil {
			return AgentMailDraft{}, err
		}
	}
	var notes []string
	if in.Open {
		if s.openForUser(ctx, d.ID, &notes) == "draft_opened" {
			notes = append(notes, "If this draft's compose window was already open, Godwit reloads it with this edit, unless the user had typed there and that input was not yet saved: then Godwit says the draft was changed elsewhere when the window next saves, and the user chooses Use latest or Keep mine.")
		}
	}
	if d, err = s.GetDraft(ctx, d.ID); err != nil {
		return AgentMailDraft{}, err
	}
	out := agentDraft("draft_edited", d)
	out.Notes = notes
	return out, nil
}

// AgentMailDeleteDraft deletes a draft a program made (Draft.FromProgram)
// for good, its files with it, and returns what it held so it can be made
// again. A draft only the user wrote is ErrNotProgramDraft: an agent never
// discards the user's own work.
func (s *Service) AgentMailDeleteDraft(ctx context.Context, draftID int64) (AgentMailDraft, error) {
	d, err := s.GetDraft(ctx, draftID)
	if err != nil {
		return AgentMailDraft{}, err
	}
	if !d.FromProgram {
		return AgentMailDraft{}, ErrNotProgramDraft
	}
	if err := s.auditMCPDraft(ctx, "DeleteDraft", d.ID, s.draftFound(ctx), d.ID); err != nil {
		return AgentMailDraft{}, err
	}
	if err := s.DeleteDraft(ctx, d.ID); err != nil {
		return AgentMailDraft{}, err
	}
	return agentDraft("draft_deleted", d), nil
}
