package mailsync

import (
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/mail"
	"github.com/stretchr/testify/require"
)

// A sync asks for every header field that tells a delivered mail from one of
// Godwit's own (ADR 0076).
func TestDeliveryHeadersAreFetched(t *testing.T) {
	for _, h := range mail.DeliveryHeaders {
		require.Contains(t, headerFields, strings.ToUpper(h))
	}
}
