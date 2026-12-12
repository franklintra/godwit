package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/backend/ews"
	"github.com/godwit-email/godwit/backend/gmailapi"
	"github.com/godwit-email/godwit/backend/graph"
	"github.com/godwit-email/godwit/backend/imapbackend"
	"github.com/godwit-email/godwit/backend/jmap"
	"github.com/godwit-email/godwit/backend/pop3"
	"github.com/godwit-email/godwit/backend/smtpbackend"
	"github.com/godwit-email/godwit/core/auth"
)

// KindInvalid marks a failed settings step: the input itself is not valid.
const KindInvalid conn.FailureKind = "invalid"

// KindConfirm marks an ews step stopped before Autodiscover sends the
// password to a host outside the address's domain: CheckReport.Confirm.
const KindConfirm conn.FailureKind = "confirm"

const (
	checkTimeout    = 20 * time.Second
	discoverTimeout = 45 * time.Second // Autodiscover tries up to four places, each SOAP and POX
)

// CheckStep is one item of a connection check. Name is settings, imap (jmap
// for a JMAP account, ews for an EWS one, pop3 for a POP3 one) and the sending
// step: smtp, or jmap_send for a JMAP account (whose session must allow email
// submission). An EWS account sends through the server it receives from, so
// its check has no sending step.
// Detail comes from conn's already redacted errors: no password, token or server text.
type CheckStep struct {
	Name    string
	OK      bool
	Skipped bool
	Kind    conn.FailureKind
	Detail  string
}

// Folders is how many selectable folders the imap step listed (0 if LIST
// failed). Host is the host the receiving step signed in to, as host:port:
// for JMAP the session's, which may be another than the one typed in.
// URL is the EWS URL Autodiscover found for an EWS account given none.
// Confirm is the host, outside the address's domain, Autodiscover stopped
// before sending the password to (the ews step's Kind is KindConfirm): the
// user confirms it by checking again with it in AccountInput.ConfirmedHosts.
type CheckReport struct {
	Steps   []CheckStep
	Folders int
	Host    string
	URL     string
	Confirm string
	desc    backend.Description // what the signed-in receiving backend declared; kept off the public report
}

// OK reports whether every step passed.
func (r CheckReport) OK() bool {
	for _, s := range r.Steps {
		if !s.OK {
			return false
		}
	}
	return len(r.Steps) > 0
}

// OnlySendingFailed reports whether settings and the receiving step passed and
// the sending step failed: what AccountInput.ReceiveOnly lets through.
func (r CheckReport) OnlySendingFailed() bool {
	return len(r.Steps) == 3 && r.Steps[0].OK && r.Steps[1].OK && !r.Steps[2].OK && !r.Steps[2].Skipped
}

// CheckError is returned by TestAccount and AddAccount when a check fails.
type CheckError struct {
	Report CheckReport
	err    error // the first failing step's error
}

func (e *CheckError) Error() string {
	for _, s := range e.Report.Steps {
		if !s.OK && !s.Skipped {
			return s.Name + ": " + s.Detail
		}
	}
	return "check failed"
}

func (e *CheckError) Unwrap() error { return e.err }

// CheckAccount runs the settings, imap and smtp checks in order; after a failure
// the remaining steps are Skipped.
func (s *Service) CheckAccount(ctx context.Context, in AccountInput) (CheckReport, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return CheckReport{}, err
	}
	defer end()
	if err := s.allowProtocol(ctx, &in); err != nil {
		return CheckReport{}, err
	}
	r, _ := s.check(ctx, in, "")
	return r, ctx.Err()
}

