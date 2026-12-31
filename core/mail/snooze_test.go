package mail

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSnoozeRoundTrip(t *testing.T) {
	st := SnoozeState{Version: 1, Kind: SnoozeWait, Token: SnoozeToken(), Seq: 3, Until: 1798700400, Created: 1798600000}
	for i := range MaxSnoozeIDs {
		st.IDs = append(st.IDs, fmt.Sprintf("%040d.é@mail.example.com", i))
	}
	raw, id, err := BuildSnooze("alice@example.com", st, nil, time.Unix(st.Created, 0))
	require.NoError(t, err)
	for line := range strings.SplitSeq(string(raw), "\r\n") {
		assert.LessOrEqual(t, len(line), 100)
	}
	p, err := Parse(raw)
	require.NoError(t, err)
	assert.Equal(t, id, p.MessageID)
	assert.Contains(t, p.Text, "à l'heure choisie")
	got, ok := ParseSnooze(p)
	require.True(t, ok)
	assert.Equal(t, st, got)

	// A server that drops unknown header fields, or rewrites the text's lines.
	bare := regexp.MustCompile(`(?s)`+SnoozeHeader+`: .*?\r\n(\S)`).ReplaceAll(raw, []byte("$1"))
	require.NotContains(t, string(bare), SnoozeHeader)
	p, err = Parse(bare)
	require.NoError(t, err)
	p.Text = strings.ReplaceAll(p.Text, "\n", " \n ")
	got, ok = ParseSnooze(p)
	require.True(t, ok)
	assert.Equal(t, st, got)
}

func TestSnoozeOnlyGodwits(t *testing.T) {
	for _, raw := range []string{
		"Message-ID: <a@b>\r\nSubject: x\r\n\r\n" + snoozeBegin + "\r\neyJ2IjoxLCJ0b2tlbiI6IngifQ==\r\n" + snoozeEnd,
		"Message-ID: <a@b>\r\n" + SnoozeHeader + ": hello\r\n\r\nx",
		"Message-ID: <a@b>\r\n" + SnoozeHeader + ": e30=\r\n\r\nx",
	} {
		p, err := Parse([]byte(raw))
		require.NoError(t, err)
		_, ok := ParseSnooze(p)
		assert.False(t, ok, raw)
	}
}
