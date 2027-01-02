package main

import (
	"bytes"
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/internal/syncserver"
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
	store, err := syncserver.Open(t.Context(), dir, 1<<20)
	require.NoError(t, err)
	join := httptest.NewRequest("POST", "/v1/join", strings.NewReader(`{"code":"`+strings.TrimSpace(strings.TrimPrefix(out, "gs1."))+`","name":"x","kind":"mac","keys":{"shared":"a","private":"b"}}`))
	join.Header.Set("Authorization", "Bearer "+strings.Repeat("t", 52))
	res := httptest.NewRecorder()
	syncserver.NewServer(t.Context(), store).ServeHTTP(res, join)
	require.Equal(t, 200, res.Code, res.Body)
	require.NoError(t, store.Close())
	code, out, errs := call("enrol")
	require.Equal(t, 1, code)
	require.Empty(t, out)
	require.Contains(t, errs, "one of them")
	code, out, _ = call("devices")
	require.Zero(t, code)
	require.Regexp(t, `^[a-z0-9]{26}  mac  joined \d{4}-\d\d-\d\d \d\d:\d\d  seen \d{4}-\d\d-\d\d \d\d:\d\d\n$`, out)
	code, _, _ = call("reset", "--yes")
	require.Zero(t, code)
	code, _, _ = call("enrol")
	require.Zero(t, code)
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
