package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai"
)

// demoService is an engine with the demo's mail and its Wit.
func demoService(t *testing.T) *core.Service {
	t.Helper()
	keyring.MockInit()
	w := serve(t)
	s, err := core.New(t.Context(), core.Options{DataDir: t.TempDir(), AutoSync: true, SystemLanguage: "fr"})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	m, err := s.AddModelService(t.Context(), core.ModelServiceInput{Name: "wit", Kind: ai.KindResponses, BaseURL: w.Wit["URL"] + "/v1", APIKey: w.Wit["Key"],
		Models: []string{w.Wit["DefaultModel"], w.Wit["SmallModel"]}})
	require.NoError(t, err)
	srv, err := s.AddMCPServer(t.Context(), core.MCPServerInput{Name: "wit", Transport: "http", URL: w.Wit["URL"] + "/mcp", Headers: map[string]string{"Authorization": "Bearer " + w.Wit["Key"]}})
	require.NoError(t, err)
	require.NoError(t, s.GrantMCPServer(t.Context(), srv.ID))
	require.NoError(t, s.SetMCPServerEnabled(t.Context(), srv.ID, true))
	st, err := s.GetSettings(t.Context())
	require.NoError(t, err)
	st.DefaultModel, st.SmallModel, st.QuickReplies, st.UILanguage = m.Slug+"/"+w.Wit["DefaultModel"], m.Slug+"/"+w.Wit["SmallModel"], true, "fr"
	_, err = s.SetSettings(t.Context(), st)
	require.NoError(t, err)
	b, err := json.Marshal(w.Accounts[0])
	require.NoError(t, err)
	var in core.AccountInput
	require.NoError(t, json.Unmarshal(b, &in))
	_, err = s.AddAccount(t.Context(), in)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		p, err := s.ListThreads(t.Context(), core.View{Unified: "inbox"}, "", 100)
		return err == nil && len(p.Items) > 40
	}, 30*time.Second, 50*time.Millisecond)
	return s
}

// ended reads ch to the end of its run: the answer's text, the mails it
// cites and the calls that wait for the user.
func ended(t *testing.T, ch <-chan core.WitEvent) (text string, cites map[string]string, waits []core.Approval) {
	t.Helper()
	cites = map[string]string{}
	for ev := range ch {
		text += ev.Text
		require.Nil(t, ev.Err)
		for _, c := range ev.Citations {
			cites[citeTag(c.N)] = c.Subject
		}
		if ev.Ends {
			return text, cites, ev.Approvals
		}
	}
	return text, cites, nil
}

func citeTag(n int) string { return fmt.Sprintf(`<mail id="%d"/>`, n) }

