package imapbackend

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
)

// While the first mail of a folder is fetched ("1:*"), another one comes and a
// client changes its flags: the server says so in a FETCH of its own, which holds
// nothing else. That one is no mail without a sender and a subject: the next
// round fetches it whole.
func TestUnsolicitedFetchIsNoNewMail(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	section := regexp.MustCompile(`BODY\.PEEK\[([^\]]*)\](<[0-9]+)?`)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		w := func(s string) { c.Write([]byte(s + "\r\n")) }
		w("* OK [CAPABILITY IMAP4rev1] ready")
		r := bufio.NewReader(c)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			f := strings.Fields(line)
			tag, verb := f[0], strings.ToUpper(strings.Join(f[1:min(len(f), 3)], " "))
			switch {
			case strings.HasPrefix(verb, "LOGIN"):
				w(tag + " OK [CAPABILITY IMAP4rev1] logged in")
				continue
			case strings.HasPrefix(verb, "LOGOUT"):
				return
			case strings.HasPrefix(verb, "LIST"):
				w(`* LIST () "/" INBOX`)
			case strings.HasPrefix(verb, "SELECT"), strings.HasPrefix(verb, "EXAMINE"):
				w("* 1 EXISTS")
				w("* OK [UIDVALIDITY 1] ok")
				w("* OK [UIDNEXT 2] ok")
			case verb == "UID SEARCH":
				w("* SEARCH 1")
			case !strings.Contains(line, "BODY"):
				w(`* 1 FETCH (UID 1 FLAGS ())`)
			default:
				if strings.HasPrefix(f[2], "1:*") {
					w("* 2 EXISTS")
					w(`* 2 FETCH (UID 2 FLAGS (\Seen))`)
				}
				body := "hello"
				if strings.Contains(line, "HEADER") {
					body = "From: Bob <bob@example.com>\r\nSubject: two\r\nMessage-ID: <two@x>\r\n\r\n"
				}
				items := `UID 1 FLAGS () RFC822.SIZE 90 INTERNALDATE "05-Oct-2026 09:00:00 +0000" BODYSTRUCTURE ("TEXT" "PLAIN" NIL NIL NIL "7BIT" 5 1 NIL NIL NIL NIL)`
				if m := section.FindStringSubmatch(line); m != nil {
					at := ""
					if m[2] != "" {
						at = m[2] + ">"
					}
					items += fmt.Sprintf(" BODY[%s]%s {%d}\r\n%s", m[1], at, len(body), body)
				}
				w("* 1 FETCH (" + items + ")")
			}
			w(tag + " OK done")
		}
	}()
	r := New(Config{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		}})
	local := refsLocal{}
	req := backend.SyncRequest{
		Folders: map[backend.FolderRef]backend.FolderState{"INBOX": {Cursor: backend.Cursor(Encode(1, 0)), Synced: true}},
		Window:  backend.Window{Newest: 100}, Local: &local, HeaderFields: []string{"From", "Subject", "Message-ID"},
	}
	var got []string
	cursor := ""
	page := func(p backend.Page) error {
		for _, c := range p.Changes {
			if m, ok := c.(backend.MessageAppeared); ok {
				got, local.refs = append(got, fmt.Sprintf("%s %d", m.Ref, m.Content.Size)), append(local.refs, m.Ref)
			}
		}
		if st, ok := p.Folders["INBOX"]; ok && len(got) > 0 && cursor == "" {
			cursor = string(st.Cursor)
		}
		return nil
	}
	synced := make(chan error, 1)
	go func() {
		_, err := r.Sync(t.Context(), req, page)
		synced <- err
	}()
	select {
	case err := <-synced:
		if err != nil {
			t.Fatal(err)
		}
		r.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("it asks for the text of a message that it only heard of")
	}
	if want := Encode(1, 1) + " 90"; len(got) != 1 || got[0] != want {
		t.Errorf("new mail %q, want %q", got, want)
	}
	if cursor != Encode(1, 1) {
		t.Errorf("the cursor is at %s, past a message not fetched", cursor)
	}
}
