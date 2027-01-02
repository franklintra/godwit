package core

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A program that a stranger's mail leads on must not put Godwit's keys in a
// draft; the user's own files, and the user, are free.
func TestProgramAttachesNoOwnFile(t *testing.T) {
	e := newAccountTest(t)
	mac := e.device(t, "mac")
	dr := mac.write("one", "text")
	dir := t.TempDir()
	key, plain, link := filepath.Join(dir, "key"), filepath.Join(dir, "plain.txt"), filepath.Join(dir, "link")
	for _, p := range []string{key, plain} {
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
	}
	require.NoError(t, os.Symlink(key, link))
	t.Setenv("GODWIT_KEYRING_KEY_FILE", key)
	token := filepath.Join(mac.s.opts.DataDir, "api-token")
	require.NoError(t, os.WriteFile(token, []byte("x"), 0o600))
	// Another name of the same file: what counts is what was opened, since a
	// link can change between the look at its path and that.
	other, swapped := filepath.Join(dir, "other"), filepath.Join(dir, "swapped")
	require.NoError(t, os.Link(token, other))
	require.NoError(t, os.Link(key, swapped))
	program := WithExternalSource(bg, AuditMCP)
	for _, p := range []string{key, link, token, other, swapped} {
		_, err := mac.s.AddAttachment(program, dr.ID, p, false)
		assert.ErrorIs(t, err, ErrOwnFile, p)
	}
	_, err := mac.s.AddAttachment(program, dr.ID, plain, false)
	require.NoError(t, err)
	_, err = mac.s.AddAttachment(bg, dr.ID, token, false)
	require.NoError(t, err)
}
