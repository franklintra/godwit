package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/archivetest"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/mcptoken"
	"github.com/godwit-email/godwit/internal/syncserver"
	"github.com/godwit-email/godwit/rpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

type bearerTransport string

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	r.Header.Set("User-Agent", "test-agent/1.0")
	return http.DefaultTransport.RoundTrip(r)
}

// A program's own Godwit, from its command line to a draft on the user's
// computer and back.
func TestPeer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	store, err := syncserver.Open(ctx, t.TempDir(), 1<<30)
	require.NoError(t, err)
	server := httptest.NewServer(syncserver.NewServer(ctx, store))
	t.Cleanup(func() { server.CloseClientConnections(); cancel(); server.Close(); store.Close() })
	archive := archivetest.Start(t, "archive-key", archivetest.Mail{ID: 41, MessageID: "<q1@example.com>", Account: "alice@example.org", From: "bob@example.com", FromName: "Bob",
		To: []string{"alice@example.org"}, References: []string{"<q0@example.com>"}, Subject: "A question", Text: "When do we meet?", Date: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)})

	// The user's computer starts the account, and makes a key for the program.
	env := coretest.New(t, coretest.WithoutAutoSync())
	mac, acc := env.Svc, env.AddAccount(t, "alice@example.org").ID
	sig, err := mac.CreateSignature(ctx, "Alice")
	require.NoError(t, err)
	html := "Alice, by hand"
	_, err = mac.UpdateSignature(ctx, sig.ID, core.SignaturePatch{HTML: &html})
	require.NoError(t, err)
	_, err = mac.UpdateAccount(ctx, acc, core.AccountPatch{SignatureID: &sig.ID})
	require.NoError(t, err)
	code, _, err := store.Enrol(ctx, syncserver.Scopes, false)
	require.NoError(t, err)
	_, err = mac.JoinSyncAccount(ctx, server.URL, syncserver.KeyPrefix+code, "Mac")
	require.NoError(t, err)
	require.NoError(t, mac.SyncAccountNow(ctx))
	inv, err := mac.InviteSyncDevice(ctx, true)
	require.NoError(t, err)

	dir, port := shortDir(t), freeTCPPort(t)
	pctx, stop := context.WithCancel(ctx)
	done := make(chan int, 1)
	errs := &syncBuf{}
	go func() {
		done <- run(pctx, []string{"--headless", "--peer", "--program", "Hermes", "--mcp-port", strconv.Itoa(port), "--data-dir", dir}, nil, &syncBuf{}, errs)
	}()
	t.Cleanup(func() { stop(); <-done })
	c := dialWait(t, dir)
	peer := func(stdin string, args ...string) (int, string) {
		out := &syncBuf{}
		n := run(ctx, append([]string{"peer", "--data-dir", dir}, args...), strings.NewReader(stdin), out, errs)
		return n, out.String()
	}
	n, _ := peer("nonsense\n", "join", "--url", server.URL)
	require.Equal(t, 1, n)
	n, _ = peer(inv.Key+"\n", "join", "--url", server.URL, "--name", "Hermes")
	require.Zero(t, n, errs.String())
	n, _ = peer("archive-key\n", "archive", "--url", archive.URL)
	require.Zero(t, n, errs.String())
	n, out := peer("", "status")
	require.Zero(t, n)
	require.Contains(t, out, `"alice@example.org"`)
	require.Contains(t, out, `"on": true`)
	require.NotContains(t, out+errs.String(), inv.Key)

	devices, err := mac.ListSyncDevices(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"Hermes", "program"}, []string{devices[1].Program, devices[1].Kind})

	token, err := mcptoken.Load(mcptoken.Path(dir))
	require.NoError(t, err)
	var session *mcp.ClientSession
	require.Eventually(t, func() bool {
		session, err = mcp.NewClient(&mcp.Implementation{Name: "some-agent", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
			Endpoint: fmt.Sprintf("http://127.0.0.1:%d/mcp", port), HTTPClient: &http.Client{Transport: bearerTransport(token)}}, nil)
		return err == nil
	}, 10*time.Second, 50*time.Millisecond)
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	require.NoError(t, err)
	var names []string
	for _, x := range tools.Tools {
		names = append(names, x.Name)
		require.NotContains(t, strings.ToLower(x.Description), "send_immediately")
	}
	slices.Sort(names)
	require.Equal(t, []string{"add_draft_attachment", "add_draft_image", "create_draft", "delete_draft", "draft_forward", "draft_reply", "get_draft", "list_accounts", "list_drafts", "update_draft"}, names)
	call := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		require.NoError(t, err)
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}
	text, bad := call("list_accounts", nil)
	require.False(t, bad, text)
	require.Contains(t, text, "alice@example.org")

	for i, args := range []map[string]any{{"archive_id": 41, "body": "Tomorrow at nine."}, {"rfc822_message_id": "<q1@example.com>", "body": "Or at ten."}} {
		text, bad = call("draft_reply", args)
		require.False(t, bad, "%d: %s", i, text)
	}
	text, bad = call("draft_reply", map[string]any{"body": "x"})
	require.True(t, bad)
	text, bad = call("create_draft", map[string]any{"to": []string{"carol@example.com"}, "subject": "Lunch", "body": "Are you free?"})
	require.False(t, bad, text)

	// They show on the computer, as Hermes's, signed and in their conversation.
	var drafts []core.Draft
	require.Eventually(t, func() bool {
		require.NoError(t, mac.SyncAccountNow(ctx))
		drafts, err = mac.ListDrafts(ctx, acc)
		require.NoError(t, err)
		return len(drafts) == 3
	}, 15*time.Second, 100*time.Millisecond)
	counts, err := mac.ProgramDraftCounts(ctx)
	require.NoError(t, err)
	require.Equal(t, []core.ProgramDrafts{{Program: "Hermes", Count: 3}}, counts)
	for _, d := range drafts {
		require.True(t, d.FromProgram)
		require.Equal(t, "Hermes", d.Program)
		require.Contains(t, d.HTML, "by hand", "the account's signature")
		if d.Mode == "reply" {
			require.Equal(t, []string{"Bob <bob@example.com>"}, d.To)
			require.Equal(t, "Re: A question", d.Subject)
			require.Contains(t, d.HTML, "When do we meet?")
		}
	}

	// What he changes reaches the program, whose old revision is refused.
	i := slices.IndexFunc(drafts, func(d core.Draft) bool { return d.Subject == "Lunch" })
	lunch := drafts[i]
	lunch.HTML = strings.Replace(lunch.HTML, "Are you free?", "Are you free on Monday?", 1)
	_, err = mac.SaveDraft(ctx, lunch)
	require.NoError(t, err)
	require.NoError(t, mac.SyncAccountNow(ctx))
	var id int64
	require.Eventually(t, func() bool {
		var l []core.Draft
		require.NoError(t, c.Call(ctx, "ListDrafts", &l, 1))
		for _, d := range l {
			if d.Subject == "Lunch" && strings.Contains(d.HTML, "on Monday") {
				id = d.ID
			}
		}
		return id != 0
	}, 15*time.Second, 50*time.Millisecond)
	text, bad = call("update_draft", map[string]any{"draft_id": id, "revision": 1, "body": "x"})
	require.True(t, bad)
	require.Contains(t, text, "read it again")

	// It sends nothing, whoever asks.
	full, err := rpc.Dial(dir, rpc.RoleFull, "test", nil)
	require.NoError(t, err)
	defer full.Close()
	require.ErrorContains(t, full.Call(ctx, "Send", nil, id), "the user sends them")
	require.Error(t, full.Call(ctx, "SyncNow", nil, 1))
	require.NoFileExists(t, filepath.Join(dir, "outbox"))
	_, err = mac.DraftArchivedAnswer(ctx, core.ArchivedAnswer{ArchiveID: 41, Mode: "reply"})
	require.ErrorIs(t, err, core.ErrPeerOnly)
	if b, err := os.ReadFile("/proc/self/status"); err == nil && testing.Verbose() {
		t.Log(strings.Join(slices.DeleteFunc(strings.Split(string(b), "\n"), func(l string) bool { return !strings.HasPrefix(l, "VmRSS") }), ""))
	}
}
