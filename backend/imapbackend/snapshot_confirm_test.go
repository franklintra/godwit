package imapbackend

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
)

// refsLocal is a backend.Local that holds the given refs in every folder.
type refsLocal struct{ refs []backend.MessageRef }

func (l refsLocal) KnownIDs(context.Context, []string) (map[string]bool, error) {
	return map[string]bool{}, nil
}

func (l refsLocal) HeldRefs(_ context.Context, _ backend.FolderRef, refs []backend.MessageRef) (map[backend.MessageRef]bool, error) {
	out := map[backend.MessageRef]bool{}
	for _, r := range refs {
		for _, h := range l.refs {
			if r == h {
				out[r] = true
			}
		}
	}
	return out, nil
}

func (l refsLocal) Held(context.Context, backend.FolderRef) (map[backend.MessageRef]string, error) {
	out := map[backend.MessageRef]string{}
	for _, r := range l.refs {
		out[r] = ""
	}
	return out, nil
}

func (l refsLocal) Lost(context.Context) ([]string, error) { return nil, nil }

// snapshotServer serves an INBOX with UIDs 1, 2 and 3 whose full FLAGS
// FETCH leaves UID 2 out, as DavMail does while it refetches a message from
// Graph. stillThere says whether UID SEARCH UID 2 finds it, and refetch
// whether a FETCH of UID 2 alone returns it. bridgeNo makes a UID SEARCH
// naming the missing UID 2 answer NO "no such message", as Proton Bridge does.
func snapshotServer(t *testing.T, stillThere, refetch bool, bridgeNo ...bool) int {
	noSuch := len(bridgeNo) > 0 && bridgeNo[0]
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				c.Write([]byte("* OK [CAPABILITY IMAP4rev1] ready\r\n"))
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
					args := ""
					if verb == "UID" && len(f) >= 3 {
						verb = "UID " + strings.ToUpper(f[2])
						args = strings.Join(f[3:], " ")
					}
					w := func(s string) { c.Write([]byte(s + "\r\n")) }
					switch verb {
					case "LOGIN":
						w(tag + " OK [CAPABILITY IMAP4rev1] logged in")
					case "LIST":
						w(`* LIST () "/" INBOX`)
						w(tag + " OK list done")
					case "SELECT", "EXAMINE":
						w("* 3 EXISTS")
						w("* OK [UIDVALIDITY 1] ok")
						w("* OK [UIDNEXT 4] ok")
						w(tag + " OK [READ-ONLY] selected")
					case "UID SEARCH":
						switch {
						case strings.Contains(args, "UID 2") && !stillThere && noSuch:
							w(tag + " NO no such message")
							continue
						case strings.Contains(args, "UID 2") && stillThere:
							w("* SEARCH 2")
						case strings.Contains(args, "UID 2"):
							w("* SEARCH")
						default: // new mail above the cursor: "4:*" answers the last
							w("* SEARCH 3")
						}
						w(tag + " OK search done")
					case "UID FETCH":
						switch {
						case strings.HasPrefix(args, "1:3"):
							w(`* 1 FETCH (UID 1 FLAGS (\Seen))`)
							w(`* 3 FETCH (UID 3 FLAGS ())`)
						case strings.HasPrefix(args, "2 ") && refetch:
							w(`* 2 FETCH (UID 2 FLAGS (\Seen))`)
						}
						w(tag + " OK fetch done")
					default:
						w(tag + " OK done")
					}
				}
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func snapshotRound(t *testing.T, port int) []backend.FolderSnapshot {
	t.Helper()
	r := New(Config{Host: "127.0.0.1", Port: port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		}})
	defer r.Close()
	held := refsLocal{refs: []backend.MessageRef{
		backend.MessageRef(Encode(1, 1)), backend.MessageRef(Encode(1, 2)), backend.MessageRef(Encode(1, 3))}}
	req := backend.SyncRequest{
		Folders: map[backend.FolderRef]backend.FolderState{"INBOX": {Cursor: backend.Cursor(Encode(1, 3)), Synced: true}},
		Local:   held,
	}
	var snaps []backend.FolderSnapshot
	if _, err := r.Sync(t.Context(), req, func(p backend.Page) error {
		for _, c := range p.Changes {
			if s, ok := c.(backend.FolderSnapshot); ok {
				snaps = append(snaps, s)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	return snaps
}

// A message the server left out of the snapshot's FETCH but still has is
// not reported gone (it stays in the snapshot, with its flags); one it no
// longer has is.
func TestSnapshotConfirmsSkippedMessages(t *testing.T) {
	two := backend.MessageRef(Encode(1, 2))

	snaps := snapshotRound(t, snapshotServer(t, true, true))
	if len(snaps) != 1 {
		t.Fatalf("got %d snapshots, want 1", len(snaps))
	}
	if fl, ok := snaps[0].Messages[two]; !ok || !fl.Seen {
		t.Fatalf("UID 2 still on the server: snapshot has %v (in it: %v), want it Seen", fl, ok)
	}

	snaps = snapshotRound(t, snapshotServer(t, false, false))
	if len(snaps) != 1 {
		t.Fatalf("got %d snapshots, want 1", len(snaps))
	}
	if _, ok := snaps[0].Messages[two]; ok {
		t.Fatal("UID 2 expunged: snapshot still has it")
	}
	if len(snaps[0].Messages) != 2 {
		t.Fatalf("snapshot has %d messages, want 2", len(snaps[0].Messages))
	}
}

// When the server finds the message by UID SEARCH but leaves it out of a
// FETCH again, the round takes no snapshot of the folder: none is better
// than one that deletes mail the server has.
func TestSnapshotPostponedWhenFetchSkipsAgain(t *testing.T) {
	if snaps := snapshotRound(t, snapshotServer(t, true, false)); len(snaps) != 0 {
		t.Fatalf("got %d snapshots, want none", len(snaps))
	}
}

// Proton Bridge answers a UID SEARCH naming a UID it no longer has with NO
// "no such message" instead of an empty result: the message is gone, and
// the round takes its snapshot instead of failing the folder.
func TestSnapshotTakesBridgeNoAsGone(t *testing.T) {
	snaps := snapshotRound(t, snapshotServer(t, false, false, true))
	if len(snaps) != 1 {
		t.Fatalf("got %d snapshots, want 1", len(snaps))
	}
	if _, ok := snaps[0].Messages[backend.MessageRef(Encode(1, 2))]; ok {
		t.Fatal("UID 2 gone: snapshot still has it")
	}
}
