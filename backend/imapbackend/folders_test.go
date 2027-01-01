package imapbackend

import (
	"slices"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/backend"
)

// A role marked SPECIAL-USE beats the same role guessed from a name.
func TestRoles(t *testing.T) {
	list := []*imap.ListData{
		{Mailbox: "INBOX", Delim: '/'},
		{Mailbox: "Sent Messages", Delim: '/'},
		{Mailbox: "[Gmail]/已发邮件", Delim: '/', Attrs: []imap.MailboxAttr{imap.MailboxAttrSent}},
		{Mailbox: "[Gmail]/已加星标", Delim: '/', Attrs: []imap.MailboxAttr{imap.MailboxAttrFlagged}},
		{Mailbox: "[Gmail]/重要", Delim: '/', Attrs: []imap.MailboxAttr{imap.MailboxAttrImportant}},
		{Mailbox: "Trash", Delim: '/'},
	}
	want := []backend.Role{"inbox", "", "sent", "flagged", "", "trash"}
	if got := Roles(list); !slices.Equal(got, want) {
		t.Fatalf("roles %q, want %q", got, want)
	}
	list[2].Attrs = append(list[2].Attrs, imap.MailboxAttrNoSelect) // the marked one unusable: the guess stands
	want = []backend.Role{"inbox", "sent", "sent", "flagged", "", "trash"}
	if got := Roles(list); !slices.Equal(got, want) {
		t.Fatalf("roles %q, want %q", got, want)
	}
}

func TestFolderPlaces(t *testing.T) {
	noselect := []imap.MailboxAttr{imap.MailboxAttrNoSelect}
	for name, c := range map[string]struct {
		list []*imap.ListData
		want []string
	}{
		"at the top, or under INBOX": {[]*imap.ListData{{Mailbox: "INBOX", Delim: '.'}, {Mailbox: "INBOX.Sent", Delim: '.'}}, []string{"Later", "INBOX.Later"}},
		"Proton Mail Bridge": {[]*imap.ListData{{Mailbox: "INBOX", Delim: '/'}, {Mailbox: "Folders", Delim: '/', Attrs: noselect},
			{Mailbox: "Labels", Delim: '/', Attrs: noselect}, {Mailbox: "Folders/Later on", Delim: '/'}}, []string{"Folders/Later"}},
		"a user's own Folders":  {[]*imap.ListData{{Mailbox: "INBOX", Delim: '/'}, {Mailbox: "Folders", Delim: '/'}}, []string{"Later", "INBOX/Later"}},
		"a server with no tree": {[]*imap.ListData{{Mailbox: "INBOX"}}, []string{"Later"}},
	} {
		if got := folderPlaces(c.list, "Later"); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		if f, ok := namedFolder(c.list, "Later"); ok {
			t.Errorf("%s: found %q", name, f.Name)
		}
	}
	f, ok := namedFolder([]*imap.ListData{{Mailbox: "Folders/Later", Delim: '/'}}, "Later")
	if !ok || f.Ref != "Folders/Later" {
		t.Errorf("named: %+v %v", f, ok)
	}
}
