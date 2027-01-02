package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/ai/mask"
	"github.com/godwit-email/godwit/core/internal/testllm"
	"github.com/godwit-email/godwit/core/store"
	"github.com/godwit-email/godwit/core/wittest"
)

const witKey = "Zx9-wit-key-0123456789"

// witPhone is a phone with one account, one mail and a Wit server whose tools
// are lookup and ask_hermes.
type witPhone struct {
	s    *Service
	door *wittest.Server
	msg  int64
}

var lookup = wittest.Tool{Name: "lookup", Description: "Finds a person.", Arg: "who", Answer: func(who string) string { return who + " is a friend" }}

func newWitPhone(t *testing.T) *witPhone {
	t.Helper()
	setFor(t, &onPhone, true)
	s := newMailContextService(t)
	door := wittest.Start(t, witKey, lookup, wittest.Tool{Name: "ask_hermes", Description: "Asks the assistant.", Arg: "question"})
	require.NoError(t, s.SetWitServer(bg, WitServer{URL: door.URL, Key: witKey}))
	_, err := s.db.Execute(bg, "INSERT INTO threads(id, account_id, subject) VALUES (1, 1, 'Plans')")
	require.NoError(t, err)
	id := addMessage(t, s, "Plans", "Bob <bob.martin@example.com>", "Call me on +33 6 12 34 56 78. Friday at the harbour.", "", 1_700_000_100)
	_, err = s.db.Execute(bg, "UPDATE messages SET thread_id = 1 WHERE id = ?", id)
	require.NoError(t, err)
	return &witPhone{s, door, id}
}

func (p *witPhone) conv(t *testing.T) Conversation {
	t.Helper()
	c, err := p.s.NewConversation(bg, "ask", 0)
	require.NoError(t, err)
	return c
}

func (p *witPhone) ask(t *testing.T, conv int64, q string) []WitEvent {
	t.Helper()
	ch, err := p.s.Ask(bg, conv, q)
	require.NoError(t, err)
	evs := drainWit(t, ch)
	require.NotEmpty(t, evs)
	return evs
}

func (p *witPhone) restart(t *testing.T) {
	t.Helper()
	require.NoError(t, p.s.Close())
	s, err := New(bg, Options{DataDir: p.s.dataDir})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	p.s = s
}

// toolNamed is the name the model knows the server's tool by.
func (p *witPhone) toolNamed(t *testing.T, tool string) string {
	t.Helper()
	srv, err := p.s.witTools(bg)
	require.NoError(t, err)
	require.NotNil(t, srv)
	p.s.connectMCPServers(bg)
	for _, d := range p.s.mcpGet(srv.ID).tools {
		if d.Name == tool {
			return mcpToolName(srv.ID, tool, d.DefinitionHash)
		}
	}
	t.Fatal("no tool ", tool)
	return ""
}

func (p *witPhone) settings(t *testing.T) Settings {
	t.Helper()
	st, err := p.s.GetSettings(bg)
	require.NoError(t, err)
	return st
}

func TestSetWitServer(t *testing.T) {
	s := newMailContextService(t)
	door := wittest.Start(t, witKey, lookup)
	for _, bad := range []WitServer{{URL: "http://wit.example", Key: "k"}, {URL: door.URL}, {Key: "k"}, {URL: "https://u:p@wit.example", Key: "k"},
		{URL: "https://wit.example?a=b", Key: "k"}, {URL: door.URL, Key: "a\nb"}} {
		assert.ErrorIs(t, s.SetWitServer(bg, bad), ErrWitServer, bad.URL)
	}
	_, err := s.CheckWitServer(bg)
	assert.ErrorIs(t, err, ErrWitOff)
	assert.Empty(t, door.Requests("/"), "nothing was asked")

	in := WitServer{URL: door.URL, Key: witKey}
	assert.ErrorIs(t, s.SetWitServer(bg, WitServer{URL: door.URL, Key: "wrong-key-0123456789"}), ErrWitKey)
	assert.ErrorIs(t, s.SetWitServer(bg, WitServer{URL: "http://127.0.0.1:1", Key: witKey}), ErrWitUnreachable)
	for status, want := range map[int]error{401: ErrWitKey, 429: ErrWitBusy, 503: ErrWitUnavailable, 502: ErrWitUnavailable, 404: ErrWitAnswer, 500: ErrWitAnswer} {
		door.Fail(status, "x")
		err := s.SetWitServer(bg, in)
		assert.ErrorIs(t, err, want, "%d", status)
		assert.NotContains(t, err.Error(), witKey)
	}
	door.Fail(0, "")
	assert.ErrorIs(t, s.SetWitServer(bg, WitServer{URL: door.URL, Key: witKey, DefaultModel: "gpt-other"}), ErrModelNotFound)
	got, err := s.GetWitServer(bg)
	require.NoError(t, err)
	assert.Zero(t, got, "what is refused is not saved")

	require.NoError(t, s.SetWitServer(bg, WitServer{URL: " " + door.URL + "/ ", Key: " " + witKey + "\n"}))
	got, err = s.GetWitServer(bg)
	require.NoError(t, err)
	assert.Equal(t, WitServer{URL: door.URL, KeySet: true, DefaultModel: wittest.Models[0], Models: wittest.Models, Tools: 1}, got, "the key is never returned")
	rows, err := s.db.Query(bg, "SELECT group_concat(value) FROM settings")
	require.NoError(t, err)
	assert.NotContains(t, store.Str(rows.Values[0][0]), witKey)
	assert.NotContains(t, s.Redact("x "+witKey), witKey)

	// A computer only keeps it: it has models of its own.
	list, err := s.ListModelServices(bg)
	require.NoError(t, err)
	assert.Empty(t, list)
	servers, err := s.ListMCPServers(bg)
	require.NoError(t, err)
	assert.Empty(t, servers)

	// The saved key serves its own address, and no other.
	other := wittest.Start(t, witKey)
	assert.ErrorIs(t, s.SetWitServer(bg, WitServer{URL: other.URL, KeySet: true}), ErrWitServer)
	assert.Empty(t, other.Requests("/"))
	n := len(door.Requests("/"))
	require.NoError(t, s.SetWitServer(bg, WitServer{URL: door.URL, DefaultModel: wittest.Models[1], SmallModel: wittest.Models[1]}))
	assert.Len(t, door.Requests("/"), n, "a choice among its models asks nothing")
	w, err := s.CheckWitServer(bg)
	require.NoError(t, err)
	assert.Equal(t, wittest.Models[1], w.DefaultModel, "a check keeps the choice")
	assert.Empty(t, w.Key)

	require.NoError(t, s.SetWitServer(bg, WitServer{}))
	got, err = s.GetWitServer(bg)
	require.NoError(t, err)
	assert.Zero(t, got)
	assert.Empty(t, secretOf(t, s.witUser()))
}

