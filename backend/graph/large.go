package graph

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"github.com/godwit-email/godwit/backend"
)

// A message over sendMail's 4 MB goes as Outlook sends one: a draft of it
// without its attachments, each attachment added to the draft (one request
// for a small one, an upload session for a big one), then the draft sent.
var (
	// attachMax: an attachment up to this many bytes is added in one request
	// ("under 3 MB"); its base64 and JSON must stay under 4 MB.
	attachMax = 2_900_000
	// uploadChunk: the bytes of one upload session PUT (Graph asks for under 4 MB).
	uploadChunk = 3 << 20
)

// errUnsplit: the message has no top-level attachment to take out.
var errUnsplit = errors.New("no attachment to send apart")

// attachment is one attachment taken out of a message.
type attachment struct {
	name, contentType, contentID string
	data                         []byte
}

// sendLarge sends raw (with its Bcc) through a draft. A failure before the
// draft is sent deletes the draft and is safe to retry; the send itself is
// read as submit reads sendMail's.
func (s *Sender) sendLarge(ctx context.Context, raw []byte) error {
	slim, atts, err := splitAttachments(raw)
	if err == nil && len(base64.StdEncoding.EncodeToString(slim)) > graphMaxBody {
		err = errUnsplit
	}
	if err != nil {
		return &backend.RejectedError{Stage: "DATA", Code: 552, Enhanced: "5.3.4",
			Message: "the message is over the 4 MB Microsoft Graph sends, even without its attachments"}
	}
	cr, err := s.creds(ctx)
	if err != nil {
		return err
	}
	base := strings.TrimSuffix(s.url, "/me/sendMail")
	var draft struct{ ID string }
	if err := call(ctx, http.MethodPost, base+"/me/messages", cr.Token, "text/plain",
		strings.NewReader(base64.StdEncoding.EncodeToString(slim)), &draft); err != nil {
		return err
	}
	if draft.ID == "" {
		return errors.New("graph send: the draft came back without an id")
	}
	msg := base + "/me/messages/" + url.PathEscape(draft.ID)
	if err := s.fillDraft(ctx, base, msg, cr.Token, slim, atts); err != nil {
		discard(ctx, msg, cr.Token)
		return err
	}
	err = submit(ctx, msg+"/send", cr.Token, nil)
	if err != nil && !errors.Is(err, backend.ErrUncertain) {
		discard(ctx, msg, cr.Token) // the send is retried, or failed for good: a new draft then
	}
	return err
}

// fillDraft sets the draft's Bcc, which a draft made from MIME may not keep,
// and adds atts to it.
func (s *Sender) fillDraft(ctx context.Context, base, msg, tok string, slim []byte, atts []attachment) error {
	if m, err := mail.ReadMessage(bytes.NewReader(slim)); err == nil {
		if bcc, _ := m.Header.AddressList("Bcc"); len(bcc) > 0 {
			type addr struct {
				EmailAddress struct {
					Address string `json:"address"`
				} `json:"emailAddress"`
			}
			list := make([]addr, len(bcc))
			for i, a := range bcc {
				list[i].EmailAddress.Address = a.Address
			}
			b, _ := json.Marshal(map[string]any{"bccRecipients": list})
			if err := call(ctx, http.MethodPatch, msg, tok, "application/json", bytes.NewReader(b), nil); err != nil {
				return err
			}
		}
	}
	for _, a := range atts {
		if err := s.attach(ctx, base, msg, tok, a); err != nil {
			return fmt.Errorf("attach %q: %w", a.name, err)
		}
	}
	return nil
}

// attach adds a to the draft at msg: in one request when small, else
// through an upload session.
func (s *Sender) attach(ctx context.Context, base, msg, tok string, a attachment) error {
	if len(a.data) > attachMax {
		err := upload(ctx, base, msg, tok, a)
		var re *graphStepError
		// Graph's least for a session ("3 MB") is not exact: below it, one request.
		if !errors.As(err, &re) || re.Code != "ErrorAttachmentSizeShouldNotBeLessThanMinimumSize" {
			return err
		}
		if base64.StdEncoding.EncodedLen(len(a.data)) > graphMaxBody-4<<10 {
			return &backend.RejectedError{Stage: "DATA", Code: 552, Enhanced: "5.3.4",
				Message: fmt.Sprintf("%q is too big for one Graph request and too small for an upload session", a.name)}
		}
	}
	b, _ := json.Marshal(map[string]any{
		"@odata.type": "#microsoft.graph.fileAttachment", "name": a.name, "contentType": a.contentType,
		"contentId": a.contentID, "contentBytes": a.data, // []byte marshals as base64
	})
	return call(ctx, http.MethodPost, msg+"/attachments", tok, "application/json", bytes.NewReader(b), nil)
}

// upload adds a to the draft at msg through an upload session, in uploadChunk PUTs.
func upload(ctx context.Context, base, msg, tok string, a attachment) error {
	b, _ := json.Marshal(map[string]any{"AttachmentItem": map[string]any{
		"attachmentType": "file", "name": a.name, "size": len(a.data), "contentType": a.contentType,
		"contentId": a.contentID,
	}})
	var sess struct {
		UploadURL string `json:"uploadUrl"`
	}
	if err := call(ctx, http.MethodPost, msg+"/attachments/createUploadSession", tok, "application/json", bytes.NewReader(b), &sess); err != nil {
		return err
	}
	// The session's URL carries its own authorization: Outlook's host, not
	// Graph's, so it never gets the token, and only over TLS (or the scheme
	// Graph itself is reached over, a test server's).
	u, err := url.Parse(sess.UploadURL)
	if b, berr := url.Parse(base); err != nil || berr != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != b.Scheme {
		return fmt.Errorf("graph send: unusable upload URL %q", bareURL(sess.UploadURL))
	}
	n := len(a.data)
	for off := 0; off < n; off += uploadChunk {
		end := min(off+uploadChunk, n)
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), bytes.NewReader(a.data[off:end]))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, end-1, n))
		if err := do(req, nil); err != nil {
			return err
		}
	}
	return nil
}

