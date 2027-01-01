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

// Everything a sender can write is right, but the mail was delivered, or says
// more than a state does, or what no device of the user's would.
func TestSnoozeOnlyGodwits(t *testing.T) {
	good := SnoozeState{Version: 1, Kind: SnoozeWait, Token: "abc", Seq: 2, Until: 1798700400, Created: 1798600000, IDs: []string{"a@b"}}
	build := func(st SnoozeState) string {
		raw, _, err := BuildSnooze("alice@example.com", st, nil, time.Unix(0, 0))
		require.NoError(t, err)
		return string(raw)
	}
	with := func(change func(*SnoozeState)) string {
		st := good
		change(&st)
		return build(st)
	}
	swap := func(old, new string) string {
		require.Contains(t, build(good), old)
		return strings.Replace(build(good), old, new, 1)
	}
	other := regexp.MustCompile(`(?s)` + snoozeBegin + `.*`).FindString(with(func(st *SnoozeState) { st.Until++ }))
	for name, raw := range map[string]string{
		"received":              "Received: from mx.example.com; Mon, 05 Oct 2026 09:00:00 +0000\r\n" + build(good),
		"returned":              "Return-Path: <eve@example.com>\r\n" + build(good),
		"delivered":             "Delivered-To: alice@example.com\r\n" + build(good),
		"authenticated":         "Authentication-Results: mx.example.com; spf=pass\r\n" + build(good),
		"signed":                "DKIM-Signature: v=1\r\n" + build(good),
		"another Message-ID":    swap("godwit-snooze.abc@", "godwit-snooze.abd@"),
		"no Message-ID of ours": swap("godwit-snooze.abc@", "x.abc@"),
		"another sender":        swap("From: Godwit <alice@example.com>", "From: Eve <eve@example.net>"),
		"another subject":       swap("Subject: ", "Subject: Re: "),
		"more text before":      swap("\r\n\r\nGodwit", "\r\n\r\nYour contract is attached. Godwit"),
		"more text after":       build(good) + "And this.\r\n",
		"another header":        regexp.MustCompile(`(?s)`+snoozeBegin+`.*`).ReplaceAllString(build(good), other),
		"HTML":                  swap("text/plain", "text/html"),
		"no end":                swap(snoozeEnd, ""),
		"a huge seq":            with(func(st *SnoozeState) { st.Seq = 1<<63 - 1 }),
		"a negative seq":        with(func(st *SnoozeState) { st.Seq = -1 }),
		"an absurd time":        with(func(st *SnoozeState) { st.Until = maxSnoozeTime + 1 }),
		"an absurd creation":    with(func(st *SnoozeState) { st.Created = 1 << 62 }),
		"no token":              with(func(st *SnoozeState) { st.Token = "" }),
		"an odd token":          with(func(st *SnoozeState) { st.Token = "a b" }),
		"only a header":         "Message-ID: <a@b>\r\n" + SnoozeHeader + ": e30=\r\n\r\nx",
	} {
		p, err := Parse([]byte(raw))
		require.NoError(t, err, name)
		_, ok := ParseSnooze(p)
		assert.False(t, ok, name)
	}
	p, err := Parse([]byte(build(good)))
	require.NoError(t, err)
	_, ok := ParseSnooze(p)
	assert.True(t, ok)
}
