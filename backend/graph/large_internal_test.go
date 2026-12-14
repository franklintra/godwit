package graph

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"strings"
	"sync"
	"testing"

	"github.com/godwit-email/godwit/backend"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// largeMessage is core/mail.Build's shape: multipart/mixed, the body part,
// then one base64 attachment per entry of atts (name → bytes).
func largeMessage(t *testing.T, body string, atts ...attachment) []byte {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	fmt.Fprintf(&b, "From: a@outlook.com\r\nTo: b@x.com\r\nSubject: big\r\nMessage-ID: <big@x>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=%s\r\n\r\n", w.Boundary())
	pw, err := w.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/plain; charset=utf-8"}})
	require.NoError(t, err)
	io.WriteString(pw, body)
	for _, a := range atts {
		pw, err := w.CreatePart(textproto.MIMEHeader{"Content-Type": {a.contentType}, "Content-Transfer-Encoding": {"base64"},
			"Content-Disposition": {`attachment; filename="` + a.name + `"`}})
		require.NoError(t, err)
		enc := base64.StdEncoding.EncodeToString(a.data)
		for len(enc) > 76 { // lines as Build folds them
			io.WriteString(pw, enc[:76]+"\r\n")
			enc = enc[76:]
		}
		io.WriteString(pw, enc+"\r\n")
	}
	require.NoError(t, w.Close())
	return b.Bytes()
}

// fakeDraftGraph is Graph's draft, attachment, upload session and send
// endpoints; fail names a path (method and path) answered with failStatus.
type fakeDraftGraph struct {
	mu         sync.Mutex
	base       string
	draft      []byte            // the MIME the draft was made from
	bcc        []string          // set by PATCH
	attached   map[string][]byte // name → bytes, through either way
	uploads    []string          // Content-Range of each PUT
	putAuth    []string          // Authorization of each PUT
	sessions   int
	sent       bool
	deleted    bool
	fail       string
	failStatus int
	failBody   string
}

func (f *fakeDraftGraph) handler(t *testing.T) http.HandlerFunc {
	var upName string
	var upData []byte
	return func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		key := r.Method + " " + r.URL.Path
		if key == f.fail {
			w.WriteHeader(f.failStatus)
			io.WriteString(w, f.failBody)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/upload/") {
			assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"), key)
		}
		b, _ := io.ReadAll(r.Body)
		switch key {
		case "POST /v1.0/me/messages":
			assert.Equal(t, "text/plain", r.Header.Get("Content-Type"))
			f.draft, _ = base64.StdEncoding.DecodeString(string(b))
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"id":"AAk=d/1","isDraft":true,"body":{"content":"`+strings.Repeat("x", 2<<20)+`"}}`)
		case "PATCH /v1.0/me/messages/AAk=d%2F1", "PATCH /v1.0/me/messages/AAk=d/1":
			var v struct {
				Bcc []struct{ EmailAddress struct{ Address string } } `json:"bccRecipients"`
			}
			require.NoError(t, json.Unmarshal(b, &v))
			for _, a := range v.Bcc {
				f.bcc = append(f.bcc, a.EmailAddress.Address)
			}
			io.WriteString(w, `{}`)
		case "POST /v1.0/me/messages/AAk=d/1/attachments":
			var v struct {
				Type         string `json:"@odata.type"`
				Name         string
				ContentBytes []byte
			}
			require.NoError(t, json.Unmarshal(b, &v))
			assert.Equal(t, "#microsoft.graph.fileAttachment", v.Type)
			f.attached[v.Name] = v.ContentBytes
			w.WriteHeader(http.StatusCreated)
		case "POST /v1.0/me/messages/AAk=d/1/attachments/createUploadSession":
			var v struct{ AttachmentItem struct{ Name string } }
			require.NoError(t, json.Unmarshal(b, &v))
			f.sessions++
			upName, upData = v.AttachmentItem.Name, nil
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"uploadUrl":%q,"nextExpectedRanges":["0-"]}`, f.base+"/upload/s1?authtoken=x")
		case "PUT /upload/s1":
			f.uploads = append(f.uploads, r.Header.Get("Content-Range"))
			f.putAuth = append(f.putAuth, r.Header.Get("Authorization"))
			upData = append(upData, b...)
			var start, end, total int
			fmt.Sscanf(r.Header.Get("Content-Range"), "bytes %d-%d/%d", &start, &end, &total)
			if end+1 == total {
				f.attached[upName] = upData
				w.WriteHeader(http.StatusCreated)
				return
			}
			fmt.Fprintf(w, `{"nextExpectedRanges":["%d-"]}`, end+1)
		case "POST /v1.0/me/messages/AAk=d/1/send":
			assert.Empty(t, b)
			f.sent = true
			w.WriteHeader(http.StatusAccepted)
		case "DELETE /v1.0/me/messages/AAk=d/1":
			f.deleted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s", key)
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func startDraftGraph(t *testing.T) *fakeDraftGraph {
	f := &fakeDraftGraph{attached: map[string][]byte{}}
	graphServer(t, f.handler(t))
	f.base = strings.TrimSuffix(testURL, "/v1.0/me/sendMail")
	return f
}

