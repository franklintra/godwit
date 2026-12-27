package mcpserver_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// list_accounts names the SimpleLogin aliases each account can send from,
// and create_draft's from takes one (ADR 0053): the draft goes from the
// alias, through an account that is one of its mailboxes.
func TestMCPCreateDraftFromSimpleLoginAlias(t *testing.T) {
	e := coretest.New(t, coretest.WithoutAutoSync())
	acc := e.AddAccount(t, "alice@example.com")
	ctx := t.Context()
	sl := simplelogintest.Start(t, "sl-key-0123456789", "alice@example.com", "other@example.com")
	sl.AddAlias("shop.cat@sl.example", "Shop", "alice@example.com")
	sl.AddAlias("elsewhere@sl.example", "", "other@example.com")
	_, err := e.Svc.SetSimpleLogin(ctx, core.SimpleLoginSetup{Enabled: true, BaseURL: sl.URL, APIKey: sl.Key})
	require.NoError(t, err)
	cs, _ := bridge(t, e)
	accounts := ok(t, cs, "list_accounts", nil)
	assert.Contains(t, accounts, "sends from SimpleLogin alias shop.cat@sl.example")
	assert.NotContains(t, accounts, "elsewhere@sl.example", "no account of Godwit is its mailbox")

	text := ok(t, cs, "create_draft", map[string]any{"to": []string{"bob@example.com"}, "subject": "hello", "body": "hi", "from": "shop.cat@sl.example"})
	var n int64
	_, err = fmt.Sscanf(text[strings.Index(text, "draft "):], "draft %d · account", &n)
	require.NoError(t, err)
	d, err := e.Svc.GetDraft(ctx, n)
	require.NoError(t, err)
	assert.Equal(t, acc.ID, d.AccountID)
	assert.Equal(t, "shop.cat@sl.example", d.SimpleLoginAlias)

	text, isErr := call(t, cs, "create_draft", map[string]any{"to": []string{"bob@example.com"}, "subject": "x", "body": "x", "from": "elsewhere@sl.example"})
	assert.True(t, isErr, text)
}

// list_accounts gives an account's last used aliases and counts the others;
// all_aliases lists every one.
func TestMCPListAccountsManyAliases(t *testing.T) {
	e := coretest.New(t, coretest.WithoutAutoSync())
	e.AddAccount(t, "alice@example.com")
	sl := simplelogintest.Start(t, "sl-key-0123456789", "alice@example.com")
	for i := range 8 {
		sl.AddAlias(fmt.Sprintf("shop%d@sl.example", i), "", "alice@example.com")
	}
	_, err := e.Svc.SetSimpleLogin(t.Context(), core.SimpleLoginSetup{Enabled: true, BaseURL: sl.URL, APIKey: sl.Key})
	require.NoError(t, err)
	cs, _ := bridge(t, e)
	short := ok(t, cs, "list_accounts", nil)
	assert.Equal(t, 5, strings.Count(short, "sends from SimpleLogin alias"), short)
	assert.Contains(t, short, "  and 3 more SimpleLogin aliases (all_aliases: true lists them)\n")
	all := ok(t, cs, "list_accounts", map[string]any{"all_aliases": true})
	assert.Equal(t, 8, strings.Count(all, "sends from SimpleLogin alias"), all)
	assert.NotContains(t, all, "more SimpleLogin aliases")
}
