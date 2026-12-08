package webui

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A compose page tells native, for its own window, whether its body editor
// has the focus; a page with no window tells nothing.
func TestComposeEditingGoesToNative(t *testing.T) {
	type told struct {
		win int
		on  bool
	}
	var got []told
	p := NewComposePage(NewCompose(), PageDeps{
		WinOf:   func(context.Context) (int, bool) { return 3, true },
		Editing: func(win int, on bool) { got = append(got, told{win, on}) },
	})
	require.NoError(t, p.Editing(t.Context(), true))
	require.NoError(t, p.Editing(t.Context(), false))
	assert.Equal(t, []told{{3, true}, {3, false}}, got)

	none := NewComposePage(NewCompose(), PageDeps{WinOf: func(context.Context) (int, bool) { return 0, false }})
	assert.ErrorIs(t, none.Editing(t.Context(), true), ErrNoDraft)
	quiet := NewComposePage(NewCompose(), PageDeps{WinOf: func(context.Context) (int, bool) { return 1, true }})
	assert.NoError(t, quiet.Editing(t.Context(), true)) // no Editing dep: nothing to tell
}