// check returns the report and the first failing step's underlying error.
// token is a stored OAuth account's access token, used instead of in.Password.
func (s *Service) check(ctx context.Context, in AccountInput, token string) (CheckReport, error) {
	fillGmailAPISlot(&in)
	r := CheckReport{Steps: []CheckStep{{Name: "settings"}, {Name: in.receiving()}, {Name: "smtp"}}}
	var first, noSend error // noSend: the JMAP session receives but may not send
	fail := func(i int, kind conn.FailureKind, err error) {
		r.Steps[i].Kind, r.Steps[i].Detail, first = kind, capDetail(err.Error()), err
	}
	user, graph := in.username(), in.graph
	steps := []func() (conn.FailureKind, error){
		func() (conn.FailureKind, error) {
			if err := in.validate(); err != nil {
				return KindInvalid, err
			}
			if in.OAuthFlowID == "" {
				if in.receiving() == auth.Graph && token == "" {
					return KindInvalid, errors.New("an OAuth sign-in needs an OAuth flow")
				}
				if in.Password == "" && token == "" {
					return KindInvalid, errors.New("password is required")
				}
				return KindInvalid, nil
			}
			g, err := s.flowGrant(in) // peeked: AddAccount still needs it
			if err == nil && in.receiving() == auth.GmailAPI {
				err = validGmailAPIGrant(g)
			}
			user, token = g.Email, g.AccessToken
			graph = func(ctx context.Context) error {
				cfg, err := oauthConfig(g.provider)
				if err != nil {
					return err
				}
				if g.client.ID != "" {
					cfg.ClientID, cfg.ClientSecret = g.client.ID, g.client.Secret
				}
				_, err = graphGrant(ctx, cfg, g.RefreshToken)
				return err
			}
			if err == nil && in.receiving() == auth.Graph {
				cfg, cerr := oauthConfig(g.provider)
				if cerr != nil {
					return KindInvalid, cerr
				}
				if cfg.GraphRead == "" {
					return KindInvalid, errNoGraphRead
				}
			}
			return KindInvalid, err
		},
		func() (conn.FailureKind, error) {
			cr := backend.Credentials{Username: user, Password: in.Password, Token: token}
			if in.Receiving.Auth == AuthAPIToken {
				cr = backend.Credentials{Username: user, Token: in.Password}
			}
			if in.receiving() == auth.Graph && in.OAuthFlowID != "" {
				tok, err := s.flowGraphToken(ctx, in.OAuthFlowID)
				if err != nil {
					return conn.Classify(err), err
				}
				cr.Token = tok
			}
			if in.receiving() == auth.EWS && in.Receiving.Host == "" {
				if kind, err := s.discover(ctx, &in, &r, cr); err != nil {
					return kind, err
				}
			}
			recv := newReceiver(in.Receiving, in.Email, func(context.Context) (backend.Credentials, error) { return cr, nil })
			defer recv.Close()
			ctx, cancel := context.WithTimeout(ctx, checkTimeout)
			defer cancel()
			c, err := recv.Check(ctx)
			r.Folders, r.Host, r.desc = c.Folders, c.Host, c.Description
			if errors.Is(err, jmap.ErrNoSubmission) { // the jmap_send step's failure
				noSend, err = err, nil
			}
			return conn.Classify(err), err
		},
		func() (conn.FailureKind, error) {
			sendUser := cmp.Or(in.SendUsername, user)
			if token != "" { // an OAuth sign-in is the grant's own: AddAccount drops SendUsername
				sendUser = user
			}
			c, err := dialStep(ctx, func(ctx context.Context) (interface{ Close() error }, error) {
				return conn.DialSMTP(ctx, conn.Endpoint{Host: in.Sending.Host, Port: in.Sending.Port, Security: in.Sending.Security, Username: sendUser,
					Password: cmp.Or(in.SendPassword, in.Password), AccessToken: token})
			})
			if err == nil {
				c.Close()
			}
			if errors.Is(err, conn.ErrSMTPAuthDisabled) && graph != nil {
				// The mailbox may still send through Graph: a token for it is the check.
				ctx, cancel := context.WithTimeout(ctx, checkTimeout)
				defer cancel()
				if err = graph(ctx); errors.Is(err, errNoGraph) {
					err = fmt.Errorf("smtp: %w", conn.ErrSMTPAuthDisabled)
				}
			}
			return conn.Classify(err), err
		},
	}
	switch receivingProtocol(in.receiving()).sendStep {
	case "":
		r.Steps, steps = r.Steps[:2], steps[:2]
	case "jmap_send": // it sends through the session it signed in to
		r.Steps[2].Name = "jmap_send"
		steps[2] = func() (conn.FailureKind, error) { return conn.Classify(noSend), noSend }
	}
	for i, run := range steps {
		if first != nil {
			r.Steps[i].Skipped = true
			continue
		}
		if kind, err := run(); err != nil {
			fail(i, kind, err)
		} else {
			r.Steps[i].OK = true
		}
	}
	return r, first
}

