package mail

import (
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"
)

func TestInlineStylesLimitBoundaries(t *testing.T) {
	for _, tc := range []struct{ name, below, above string }{
		{"classes", strings.Repeat(".a", maxInlineClasses), strings.Repeat(".a", maxInlineClasses+1)},
		{"depth", strings.Repeat("div ", maxInlineSelectorDepth-1) + "p", strings.Repeat("div ", maxInlineSelectorDepth) + "p"},
		{"selector count", strings.TrimSuffix(strings.Repeat("p,", maxInlineSelectors), ","), strings.TrimSuffix(strings.Repeat("p,", maxInlineSelectors+1), ",")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Repeat("<div>", maxInlineSelectorDepth) + `<p class="a">x</p>` + strings.Repeat("</div>", maxInlineSelectorDepth)
			below := "<style>" + tc.below + "{color:red}</style>" + body
			above := "<style>" + tc.above + "{color:red}</style>" + body
			require.NotEqual(t, below, InlineStyles(below), "near miss must inline, not always fall back")
			require.Equal(t, above, InlineStyles(above), "over limit returns original")
		})
	}
	t.Run("input bytes", func(t *testing.T) {
		prefix := "<style>p{color:red}</style><p>x</p>"
		below := prefix + strings.Repeat(" ", maxInlineInputBytes-len(prefix))
		require.NotEqual(t, below, InlineStyles(below))
		require.Equal(t, below+" ", InlineStyles(below+" "))
	})
	t.Run("aggregate css bytes", func(t *testing.T) {
		css := "p{color:red}/*" + strings.Repeat("x", maxCSSBytes-len("p{color:red}/**/")) + "*/"
		below := "<style>" + css + "</style><p>x</p>"
		above := "<style>" + css + " </style><p>x</p>"
		require.NotEqual(t, below, InlineStyles(below))
		require.Equal(t, above, InlineStyles(above))
	})
}

func TestInlineStylesMatcherStopsWhenExhausted(t *testing.T) {
	sel, ok := parseSelector("div p")
	require.True(t, ok)
	root := &html.Node{Type: html.ElementNode, Data: "section"}
	leaf := root
	for range 100000 {
		next := &html.Node{Type: html.ElementNode, Data: "section"}
		leaf.AppendChild(next)
		leaf = next
	}
	leaf.Data = "p"
	steps := maxInlineSteps - 1
	require.False(t, sel.matches(leaf, &steps))
	require.LessOrEqual(t, steps, maxInlineSteps+2, "must stop ancestor scan immediately")
}

func TestInlineStylesChargesAttributeScanWork(t *testing.T) {
	c := compound{id: "x"}
	n := &html.Node{Type: html.ElementNode, Data: "p"}
	for range 100 {
		n.Attr = append(n.Attr, html.Attribute{Key: "unused", Val: "x"})
	}
	n.Attr = append(n.Attr, html.Attribute{Key: "id", Val: "x"})
	steps := maxInlineSteps - 10
	require.False(t, c.matches(n, &steps))
	require.Greater(t, steps, maxInlineSteps)
}

func TestInlineStylesChargesClassMembershipWork(t *testing.T) {
	c := compound{classes: []string{"a", "b"}}
	n := &html.Node{Type: html.ElementNode, Data: "p", Attr: []html.Attribute{{Key: "class", Val: strings.Repeat("a ", 10000)}}}
	steps := maxInlineSteps - 10
	require.False(t, c.matches(n, &steps))
	require.Greater(t, steps, maxInlineSteps)
}

func TestInlineStylesDeclarationAmplificationIsBounded(t *testing.T) {
	src := "<style>" + strings.TrimSuffix(strings.Repeat("p,", 500), ",") + "{font-family:" + strings.Repeat("a", 200000) + "}</style><p>x</p>"
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got := InlineStyles(src)
	runtime.ReadMemStats(&after)
	require.Equal(t, src, got)
	require.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(32<<20), "output limit must be checked before declaration amplification allocation")
}

func TestInlineStylesOutputWriterBound(t *testing.T) {
	var w inlineWriter
	_, err := w.Write([]byte(strings.Repeat("x", maxInlineOutputBytes)))
	require.NoError(t, err)
	_, err = w.Write([]byte("x"))
	require.Error(t, err)
	require.Equal(t, maxInlineOutputBytes, w.b.Len())
}

// When the inliner falls back, a stylesheet can still hide an image the
// projection cannot see: no reference may survive to be copied and shown.
func TestProjectQuoteImagesDropsImagesOnInlinerFallback(t *testing.T) {
	cids := map[string]bool{"secret": true, "shown": true}
	small := `<style>.secret{display:none}</style><div class="secret"><img src="cid:secret"></div><img src="cid:shown">`
	require.Equal(t, []string{"shown"}, CIDs(ProjectQuoteImages(small, cids)), "within limits the cascade hides the image")
	big := small + strings.Repeat("<br>", maxInlineNodes)
	_, ok := inlineStyles(big, true)
	require.False(t, ok, "over the node limit the inliner falls back")
	require.Empty(t, CIDs(ProjectQuoteImages(big, cids)))
}

// A rule whose selector the inliner cannot apply may still hide an image in the
// received mail: the projection fails closed rather than copying it.
func TestProjectQuoteImagesFailsClosedOnUnsupportedHidingSelector(t *testing.T) {
	cids := map[string]bool{"x": true}
	hidden := `<style>img[alt=private]{display:none}</style><img alt="private" src="cid:x">`
	require.Empty(t, CIDs(ProjectQuoteImages(hidden, cids)))
	coloured := `<style>img[alt=private]{color:red}</style><img alt="private" src="cid:x">`
	require.Equal(t, []string{"x"}, CIDs(ProjectQuoteImages(coloured, cids)), "a skipped rule that cannot hide changes nothing")
	media := `<style>@media (max-width:600px){.m{display:none}}</style><img class="m" src="cid:x">`
	require.Equal(t, []string{"x"}, CIDs(ProjectQuoteImages(media, cids)), "a narrow-screen rule does not hide the quote's image")
}
