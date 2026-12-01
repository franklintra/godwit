package core

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelCatalogFetch(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, `{"acme": {"api": "https://llm.acme.test/v1", "models": {"big": {"name": "Big One", "limit": {"context": 100000}}}}}`)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	s, err := New(t.Context(), Options{DataDir: dir, ModelsDev: srv.URL})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return s.historyBudget("https://llm.acme.test/v1", "big") == 80000 },
		5*time.Second, 10*time.Millisecond, "fetched at start: 80% of the window")
	assert.Equal(t, defaultHistoryBudget, s.historyBudget("https://llm.acme.test/v1", "small"), "an unlisted model")
	assert.Equal(t, map[string]string{"big": "Big One"}, s.catalogNames(ModelService{BaseURL: "https://llm.acme.test/v1", Models: []string{"big", "small"}}))
	require.NoError(t, s.Close())
	assert.FileExists(t, filepath.Join(dir, catalogFile))
	assert.EqualValues(t, 1, hits.Load(), "an unlisted model fetches no sooner than catalogMissing")

	s, err = New(t.Context(), Options{DataDir: dir, ModelsDev: srv.URL})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	assert.Equal(t, 80000, s.historyBudget("https://llm.acme.test/v1", "big"), "the cache, at once")
	assert.EqualValues(t, 1, hits.Load(), "a fresh cache is not fetched again")
}

// The catalog is fetched through the user's proxy, as mail is: models.test
// resolves nowhere, only the proxy reaches it.
func TestModelCatalogFetchUsesProxy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"acme": {"api": "https://llm.acme.test/v1", "models": {"big": {"name": "Big One", "limit": {"context": 100000}}}}}`)
	}))
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	require.NoError(t, err)
	proxyURL, asked := tcpConnectProxy(t, port)
	s, err := New(t.Context(), Options{DataDir: t.TempDir(), ModelsDev: "http://" + net.JoinHostPort("models.test", port),
		SystemProxy: func(*url.URL) *url.URL { return proxyURL }})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	require.Eventually(t, func() bool { return s.historyBudget("https://llm.acme.test/v1", "big") == 80000 },
		5*time.Second, 10*time.Millisecond, "fetched through the proxy")
	assert.Contains(t, asked(), net.JoinHostPort("models.test", port))
}
