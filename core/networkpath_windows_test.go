package core_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
)

// The mcp role's image never comes from a path that names a host: Windows
// would connect to it. A file on a drive is read as ever.
func TestMCPRefusesNetworkPath(t *testing.T) {
	e := coretest.New(t, coretest.WithoutAutoSync())
	ctx := core.WithExternalSource(t.Context(), core.AuditMCP)
	acc := e.AddAccount(t, "alice@example.com")
	d, err := e.Svc.NewDraft(ctx, acc.ID, "new", 0)
	require.NoError(t, err)
	for _, p := range []string{`\\127.0.0.1\share\a.png`, `//127.0.0.1/share/a.png`, `\\?\UNC\127.0.0.1\share\a.png`, `\\.\UNC\127.0.0.1\share\a.png`, `\??\UNC\127.0.0.1\share\a.png`} {
		_, _, err := e.Svc.AddAttachmentAt(ctx, d.ID, d.Revision, p, true)
		assert.ErrorIs(t, err, core.ErrNetworkPath, p)
	}
	_, _, err = e.Svc.AddAttachmentAt(ctx, d.ID, d.Revision, filepath.Join(t.TempDir(), "missing.png"), true)
	require.Error(t, err)
	assert.NotErrorIs(t, err, core.ErrNetworkPath)
}
