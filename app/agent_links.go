package app

import (
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/godwit-email/godwit/core"
)

// agentPrompt tells the agent which mail to read before taking a task.
func agentPrompt(m core.MessageSummary) string {
	subject := m.Subject
	if subject == "" {
		subject = "(no subject)"
	}
	sender := "<" + m.From + ">"
	if m.FromName != "" {
		sender = m.FromName + " " + sender
	}
	tail := fmt.Sprintf(", %s.\nmessage_id=%d, thread_id=%d.\nRead it with the Godwit MCP tools (get_message, get_thread) before answering, then wait for my task.", m.Date.UTC().Format(time.RFC3339), m.ID, m.ThreadID)
	// reserve the ids and instructions before spending the budget on mail headers.
	budget := 1000 - utf8.RuneCountInString("Email in Godwit: \"\" from "+tail)
	if utf8.RuneCountInString(sender) > budget {
		sender = string([]rune(sender)[:budget])
	}
	budget -= utf8.RuneCountInString(sender)
	if utf8.RuneCountInString(subject) > budget {
		subject = string([]rune(subject)[:budget])
	}
	return "Email in Godwit: \"" + subject + "\" from " + sender + tail
}

func claudeLink(m core.MessageSummary) string {
	return "claude://code/new?q=" + strings.ReplaceAll(url.QueryEscape(agentPrompt(m)), "+", "%20")
}

func codexLink(m core.MessageSummary) string {
	return "codex://new?prompt=" + strings.ReplaceAll(url.QueryEscape(agentPrompt(m)), "+", "%20")
}