// discover finds in's EWS URL by Autodiscover and makes it both of in's
// slots, as r.URL; a host to confirm first is r.Confirm.
func (s *Service) discover(ctx context.Context, in *AccountInput, r *CheckReport, cr backend.Credentials) (conn.FailureKind, error) {
	ctx, cancel := context.WithTimeout(ctx, discoverTimeout)
	defer cancel()
	u, err := ews.Discover(ctx, ews.DiscoverConfig{Email: in.Email, Confirmed: in.ConfirmedHosts, Net: s.opts.EWSNet,
		Credentials: func(context.Context) (backend.Credentials, error) { return cr, nil }})
	var confirm *ews.ConfirmError
	if errors.As(err, &confirm) {
		r.Confirm = confirm.Host
		return KindConfirm, err
	}
	if err != nil {
		return conn.Classify(err), err
	}
	srv, err := ewsSlot(u)
	if err == nil {
		in.Receiving, in.Sending = srv, srv
		err = in.validate() // an http URL to another computer, say
	}
	if err != nil {
		return KindInvalid, fmt.Errorf("Autodiscover gave the EWS URL %q: %w", u, err)
	}
	r.URL = u
	return "", nil
}

// ewsSlot is the EWS slot of the EWS URL u.
func ewsSlot(u string) (Server, error) {
	p, err := url.Parse(u)
	if err != nil {
		return Server{}, err
	}
	srv := Server{Protocol: auth.EWS, Host: p.Hostname(), Port: 443, Security: SecurityTLS, Path: p.EscapedPath()}
	switch p.Scheme {
	case "https":
	case "http":
		srv.Port, srv.Security = 80, SecurityNone
	default:
		return Server{}, fmt.Errorf("scheme %q", p.Scheme)
	}
	if port := p.Port(); port != "" {
		if srv.Port, err = strconv.Atoi(port); err != nil {
			return Server{}, err
		}
	}
	return srv, nil
}

// protocol is what core asks of one protocol (auth.IMAP, auth.SMTP, ...): how
// to build its backends, which protocol its accounts send with, what the
// check's sending step is, and the setting that offers it.
type protocol struct {
	// receiver builds the receiving backend of srv for the account email;
	// nil: not a receiving protocol.
	receiver func(srv Server, email string, creds backend.CredentialsFunc) backend.Receiver
	// sender builds acc's sending backend, filing into sent where the
	// protocol does that itself; nil: not a sending protocol.
	sender func(acc Account, creds backend.CredentialsFunc, sent *backend.FolderRef) backend.Sender
	// sends is the protocol a receiving protocol's accounts send with:
	// auth.SMTP, or itself when they send through the receiving server
	// (whose slot is then their sending slot too). Graph is stored as the
	// sending protocol of an SMTP account later, after SMTP refused AUTH.
	sends string
	// sendStep is the check's step after receiving: "smtp", "jmap_send"
	// (the session may submit), or "" when signing in to receive is the
	// whole check.
	sendStep string
	// setting is the experimental setting that must be on to add an account
	// of it (nil: none), and off the refusal while it is not. checkRefuses:
	// the check refuses it too, as an unsupported protocol, unless the
	// account is a stored one.
	setting      func(Settings) bool
	off          error
	checkRefuses bool
}

