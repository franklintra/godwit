package core

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The log file rolls at LogFileMax into one older file, and its tail reads
// across both, oldest first, as the user alone can.
func TestLogFileRollsAndTails(t *testing.T) {
	dir := t.TempDir()
	assert.Empty(t, ReadLogTail(dir, 10))
	l, err := OpenLogFile(dir)
	require.NoError(t, err)
	line := strings.Repeat("x", 1000)
	n := 3*LogFileMax/1000 + 1
	for i := range n {
		_, err := fmt.Fprintf(l, "%d %s\n", i, line)
		require.NoError(t, err)
	}
	require.NoError(t, l.Close())

	cur, err := os.Stat(filepath.Join(LogDir(dir), LogFileName))
	require.NoError(t, err)
	old, err := os.Stat(filepath.Join(LogDir(dir), LogFileName+".1"))
	require.NoError(t, err)
	assert.LessOrEqual(t, cur.Size(), int64(LogFileMax))
	assert.LessOrEqual(t, old.Size(), int64(LogFileMax))
	if runtime.GOOS != "windows" {
		assert.Equal(t, os.FileMode(0o600), cur.Mode().Perm())
	}

	all := strings.Split(ReadLogTail(dir, 1<<20), "\n")
	assert.Greater(t, len(all), LogFileMax/len(line)) // more than the current file holds: the rolled one first
	for i, got := range all {
		require.True(t, strings.HasPrefix(got, fmt.Sprintf("%d ", n-len(all)+i)), "line %d: %.10s", i, got)
	}
	assert.Len(t, strings.Split(ReadLogTail(dir, 7), "\n"), 7)

	l, err = OpenLogFile(dir) // a restart appends
	require.NoError(t, err)
	_, err = fmt.Fprintln(l, "after restart")
	require.NoError(t, err)
	require.NoError(t, l.Close())
	tail := strings.Split(ReadLogTail(dir, 2), "\n")
	assert.Equal(t, []string{fmt.Sprintf("%d %s", n-1, line), "after restart"}, tail)
}
