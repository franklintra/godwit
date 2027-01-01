package core

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/internal/testllm"
	"github.com/stretchr/testify/require"
)

// TestWitSequences writes the events of scripted runs, with the conversation as
// it is saved after each, for the phone's tests (GodwitKit's WitTalkTests):
//
//	GODWIT_WIT_SEQUENCES=ios/GodwitKit/Tests/GodwitKitTests/Fixtures/wit.json go test ./core -run TestWitSequences
//
// Run it again when the events of a run change.
func TestWitSequences(t *testing.T) {
	path := os.Getenv("GODWIT_WIT_SEQUENCES")
	e := newAssistEnv(t)
	conv := e.askConv(t)
	sub, stop := e.s.SubscribeConversation(conv.ID)
	defer stop()
	type step struct {
		Name   string
		Events []WitEvent
		After  Conversation
	}
	var steps []step
	// until reads what a run sends up to its end.
	until := func(name string) []WitEvent {
		t.Helper()
		var evs []WitEvent
		for {
			select {
			case ev := <-sub:
				evs = append(evs, ev)
				if !ev.Ends {
					continue
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("%s: no end after %d events", name, len(evs))
			}
			// The run is let go of right after its end is told.
			require.Eventually(t, func() bool {
				c, err := e.s.GetConversation(t.Context(), conv.ID)
				return err == nil && !c.Answering
			}, 10*time.Second, 5*time.Millisecond)
			c, err := e.s.GetConversation(t.Context(), conv.ID)
			require.NoError(t, err)
			steps = append(steps, step{name, evs, c})
			return evs
		}
	}
	go_ := func(ch <-chan WitEvent, err error) {
		t.Helper()
		require.NoError(t, err)
		go func() {
			for range ch {
			}
		}()
	}
	call := func(name, args string) testllm.Turn {
		return testllm.Turn{Calls: []testllm.Call{{Name: name, Args: args}}}
	}

	search := call("search_mail", `{"query":"harbour"}`)
	search.Text, search.Think = []string{"Je ", "cherche."}, []string{"**Le port**\n", "Il faut chercher."}
	e.srv.Script(search, testllm.Turn{Text: []string{"Vendredi, ", "au port <mail id=\"1\"/>."}})
	go_(e.s.AskWith(t.Context(), conv.ID, "Quand ?", []int64{e.msg}))
	until("search")

	two := testllm.Turn{Calls: []testllm.Call{
		{Name: "create_draft", Args: `{"to":["Carol <carol@y.example>"],"subject":"Vendredi","html":"<p>Bonjour</p>"}`},
		{Name: "unstar_mail", Args: `{"ids":[1]}`}}}
	e.srv.Script(testllm.Turn{Text: []string{"Je prépare."}, Calls: two.Calls})
	go_(e.s.Ask(t.Context(), conv.ID, "Écris à Carol"))
	evs := until("interrupted")
	as := evs[len(evs)-1].Approvals
	require.Len(t, as, 2)
	e.srv.Script(testllm.Turn{Text: []string{"C'est ", "prêt."}})
	require.NoError(t, e.s.ResolveApproval(t.Context(), as[0].ID, true))
	require.NoError(t, e.s.ResolveApproval(t.Context(), as[1].ID, false))
	until("resumed")

	e.srv.Script(testllm.Turn{Text: []string{"À moitié"}, Hang: true})
	ch, err := e.s.Ask(t.Context(), conv.ID, "Stop ?")
	run := <-ch
	go_(ch, err)
	require.Equal(t, "text", (<-ch).Kind)
	require.NoError(t, e.s.CancelRun(t.Context(), run.RunID))
	until("stopped")

	e.srv.Script(testllm.Turn{Status: 401})
	go_(e.s.Ask(t.Context(), conv.ID, "Et là ?"))
	until("failed")

	c, err := e.s.GetConversation(t.Context(), conv.ID)
	require.NoError(t, err)
	e.srv.Script(testllm.Turn{Text: []string{"Autrement."}})
	go_(e.s.AskAgain(t.Context(), conv.ID, c.Turns[1].ID, "Écris plutôt à Dan", nil))
	until("again")

	if path == "" {
		return
	}
	b, err := json.MarshalIndent(steps, "", " ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(b, '\n'), 0o644))
}