// discard deletes the draft at msg, as far as it can: one left over is the
// user's to delete.
func discard(ctx context.Context, msg, tok string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_ = call(ctx, http.MethodDelete, msg, tok, "", nil, nil)
}

// bareURL is u without what may authorize it (its query and user), for an error.
func bareURL(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return "(unparsable URL)"
	}
	p.User, p.RawQuery, p.ForceQuery, p.Fragment, p.RawFragment = nil, "", false, "", ""
	return p.String()
}

// graphStepError is a refused request before the draft is sent.
type graphStepError struct {
	Status int
	graphError
}

func (e *graphStepError) Error() string {
	return fmt.Sprintf("graph send: the server answered %d %s: %s", e.Status, e.Code, e.Message)
}

// call sends one request of a draft's making with tok and decodes a JSON
// answer into out (when not nil).
func call(ctx context.Context, method, u, tok, ctype string, body io.Reader, out any) error {
	if body == nil {
		body = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	req.Header.Set("Prefer", `IdType="ImmutableId"`)
	return do(req, out)
}

// do runs req and reads its answer. Nothing is sent before the draft's send,
// so every failure may be retried, except a refused token (ErrAuthFailed)
// and refused content (a *backend.RejectedError, for good).
func do(req *http.Request, out any) error {
	resp, err := graphClient.Do(req)
	if err != nil {
		if ue := (*url.Error)(nil); errors.As(err, &ue) {
			ue.URL = bareURL(ue.URL) // the outbox keeps the error: never an upload session's authtoken
		}
		return fmt.Errorf("graph send: %w", err)
	}
	defer resp.Body.Close()
	c := resp.StatusCode
	if c >= 200 && c < 300 {
		if out != nil {
			return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out) // a draft comes back with its body
		}
		return nil
	}
	e := &graphStepError{c, readGraphError(resp.Body)}
	switch {
	case (c == http.StatusUnauthorized || c == http.StatusForbidden) && req.Header.Get("Authorization") != "": // no Mail.ReadWrite consent, or a stale token; an upload URL's own authorization is not the sign-in
		return fmt.Errorf("%w: %w", backend.ErrAuthFailed, e)
	case c == http.StatusRequestEntityTooLarge:
		return &backend.RejectedError{Stage: "DATA", Code: 552, Enhanced: "5.3.4", Message: e.Error()}
	case c == http.StatusBadRequest && e.Code != "ErrorAttachmentSizeShouldNotBeLessThanMinimumSize":
		return &backend.RejectedError{Stage: "DATA", Code: 554, Message: e.Error()}
	}
	return e
}

// splitAttachments is raw with its top-level attachments taken out, and
// those, decoded. Only a multipart/mixed message has any (core/mail.Build's
// shape); inline images stay in its body part. raw keeps its header bytes.
func splitAttachments(raw []byte) ([]byte, []attachment, error) {
	i := bytes.Index(raw, []byte("\r\n\r\n"))
	if i < 0 {
		return nil, nil, errUnsplit
	}
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, err
	}
	mt, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mt, "multipart/mixed") || params["boundary"] == "" {
		return nil, nil, errUnsplit
	}
	var out bytes.Buffer
	out.Write(raw[:i+4])
	w := multipart.NewWriter(&out)
	if err := w.SetBoundary(params["boundary"]); err != nil {
		return nil, nil, err
	}
	var atts []attachment
	mr := multipart.NewReader(m.Body, params["boundary"])
	for {
		p, err := mr.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		if a, ok, err := takeAttachment(p.Header, p); err != nil {
			return nil, nil, err
		} else if ok {
			atts = append(atts, a)
			continue
		}
		pw, err := w.CreatePart(p.Header)
		if err != nil {
			return nil, nil, err
		}
		if _, err := io.Copy(pw, p); err != nil {
			return nil, nil, err
		}
	}
	if len(atts) == 0 {
		return nil, nil, errUnsplit
	}
	if err := w.Close(); err != nil {
		return nil, nil, err
	}
	return out.Bytes(), atts, nil
}

// takeAttachment reads the part with header h and transfer-encoded body r,
// if its disposition is attachment.
func takeAttachment(h textproto.MIMEHeader, r io.Reader) (attachment, bool, error) {
	disp, dp, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
	if !strings.EqualFold(disp, "attachment") {
		return attachment{}, false, nil
	}
	ct, cp, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil || ct == "" {
		ct = "application/octet-stream"
	}
	switch strings.ToLower(strings.TrimSpace(h.Get("Content-Transfer-Encoding"))) {
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, r) // skips the line breaks
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return attachment{}, false, err
	}
	name := lowerMap(dp)["filename"]
	if name == "" {
		name = lowerMap(cp)["name"]
	}
	if name == "" {
		name = "attachment"
	}
	return attachment{name: name, contentType: strings.ToLower(ct), data: data,
		contentID: strings.Trim(strings.TrimSpace(h.Get("Content-Id")), "<>")}, true, nil
}