func TestWitAnswersAsWritten(t *testing.T) {
	s := demoService(t)
	threadOf := func(subject string) core.ThreadSummary {
		p, err := s.ListThreads(t.Context(), core.View{Unified: "inbox"}, "", 100)
		require.NoError(t, err)
		for _, th := range p.Items {
			if strings.Contains(th.Subject, subject) {
				return th
			}
		}
		t.Fatal("no thread ", subject)
		return core.ThreadSummary{}
	}
	ask := func(q string) (int64, string, map[string]string, []core.Approval) {
		t.Helper()
		c, err := s.NewConversation(t.Context(), "ask", 0)
		require.NoError(t, err)
		ch, err := s.Ask(t.Context(), c.ID, q)
		require.NoError(t, err)
		text, cites, waits := ended(t, ch)
		return c.ID, text, cites, waits
	}
	// decide settles the one call that waits, and reads what follows.
	decide := func(conv int64, a core.Approval, answers [][]string) string {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		follow, err := s.FollowConversationStream(ctx, conv)
		require.NoError(t, err)
		if c := (<-follow).Conversation; assert.NotNil(t, c) {
			assert.True(t, c.Awaiting)
		}
		if answers != nil {
			require.NoError(t, s.AnswerQuestion(t.Context(), a.ID, 0, answers))
		} else {
			require.NoError(t, s.ResolveApproval(t.Context(), a.ID, true))
		}
		text := ""
		for f := range follow {
			if text += f.Event.Text; f.Event.Ends {
				break
			}
		}
		return text
	}

	_, text, cites, _ := ask("Quand part-on en Normandie avec Camille ?")
	assert.Contains(t, text, "18 h 15")
	assert.Contains(t, text, " card/>")
	for tag, subject := range cites {
		if strings.Contains(text, tag) {
			assert.Contains(t, subject, "Normandie", tag)
		}
	}
	assert.NotContains(t, text, `id=""`)
	_, text, _, _ = ask("Combien coûte ma facture d'électricité ?")
	assert.Contains(t, text, "64,20")
	assert.NotContains(t, text, `id=""`)

	for _, c := range []struct{ q, tool, says string }{
		{"Réponds à Camille que c'est d'accord", "reply_to_mail", "brouillons"},
		{"Écris à Hugo que la maquette part mardi", "create_draft", "Hugo"},
		{"Retire le drapeau du compte rendu", "unstar_mail", "retiré"},
		{"Qui est Camille ?", "search_people", "9 janvier"},
		{"Demande à Hermes mes horaires de réunion", "ask_hermes", "matin"},
	} {
		conv, _, _, waits := ask(c.q)
		require.Len(t, waits, 1, c.q)
		assert.Contains(t, waits[0].Tool, c.tool)
		assert.Contains(t, decide(conv, waits[0], nil), c.says, c.q)
	}
	_, text, _, _ = ask("Fais le ménage dans les vieux mails")
	assert.Contains(t, text, "Voici la liste")
	conv, _, _, waits := ask("Range les rappels")
	require.Len(t, waits, 1)
	assert.Equal(t, "ask_user_question", waits[0].Tool)
	assert.Contains(t, decide(conv, waits[0], [][]string{{"Les archiver (Recommended)"}}), "archivé")

	trip, bill, stay := threadOf("Normandie"), threadOf("facture"), threadOf("Edinburgh")
	skill := func(name string, tg core.Target) (string, ai.Event) {
		t.Helper()
		ch, err := s.RunSkill(t.Context(), name, tg)
		require.NoError(t, err)
		text, last := "", ai.Event{}
		for ev := range ch {
			text += ev.Text
			require.Nil(t, ev.Err)
			if ev.Kind == "text" {
				last = ev
			}
		}
		return text, last
	}
	msgs, err := s.GetThread(t.Context(), trip.ID)
	require.NoError(t, err)
	var ids []int64
	for _, m := range msgs.Messages {
		ids = append(ids, m.ID)
	}
	text, _ = skill("summarize", core.Target{Kind: "thread", ID: trip.ID})
	d, ok := core.ParseThreadDigest(text[strings.Index(text, "PROGRESS"):], ids)
	require.True(t, ok, text)
	assert.Len(t, d.Progress, 3)
	assert.NotEmpty(t, d.Todo)
	assert.NotContains(t, text, "REPLY BY")
	one := func(th core.ThreadSummary) int64 {
		ms, err := s.GetThread(t.Context(), th.ID)
		require.NoError(t, err)
		return ms.Messages[len(ms.Messages)-1].ID
	}
	text, _ = skill("summarize", core.Target{Kind: "message", ID: one(bill)})
	assert.Contains(t, text, "64,20")
	_, last := skill("translate", core.Target{Kind: "message", ID: one(stay), PreserveHTML: true})
	assert.Equal(t, "Chère Alice,", last.Translations["Dear Alice,"])
	assert.Equal(t, "Votre séjour à Édimbourg", last.Subject)
	rs, err := s.QuickReplies(t.Context(), one(trip))
	require.NoError(t, err)
	require.Len(t, rs, 3)
	assert.Equal(t, "D'accord", rs[0].Label)
	g, err := s.MessageGist(t.Context(), one(trip))
	require.NoError(t, err)
	assert.Contains(t, g, "18 h 15")

	draft, err := s.NewDraft(t.Context(), trip.AccountID, "reply", one(trip))
	require.NoError(t, err)
	ch, err := s.Assist(t.Context(), draft.ID, "Dis que c'est parfait")
	require.NoError(t, err)
	ended(t, ch)
	draft, err = s.GetDraft(t.Context(), draft.ID)
	require.NoError(t, err)
	assert.Contains(t, draft.HTML, "le fromage", "an empty draft is written at once")
	ch, err = s.AssistSkill(t.Context(), draft.ID, "shorter", core.SkillOptions{})
	require.NoError(t, err)
	_, _, waits = ended(t, ch)
	require.Len(t, waits, 1)
	assert.Equal(t, "update_draft", waits[0].Tool)
}

func TestWitFails(t *testing.T) {
	s := demoService(t)
	c, err := s.NewConversation(t.Context(), "ask", 0)
	require.NoError(t, err)
	ch, err := s.Ask(t.Context(), c.ID, "Simule une panne")
	require.NoError(t, err)
	var last core.WitEvent
	for ev := range ch {
		last = ev
	}
	require.NotNil(t, last.Err)
	assert.Equal(t, ai.CodeUnavailable, last.Err.Code)
}
