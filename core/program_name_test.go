package core

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDraftProgram(t *testing.T) {
	e := newSendEnv(t, false)
	as := func(name string) context.Context {
		return WithProgramName(WithExternalSource(bg, AuditMCP), name)
	}
	d, err := e.s.NewDraft(as(" Claude\u202e\nCode\x07 "), e.acc.ID, "new", 0)
	require.NoError(t, err)
	require.Equal(t, "Claude Code", d.Program, "cleaned")
	require.True(t, d.FromProgram)
	d.Program, d.Subject = "Someone else", "x"
	d, err = e.s.SaveDraft(as("Hermes"), d)
	require.NoError(t, err)
	d, err = e.s.GetDraft(bg, d.ID)
	require.NoError(t, err)
	require.Equal(t, "Claude Code", d.Program, "the first that wrote it")

	mine, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	require.Empty(t, mine.Program)
	_, err = e.s.SaveDraft(WithProgramName(bg, "Eve"), mine)
	require.NoError(t, err)
	mine, err = e.s.GetDraft(bg, mine.ID)
	require.NoError(t, err)
	require.Empty(t, mine.Program, "the interface is no program")
	_, err = e.s.SaveDraft(as("Hermes"), mine)
	require.NoError(t, err)
	mine, err = e.s.GetDraft(bg, mine.ID)
	require.NoError(t, err)
	require.Equal(t, "Hermes", mine.Program)
	_, err = e.s.NewDraft(as(""), e.acc.ID, "new", 0)
	require.NoError(t, err)

	counts, err := e.s.ProgramDraftCounts(bg)
	require.NoError(t, err)
	require.Equal(t, []ProgramDrafts{{"", 1}, {"Claude Code", 1}, {"Hermes", 1}}, counts)
	require.Len(t, []rune(cleanProgram(strings.Repeat("é", 90))), maxProgram)

	e.s.opts.Program = "Hermes"
	d, err = e.s.NewDraft(as("some-client"), e.acc.ID, "new", 0)
	require.NoError(t, err)
	require.Equal(t, "Hermes", d.Program, "what this Godwit is told at its start")
}
