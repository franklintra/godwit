package mailsync

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A list's mail through the user's address is the Reply-To's, for subject
// threading and for the security check of mail filed in Sent (ADR 0055).
func TestListMail(t *testing.T) {
	self := []string{"me@example.com", "contact@belcova.fr"}
	assert.True(t, listMail(self, "'Marie' via Contact <contact@belcova.fr>", "Marie <marie@client.example>"))
	assert.False(t, listMail(self, "Belcova <contact@belcova.fr>", ""), "the user's own")
	assert.False(t, listMail(self, "Belcova <contact@belcova.fr>", "me@example.com"), "the user's own, answered at another of theirs")
	assert.False(t, listMail(self, "Bob <bob@example.com>", "marie@client.example"), "someone else's")

	got := participants(self, "Marie <marie@client.example>", []string{"'Marie' via Contact <contact@belcova.fr>", "contact@belcova.fr"})
	assert.Equal(t, map[string]bool{"marie@client.example": true}, got)
}