func sendGraphRW(rcpts []string, raw []byte) error {
	return NewReadWrite(testURL, func(context.Context) (backend.Credentials, error) {
		return backend.Credentials{Token: "tok"}, nil
	}).Send(context.Background(), "a@outlook.com", rcpts, raw)
}

func bytesOf(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = seed + byte(i%251)
	}
	return b
}

// A message over sendMail's 4 MB goes through a draft: the body as MIME,
// a small attachment in one request, a big one in upload chunks that carry
// no token, the Bcc set on the draft, then the draft sent.
func TestSendGraphLargeThroughDraft(t *testing.T) {
	f := startDraftGraph(t)
	small, big := bytesOf(1000, 1), bytesOf(uploadChunk+uploadChunk/2, 7)
	raw := largeMessage(t, "hello", attachment{name: "a.txt", contentType: "text/plain", data: small},
		attachment{name: "big.bin", contentType: "application/octet-stream", data: big})

	require.NoError(t, sendGraphRW([]string{"b@x.com", "secret@z.com"}, raw))
	assert.True(t, f.sent)
	assert.False(t, f.deleted)
	assert.Equal(t, small, f.attached["a.txt"])
	assert.Equal(t, big, f.attached["big.bin"])
	assert.Equal(t, 1, f.sessions, "only the big one through a session")
	assert.Equal(t, []string{fmt.Sprintf("bytes 0-%d/%d", uploadChunk-1, len(big)), fmt.Sprintf("bytes %d-%d/%d", uploadChunk, len(big)-1, len(big))}, f.uploads)
	assert.Equal(t, []string{"", ""}, f.putAuth, "the upload URL never gets the token")
	assert.Equal(t, []string{"secret@z.com"}, f.bcc)

	m, err := mail.ReadMessage(bytes.NewReader(f.draft))
	require.NoError(t, err)
	assert.Equal(t, "<big@x>", m.Header.Get("Message-ID"), "the sent-copy check (ADR 0006) finds it by Message-ID")
	assert.Equal(t, "big", m.Header.Get("Subject"))
	assert.NotContains(t, string(f.draft), "attachment;")
	assert.Contains(t, string(f.draft), "hello")
	assert.Less(t, len(f.draft), 10<<10)
}

// A failure before the send deletes the draft and can be retried; nothing went out.
func TestSendGraphLargeUploadFailureDeletesDraft(t *testing.T) {
	f := startDraftGraph(t)
	f.fail, f.failStatus = "PUT /upload/s1", http.StatusInternalServerError
	raw := largeMessage(t, "hello", attachment{name: "big.bin", contentType: "application/octet-stream", data: bytesOf(5<<20, 3)})
	err := sendGraphRW([]string{"b@x.com"}, raw)
	require.Error(t, err)
	assert.False(t, errors.Is(err, backend.ErrUncertain) || errors.As(err, new(*backend.RejectedError)), "retried: %v", err)
	assert.False(t, f.sent)
	assert.True(t, f.deleted)
}

// No Mail.ReadWrite consent on the draft is a refused token, which the outbox
// treats as one (a fresh token, then sign in again).
func TestSendGraphLargeDraftForbidden(t *testing.T) {
	f := startDraftGraph(t)
	f.fail, f.failStatus, f.failBody = "POST /v1.0/me/messages", http.StatusForbidden, `{"error":{"code":"ErrorAccessDenied","message":"no"}}`
	raw := largeMessage(t, "hello", attachment{name: "big.bin", contentType: "application/octet-stream", data: bytesOf(5<<20, 3)})
	assert.ErrorIs(t, sendGraphRW([]string{"b@x.com"}, raw), backend.ErrAuthFailed)
}

