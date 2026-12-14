package coretest_test

import (
	"bytes"
	"net"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/internal/testoauth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// outlookIMAP adds alice@outlook.com as an Outlook account receiving over IMAP
// (im) and sending over SMTP, signed in with scope. The IMAP server refuses
// every token while refuse is set.
func outlookIMAP(t *testing.T, e *coretest.Env, oa *testoauth.Server, scope string) (core.Account, *testmail.IMAP, *testmail.Inbox, *atomic.Bool) {
	t.Helper()
	refuse := new(atomic.Bool)
	im := testmail.StartIMAP(t, testmail.WithXOAuth2Func(func(tok string) bool { return !refuse.Load() && oa.ValidAccess(tok) }))
	smtpAddr, sent := testmail.StartSMTP(t, testmail.WithXOAuth2Func(oa.ValidAccess))
	ih, ipStr, _ := net.SplitHostPort(im.Addr)
	ip, _ := strconv.Atoi(ipStr)
	sh, spStr, _ := net.SplitHostPort(smtpAddr)
	sp, _ := strconv.Atoi(spStr)
	oa.GrantScope(scope)
	acc, err := e.Svc.AddAccount(t.Context(), core.AccountInput{
		Email:       "alice@outlook.com",
		Provider:    "outlook",
		OAuthFlowID: completeOAuth(t, e.Svc, oa, "alice@outlook.com"),
		Receiving:   core.Server{Protocol: auth.IMAP, Host: ih, Port: ip, Security: core.SecurityNone},
		Sending:     core.Server{Protocol: auth.SMTP, Host: sh, Port: sp, Security: core.SecurityNone},
	})
	require.NoError(t, err)
	return acc, im, sent, refuse
}

func accountOf(t *testing.T, e *coretest.Env, id int64) core.Account {
	t.Helper()
	accs, err := e.Svc.ListAccounts(t.Context())
	require.NoError(t, err)
	i := slices.IndexFunc(accs, func(a core.Account) bool { return a.ID == id })
	require.GreaterOrEqual(t, i, 0)
	return accs[i]
}

func folderNamed(t *testing.T, e *coretest.Env, accountID int64, name string) core.Folder {
	t.Helper()
	fs, err := e.Svc.ListFolders(t.Context(), accountID)
	require.NoError(t, err)
	for _, f := range fs {
		if f.Name == name {
			return f
		}
	}
	require.Failf(t, "no folder", "%q in %+v", name, fs)
	return core.Folder{}
}

// An Outlook account on IMAP whose server refuses it switches to Microsoft
// Graph in place: its folders, messages, a reply draft and a queued send keep
// their rows, the Graph round finds the mail by Message-ID instead of
// downloading it again, and the queued send goes out through Graph.
func TestOutlookSwitchesFromIMAPToGraph(t *testing.T) {
	e := coretest.New(t, coretest.WithoutAutoSync())
	oa := setupOutlookOAuth(t)
	acc, im, smtpIn, refuse := outlookIMAP(t, e, oa, outlookTestScopes+" Mail.ReadWrite Mail.Send")

	welcome := coretest.Msg("bob@example.com", "alice@outlook.com", "Welcome aboard", "kept over the switch", coretest.MessageID("w1@example.com"))
	plan := coretest.Msg("carol@example.com", "alice@outlook.com", "Project plan", "in a folder of its own", coretest.MessageID("p1@example.com"))
	report := coretest.Msg("alice@outlook.com", "dave@example.com", "Weekly report", "sent earlier", coretest.MessageID("s1@example.com"))
	archived := coretest.Msg("gina@example.com", "alice@outlook.com", "Archive me", "moved while IMAP refused", coretest.MessageID("a1@example.com"))
	filed := coretest.Msg("hank@example.com", "alice@outlook.com", "File me later", "moved right after the switch", coretest.MessageID("f1@example.com"))
	gone := coretest.Msg("frank@example.com", "alice@outlook.com", "Old news", "deleted on the server before the switch", coretest.MessageID("o1@example.com"))
	require.NoError(t, im.User.Create("Projects", nil))
	for _, m := range []struct {
		folder string
		raw    []byte
	}{{"INBOX", welcome}, {"INBOX", archived}, {"INBOX", filed}, {"Projects", plan}, {"Sent", report}, {"Trash", gone}} {
		_, err := im.User.Append(m.folder, bytes.NewReader(m.raw), &imap.AppendOptions{})
		require.NoError(t, err)
	}
	require.NoError(t, e.Svc.SyncNow(t.Context(), acc.ID))
	welcomeID, planID, reportID := searchOne(t, e, acc.ID, "Welcome").ID, searchOne(t, e, acc.ID, "Project plan").ID, searchOne(t, e, acc.ID, "Weekly report").ID
	archivedID := searchOne(t, e, acc.ID, "Archive me").ID
	filedID := searchOne(t, e, acc.ID, "File me later").ID
	searchOne(t, e, acc.ID, "Old news")
	inbox, sentF, projects := graphFolderID(t, e, acc.ID, "inbox"), graphFolderID(t, e, acc.ID, "sent"), folderNamed(t, e, acc.ID, "Projects").ID

	reply, err := e.Svc.NewDraft(t.Context(), acc.ID, "reply", welcomeID)
	require.NoError(t, err)
	queued, err := e.Svc.NewDraft(t.Context(), acc.ID, "new", 0)
	require.NoError(t, err)
	queued.To, queued.Subject, queued.HTML = []string{"erin@example.com"}, "Queued before the switch", "<p>through Graph</p>"
	_, err = e.Svc.SaveDraft(t.Context(), queued)
	require.NoError(t, err)
	require.NoError(t, e.Svc.Send(t.Context(), queued.ID)) // waits out the undo window in the outbox

	// Outlook's IMAP refuses the sign-in (#981).
	refuse.Store(true)
	oa.RevokeAccess()
	require.Error(t, e.Svc.SyncNow(t.Context(), acc.ID))
	acc = accountOf(t, e, acc.ID)
	require.Equal(t, "reauth_required", acc.Status)
	require.Equal(t, "auth_rejected", acc.StatusDetail)
	// A move queued meanwhile never reaches IMAP.
	require.NoError(t, e.Svc.Move(t.Context(), []int64{archivedID}, graphFolderID(t, e, acc.ID, "archive")))

	// The same mailbox over Graph.
	srv := testmail.StartGraph(t)
	srv.SetTokenValidator(oa.ValidAccess)
	welcomeGID := srv.Deliver("INBOX", welcome)
	srv.Deliver("INBOX", archived)
	filedGID := srv.Deliver("INBOX", filed)
	srv.Deliver("Projects", plan)
	srv.Deliver("Sent Items", report)
	core.SetGraphSlotForTest(t, graphInput(t, srv, "alice@outlook.com", "").Receiving)
	oa.GrantScope("Mail.ReadWrite Mail.Send offline_access") // what Microsoft answers a refresh for Graph

	acc, err = e.Svc.SwitchToGraph(t.Context(), acc.ID)
	require.NoError(t, err)
	assert.Equal(t, auth.Graph, acc.Receiving.Protocol)
	assert.Equal(t, auth.Graph, acc.Sending.Protocol)
	assert.Equal(t, "ok", acc.Status)
	assert.Empty(t, acc.StatusDetail)
	// Read before the Graph round found it: the change waits for it, not a conflict.
	require.NoError(t, e.Svc.SetFlags(t.Context(), []int64{welcomeID}, []string{`\Seen`}, nil))
	// Moved before the Graph round found it: its Inbox location goes (ShowIn), the move waits.
	require.NoError(t, e.Svc.Move(t.Context(), []int64{filedID}, graphFolderID(t, e, acc.ID, "archive")))
	e.AdvanceClock(time.Minute) // due at the round's first push, before its fetch

	require.NoError(t, e.Svc.SyncNow(t.Context(), acc.ID))
	require.NoError(t, e.Svc.SyncNow(t.Context(), acc.ID)) // pushes what waited
	_, read, _, _, ok := srv.MessageState(welcomeGID)
	require.True(t, ok)
	assert.True(t, read, "isRead written back to Graph")
	assert.Equal(t, inbox, graphFolderID(t, e, acc.ID, "inbox"), "the inbox keeps its row")
	assert.Equal(t, sentF, graphFolderID(t, e, acc.ID, "sent"))
	assert.Equal(t, "Sent Items", folderNamed(t, e, acc.ID, "Sent Items").Name)
	assert.Equal(t, projects, folderNamed(t, e, acc.ID, "Projects").ID)
	assert.Equal(t, welcomeID, searchOne(t, e, acc.ID, "Welcome").ID, "found by Message-ID, not downloaded again")
	assert.Equal(t, planID, searchOne(t, e, acc.ID, "Project plan").ID)
	assert.Equal(t, reportID, searchOne(t, e, acc.ID, "Weekly report").ID)
	assert.Equal(t, archivedID, searchOne(t, e, acc.ID, "Archive me").ID, "the conflicted move keeps the message's row")
	inFolder := func(role string, id int64) bool {
		page, err := e.Svc.ListMessages(t.Context(), core.View{FolderID: graphFolderID(t, e, acc.ID, role)}, "", 200)
		require.NoError(t, err)
		return slices.ContainsFunc(page.Items, func(m core.MessageSummary) bool { return m.ID == id })
	}
	assert.True(t, inFolder("inbox", archivedID), "back where the server has it")
	assert.False(t, inFolder("archive", archivedID), "not also where the conflicted move put it")
	assert.Equal(t, filedID, searchOne(t, e, acc.ID, "File me later").ID, "moved after the switch: adopted, not downloaded again")
	filedAt, _, _, _, ok := srv.MessageState(filedGID)
	require.True(t, ok)
	assert.Equal(t, srv.Folder("Archive"), filedAt, "the move pushed through Graph")
	ms, err := e.Svc.Search(t.Context(), acc.ID, "Old news", 10)
	require.NoError(t, err)
	assert.Empty(t, ms, "mail the Graph round did not find is gone, as on any server")
	d, err := e.Svc.GetDraft(t.Context(), reply.ID)
	require.NoError(t, err)
	assert.Equal(t, welcomeID, d.SourceMessageID, "the reply draft still answers its message")

	e.AdvanceClock(core.UndoSendWindow)
	require.NoError(t, e.Svc.SyncNow(t.Context(), acc.ID))
	require.Len(t, srv.Sent(), 1, "the queued send goes through Graph")
	assert.Contains(t, string(srv.Sent()[0].Raw), "Queued before the switch")
	assert.Empty(t, smtpIn.Messages(), "not through SMTP")
	out, err := e.Svc.ListOutbox(t.Context(), acc.ID)
	require.NoError(t, err)
	assert.Empty(t, out)
}

// A sign-in from before Godwit asked for Graph's Mail.ReadWrite cannot switch:
// ErrGraphConsent, and the account stays on IMAP until it signs in again.
func TestOutlookSwitchToGraphNeedsConsent(t *testing.T) {
	e := coretest.New(t, coretest.WithoutAutoSync())
	oa := setupOutlookOAuth(t)
	acc, _, _, _ := outlookIMAP(t, e, oa, outlookTestScopes)
	srv := testmail.StartGraph(t)
	srv.SetTokenValidator(oa.ValidAccess)
	core.SetGraphSlotForTest(t, graphInput(t, srv, "alice@outlook.com", "").Receiving)

	_, err := e.Svc.SwitchToGraph(t.Context(), acc.ID)
	require.ErrorIs(t, err, core.ErrGraphConsent)
	acc = accountOf(t, e, acc.ID)
	assert.Equal(t, auth.IMAP, acc.Receiving.Protocol)
	assert.Equal(t, "ok", acc.Status)
	require.NoError(t, e.Svc.SyncNow(t.Context(), acc.ID), "IMAP still works")

	oa.GrantScope("Mail.ReadWrite Mail.Send offline_access")
	require.NoError(t, e.Svc.Reauthorize(t.Context(), acc.ID, completeOAuth(t, e.Svc, oa, "alice@outlook.com")))
	acc, err = e.Svc.SwitchToGraph(t.Context(), acc.ID)
	require.NoError(t, err)
	assert.Equal(t, auth.Graph, acc.Receiving.Protocol)
	require.NoError(t, e.Svc.SyncNow(t.Context(), acc.ID))
}
