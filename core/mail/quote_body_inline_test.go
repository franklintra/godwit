package mail_test

import (
	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/assert"
	"testing"
)

func TestQuoteBodyInlineWithoutSupportedStylesheet(t *testing.T) {
	for _, sheet := range []string{"", `<style>@media print { body { color:blue } }</style>`, `<style>a:hover { color:blue }</style>`} {
		q := mail.QuoteHTMLIn(&mail.Parsed{HTML: `<html><head>` + sheet + `</head><body style="color:red;font-family:Arial;background:url(https://tracker.invalid/x)" onload="alert(1)"><p>Hi</p><script>alert(1)</script></body></html>`}, "en")
		assert.Contains(t, q, "color: red")
		assert.Contains(t, q, "font-family: Arial")
		assert.NotContains(t, q, "tracker.invalid")
		assert.NotContains(t, q, "onload")
		assert.NotContains(t, q, "script")
	}
}