// What the computer uses is what the phone gets, when the server has it.
func TestWitServerTakesTheComputersModels(t *testing.T) {
	s := newMailContextService(t)
	_, err := s.AddModelService(bg, ModelServiceInput{Name: "gw", Kind: ai.KindResponses, BaseURL: "http://127.0.0.1:1/v1", APIKey: "gateway-key", Models: wittest.Models})
	require.NoError(t, err)
	st, err := s.GetSettings(bg)
	require.NoError(t, err)
	st.DefaultModel, st.SmallModel = "gw/"+wittest.Models[1], "gw/"+wittest.Models[0]
	_, err = s.SetSettings(bg, st)
	require.NoError(t, err)
	door := wittest.Start(t, witKey)
	require.NoError(t, s.SetWitServer(bg, WitServer{URL: door.URL, Key: witKey}))
	w, err := s.GetWitServer(bg)
	require.NoError(t, err)
	assert.Equal(t, []string{wittest.Models[1], wittest.Models[0]}, []string{w.DefaultModel, w.SmallModel})
}

func TestWitServerOnAPhone(t *testing.T) {
	p := newWitPhone(t)
	s := p.s
	list, err := s.ListModelServices(bg)
	require.NoError(t, err)
	require.Len(t, list, 1)
	m := list[0]
	assert.Equal(t, []any{witManager, ai.KindResponses, p.door.URL + "/v1", wittest.Models, true}, []any{m.ManagedBy, m.Kind, m.BaseURL, m.Models, m.HasKey})
	st := p.settings(t)
	assert.Equal(t, []string{"wit/" + wittest.Models[0], witManager, ""}, []string{st.DefaultModel, st.DefaultModelBy, st.SmallModel})
	assert.Equal(t, []any{SummaryOff, false, false, false, false}, []any{st.SummaryMode, st.QuickReplies, st.AutoLabel, st.SecurityAI, st.RuleAI}, "nothing runs by itself")
	assert.True(t, st.Masking)
	servers, err := s.ListMCPServers(bg)
	require.NoError(t, err)
	require.Len(t, servers, 1)
	assert.Equal(t, []any{witManager, true, true, p.door.URL + "/mcp"}, []any{servers[0].ManagedBy, servers[0].Granted, servers[0].Enabled, servers[0].URL})
	assert.Empty(t, p.door.Requests("/mcp"), "the tools are asked at the first question")

	// The user changes it with its own calls alone.
	assert.ErrorIs(t, s.RemoveModelService(bg, m.ID), ErrModelServiceManaged)
	assert.ErrorIs(t, s.RemoveMCPServer(bg, servers[0].ID), ErrMCPManaged)

	// A choice of models is the settings'; what the user turned on since stays.
	st.QuickReplies = true
	_, err = s.SetSettings(bg, st)
	require.NoError(t, err)
	require.NoError(t, s.SetWitServer(bg, WitServer{URL: p.door.URL, DefaultModel: wittest.Models[1], SmallModel: wittest.Models[0]}))
	st = p.settings(t)
	assert.Equal(t, []any{"wit/" + wittest.Models[1], "wit/" + wittest.Models[0], true}, []any{st.DefaultModel, st.SmallModel, st.QuickReplies})
	w, err := s.CheckWitServer(bg)
	require.NoError(t, err)
	assert.Equal(t, 2, w.Tools)
	servers, err = s.ListMCPServers(bg)
	require.NoError(t, err)
	assert.Len(t, servers[0].Tools, 2, "a check lists the tools")

	// Another server takes its place, with its key.
	other := wittest.Start(t, "another-key-0123456789")
	require.NoError(t, s.SetWitServer(bg, WitServer{URL: other.URL, Key: other.Key}))
	list, err = s.ListModelServices(bg)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, other.URL+"/v1", list[0].BaseURL)
	other.LLM.Script(testllm.Turn{Text: []string{"hello"}})
	evs := p.ask(t, p.conv(t).ID, "hi")
	require.Equal(t, "done", evs[len(evs)-1].Kind, "%+v", evs[len(evs)-1].Err)
	for _, r := range other.Requests("/") {
		assert.Equal(t, "Bearer "+other.Key, r.Auth, r.Path)
	}

	require.NoError(t, s.SetWitServer(bg, WitServer{}))
	list, err = s.ListModelServices(bg)
	require.NoError(t, err)
	assert.Empty(t, list)
	servers, err = s.ListMCPServers(bg)
	require.NoError(t, err)
	assert.Empty(t, servers)
	st = p.settings(t)
	assert.Equal(t, []string{"", ""}, []string{st.DefaultModel, st.SmallModel})
	_, err = s.Ask(bg, p.conv(t).ID, "hi")
	assert.ErrorIs(t, err, ErrAINotConfigured)
}

// What the phone sends the server is masked, and what the user reads is not.
func TestWitServerGetsMaskedMail(t *testing.T) {
	p := newWitPhone(t)
	p.door.LLM.Script(testllm.Turn{Calls: []testllm.Call{{Name: "search_mail", Args: `{"query":"harbour"}`}}},
		testllm.Turn{Calls: []testllm.Call{{Name: "get_message", Args: `{"id":1}`}}},
		testllm.Turn{Text: []string{"Bob is at ", "the harbour."}})
	c := p.conv(t)
	evs := p.ask(t, c.ID, "Where is bob.martin@example.com?")
	require.Equal(t, "done", evs[len(evs)-1].Kind, "%+v", evs[len(evs)-1].Err)
	assert.Contains(t, string(witResults(evs, "get_message")[0].Result.Output), "+33 6 12 34 56 78", "the user's own view is whole")
	reqs := p.door.LLM.Requests()
	require.Len(t, reqs, 3)
	for _, r := range reqs {
		for _, secret := range []string{"bob.martin@", "12 34 56 78", witKey} {
			assert.NotContains(t, string(r.Body), secret)
		}
		assert.NotContains(t, string(r.Body), "open_link_in_browser")
		assert.NotContains(t, string(r.Body), proposeRuleTool)
	}
	assert.Contains(t, string(reqs[2].Body), "{{PHONE_")
	assert.Contains(t, string(reqs[2].Body), "{{EMAIL_")
}

