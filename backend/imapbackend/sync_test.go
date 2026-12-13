package imapbackend

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
)

// Sync visits INBOX before other folders even when LIST returns another folder
// alphabetically before INBOX, while preserving relative LIST order otherwise.
func TestSyncOrderPutsInboxFirst(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	var mu sync.Mutex
	var selected []string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				c.Write([]byte("* OK [CAPABILITY IMAP4rev1 UIDPLUS] ready\r\n"))
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					f := strings.Fields(line)
					if len(f) < 2 {
						return
					}
					tag, verb := f[0], strings.ToUpper(f[1])
					switch verb {
					case "LOGIN":
						c.Write([]byte(tag + " OK [CAPABILITY IMAP4rev1 UIDPLUS] logged in\r\n"))
					case "LIST":
						c.Write([]byte("* LIST () \"/\" \"Aaa\"\r\n"))
						c.Write([]byte("* LIST () \"/\" \"INBOX\"\r\n"))
						c.Write([]byte("* LIST () \"/\" \"Zzz\"\r\n"))
						c.Write([]byte(tag + " OK list done\r\n"))
					case "SELECT", "EXAMINE":
						box := strings.Trim(f[2], "\"")
						mu.Lock()
						selected = append(selected, box)
						mu.Unlock()
						c.Write([]byte("* 0 EXISTS\r\n* OK [UIDVALIDITY 1] ok\r\n" + tag + " OK selected\r\n"))
					case "LOGOUT":
						c.Write([]byte("* BYE bye\r\n" + tag + " OK logged out\r\n"))
						return
					default:
						c.Write([]byte(tag + " OK done\r\n"))
					}
				}
			}(c)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := net.LookupPort("tcp", portStr)
	recv := New(Config{
		Host: host, Port: port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		},
	})
	defer recv.Close()

	_, err = recv.Sync(context.Background(), backend.SyncRequest{Folders: map[backend.FolderRef]backend.FolderState{}}, func(backend.Page) error {
		return nil
	})
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"INBOX", "Aaa", "Zzz"}
	if strings.Join(selected, ",") != strings.Join(want, ",") {
		t.Fatalf("SELECT order = %v, want %v", selected, want)
	}
}

// A targeted Sync (Only != nil) skips LIST "" "*" when local storage already
// knows every requested folder, and falls back to LIST when one is unknown.
func TestTargetedSyncSkipsListWhenFoldersKnown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	var mu sync.Mutex
	var lists int
	var selected []string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				c.Write([]byte("* OK [CAPABILITY IMAP4rev1 UIDPLUS] ready\r\n"))
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					f := strings.Fields(line)
					if len(f) < 2 {
						return
					}
					tag, verb := f[0], strings.ToUpper(f[1])
					switch verb {
					case "LOGIN":
						c.Write([]byte(tag + " OK [CAPABILITY IMAP4rev1 UIDPLUS] logged in\r\n"))
					case "LIST":
						mu.Lock()
						lists++
						mu.Unlock()
						c.Write([]byte("* LIST () \"/\" \"INBOX\"\r\n"))
						c.Write([]byte("* LIST () \"/\" \"Archive\"\r\n"))
						c.Write([]byte(tag + " OK list done\r\n"))
					case "SELECT", "EXAMINE":
						box := strings.Trim(f[2], "\"")
						mu.Lock()
						selected = append(selected, box)
						mu.Unlock()
						c.Write([]byte("* 0 EXISTS\r\n* OK [UIDVALIDITY 1] ok\r\n" + tag + " OK selected\r\n"))
					case "LOGOUT":
						c.Write([]byte("* BYE bye\r\n" + tag + " OK logged out\r\n"))
						return
					default:
						c.Write([]byte(tag + " OK done\r\n"))
					}
				}
			}(c)
		}
	}()

	recv := New(Config{
		Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		},
	})
	defer recv.Close()

	// Known folders in Only (even duplicated, with Archive before INBOX) -> zero LIST commands, selects INBOX first then Archive.
	known := map[backend.FolderRef]backend.FolderState{
		"INBOX":   {Cursor: backend.Cursor(Encode(1, 0)), Synced: true},
		"Archive": {Cursor: backend.Cursor(Encode(2, 0)), Synced: true},
	}
	if _, err := recv.Sync(context.Background(), backend.SyncRequest{
		Folders: known,
		Only:    []backend.FolderRef{"Archive", "INBOX", "INBOX"},
	}, func(backend.Page) error { return nil }); err != nil {
		t.Fatalf("Sync (known Only): %v", err)
	}
	mu.Lock()
	if lists != 0 || strings.Join(selected, ",") != "INBOX,Archive" {
		t.Fatalf("known Only: lists=%d selected=%v, want 0 and [INBOX Archive]", lists, selected)
	}
	selected = nil
	mu.Unlock()

	// Unknown folder in Only -> falls back to LIST.
	if _, err := recv.Sync(context.Background(), backend.SyncRequest{
		Folders: map[backend.FolderRef]backend.FolderState{},
		Only:    []backend.FolderRef{"INBOX"},
	}, func(backend.Page) error { return nil }); err != nil {
		t.Fatalf("Sync (unknown Only): %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if lists != 1 || strings.Join(selected, ",") != "INBOX" {
		t.Fatalf("unknown Only: lists=%d selected=%v, want 1 and [INBOX]", lists, selected)
	}
}
