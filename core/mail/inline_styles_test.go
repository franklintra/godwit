package mail_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/assert"
)

var styleElement = regexp.MustCompile(`(?s)<style.*?</style>`)

// compact is html without its <style> sheets and spaces: what is left is the
// elements, with their style attributes.
func compact(html string) string {
	return strings.Join(strings.Fields(styleElement.ReplaceAllString(html, "")), "")
}

func TestInlineStyles(t *testing.T) {
	const doc = `<html><head><style>
		p{margin:0}
		.heading{font-size:28px;color:#123456}
		#total{font-weight:bold}
		table.receipt td{padding:4px}
		div > span{color:red}
		a:hover{color:blue}
		@media (max-width:600px){.heading{font-size:10px}}
	</style></head><body>
		<table class="receipt"><tr><td><p class="heading" id="x">Hi</p></td></tr></table>
		<p id="total" style="color:#000000">Total</p>
		<div><span>child</span></div><div><b><span>deep</span></b></div>
	</body></html>`
	got := compact(mail.InlineStyles(doc))
	assert.Contains(t, got, `font-size:28px`)
	assert.Contains(t, got, `color:#123456`)
	assert.Contains(t, got, `padding:4px`, "descendant selector")
	assert.Contains(t, got, `font-weight:bold`, "id selector")
	assert.NotContains(t, got, `font-size:10px`, "media rules are not applied")
	assert.NotContains(t, got, `color:blue`, "pseudo-classes are not applied")
	assert.Contains(t, got, `<spanstyle="color:red;">child</span>`, "child combinator matches a direct child")
	assert.Contains(t, got, `<span>deep</span>`, "child combinator skips a grandchild")
}

func TestInlineStylesElementStyleWins(t *testing.T) {
	got := compact(mail.InlineStyles(`<style>p{color:red;margin:0}</style><p style="color:blue">x</p>`))
	assert.Contains(t, got, `style="color:red;margin:0;color:blue"`, "the element's own declaration comes last")
}

func TestInlineStylesSpecificity(t *testing.T) {
	got := compact(mail.InlineStyles(`<style>#a{color:green}.b{color:red}p{color:blue}</style><p id="a" class="b">x</p>`))
	assert.Contains(t, got, `style="color:blue;color:red;color:green;"`, "lowest specificity first")
}

func TestInlineStylesIDOutranksManyClasses(t *testing.T) {
	got := compact(mail.InlineStyles(`<style>#x{color:blue}` + strings.Repeat(`.a`, 11) + `{color:red}</style><p id="x" class="a">x</p>`))
	assert.Contains(t, got, `style="color:red;color:blue;"`)
}

func TestQuoteStylesImportantCascade(t *testing.T) {
	tests := []struct{ name, css, attrs, want string }{
		{"sheet important over id", `p{color:red!important}#x{color:blue}`, `id="x"`, `color:blue;color:red`},
		{"sheet important over inline", `p{color:red!important}`, `style="color:blue"`, `color:blue;color:red`},
		{"inline important over sheet", `p{color:red!important}`, `style="color:blue!important"`, `color:red;color:blue`},
		{"important specificity", `#x{color:blue!important}p{color:red!important}`, `id="x"`, `color:red;color:blue`},
		{"important source order", `p{color:red!important}p{color:blue!important}`, ``, `color:red;color:blue`},
		{"shorthand beats inline longhand", `p{margin:1px!important}`, `style="margin-left:2px"`, `margin-left:2px;margin:1px`},
		{"longhand beats inline shorthand", `p{margin-left:1px!important}`, `style="margin:2px"`, `margin:2px;margin-left:1px`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := mail.QuoteHTMLIn(&mail.Parsed{HTML: `<style>` + tt.css + `</style><p ` + tt.attrs + `>x</p>`}, "en")
			assert.Contains(t, compact(q), tt.want)
			assert.NotContains(t, q, "!important")
		})
	}
}

func TestQuoteHTMLKeepsBodyStyles(t *testing.T) {
	q := mail.QuoteHTMLIn(&mail.Parsed{HTML: `<html><head><style>body{color:red;font-family:Arial}</style></head><body><p>x</p></body></html>`}, "en")
	assert.Contains(t, compact(q), `<divstyle="color:red;font-family:Arial"><p>x</p></div>`)
}

func TestQuoteHTMLKeepsStylesheetFormatting(t *testing.T) {
	q := mail.QuoteHTMLIn(&mail.Parsed{From: "a@example.org", HTML: `<style>.h{font-size:28px;color:#123456}</style><p class="h">Hello</p>`}, "en")
	q = compact(q)
	assert.Contains(t, q, "font-size:28px")
	assert.Contains(t, q, "color:#123456")
	assert.NotContains(t, q, "<style")
}

func TestQuoteHTMLStillDropsUnsafeStyles(t *testing.T) {
	q := mail.QuoteHTMLIn(&mail.Parsed{From: "a@example.org", HTML: `<style>.h{background:url(https://tracker.example/x.png);position:fixed;color:red;behavior:url(x)}</style><p class="h">Hello</p>`}, "en")
	q = compact(q)
	assert.Contains(t, q, "color:red")
	assert.NotContains(t, q, "tracker.example")
	assert.NotContains(t, q, "position")
	assert.NotContains(t, q, "url(")
}

func TestInlineStylesFallsBackOnResourceLimits(t *testing.T) {
	tests := []struct{ name, src string }{
		{"aggregate sheets", strings.Repeat(`<style>/*`+strings.Repeat("x", 20000)+`*/p{color:red}</style>`, 14) + `<p>x</p>`},
		{"selector expansion", `<style>` + strings.Repeat(`p,`, 5000) + `p{color:red}</style><p>x</p>`},
		{"long compound", `<style>` + strings.Repeat(`.a`, 10000) + `{color:red}</style><p class="a">x</p>`},
		{"deep selector", `<style>` + strings.Repeat(`div `, 100) + `p{color:red}</style><p>x</p>`},
		{"many nodes", `<style>p{color:red}</style>` + strings.Repeat(`<p>x</p>`, 30000)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.True(t, tt.src == mail.InlineStyles(tt.src), "expected unchanged source on budget exhaustion")
		})
	}
}

// A sheet of long descendant selectors over a deep document is bounded: the
// quote is not styled, and not slow.
func TestInlineStylesHostileSheetIsBounded(t *testing.T) {
	var css strings.Builder
	for range 3000 {
		css.WriteString("div div div div .c td{color:red}\n")
	}
	src := "<style>" + css.String() + "</style>" + strings.Repeat("<div>", 400) +
		strings.Repeat(`<table><tr><td class="cx">a</td></tr></table>`, 2000) + strings.Repeat("</div>", 400)
	start := time.Now()
	got := mail.InlineStyles(src)
	assert.Less(t, time.Since(start), 10*time.Second)
	assert.Equal(t, src, got, "given up on: returned as is")
}