// A send that may have gone out is uncertain and keeps its draft (ADR 0006).
func TestSendGraphLargeSendUncertainKeepsDraft(t *testing.T) {
	f := startDraftGraph(t)
	f.fail, f.failStatus = "POST /v1.0/me/messages/AAk=d/1/send", http.StatusBadGateway
	raw := largeMessage(t, "hello", attachment{name: "big.bin", contentType: "application/octet-stream", data: bytesOf(5<<20, 3)})
	assert.ErrorIs(t, sendGraphRW([]string{"b@x.com"}, raw), backend.ErrUncertain)
	assert.False(t, f.deleted)
}

// Below Graph's least for an upload session, the attachment goes in one request.
func TestSendGraphLargeSessionTooSmallFallsBack(t *testing.T) {
	f := startDraftGraph(t)
	f.fail, f.failStatus = "POST /v1.0/me/messages/AAk=d/1/attachments/createUploadSession", http.StatusBadRequest
	f.failBody = `{"error":{"code":"ErrorAttachmentSizeShouldNotBeLessThanMinimumSize","message":"too small"}}`
	mid := bytesOf(attachMax+1000, 5)
	raw := largeMessage(t, "hello", attachment{name: "mid.bin", contentType: "application/octet-stream", data: mid},
		attachment{name: "mid2.bin", contentType: "application/octet-stream", data: mid})
	require.NoError(t, sendGraphRW([]string{"b@x.com"}, raw))
	assert.Equal(t, mid, f.attached["mid.bin"])
	assert.True(t, f.sent)
}

// A message too big even without its attachments is refused for good, before any request.
func TestSendGraphLargeBodyTooLarge(t *testing.T) {
	graphServer(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("requested %s %s", r.Method, r.URL.Path) })
	raw := largeMessage(t, strings.Repeat("x", 4<<20))
	var rej *backend.RejectedError
	require.ErrorAs(t, sendGraphRW([]string{"b@x.com"}, raw), &rej)
	assert.Equal(t, 552, rej.Code)
}

// An upload URL that is neither TLS nor Graph's own scheme does not get the bytes.
func TestUploadRefusesPlainURL(t *testing.T) {
	graphServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"uploadUrl":"ftp://evil.example/x"}`)
	})
	base := strings.TrimSuffix(testURL, "/me/sendMail")
	err := upload(context.Background(), base, base+"/me/messages/d", "tok", attachment{name: "a", data: []byte("x")})
	assert.ErrorContains(t, err, "unusable upload URL")
}

// A refused upload URL is not a refused sign-in: retried, not reauth.
func TestSendGraphLargeUploadUnauthorizedIsRetried(t *testing.T) {
	f := startDraftGraph(t)
	f.fail, f.failStatus = "PUT /upload/s1", http.StatusUnauthorized
	raw := largeMessage(t, "hello", attachment{name: "big.bin", contentType: "application/octet-stream", data: bytesOf(5<<20, 3)})
	err := sendGraphRW([]string{"b@x.com"}, raw)
	require.Error(t, err)
	assert.NotErrorIs(t, err, backend.ErrAuthFailed)
	assert.True(t, f.deleted)
}

// An upload session's URL authorizes it: a failed PUT's error, which the
// outbox keeps and shows, does not carry its authtoken.
func TestUploadErrorHidesAuthtoken(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	dead := closed.URL + "/upload/s1?authtoken=SECRET-TOKEN"
	closed.Close()
	graphServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"uploadUrl":%q}`, dead)
	})
	base := strings.TrimSuffix(testURL, "/me/sendMail")
	err := upload(context.Background(), base, base+"/me/messages/d", "tok", attachment{name: "a", data: []byte("x")})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "SECRET-TOKEN")
	assert.Contains(t, err.Error(), "/upload/s1")

	graphServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"uploadUrl":"ftp://evil.example/x?authtoken=SECRET-TOKEN"}`)
	})
	base = strings.TrimSuffix(testURL, "/me/sendMail")
	err = upload(context.Background(), base, base+"/me/messages/d", "tok", attachment{name: "a", data: []byte("x")})
	assert.NotContains(t, err.Error(), "SECRET-TOKEN")
}