var protocols = map[string]protocol{
	auth.IMAP: {sends: auth.SMTP, sendStep: "smtp",
		receiver: func(srv Server, _ string, creds backend.CredentialsFunc) backend.Receiver {
			return imapbackend.New(imapbackend.Config{Host: srv.Host, Port: srv.Port, Security: srv.Security, Credentials: creds})
		}},
	auth.POP3: {sends: auth.SMTP, sendStep: "smtp",
		setting: func(s Settings) bool { return s.ExperimentalPOP3 }, off: errPOP3Off, checkRefuses: true,
		receiver: func(srv Server, _ string, creds backend.CredentialsFunc) backend.Receiver {
			return pop3.New(pop3.Config{Host: srv.Host, Port: srv.Port, Security: srv.Security, Credentials: creds})
		}},
	auth.SMTP: {
		sender: func(acc Account, creds backend.CredentialsFunc, _ *backend.FolderRef) backend.Sender {
			return smtpSender(acc.Sending, creds)
		}},
	auth.JMAP: {sends: auth.JMAP, sendStep: "jmap_send",
		setting: func(s Settings) bool { return s.ExperimentalJMAP }, off: ErrJMAPOff,
		receiver: func(srv Server, _ string, creds backend.CredentialsFunc) backend.Receiver {
			return jmap.New(jmap.Config{SessionURL: sessionURL(srv), Credentials: creds})
		},
		sender: func(acc Account, creds backend.CredentialsFunc, sent *backend.FolderRef) backend.Sender {
			return jmap.NewSender(jmap.Config{SessionURL: sessionURL(acc.Receiving), Credentials: creds, SentFolder: sent})
		}},
	auth.EWS: {sends: auth.EWS,
		setting: func(s Settings) bool { return s.ExperimentalEWS }, off: ErrEWSOff,
		receiver: func(srv Server, email string, creds backend.CredentialsFunc) backend.Receiver {
			return ews.New(ews.Config{URL: slotURL(srv, srv.Path), Address: email, Credentials: creds})
		},
		sender: func(acc Account, creds backend.CredentialsFunc, _ *backend.FolderRef) backend.Sender {
			return ews.NewSender(ews.Config{URL: ewsURL(acc), Credentials: creds})
		}},
	auth.Graph: {sends: auth.Graph,
		receiver: func(srv Server, _ string, creds backend.CredentialsFunc) backend.Receiver {
			return graph.NewReceiver(graph.Config{URL: graphURL(srv), Credentials: creds})
		},
		sender: func(acc Account, creds backend.CredentialsFunc, _ *backend.FolderRef) backend.Sender {
			if acc.Receiving.Protocol == auth.Graph { // its token reads mail too: big mail goes through a draft
				return graph.NewReadWrite(graphURL(acc.Receiving)+"/me/sendMail", creds)
			}
			return graph.New(graphSendURL, creds)
		}},
	auth.GmailAPI: {sends: auth.GmailAPI,
		setting: func(s Settings) bool { return s.ExperimentalGmailAPI }, off: errGmailAPIOff, checkRefuses: true,
		receiver: func(srv Server, _ string, creds backend.CredentialsFunc) backend.Receiver {
			return gmailapi.New(gmailapi.Config{BaseURL: slotURL(srv, srv.Path), Credentials: creds})
		},
		sender: func(acc Account, creds backend.CredentialsFunc, _ *backend.FolderRef) backend.Sender {
			return gmailapi.NewSender(gmailapi.Config{BaseURL: slotURL(acc.Receiving, acc.Receiving.Path), Credentials: creds})
		}},
}

// receivingProtocol is p's entry as a receiving protocol; one that is none
// (empty, or refused by the check) is read as IMAP.
func receivingProtocol(p string) protocol {
	if e := protocols[p]; e.receiver != nil {
		return e
	}
	return protocols[auth.IMAP]
}

