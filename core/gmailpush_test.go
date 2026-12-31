package core

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/godwit-email/godwit/core/internal/testmail"
)

// A signal of the account's subscription syncs the inbox at once, on a server
// whose IDLE says nothing; the signal is acknowledged.
func TestGmailPushSyncsInbox(t *testing.T) {
	setFor(t, &gmailPushSpacing, 10*time.Millisecond)
	setFor(t, &gmailPushRetryMin, 10*time.Millisecond)
	const sub = "projects/p/subscriptions/s"
	signals := make(chan struct{}, 1)
	var acked, refused atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"tok","token_type":"Bearer","expires_in":3600}`))
		case r.Header.Get("Authorization") != "Bearer tok":
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/v1/"+sub+":pull":
			if refused.Add(1) == 1 { // a failure is tried again
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			select {
			case <-signals:
				_, _ = w.Write([]byte(`{"receivedMessages":[{"ackId":"a1","message":{"data":"x"}}]}`))
			case <-r.Context().Done():
			case <-time.After(50 * time.Millisecond):
				_, _ = w.Write([]byte(`{}`))
			}
		case r.URL.Path == "/v1/"+sub+":acknowledge":
			acked.Add(1)
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	setFor(t, &pubsubURL, srv.URL+"/v1/")
	setFor(t, &pubsubTokenURL, srv.URL+"/token")

	keyring.MockInit()
	useTestClock(t)
	dir := t.TempDir()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	conf := map[string]any{"subscriptions": map[string]string{"alice@example.com": sub}, "credentials": map[string]string{
		"client_email": "push@example.com", "private_key": string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))}}
	raw, err := json.Marshal(conf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, gmailPushFile), raw, 0o600))

	s, err := New(bg, Options{DataDir: dir, AutoSync: true, ImageClient: loopbackImageClient()})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	smtpAddr, _ := testmail.StartSMTP(t)
	im := testmail.StartIMAP(t, testmail.WithSilentIdle())
	acc, err := s.AddAccount(bg, internalInput(t, im.Addr, smtpAddr, "alice@example.com", true))
	require.NoError(t, err)
	e := &syncEnv{s: s, im: im, acc: acc, dir: dir}
	has := func(id string) bool { return e.count(t, "SELECT count(*) FROM messages WHERE message_id = ?", id) == 1 }

	e.put(t, "INBOX", msg("first@x"))
	require.Eventually(t, func() bool {
		select {
		case signals <- struct{}{}:
		default:
		}
		return has("first@x")
	}, 5*time.Second, 20*time.Millisecond)
	assert.Positive(t, acked.Load())
	time.Sleep(300 * time.Millisecond) // the signals sent above are spent
	for len(signals) > 0 {
		<-signals
	}
	time.Sleep(300 * time.Millisecond)
	e.put(t, "INBOX", msg("quiet@x"))
	time.Sleep(300 * time.Millisecond)
	require.False(t, has("quiet@x"), "without a signal the mail waits")
	signals <- struct{}{}
	require.Eventually(t, func() bool { return has("quiet@x") }, 5*time.Second, 20*time.Millisecond)
}

func TestGmailPushConfig(t *testing.T) {
	s := &Service{dataDir: t.TempDir()}
	write := func(raw string) {
		require.NoError(t, os.WriteFile(filepath.Join(s.dataDir, gmailPushFile), []byte(raw), 0o600))
	}
	get := func(email string) (string, error) {
		sub, _, err := s.gmailPushSubscription(bg, email, &http.Transport{})
		return sub, err
	}
	sub, err := get("a@x")
	require.NoError(t, err, "no file: off")
	assert.Empty(t, sub)
	write(`{"subscriptions":{"a@x":"projects/p/subscriptions/s"}}`)
	sub, err = get("A@x")
	require.NoError(t, err)
	assert.Equal(t, "projects/p/subscriptions/s", sub)
	sub, err = get("b@x")
	require.NoError(t, err)
	assert.Empty(t, sub)
	write(`{"subscriptions":{"a@x":"projects/p/../../evil"}}`)
	_, err = get("a@x")
	require.Error(t, err)
	write(`{"credentials":{"private_key":"SECRET`)
	_, err = get("a@x")
	require.Error(t, err)
	assert.False(t, strings.Contains(err.Error(), "SECRET"))
}