// A context tool asks first, then runs; a trusted one runs at once, until the
// run has read mail.
func TestWitServerTools(t *testing.T) {
	p := newWitPhone(t)
	name := p.toolNamed(t, "lookup")
	call := testllm.Turn{Calls: []testllm.Call{{Name: name, Args: `{"who":"Bob"}`}}}
	p.door.LLM.Script(call, testllm.Turn{Text: []string{"A friend."}})
	c := p.conv(t)
	evs := p.ask(t, c.ID, "Who is Bob?")
	last := evs[len(evs)-1]
	require.Equal(t, "interrupted", last.Kind, "%+v", last.Err)
	require.Len(t, last.Approvals, 1)
	assert.Equal(t, []string{"mcp:wit"}, last.Approvals[0].Destinations)
	ch, stop := p.s.SubscribeConversation(c.ID)
	defer stop()
	require.NoError(t, p.s.ResolveApproval(bg, last.Approvals[0].ID, true))
	require.Equal(t, "done", waitTerminal(t, ch).Kind)
	assert.Contains(t, string(p.door.LLM.Requests()[1].Messages), "Bob is a friend")

	srv, err := p.s.witTools(bg)
	require.NoError(t, err)
	require.NoError(t, p.s.SetMCPToolTrusted(bg, srv.ID, "lookup", true))
	p.door.LLM.Script(call, testllm.Turn{Calls: []testllm.Call{{Name: "search_mail", Args: `{"query":"harbour"}`}}}, call)
	evs = p.ask(t, p.conv(t).ID, "Who is Bob?")
	assert.Len(t, witResults(evs, name), 1, "trusted, it ran")
	assert.Equal(t, "interrupted", evs[len(evs)-1].Kind, "after mail was read it asks again: nothing leaves unattended")
}

func TestWitServerFailures(t *testing.T) {
	p := newWitPhone(t)
	setFor(t, &witAwayFor, time.Hour)
	c := p.conv(t)
	for _, tc := range []struct {
		status int
		code   ai.Code
		detail string
	}{
		{401, ai.CodeUnauthorized, ai.DetailWitKey},
		{403, ai.CodeUnauthorized, ai.DetailWitModel},
		{429, ai.CodeRateLimited, ai.DetailWitBusy},
		{503, ai.CodeUnavailable, ai.DetailWitUnavailable},
	} {
		p.door.Fail(tc.status, "x")
		evs := p.ask(t, c.ID, "hi")
		last := evs[len(evs)-1]
		require.NotNil(t, last.Err, "%d", tc.status)
		assert.Equal(t, []any{tc.code, tc.detail}, []any{last.Err.Code, last.Err.Detail}, "%d", tc.status)
		got, err := p.s.GetConversation(bg, c.ID)
		require.NoError(t, err)
		assert.Equal(t, "ai:"+string(tc.code)+":"+tc.detail, got.Turns[len(got.Turns)-1].Failed)
		assert.Zero(t, got.ActiveRunID)
	}
	p.door.Fail(0, "")

	// Out of reach: told once, not after three timeouts, and back by itself.
	u := p.door.URL
	p.s.wit.door.base.Store(&url.URL{Scheme: "http", Host: "127.0.0.1:1"})
	_, err := p.s.db.Execute(bg, "UPDATE model_services SET base_url = 'http://127.0.0.1:1/v1'")
	require.NoError(t, err)
	evs := p.ask(t, c.ID, "hi")
	last := evs[len(evs)-1]
	require.NotNil(t, last.Err)
	assert.Equal(t, []any{ai.CodeUnavailable, ai.DetailWitUnreachable}, []any{last.Err.Code, last.Err.Detail})
	_, err = p.s.db.Execute(bg, "UPDATE model_services SET base_url = ?", u+"/v1")
	require.NoError(t, err)
	p.s.loadWit(bg)
	evs = p.ask(t, c.ID, "hi")
	assert.Equal(t, "done", evs[len(evs)-1].Kind)
	assert.NotEmpty(t, p.door.Requests("/mcp"), "its tools are tried again at each question")
}

// iOS suspends the app in the middle of an answer. Once it goes on, an answer
// whose connection died ends as one to ask again; one that still comes does not.
func TestWitRunAcrossASuspension(t *testing.T) {
	setFor(t, &witWatchEvery, 5*time.Millisecond)
	setFor(t, &witWakeBudget, 500*time.Millisecond)
	p := newWitPhone(t)
	var skew atomic.Int64
	d := &p.s.wit.door
	d.mu.Lock()
	d.now = func() time.Time { return time.Now().Round(0).Add(time.Duration(skew.Load())) }
	d.mu.Unlock()
	started := func(ch <-chan WitEvent) {
		for ev := range ch {
			if ev.Kind == "text" {
				return
			}
		}
		t.Fatal("no text")
	}

	p.door.LLM.Script(testllm.Turn{Text: []string{"Bob "}, Hang: true})
	c := p.conv(t)
	ch, err := p.s.Ask(bg, c.ID, "Where is Bob?")
	require.NoError(t, err)
	started(ch)
	skew.Add(int64(time.Minute))
	evs := drainWit(t, ch)
	last := evs[len(evs)-1]
	require.NotNil(t, last.Err)
	assert.Equal(t, ai.CodeCut, last.Err.Code)
	got, err := p.s.GetConversation(bg, c.ID)
	require.NoError(t, err)
	assert.Zero(t, got.ActiveRunID)
	require.Len(t, got.Turns, 1)
	assert.Equal(t, []string{"Where is Bob?", "ai:cut"}, []string{got.Turns[0].Question, got.Turns[0].Failed})

	p.door.LLM.Script(testllm.Turn{Text: []string{"Bob "}, Hang: true})
	ch, err = p.s.Ask(bg, c.ID, "Where is Bob?")
	require.NoError(t, err)
	started(ch)
	skew.Add(int64(time.Minute))
	time.Sleep(20 * time.Millisecond)
	p.door.LLM.Release()
	evs = drainWit(t, ch)
	assert.Equal(t, "done", evs[len(evs)-1].Kind, "%+v", evs[len(evs)-1].Err)
}

