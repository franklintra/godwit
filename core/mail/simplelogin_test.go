package mail

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSimpleLoginForward(t *testing.T) {
	raw := "From: \"Shop Service - do-not-reply at shop.example\" <do-not-reply_at_shop_example_abcdwxyz@simplelogin.co>\r\n" +
		"Reply-To: \"Shop Service - do-not-reply at shop.example\" <do-not-reply_at_shop_example_abcdwxyz@simplelogin.co>\r\n" +
		"To: shop.cat123@simplelogin.com\r\n" +
		"Subject: Your report\r\n" +
		"X-SimpleLogin-Type: Forward\r\n" +
		"X-SimpleLogin-EmailLog-ID: 123\r\n" +
		"X-SimpleLogin-Envelope-To: Shop.Cat123@simplelogin.com\r\n" +
		"Content-Type: text/plain\r\n\r\nhi\r\n"
	p, err := Parse([]byte(raw))
	require.NoError(t, err)
	assert.Equal(t, "shop.cat123@simplelogin.com", p.SimpleLoginAlias)
	assert.Empty(t, p.SimpleLoginOriginalFrom)
	name, addr := SimpleLoginSender(p.From, p.SimpleLoginOriginalFrom)
	assert.Equal(t, "Shop Service", name)
	assert.Empty(t, addr, "an address in the display name is the sender's claim")

	// A reply SimpleLogin relayed is not forwarded mail.
	p, err = Parse([]byte("From: a@b.example\r\nX-SimpleLogin-Type: Reply\r\nX-SimpleLogin-Envelope-To: x@sl.example\r\n\r\nhi\r\n"))
	require.NoError(t, err)
	assert.Empty(t, p.SimpleLoginAlias)
}

func TestSimpleLoginSender(t *testing.T) {
	for _, c := range []struct{ from, orig, name, addr string }{
		{`"John Wick - john at wick.example" <ra1@sl.example>`, "", "John Wick", ""},
		{`"John Wick - john(a)wick.example" <ra1@sl.example>`, "", "John Wick", ""},
		{`"PayPal - service at paypal.com" <ra1@sl.example>`, "", "PayPal", ""}, // "name only": the sender's own text, no address taken
		{`"john at wick.example" <ra1@sl.example>`, "", "john at wick.example", ""},
		{`"John Wick" <ra1@sl.example>`, "", "John Wick", ""},
		{`ra1@sl.example`, "", "", ""},
		{`"A - B - c at d.example" <ra1@sl.example>`, "", "A - B", ""},
		{`"Meet at noon - x" <ra1@sl.example>`, "", "Meet at noon - x", ""},
		{`"John Wick - john at wick.example" <ra1@sl.example>`, "Jonathan <jw@wick.example>", "Jonathan", "jw@wick.example"},
	} {
		name, addr := SimpleLoginSender(c.from, c.orig)
		assert.Equal(t, c.name, name, c.from)
		assert.Equal(t, c.addr, addr, c.from)
	}
}
