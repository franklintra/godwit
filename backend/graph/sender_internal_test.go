package graph

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const graphRaw = "From: a@outlook.com\r\nTo: \"B\" <b@x.com>\r\nCc: C@x.com\r\nSubject: hi\r\n\r\nbody\r\n"

func graphServer(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	testURL = srv.URL + "/v1.0/me/sendMail"
	old := conn.SystemProxy
	conn.SystemProxy = func(*url.URL) *url.URL { return nil }
	t.Cleanup(func() { conn.SystemProxy = old })
}

var testURL string

// sendGraph sends with the token tok to the test server.
func sendGraph(tok string, rcpts []string, raw []byte) error {
	return New(testURL, func(context.Context) (backend.Credentials, error) {
		return backend.Credentials{Token: tok}, nil
	}).Send(context.Background(), "a@outlook.com", rcpts, raw)
}

func TestSendGraphPostsMIMEWithBcc(t *testing.T) {
	var got string
	graphServer(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		assert.Equal(t, "text/plain", r.Header.Get("Content-Type"))
		b, _ := io.ReadAll(r.Body)
		d, err := base64.StdEncoding.DecodeString(string(b))
		assert.NoError(t, err)
		got = string(d)
		w.WriteHeader(http.StatusAccepted)
	})
	require.NoError(t, sendGraph("tok", []string{"b@x.com", "c@x.com", "secret@z.com"}, []byte(graphRaw)))
	assert.Equal(t, "Bcc: <secret@z.com>\r\n"+graphRaw, got)
}

func TestSendGraphWithoutBccIsUnchanged(t *testing.T) {
	assert.Equal(t, graphRaw, string(withBcc([]byte(graphRaw), []string{"B@X.com", "c@x.com"})))
}

func TestSendGraphErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		check  func(t *testing.T, err error)
	}{
		{401, func(t *testing.T, err error) { assert.ErrorIs(t, err, backend.ErrAuthFailed) }},
		{403, func(t *testing.T, err error) { assert.ErrorIs(t, err, backend.ErrAuthFailed) }},
		{504, func(t *testing.T, err error) { assert.ErrorIs(t, err, backend.ErrUncertain) }},
		{500, func(t *testing.T, err error) { assert.ErrorIs(t, err, backend.ErrUncertain) }},
		{502, func(t *testing.T, err error) { assert.ErrorIs(t, err, backend.ErrUncertain) }},
		{503, func(t *testing.T, err error) { // retried later
			assert.False(t, errors.Is(err, backend.ErrUncertain) || errors.As(err, new(*backend.RejectedError)))
		}},
		{400, func(t *testing.T, err error) {
			var rej *backend.RejectedError
			require.ErrorAs(t, err, &rej)
			assert.GreaterOrEqual(t, rej.Code, 500) // fails for good
			assert.Contains(t, rej.Message, "ErrorInvalidRecipients")
		}},
	} {
		graphServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			io.WriteString(w, `{"error":{"code":"ErrorInvalidRecipients","message":"bad"}}`)
		})
		err := sendGraph("tok", []string{"b@x.com"}, []byte(graphRaw))
		require.Error(t, err, tc.status)
		tc.check(t, err)
	}
}

// A From the mailbox may not send as fails that message alone, not the sign-in (#958).
func TestSendGraphSendAsDenied(t *testing.T) {
	graphServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"error":{"code":"ErrorSendAsDenied","message":"no send-as"}}`)
	})
	err := sendGraph("tok", []string{"b@x.com"}, []byte(graphRaw))
	assert.NotErrorIs(t, err, backend.ErrAuthFailed)
	var rej *backend.RejectedError
	require.ErrorAs(t, err, &rej)
	assert.Equal(t, 550, rej.Code)
}

func TestSendGraphTooLarge(t *testing.T) {
	graphServer(t, func(w http.ResponseWriter, r *http.Request) { t.Error("sent") })
	raw := graphRaw + strings.Repeat("x", 3<<20+1)
	var rej *backend.RejectedError
	require.ErrorAs(t, sendGraph("tok", []string{"b@x.com"}, []byte(raw)), &rej)
	assert.Equal(t, 552, rej.Code)
}

func TestSendGraphLostAnswerIsUncertain(t *testing.T) {
	graphServer(t, func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		c, _, _ := http.NewResponseController(w).Hijack()
		c.Close()
	})
	assert.ErrorIs(t, sendGraph("tok", []string{"b@x.com"}, []byte(graphRaw)), backend.ErrUncertain)
}

func TestSendGraphStalledAnswerIsUncertain(t *testing.T) {
	release := make(chan struct{})
	graphServer(t, func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		<-release
	})
	t.Cleanup(func() { close(release) })
	old := graphClient.Transport.(*http.Transport).ResponseHeaderTimeout
	graphClient.Transport.(*http.Transport).ResponseHeaderTimeout = 100 * time.Millisecond
	t.Cleanup(func() { graphClient.Transport.(*http.Transport).ResponseHeaderTimeout = old })
	assert.ErrorIs(t, sendGraph("tok", []string{"b@x.com"}, []byte(graphRaw)), backend.ErrUncertain)
}

func TestWithBccQuotesLocalPart(t *testing.T) {
	out := withBcc([]byte(graphRaw), []string{"b@x.com", "last,first@example.com", "x@y.com"})
	m, err := mail.ReadMessage(bytes.NewReader(out))
	require.NoError(t, err)
	list, err := m.Header.AddressList("Bcc")
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "last,first@example.com", list[0].Address)
	assert.Equal(t, "x@y.com", list[1].Address)
}

func TestWithBccFoldsLongLists(t *testing.T) {
	var rcpts []string
	for i := range 50 {
		rcpts = append(rcpts, fmt.Sprintf("person%02d@example.com", i))
	}
	out := withBcc([]byte(graphRaw), rcpts)
	for _, l := range strings.Split(string(out), "\r\n") {
		assert.LessOrEqual(t, len(l), 78)
	}
	m, err := mail.ReadMessage(bytes.NewReader(out))
	require.NoError(t, err)
	list, err := m.Header.AddressList("Bcc")
	require.NoError(t, err)
	assert.Len(t, list, 50)
}