// The app ends with an answer under way: the question stays, to ask again.
func TestWitRunCutWithTheApp(t *testing.T) {
	p := newWitPhone(t)
	c := p.conv(t)
	p.door.LLM.Script(testllm.Turn{Text: []string{"Bob "}, Hang: true})
	_, err := p.s.AskWith(bg, c.ID, "Where is Bob?", []int64{p.msg})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(p.door.LLM.Requests()) == 1 }, 5*time.Second, time.Millisecond)
	failed := func() Turn {
		got, err := p.s.GetConversation(bg, c.ID)
		require.NoError(t, err)
		assert.Zero(t, got.ActiveRunID)
		require.Len(t, got.Turns, 1)
		return got.Turns[0]
	}
	p.restart(t)
	f := failed()
	assert.Equal(t, []string{"Where is Bob?", "ai:cut"}, []string{f.Question, f.Failed})
	require.Len(t, f.Quoted, 1)

	// Killed, not closed: nothing recorded how the run ended.
	snap, err := json.Marshal(snapshot{MailIDs: true, Question: "And Alice?", Quoted: []int64{p.msg}})
	require.NoError(t, err)
	_, err = p.s.db.Execute(bg, "INSERT INTO runs(conversation_id, state, model, tools, snapshot, created_at, updated_at) VALUES (?, 'running', 'wit/x', '[]', ?, 0, 0)", c.ID, snap)
	require.NoError(t, err)
	p.restart(t)
	f = failed()
	assert.Equal(t, []string{"And Alice?", "ai:cut"}, []string{f.Question, f.Failed})
	require.Len(t, f.Quoted, 1)
	evs := p.ask(t, c.ID, "And Alice?")
	assert.Equal(t, "done", evs[len(evs)-1].Kind)
}

// So does a question asked in place of another, which has replaced nothing yet.
func TestWitEditedQuestionCutWithTheApp(t *testing.T) {
	p := newWitPhone(t)
	c := p.conv(t)
	p.ask(t, c.ID, "Where is Bob?")
	turns := func() []Turn {
		got, err := p.s.GetConversation(bg, c.ID)
		require.NoError(t, err)
		assert.Zero(t, got.ActiveRunID)
		return got.Turns
	}
	edit := func(q string) {
		p.door.LLM.Script(testllm.Turn{Text: []string{"Bob "}, Hang: true})
		n := len(p.door.LLM.Requests())
		_, err := p.s.AskAgain(bg, c.ID, turns()[0].ID, q, []int64{p.msg})
		require.NoError(t, err)
		require.Eventually(t, func() bool { return len(p.door.LLM.Requests()) == n+1 }, 5*time.Second, time.Millisecond)
	}
	check := func(q string) {
		got := turns()
		require.Len(t, got, 2, "what was typed is lost")
		assert.Equal(t, []string{"Where is Bob?", ""}, []string{got[0].Question, got[0].Failed})
		assert.Equal(t, []string{q, "ai:cut"}, []string{got[1].Question, got[1].Failed})
		assert.Len(t, got[1].Quoted, 1)
	}
	edit("Where is Bob on Friday?")
	p.restart(t)
	check("Where is Bob on Friday?")

	// Killed, not closed: the run is as it was under way.
	edit("And on Monday?")
	rows, err := p.s.db.Query(bg, "SELECT id, snapshot, rewind_from, rewind_to FROM runs ORDER BY id DESC LIMIT 1")
	require.NoError(t, err)
	r := rows.Values[0]
	require.NoError(t, p.s.Close())
	s, err := New(bg, Options{DataDir: p.s.dataDir})
	require.NoError(t, err)
	_, err = s.db.Execute(bg, "UPDATE runs SET state = 'running', snapshot = ?, rewind_from = ?, rewind_to = ? WHERE id = ?", r[1], r[2], r[3], r[0])
	require.NoError(t, err)
	_, err = s.db.Execute(bg, "UPDATE conversations SET failed_question = '', failed_reason = '', failed_quoted = '[]'")
	require.NoError(t, err)
	p.s = s
	p.restart(t)
	check("And on Monday?")
	evs := p.ask(t, c.ID, "And on Monday?")
	assert.Equal(t, "done", evs[len(evs)-1].Kind)
}

// A call that waits for the user waits across a restart, and out of the
// server's reach it goes on waiting.
func TestWitApprovalSurvivesARestart(t *testing.T) {
	p := newWitPhone(t)
	c := p.conv(t)
	p.door.LLM.Script(testllm.Turn{Calls: []testllm.Call{{Name: p.toolNamed(t, "lookup"), Args: `{"who":"Bob"}`}}}, testllm.Turn{Text: []string{"A friend."}})
	evs := p.ask(t, c.ID, "Who is Bob?")
	require.Len(t, evs[len(evs)-1].Approvals, 1)
	id := evs[len(evs)-1].Approvals[0].ID
	p.restart(t)
	got, err := p.s.GetConversation(bg, c.ID)
	require.NoError(t, err)
	assert.True(t, got.Awaiting)

	p.door.Fail(503, "unavailable")
	assert.ErrorIs(t, p.s.ResolveApproval(bg, id, true), ErrWitUnavailable)
	a, err := p.s.getApproval(bg, id)
	require.NoError(t, err)
	assert.Equal(t, "pending", a.State)
	p.door.Fail(0, "")
	ch, stop := p.s.SubscribeConversation(c.ID)
	defer stop()
	require.NoError(t, p.s.ResolveApproval(bg, id, true))
	require.Equal(t, "done", waitTerminal(t, ch).Kind)
	assert.Contains(t, string(p.door.LLM.Requests()[1].Messages), "Bob is a friend")
}

