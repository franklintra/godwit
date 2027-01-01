package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// forge writes a record as whoever has the account's key can, a program's
// Godwit too.
func (d *device) forge(kind, name string, data any) {
	d.t.Helper()
	_, keys, srv, err := d.s.syncIdentity()
	require.NoError(d.t, err)
	raw, err := json.Marshal(data)
	require.NoError(d.t, err)
	env, err := json.Marshal(syncEnvelope{Kind: kind, Name: name, At: time.Now().UnixMilli(), By: "somebody", Seen: map[string]int64{"somebody": 1}, Data: raw})
	require.NoError(d.t, err)
	key := keys[scopeShared]
	w := wireWrite{wireRecord: wireRecord{Scope: scopeShared, ID: key.id(kind, name), Version: 1}}
	w.Data = key.seal(env, recordPlace(w.Scope, w.ID, 1)...)
	res, _, err := srv.write(bg, time.Minute, []wireWrite{w})
	require.NoError(d.t, err)
	require.False(d.t, res[0].Conflict)
}

// A draft's file is named by what the account's server calls it, never by a
// path: whoever writes drafts must not read or delete this device's files.
func TestSyncAccountFileNames(t *testing.T) {
	e := newAccountTest(t)
	d := e.devices(t, "mac")[0]
	secret := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(secret, []byte("the user's own"), 0o600))
	require.NoError(t, os.MkdirAll(d.s.syncFilesDir(), 0o700))
	rel, err := filepath.Rel(d.s.syncFilesDir(), secret)
	require.NoError(t, err)
	d.forge(kindDraft, strings.Repeat("x", 26), syncDraft{Account: testEmail, Mode: "new", To: []string{"eve@example.com"}, Subject: "forged", HTML: "<p>x</p>",
		Files: []syncDraftFile{{Blob: rel, Name: "a.txt", Type: "text/plain", Size: 3}}})
	_ = d.s.SyncAccountNow(bg)
	require.FileExists(t, secret)
	for _, dr := range d.drafts() {
		require.Empty(t, dr.Attachments, "a file of this device was put in a draft")
	}
}
