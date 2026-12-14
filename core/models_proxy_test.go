package core

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/core/internal/testllm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// A model service reachable only through the user's proxy (#1021: a provider
// that answers HTTP 451 to a direct request from the user's region) is
// listed and run through it, as mail is.
func TestModelRequestsUseProxy(t *testing.T) {
	keyring.MockInit()
	llm := testllm.Start(t, "openai")
	llm.SetModels("m")
	cert, pool := hostCert(t, "llm.test") // resolvable only by the proxy
	srv := httptest.NewUnstartedServer(llm.Mux)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	conn.TLSRoots = pool
	t.Cleanup(func() { conn.TLSRoots = nil })
	_, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "https://"))
	require.NoError(t, err)
	proxyURL, asked := tcpConnectProxy(t, port)
	s, err := New(context.Background(), Options{DataDir: t.TempDir(), SystemProxy: func(*url.URL) *url.URL { return proxyURL }})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	host := net.JoinHostPort("llm.test", port)
	in := ModelServiceInput{Name: "x", Kind: "openai", BaseURL: "https://" + host, KeyAction: KeyReplace, APIKey: "k-123456", Models: []string{"m"}}

	c, err := s.CheckModelService(t.Context(), 0, in)
	require.NoError(t, err, "the model list goes through the proxy")
	assert.Equal(t, []string{"m"}, c.Models)

	st, err := s.TestCapability(t.Context(), 0, in, CapGen)
	require.NoError(t, err, "a run goes through the proxy")
	assert.Equal(t, "ok", st.State)
	assert.Contains(t, asked(), host)
}

// hostCert is a self-signed certificate for host, and a pool that trusts it.
func hostCert(t *testing.T, host string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}