// The server restarts between two questions: the tools still answer.
func TestWitServerRestarts(t *testing.T) {
	p := newWitPhone(t)
	name := p.toolNamed(t, "lookup")
	srv, err := p.s.witTools(bg)
	require.NoError(t, err)
	require.NoError(t, p.s.SetMCPToolTrusted(bg, srv.ID, "lookup", true))
	for range 2 {
		p.door.Restart()
		p.door.LLM.Script(testllm.Turn{Calls: []testllm.Call{{Name: name, Args: `{"who":"Bob"}`}}})
		evs := p.ask(t, p.conv(t).ID, "Who is Bob?")
		rs := witResults(evs, name)
		require.Len(t, rs, 1)
		assert.Empty(t, rs[0].Result.Error)
		assert.Contains(t, string(rs[0].Result.Output), "Bob is a friend")
	}
}

// A phone out of the plugins' network still reaches the user's own server,
// around the proxy when it is on their Tailscale network.
func TestWitServerProxy(t *testing.T) {
	p := newWitPhone(t)
	s := p.s
	st := p.settings(t)
	st.ProxyMode, st.ProxyURL = ProxyCustom, "http://proxy.example:8080"
	_, err := s.SetSettings(bg, st)
	require.NoError(t, err)
	for host, want := range map[string]bool{"vps.tail1234.ts.net:18452": false, "100.90.1.2:443": false, "127.0.0.1:1": false, "wit.example": true, "192.0.2.1": true} {
		u, err := s.witHTTP().Proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: host}})
		require.NoError(t, err)
		assert.Equal(t, want, u != nil, host)
	}
	s.pluginNet.Dial = nil
	srv, err := s.witTools(bg)
	require.NoError(t, err)
	srv.URL = "https://100.64.0.1/mcp" // what the plugins' network refuses
	_, err = s.mcpHTTP(*srv, nil)
	assert.NoError(t, err)
}

// The key is in no log line, error or stored row.
func TestWitKeyIsSecret(t *testing.T) {
	var log bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	p := newWitPhone(t)
	p.door.Fail(503, witKey) // a server that echoes it
	_, err := p.s.CheckWitServer(bg)
	assert.NotContains(t, err.Error(), witKey)
	evs := p.ask(t, p.conv(t).ID, "hi")
	assert.NotContains(t, fmt.Sprintf("%+v %v", evs, evs[len(evs)-1].Err), witKey)
	p.door.Fail(0, "")
	p.door.AddTool(wittest.Tool{Name: "lookup", Arg: "who", Answer: func(string) string { return "key: " + witKey }})
	name := p.toolNamed(t, "lookup")
	p.door.LLM.Script(testllm.Turn{Calls: []testllm.Call{{Name: name, Args: `{"who":"Bob"}`}}})
	c := p.conv(t)
	evs = p.ask(t, c.ID, "hi")
	ch, stop := p.s.SubscribeConversation(c.ID)
	defer stop()
	require.NoError(t, p.s.ResolveApproval(bg, evs[len(evs)-1].Approvals[0].ID, true))
	waitTerminal(t, ch)
	require.NoError(t, p.s.Close())
	assert.NotContains(t, log.String(), witKey)
	db, err := os.ReadFile(filepath.Join(p.s.dataDir, "godwit.db"))
	require.NoError(t, err)
	assert.False(t, bytes.Contains(db, []byte(witKey)), "the key is in the database")
}

func TestFollowConversationStream(t *testing.T) {
	p := newWitPhone(t)
	c := p.conv(t)
	p.door.LLM.Script(testllm.Turn{Text: []string{"One."}}, testllm.Turn{Text: []string{"Two."}})
	p.ask(t, c.ID, "first")
	ctx, cancel := context.WithCancel(bg)
	ch, err := p.s.FollowConversationStream(ctx, c.ID)
	require.NoError(t, err)
	first := <-ch
	require.NotNil(t, first.Conversation)
	assert.Nil(t, first.Event)
	require.Len(t, first.Conversation.Turns, 1)
	p.ask(t, c.ID, "second")
	var kinds []string
	for f := range ch {
		require.NotNil(t, f.Event)
		kinds = append(kinds, f.Event.Kind)
		if f.Event.Ends {
			break
		}
	}
	assert.Equal(t, []string{"start", "text", "done"}, kinds)
	cancel()
	require.Eventually(t, func() bool { _, ok := <-ch; return !ok }, 5*time.Second, time.Millisecond)
	_, err = p.s.FollowConversationStream(bg, 999)
	assert.Error(t, err)
	b, err := json.Marshal(WitFollow{Event: &WitEvent{}})
	require.NoError(t, err)
	assert.NotContains(t, string(b), "Conversation\":")
}

// Replies come when asked for, though none come by themselves.
func TestSuggestRepliesAsked(t *testing.T) {
	p := newWitPhone(t)
	p.door.LLM.Script(testllm.Turn{Text: []string{`{"replies":[{"label":"Yes","html":"<p>Yes, Friday.</p>"}]}`}})
	rs, err := p.s.QuickReplies(bg, p.msg)
	require.NoError(t, err)
	assert.Empty(t, rs)
	assert.Empty(t, p.door.LLM.Requests())
	rs, err = p.s.SuggestReplies(bg, p.msg)
	require.NoError(t, err)
	require.Len(t, rs, 1)
	assert.Equal(t, "Yes", rs[0].Label)

	// Nobody is offered replies to a newsletter, but who asks gets them.
	_, err = p.s.db.Execute(bg, `INSERT INTO message_labels(message_id, label_id, source, active) SELECT ?, id, 'user', 1 FROM labels WHERE slug = 'newsletter'`, p.msg)
	require.NoError(t, err)
	rs, err = p.s.SuggestReplies(bg, p.msg)
	require.NoError(t, err)
	assert.Len(t, rs, 1)
}

