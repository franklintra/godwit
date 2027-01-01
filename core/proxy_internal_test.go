package core

import (
	"net"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// The proxy password lives in the keychain, never in the settings row;
// saving other settings keeps it, and clearing it deletes the entry.
func TestProxyPasswordInKeychain(t *testing.T) {
	keyring.MockInit()
	ctx := t.Context()
	s, err := New(ctx, Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	defer s.Close()
	row := func() string { return queryStr(t, s, "SELECT value FROM settings WHERE key = 'app'") }
	entry := s.installID + "/proxy"

	st, err := s.GetSettings(ctx)
	require.NoError(t, err)
	st.ProxyUser, st.ProxyPassword = "alice", "pr0xy-pass"
	_, err = s.SetSettings(ctx, st)
	require.NoError(t, err)
	pw, err := keyring.Get(keyringService, entry)
	require.NoError(t, err)
	assert.Equal(t, "pr0xy-pass", pw)
	assert.NotContains(t, row(), "pr0xy-pass")
	assert.Contains(t, row(), "alice")

	st, err = s.GetSettings(ctx)
	require.NoError(t, err)
	assert.Empty(t, st.ProxyPassword, "never read back")
	st.Theme = "dark"
	_, err = s.SetSettings(ctx, st)
	require.NoError(t, err)
	pw, err = keyring.Get(keyringService, entry)
	require.NoError(t, err)
	assert.Equal(t, "pr0xy-pass", pw, "another setting's save keeps the password")

	st.ProxyPasswordSet = false
	_, err = s.SetSettings(ctx, st)
	require.NoError(t, err)
	_, err = keyring.Get(keyringService, entry)
	assert.ErrorIs(t, err, keyring.ErrNotFound)
}

// The user's own mail server on Tailscale is reached directly whatever the
// proxy, from the moment its account is there and after a restart; another
// name under ts.net, which can be public, is not.
func TestProxyLeavesOwnTailnetServersDirect(t *testing.T) {
	keyring.MockInit()
	ctx, dir := t.Context(), t.TempDir()
	open := func() *Service {
		s, err := New(ctx, Options{DataDir: dir})
		require.NoError(t, err)
		return s
	}
	s := open()
	st, err := s.GetSettings(ctx)
	require.NoError(t, err)
	st.ProxyMode, st.ProxyURL = ProxyCustom, "http://127.0.0.1:8888"
	_, err = s.SetSettings(ctx, st)
	require.NoError(t, err)
	direct := func(s *Service, host string) bool {
		return s.Proxy(&url.URL{Scheme: "https", Host: net.JoinHostPort(host, "993")}) == nil
	}
	assert.False(t, direct(s, "vps.tail1234.ts.net"), "no account uses it yet")
	_, err = s.db.Execute(ctx, `INSERT INTO accounts(email, recv_host, send_host) VALUES ('a@example.com', 'VPS.tail1234.ts.net', '100.90.1.2')`)
	require.NoError(t, err)
	s.accountsChanged(0)
	check := func(s *Service) {
		assert.True(t, direct(s, "vps.tail1234.ts.net"))
		assert.True(t, direct(s, "100.90.1.2"))
		assert.False(t, direct(s, "tracker.tail9999.ts.net"))
		assert.False(t, direct(s, "100.90.1.3"))
		assert.False(t, direct(s, "imap.example.com"))
	}
	check(s)
	require.NoError(t, s.Close())
	s = open()
	defer s.Close()
	check(s)
}