// sendsViaReceiving reports that p sends through the server it receives
// from (EWS, JMAP, Graph, Gmail API), not through SMTP.
func sendsViaReceiving(p string) bool { return p != "" && protocols[p].sends == p }

// newReceiver is the receiving backend of srv for the account email, signing in with creds.
func newReceiver(srv Server, email string, creds backend.CredentialsFunc) backend.Receiver {
	return receivingProtocol(srv.Protocol).receiver(srv, email, creds)
}

// newSender is acc's sending backend, signing in with creds and filing into
// sent where it does that itself; one that is none is read as SMTP.
func newSender(acc Account, creds backend.CredentialsFunc, sent *backend.FolderRef) backend.Sender {
	p := protocols[acc.Sending.Protocol]
	if p.sender == nil {
		p = protocols[auth.SMTP]
	}
	return p.sender(acc, creds, sent)
}

// smtpSender is the SMTP sending backend of srv.
func smtpSender(srv Server, creds backend.CredentialsFunc) *smtpbackend.Sender {
	return smtpbackend.New(smtpbackend.Config{Host: srv.Host, Port: srv.Port, Security: srv.Security, Credentials: creds})
}

// graphURL is a Graph slot's API root (/v1.0 by default).
func graphURL(srv Server) string {
	return slotURL(srv, cmp.Or(srv.Path, "/v1.0"))
}

// flowGraphToken exchanges flowID's refresh token for a Microsoft Graph access
// token carrying both GraphRead and GraphSend.
func (s *Service) flowGraphToken(ctx context.Context, flowID string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	s.oauthMu.Lock()
	g, ok := s.grants[flowID]
	s.oauthMu.Unlock()
	if !ok {
		return "", ErrUnknownFlow
	}
	cfg, err := oauthConfig(g.provider)
	if err != nil {
		return "", err
	}
	if g.client.ID != "" {
		cfg.ClientID, cfg.ClientSecret = g.client.ID, g.client.Secret
	}
	gg, err := graphAccountGrant(ctx, cfg, g.RefreshToken)
	if err != nil {
		return "", err
	}
	if gg.RefreshToken != "" {
		s.oauthMu.Lock()
		if cur, ok := s.grants[flowID]; ok {
			cur.RefreshToken = gg.RefreshToken
			s.grants[flowID] = cur
		}
		s.oauthMu.Unlock()
	}
	keychainValues.Add(gg.AccessToken)
	return gg.AccessToken, nil
}

// ewsURL is an EWS account's EWS URL, which it sends through too: the
// receiving slot's, as the sending slot's path is not stored.
func ewsURL(acc Account) string { return slotURL(acc.Receiving, acc.Receiving.Path) }

// sessionURL is a JMAP slot's session resource: Path on the host, or
// /.well-known/jmap to discover it.
func sessionURL(srv Server) string {
	return slotURL(srv, cmp.Or(srv.Path, "/.well-known/jmap"))
}

// slotURL is path on an HTTP slot's host: https, or http for SecurityNone.
func slotURL(srv Server, path string) string {
	u := url.URL{Scheme: "https", Host: net.JoinHostPort(srv.Host, strconv.Itoa(srv.Port)), Path: path}
	if p, err := url.PathUnescape(path); err == nil { // a stored path is escaped (url.URL.EscapedPath)
		u.Path, u.RawPath = p, path
	}
	if srv.Security == SecurityNone {
		u.Scheme = "http"
	}
	return u.String()
}

func dialStep(ctx context.Context, dial func(context.Context) (interface{ Close() error }, error)) (interface{ Close() error }, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	return dial(ctx)
}

const maxDetail = 200

// capDetail cuts s to maxDetail bytes on a UTF-8 boundary.
func capDetail(s string) string {
	if len(s) <= maxDetail {
		return s
	}
	s = s[:maxDetail]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
