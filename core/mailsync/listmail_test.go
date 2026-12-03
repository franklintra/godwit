package mailsync

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A list's mail through the user's address is the Reply-To's, for subject
// threading and for the security check of mail filed in Sent (ADR 0052).
func TestListMail(t *testing.T) {
	self := []string{"me@example.com", "contact@example.org"}
	const list = "Contact <contact.example.org>"
	assert.True(t, listMail(self, "'Marie' via Contact <contact@example.org>", "Marie <marie@client.example>", list))
	assert.False(t, listMail(self, "Acme <contact@example.org>", "", list), "the user's own")
	assert.False(t, listMail(self, "Acme <contact@example.org>", "me@example.com", list), "the user's own, answered at another of theirs")
	assert.False(t, listMail(self, "Bob <bob@example.com>", "marie@client.example", list), "someone else's")
	assert.False(t, listMail(self, "Acme <contact@example.org>", "support@helpdesk.example", ""), "the user's own, with a Reply-To of their choosing: no list")

	got := participants(self, "Marie <marie@client.example>", list, []string{"'Marie' via Contact <contact@example.org>", "contact@example.org"})
	assert.Equal(t, map[string]bool{"marie@client.example": true}, got)
}
