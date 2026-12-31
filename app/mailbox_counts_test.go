package app

import (
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/stretchr/testify/require"
)

func TestSidebarOverlappingAliases(test *testing.T) {
	for _, source := range []string{"SimpleLogin", "AppleRelay"} {
		test.Run(source, func(test *testing.T) {
			tester, accounts := mailHarness(test, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com", "carol@example.com")
			recipient := accounts[1]
			view := core.SimpleLoginView
			first, second := "shop@sl.example", "work@sl.example"
			from := "bob_at_example_org_x@" + simplelogintest.ReverseDomain
			if source == "AppleRelay" {
				view = core.AppleRelayView
				first, second = "shop@icloud.com", "work@icloud.com"
				from = "bob_at_example_org_k3v9q2xw7p_a1b2c3d4@privaterelay.appleid.com"
			} else {
				server := simplelogintest.Start(test, "sl-key-0123456789", accounts[0].Email)
				server.AddAlias(first, "", accounts[0].Email)
				server.AddAlias(second, "", accounts[0].Email)
				_, err := tester.env.Svc.SetSimpleLogin(test.Context(), core.SimpleLoginSetup{Enabled: true, BaseURL: server.URL, APIKey: server.Key})
				require.NoError(test, err)
			}
			put := func(alias, subject string, options ...coretest.MsgOption) {
				headers := "X-SimpleLogin-Type: Forward\r\nX-SimpleLogin-Envelope-To: " + alias + "\r\n"
				if source == "AppleRelay" {
					headers = "Authentication-Results: mx.receiver.test; dmarc=pass header.from=privaterelay.appleid.com\r\n"
				}
				tester.put(recipient, "INBOX", append([]byte(headers), coretest.Msg(from, alias, subject, "body", options...)...))
			}
			put(first, "Order", coretest.MessageID("order@x"))
			put(second, "Re: Order", coretest.InReplyTo("order@x"))
			put(second, "Separate")
			tester.syncNow(accounts[0])
			tester.syncNow(recipient)
			page := tester.app.mail
			whole := view(recipient.ID, "")
			tester.waitMail("the forwarding mailbox under its receiving account", func() bool {
				_, found := page.viewUnread(whole)
				return found && page.inboxUnread() == 3 && tester.app.maskedUnread() == 3
			})
			_, elsewhere := page.viewUnread(view(accounts[0].ID, ""))
			require.False(test, elsewhere)
			tester.app.navigate(Route{Page: PageMail, View: whole})
			tester.waitMail("the two aliases and their conversations", func() bool {
				return tester.app.route.View == whole && len(tester.items()) == 2
			})
			check := func(total, shop, work int) {
				test.Helper()
				for alias, want := range map[string]int{"": total, first: shop, second: work} {
					got, found := page.viewUnread(view(recipient.ID, alias))
					require.True(test, found, alias)
					require.Equal(test, want, got, alias)
				}
				_, subtitle := page.Title()
				require.Equal(test, unreadSub(total), subtitle)
			}
			check(3, 2, 3)
			page.markViewAsRead(view(recipient.ID, first))
			tester.waitMail("only the separate message unread", func() bool { return page.inboxUnread() == 1 })
			check(1, 0, 1)
		})
	}
}