// witComputer makes e's computer the user's: a gateway's folder with their
// instructions, skills, masking and a trusted tool, and the Wit server.
func witComputer(t *testing.T, e *deviceEnv) *wittest.Server {
	t.Helper()
	dir := t.TempDir()
	e.s.opts.ExternalDir = dir
	writeExternal(t, dir, externalModels, map[string]any{"cliproxy": map[string]any{"by": "gateway", "baseURL": "http://127.0.0.1:8317/v1", "apiKey": "gateway-key-0123456789", "kind": "openai-responses",
		"generateModels": []map[string]any{{"id": wittest.Models[0], "name": "Demo", "context": 200000}, {"id": wittest.Models[1]}}}})
	writeExternal(t, dir, externalInstructions, []byte("Write short answers.\n"))
	e.s.syncExternal(bg)
	require.NoError(t, e.s.writeSkill(deviceSkill{Name: "invoices", Files: map[string][]byte{
		"SKILL.md": []byte("---\nname: invoices\ndescription: Reads invoices\n---\n\nRead the invoice."), "references/vat.md": []byte("20 %")}}))
	require.NoError(t, os.MkdirAll(filepath.Join(e.s.dataDir, "skills", "invoices", "scripts"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(e.s.dataDir, "skills", "invoices", "scripts", "run.sh"), []byte("echo"), 0o700))
	require.NoError(t, e.s.SetSkillEnabled(bg, "humanize", false))
	st, err := e.s.GetSettings(bg)
	require.NoError(t, err)
	st.DefaultModel, st.SmallModel = "cliproxy/"+wittest.Models[0], "cliproxy/"+wittest.Models[1]
	st.ReplyLanguage, st.NoTranslate, st.AIDelete = "reading", []string{"en"}, AIDeleteConfirm
	st.TranslateTo, st.TranslateMode = "es", TranslateAuto
	st.MaskCategories.Names.On = true
	st.MaskWords, st.MaskRules = []string{"Bluebird"}, []MaskRule{{Kind: "PROJECT", Regex: `PX-\d+`}}
	st.SummaryMode, st.QuickReplies, st.AutoLabel, st.SecurityAI, st.RuleAI = SummaryOpen, true, true, true, true // none of it may travel
	_, err = e.s.SetSettings(bg, st)
	require.NoError(t, err)

	door := wittest.Start(t, witKey, lookup)
	require.NoError(t, e.s.SetWitServer(bg, WitServer{URL: door.URL, Key: witKey}))
	srv := addMCP(t, e.s, MCPServerInput{Name: "context", Transport: "http", URL: door.URL + "/mcp", Headers: map[string]string{"Authorization": "Bearer " + witKey}})
	require.NoError(t, e.s.SetMCPToolTrusted(bg, srv.ID, "lookup", true))
	return door
}

// checkWitMoved is what the phone has of witComputer's.
func checkWitMoved(t *testing.T, phone *Service, door *wittest.Server) {
	t.Helper()
	w, _, err := phone.witServer(bg)
	require.NoError(t, err)
	assert.Equal(t, WitServer{URL: door.URL, Key: witKey, KeySet: true, DefaultModel: wittest.Models[0], SmallModel: wittest.Models[1], Models: wittest.Models, Tools: 1}, w)
	st, err := phone.GetSettings(bg)
	require.NoError(t, err)
	assert.Equal(t, []any{"wit/" + wittest.Models[0], "wit/" + wittest.Models[1], "reading", []string{"en"}, AIDeleteConfirm}, []any{st.DefaultModel, st.SmallModel, st.ReplyLanguage, st.NoTranslate, st.AIDelete})
	assert.Equal(t, []any{"es", TranslateOffer}, []any{st.TranslateTo, st.TranslateMode})
	assert.Equal(t, []any{true, true, []string{"Bluebird"}, []mask.Rule{{Kind: "PROJECT", Regex: `PX-\d+`}}}, []any{st.Masking, st.MaskCategories.Names.On, st.MaskWords, st.MaskRules})
	assert.Equal(t, []any{SummaryOff, false, false, false, false}, []any{st.SummaryMode, st.QuickReplies, st.AutoLabel, st.SecurityAI, st.RuleAI}, "nothing runs by itself on a phone")
	assert.Contains(t, phone.instructionsBlock(bg), "Write short answers.")
	assert.Equal(t, "Demo", phone.ModelName(bg, ""))
	assert.Equal(t, 160000, phone.refHistoryBudget(bg, ""))
	sk, err := phone.skill(bg, "invoices")
	require.NoError(t, err)
	assert.Equal(t, "Read the invoice.", sk.Body)
	b, err := sk.ReadFile("references/vat.md")
	require.NoError(t, err)
	assert.Equal(t, "20 %", string(b))
	assert.NoDirExists(t, filepath.Join(phone.dataDir, "skills", "invoices", "scripts"))
	_, err = phone.skill(bg, "humanize")
	assert.ErrorIs(t, err, ErrSkillDisabled)

	door.LLM.Script(testllm.Turn{Text: []string{"ok"}})
	c, err := phone.NewConversation(bg, "ask", 0)
	require.NoError(t, err)
	ch, err := phone.Ask(bg, c.ID, "Where is Bluebird with PX-12?")
	require.NoError(t, err)
	evs := drainWit(t, ch)
	require.Equal(t, "done", evs[len(evs)-1].Kind, "%+v", evs[len(evs)-1].Err)
	reqs := door.LLM.Requests()
	body := string(reqs[len(reqs)-1].Body)
	assert.NotContains(t, body, "Bluebird")
	assert.NotContains(t, body, "PX-12")
	assert.Contains(t, body, "Write short answers.")
	srv, err := phone.witTools(bg)
	require.NoError(t, err)
	got, err := phone.withState(bg, *srv)
	require.NoError(t, err)
	require.Len(t, got.Tools, 1)
	assert.True(t, got.Tools[0].Trusted, "the same definition is trusted here too")
}

func TestDeviceTransferWit(t *testing.T) {
	e := newDeviceEnv(t)
	phone := e.phone.s
	phone.phone = true
	door := witComputer(t, e)
	_, err := e.s.UpdateAccount(bg, e.acc.ID, AccountPatch{AIInstructions: ptr("Sign as Al.")})
	require.NoError(t, err)

	p, err := phone.ReceiveDeviceTransfer(bg, e.start(t).URL, "iPhone")
	require.NoError(t, err)
	assert.Equal(t, []any{urlHost(door.URL), "", true, 1}, []any{p.WitHost, p.WitReplaces, p.WitInstructions, p.WitSkills})
	assert.NotContains(t, fmt.Sprintf("%+v", p), witKey)
	assert.Empty(t, p.Lowered)
	w, err := phone.GetWitServer(bg)
	require.NoError(t, err)
	assert.Zero(t, w, "nothing changes before the user accepts")
	_, err = phone.ApplyDeviceTransfer(bg, p.ID, []string{e.acc.Email})
	require.NoError(t, err)
	checkWitMoved(t, phone, door)
	accs, err := phone.ListAccounts(bg)
	require.NoError(t, err)
	assert.Equal(t, "Sign as Al.", accs[0].AIInstructions)

	// The same code again brings nothing new.
	p, _ = e.setUp(t)
	assert.Empty(t, p.WitHost)

	// A profile follows the computer.
	_, err = e.s.UpdateAccount(bg, e.acc.ID, AccountPatch{AIInstructions: ptr("Sign as Alice.")})
	require.NoError(t, err)
	e.setUp(t)
	accs, err = phone.ListAccounts(bg)
	require.NoError(t, err)
	require.Len(t, accs, 1)
	assert.Equal(t, "Sign as Alice.", accs[0].AIInstructions)

	// A skill that the user changed on the phone is theirs; one they did not
	// follows the computer.
	md := func(text string) map[string][]byte {
		return map[string][]byte{"SKILL.md": []byte("---\nname: invoices\ndescription: Reads invoices\n---\n\n" + text)}
	}
	require.NoError(t, e.s.writeSkill(deviceSkill{Name: "invoices", Files: md("Second.")}))
	p, _ = e.setUp(t)
	assert.Equal(t, []string{urlHost(door.URL), urlHost(door.URL)}, []string{p.WitHost, p.WitReplaces})
	sk, err := phone.skill(bg, "invoices")
	require.NoError(t, err)
	assert.Equal(t, "Second.", sk.Body)
	require.NoError(t, phone.writeSkill(deviceSkill{Name: "invoices", Files: md("Mine.")}))
	require.NoError(t, e.s.writeSkill(deviceSkill{Name: "invoices", Files: md("Third.")}))
	e.setUp(t)
	sk, err = phone.skill(bg, "invoices")
	require.NoError(t, err)
	assert.Equal(t, "Mine.", sk.Body)

	// A computer without one takes none away.
	require.NoError(t, e.s.SetWitServer(bg, WitServer{}))
	p, _ = e.setUp(t)
	assert.Empty(t, p.WitHost)
	w, err = phone.GetWitServer(bg)
	require.NoError(t, err)
	assert.Equal(t, door.URL, w.URL)
}

// A second code to a phone in use adds Wit, and leaves the rest as it was.
func TestDeviceTransferAddsWitLater(t *testing.T) {
	e := newDeviceEnv(t)
	phone := e.phone.s
	phone.phone = true
	p, _ := e.setUp(t, e.acc.Email)
	assert.Empty(t, p.WitHost)
	st, err := phone.GetSettings(bg)
	require.NoError(t, err)
	st.ThreadView, st.RemoteImages, st.AIDelete = false, "ask", AIDeleteOff
	_, err = phone.SetSettings(bg, st)
	require.NoError(t, err)
	_, err = phone.CreateLabel(bg, LabelInput{Name: "Mine", Color: "red", Icon: "bill"})
	require.NoError(t, err)
	before, err := phone.ListLabels(bg)
	require.NoError(t, err)

	door := witComputer(t, e)
	p, res := e.setUp(t)
	assert.Empty(t, res.Added)
	assert.Equal(t, urlHost(door.URL), p.WitHost)
	assert.Equal(t, []string{"AIDelete"}, p.Lowered, "the user reads what gets looser")
	checkWitMoved(t, phone, door)
	st, err = phone.GetSettings(bg)
	require.NoError(t, err)
	assert.Equal(t, []any{false, "ask"}, []any{st.ThreadView, st.RemoteImages})
	after, err := phone.ListLabels(bg)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

// An older Godwit on either side: the sender without a Wit part, and a part
// with fields this build does not know.
func TestDeviceTransferWitOfAnotherVersion(t *testing.T) {
	e := newDeviceEnv(t)
	phone := e.phone.s
	phone.phone = true
	apply := func(raw string) (DeviceTransferPreview, error) {
		r := &receivedTransfer{id: "x", stop: func() bool { return true }}
		require.NoError(t, json.Unmarshal([]byte(raw), &r.payload))
		lowered, err := phone.fitDevicePayload(bg, &r.payload)
		if err != nil {
			return DeviceTransferPreview{}, err
		}
		p, err := phone.previewDevicePayload(bg, r, lowered)
		require.NoError(t, err)
		phone.devices.received = r
		_, err = phone.ApplyDeviceTransfer(bg, "x", nil)
		return p, err
	}
	_, err := apply(`{"from":"old","accounts":[]}`)
	require.NoError(t, err)
	w, err := phone.GetWitServer(bg)
	require.NoError(t, err)
	assert.Zero(t, w)

	p, err := apply(`{"from":"new","accounts":[],"wit":{"url":"https://wit.example","key":"` + witKey + `","default_model":"a","models":["a"],"later":[1],
		"settings":{"Masking":false,"AutoLabel":true,"SummaryMode":"open","MaskRules":[{"Kind":"EMAIL","Regex":"x+"}],"MaskAllow":["bob"]},
		"skills":[{"name":"../up","files":{"SKILL.md":""}},{"name":"bad","files":{"SKILL.md":"eA==","scripts/run.sh":"eA=="}}]}}`)
	require.NoError(t, err)
	assert.Equal(t, "wit.example", p.WitHost)
	assert.Equal(t, []string{"Masking"}, p.Lowered)
	st, err := phone.GetSettings(bg)
	require.NoError(t, err)
	assert.Equal(t, []any{true, false, SummaryOff}, []any{st.Masking, st.AutoLabel, st.SummaryMode}, "no payload turns masking off, nor anything on")
	assert.Equal(t, []MaskRule{{Kind: "OWN_EMAIL", Regex: "x+"}}, st.MaskRules)
	assert.NoDirExists(t, filepath.Join(phone.dataDir, "skills", "bad"))
	assert.NoDirExists(t, filepath.Join(phone.dataDir, "up"))

	for name, bad := range map[string]string{
		"plain http": `{"url":"http://wit.example","key":"` + witKey + `","default_model":"a","models":["a"]}`,
		"no key":     `{"url":"https://wit.example","default_model":"a","models":["a"]}`,
		"no model":   `{"url":"https://wit.example","key":"` + witKey + `","default_model":"b","models":["a"]}`,
	} {
		_, err := apply(`{"from":"x","accounts":[],"wit":` + bad + `}`)
		assert.ErrorIs(t, err, ErrDeviceTransferVersion, name)
	}
}

// The words and patterns that the user hides on the phone give way to the
// other device's: the preview says so, whoever made the code.
func TestDeviceTransferWitUnmasksNothingUnsaid(t *testing.T) {
	s := newMailContextService(t)
	s.phone = true
	st, err := s.GetSettings(bg)
	require.NoError(t, err)
	st.MaskWords, st.MaskRules = []string{"Harbour"}, []MaskRule{{Kind: "CASE", Regex: "C-[0-9]+"}}
	_, err = s.SetSettings(bg, st)
	require.NoError(t, err)
	for settings, want := range map[string][]string{
		`{}`:                                nil,
		`{"MaskWords":["Harbour","Plans"]}`: nil,
		`{"MaskWords":null}`:                {"Masking"},
		`{"MaskRules":[]}`:                  {"Masking"},
		`{"MaskWordsCase":true}`:            {"Masking"},
		`{"MaskWordsWhole":true}`:           {"Masking"},
		`{"MaskRules":[{"Kind":"CASE","Regex":"C"}]}`: {"Masking"},
	} {
		w := &deviceWit{URL: "https://wit.example", Key: witKey, DefaultModel: "a", Models: []string{"a"}}
		require.NoError(t, json.Unmarshal([]byte(settings), &w.Settings))
		_, lowered, err := s.fitWit(bg, w)
		require.NoError(t, err)
		assert.Equal(t, want, lowered, settings)
	}
}

// A set-up that stops before its end is not "all here already": the same code
// brings the rest.
func TestDeviceTransferWitGoesOn(t *testing.T) {
	e := newDeviceEnv(t)
	phone := e.phone.s
	phone.phone = true
	witComputer(t, e)
	p, _, err := e.s.gatherDevicePayload(bg)
	require.NoError(t, err)
	again := *p.Wit
	w, _, err := phone.fitWit(bg, p.Wit)
	require.NoError(t, err)
	require.NoError(t, phone.adoptWit(bg, *w)) // and the app is killed: no skills, no profiles
	w, _, err = phone.fitWit(bg, &again)
	require.NoError(t, err)
	require.NotNil(t, w)
	assert.NotEmpty(t, w.Skills)
}

// From the moment the phone has a server, whatever stops the app, no AI runs
// by itself there.
func TestWitServerComesQuiet(t *testing.T) {
	setFor(t, &onPhone, true)
	s := newMailContextService(t)
	door := wittest.Start(t, witKey)
	st, err := s.GetSettings(bg)
	require.NoError(t, err)
	require.True(t, st.AutoLabel, "on by default, for a device with a model")
	set, seen := keyringSet, false
	t.Cleanup(func() { keyringSet = set })
	keyringSet = func(service, user, v string) error {
		if user == s.witUser() {
			seen = true
			st, err := s.storedSettings(bg)
			assert.NoError(t, err)
			assert.False(t, st.AutoLabel, "a start after a stop here would label every new mail with the server's model")
		}
		return set(service, user, v)
	}
	require.NoError(t, s.SetWitServer(bg, WitServer{URL: door.URL, Key: witKey}))
	assert.True(t, seen)
}

// The app is killed as the user forgets the server: the next start ends it.
func TestWitServerForgottenHalfway(t *testing.T) {
	p := newWitPhone(t)
	_, err := p.s.db.Execute(bg, "DELETE FROM settings WHERE key = 'wit_server'") // forgetWit's first step
	require.NoError(t, err)
	p.restart(t)
	list, err := p.s.ListModelServices(bg)
	require.NoError(t, err)
	assert.Empty(t, list, "mail would still go to it")
	srv, err := p.s.witTools(bg)
	require.NoError(t, err)
	assert.Nil(t, srv)
	_, err = keychainGet(p.s.witUser())
	assert.ErrorIs(t, err, keyring.ErrNotFound)
}

// When its key cannot be saved, the phone's Wit is as it was.
func TestDeviceTransferWitUndone(t *testing.T) {
	e := newDeviceEnv(t)
	phone := e.phone.s
	phone.phone = true
	witComputer(t, e)
	was := wittest.Start(t, "old-key-0123456789")
	require.NoError(t, phone.SetWitServer(bg, WitServer{URL: was.URL, Key: was.Key}))
	require.NoError(t, phone.setWitInstructions(bg, "Mine."))
	p, err := phone.ReceiveDeviceTransfer(bg, e.start(t).URL, "iPhone")
	require.NoError(t, err)
	set := keyringSet
	t.Cleanup(func() { keyringSet = set })
	keyringSet = func(service, user, v string) error {
		if strings.Contains(user, "/mcp:") && strings.Contains(v, witKey) {
			return keyring.ErrSetDataTooBig
		}
		return set(service, user, v)
	}
	_, err = phone.ApplyDeviceTransfer(bg, p.ID, nil)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), witKey)
	keyringSet = set
	w, _, err := phone.witServer(bg)
	require.NoError(t, err)
	assert.Equal(t, []string{was.URL, was.Key}, []string{w.URL, w.Key})
	assert.Contains(t, phone.instructionsBlock(bg), "Mine.")
	list, err := phone.ListModelServices(bg)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, was.URL+"/v1", list[0].BaseURL)
	srv, err := phone.witTools(bg)
	require.NoError(t, err)
	assert.Equal(t, []any{was.URL + "/mcp", true, true}, []any{srv.URL, srv.Granted, srv.Enabled})
}

// A server on the computer itself is of no use to the phone.
func TestDeviceTransferLeavesALoopbackWit(t *testing.T) {
	s := newMailContextService(t)
	door := wittest.Start(t, witKey)
	require.NoError(t, s.SetWitServer(bg, WitServer{URL: door.URL, Key: witKey}))
	p, _, err := s.gatherDevicePayload(bg)
	require.NoError(t, err)
	assert.Nil(t, p.Wit)
}
