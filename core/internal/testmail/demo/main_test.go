package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	gomail "github.com/godwit-email/godwit/core/mail"
)

// The demo's invitation is one the app can answer.
func TestMeeting(t *testing.T) {
	now := time.Now()
	for _, m := range mails("alice@demo.example", now) {
		p, err := gomail.Parse(m.bytes(now))
		require.NoError(t, err, m.id)
		if m.calendar == "" {
			continue
		}
		require.Len(t, p.Attachments, 2)
		v, err := gomail.ParseInvite(p.Attachments[0].Data, time.UTC)
		require.NoError(t, err)
		assert.Equal(t, "Point maquette", v.Event.Summary)
		assert.True(t, v.Event.Start.After(now))
		assert.Equal(t, time.Thursday, v.Event.Start.Weekday())
		assert.Equal(t, "alice@demo.example", v.Event.Attendees[1].Email)
		assert.Equal(t, "Atelier des Lilas, 12 rue des Lilas, 75020 Paris", v.Event.Location)
		return
	}
	t.Fatal("no invitation")
}
