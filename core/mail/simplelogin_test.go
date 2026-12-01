package mail

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSimpleLoginForward(t *testing.T) {
	raw := "From: \"North Data Premium Service - do-not-reply at northdata.de\" <do-not-reply_at_northdata_de_qmxtlojb@simplelogin.co>\r\n" +
		"Reply-To: \"North Data Premium Service - do-not-reply at northdata.de\" <do-not-reply_at_northdata_de_qmxtlojb@simplelogin.co>\r\n" +
		"To: northdata.shortcake881@simplelogin.com\r\n" +
		"Subject: Your report\r\n" +
		"X-SimpleLogin-Type: Forward\r\n" +
		"X-SimpleLogin-EmailLog-ID: 123\r\n" +
		"X-SimpleLogin-Envelope-To: Northdata.Shortcake881@simplelogin.com\r\n" +
		"Content-Type: text/plain\r\n\r\nhi\r\n"
	p, err := Parse([]byte(raw))
	require.NoError(t, err)
	assert.Equal(t, "northdata.shortcake881@simplelogin.com", p.SimpleLoginAlias)
	assert.Empty(t, p.SimpleLoginOriginalFrom)
	name, addr := SimpleLoginSender(p.From, p.SimpleLoginOriginalFrom)
	assert.Equal(t, "North Data Premium Service", name)
	assert.Equal(t, "do-not-reply@northdata.de", addr)

	// A reply SimpleLogin relayed is not forwarded mail.
	p, err = Parse([]byte("From: a@b.example\r\nX-SimpleLogin-Type: Reply\r\nX-SimpleLogin-Envelope-To: x@sl.example\r\n\r\nhi\r\n"))
	require.NoError(t, err)
	assert.Empty(t, p.SimpleLoginAlias)
}

func TestSimpleLoginSender(t *testing.T) {
	for _, c := range []struct{ from, orig, name, addr string }{
		{`"John Wick - john at wick.com" <ra1@sl.example>`, "", "John Wick", "john@wick.com"},
		{`"John Wick - john(a)wick.com" <ra1@sl.example>`, "", "John Wick", "john@wick.com"},
		{`"john at wick.com" <ra1@sl.example>`, "", "", "john@wick.com"},
		{`"John Wick" <ra1@sl.example>`, "", "John Wick", ""},
		{`ra1@sl.example`, "", "", ""},
		{`"A - B - c at d.example" <ra1@sl.example>`, "", "A - B", "c@d.example"},
		{`"Meet at noon - x" <ra1@sl.example>`, "", "Meet at noon - x", ""},
		{`"John Wick - john at wick.com" <ra1@sl.example>`, "Jonathan <jw@wick.com>", "Jonathan", "jw@wick.com"},
	} {
		name, addr := SimpleLoginSender(c.from, c.orig)
		assert.Equal(t, c.name, name, c.from)
		assert.Equal(t, c.addr, addr, c.from)
	}
}
