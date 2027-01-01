package main

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCommands(t *testing.T) {
	dir := t.TempDir()
	call := func(args ...string) (int, string, string) {
		var out, errs bytes.Buffer
		code := run(context.Background(), append([]string{"--dir", dir}, args...), &out, &errs)
		return code, out.String(), errs.String()
	}
	code, out, _ := call("enrol")
	require.Zero(t, code)
	require.Regexp(t, `^gs1\.[a-z0-9]{26}\n$`, out)
	code, out, _ = call("devices")
	require.Zero(t, code)
	require.Empty(t, out)
	code, _, _ = call("backup", filepath.Join(t.TempDir(), "copy.db"))
	require.Zero(t, code)
	for _, args := range [][]string{{"remove", "nobody"}, {"reset"}, {"serve", "--listen", "0.0.0.0:0"}} {
		code, _, _ = call(args...)
		require.Equal(t, 1, code, args)
	}
	for _, args := range [][]string{{}, {"nothing"}, {"backup"}, {"enrol", "more"}} {
		code, _, _ = call(args...)
		require.Equal(t, 2, code, args)
	}
}
