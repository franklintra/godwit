package app

import (
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/godwit-email/godwit/core"
)

func TestAgentLinks(t *testing.T) {
	m := core.MessageSummary{ID: 42, ThreadID: 17, Subject: "Hello + 世界", From: "alice@example.com", FromName: "Alice", Date: time.Date(2026, 12, 1, 12, 0, 0, 0, time.FixedZone("offset", 3600))}
	for _, subject := range []string{m.Subject, strings.Repeat("界", 5000), ""} {
		m.Subject = subject
		prompt := agentPrompt(m)
		for _, want := range []string{"Alice <alice@example.com>", "message_id=42, thread_id=17.", "2026-12-01T11:00:00Z", "Read it with the Godwit MCP tools (get_message, get_thread) before answering, then wait for my task."} {
			if !strings.Contains(prompt, want) {
				t.Errorf("prompt missing %q: %q", want, prompt)
			}
		}
		if !utf8.ValidString(prompt) || utf8.RuneCountInString(prompt) > 1000 {
			t.Fatalf("invalid prompt length: %d", utf8.RuneCountInString(prompt))
		}
		if subject == "" {
			if !strings.Contains(prompt, `"(no subject)"`) {
				t.Error("missing subject fallback")
			}
		} else if utf8.RuneCountInString(subject) < 1000 && !strings.Contains(prompt, subject) {
			t.Error("missing subject")
		}
		for prefix, link := range map[string]string{"claude://code/new?q=": claudeLink(m), "codex://new?prompt=": codexLink(m)} {
			encoded, ok := strings.CutPrefix(link, prefix)
			if !ok || strings.Contains(encoded, "+") {
				t.Fatalf("invalid link: %q", link)
			}
			decoded, err := url.QueryUnescape(encoded)
			if err != nil || decoded != prompt {
				t.Fatalf("round trip: %q, %v", decoded, err)
			}
		}
	}
	m.FromName = ""
	if !strings.Contains(agentPrompt(m), "from <alice@example.com>,") {
		t.Error("missing sender fallback")
	}
	m.FromName = strings.Repeat("名", 5000)
	if prompt := agentPrompt(m); utf8.RuneCountInString(prompt) > 1000 || !strings.Contains(prompt, "message_id=42, thread_id=17.") {
		t.Error("long sender lost ids or exceeded cap")
	}
}
