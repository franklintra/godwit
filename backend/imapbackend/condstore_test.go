package imapbackend

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
)

// modServer is a scripted IMAP server with CONDSTORE: each folder is a list
// of UIDs with flags, and a HIGHESTMODSEQ that the test moves by hand. It
// records the commands it gets, so a test can tell which flags pass a round
// took.
type modServer struct {
	mu       sync.Mutex
	folders  map[string]*modBox
	list     []string // LIST order
	commands []string
}

type modBox struct {
	uids    []uint32
	flags   map[uint32]string
	modseqs map[uint32]uint64
	highest uint64
}

func (s *modServer) box(name string) *modBox {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.folders[name]
}

func (s *modServer) took() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.commands
	s.commands = nil
	return out
}

func (s *modServer) serve(t *testing.T) int {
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
			go s.session(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func (s *modServer) session(c net.Conn) {
	defer c.Close()
	const caps = "IMAP4rev1 UIDPLUS CONDSTORE"
	fmt.Fprintf(c, "* OK [CAPABILITY %s] ready\r\n", caps)
	r := bufio.NewReader(c)
	var selected string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		f := strings.Fields(line)
		if len(f) < 2 {
			return
		}
		tag, verb := f[0], strings.ToUpper(f[1])
		rest := strings.Join(f[2:], " ")
		if verb == "UID" && len(f) >= 3 {
			verb, rest = "UID "+strings.ToUpper(f[2]), strings.Join(f[3:], " ")
		}
		s.mu.Lock()
		switch verb {
		case "LOGIN":
			fmt.Fprintf(c, "%s OK [CAPABILITY %s] logged in\r\n", tag, caps)
		case "LIST":
			for _, name := range s.list {
				fmt.Fprintf(c, "* LIST () \"/\" %q\r\n", name)
			}
			fmt.Fprintf(c, "%s OK list done\r\n", tag)
		case "SELECT", "EXAMINE":
			name, _ := strconv.Unquote(f[2])
			if name == "" {
				name = f[2]
			}
			selected = name
			s.commands = append(s.commands, "SELECT "+name)
			b := s.folders[name]
			next := uint32(1)
			if len(b.uids) > 0 {
				next = b.uids[len(b.uids)-1] + 1
			}
			fmt.Fprintf(c, "* %d EXISTS\r\n* OK [UIDVALIDITY 1] ok\r\n* OK [UIDNEXT %d] ok\r\n", len(b.uids), next)
			if strings.Contains(strings.ToUpper(rest), "CONDSTORE") {
				fmt.Fprintf(c, "* OK [HIGHESTMODSEQ %d] ok\r\n", b.highest)
			}
			fmt.Fprintf(c, "%s OK [READ-ONLY] selected\r\n", tag)
		case "UID FETCH":
			s.commands = append(s.commands, "FETCH "+selected+" "+rest)
			b := s.folders[selected]
			since := uint64(0)
			if i := strings.Index(strings.ToUpper(rest), "CHANGEDSINCE "); i >= 0 {
				since, _ = strconv.ParseUint(strings.TrimRight(rest[i+len("CHANGEDSINCE "):], ")"), 10, 64)
			}
			for i, u := range b.uids {
				if b.modseqs[u] > since {
					fmt.Fprintf(c, "* %d FETCH (UID %d FLAGS (%s) MODSEQ (%d))\r\n", i+1, u, b.flags[u], b.modseqs[u])
				}
			}
			fmt.Fprintf(c, "%s OK fetch done\r\n", tag)
		case "UID SEARCH":
			s.commands = append(s.commands, "SEARCH "+selected+" "+rest)
			b := s.folders[selected]
			out := "* SEARCH"
			for _, u := range b.uids {
				out += " " + strconv.Itoa(int(u))
			}
			fmt.Fprintf(c, "%s\r\n%s OK search done\r\n", out, tag)
		default:
			fmt.Fprintf(c, "%s OK done\r\n", tag)
		}
		s.mu.Unlock()
	}
}

// modLocal is local storage holding every message the server had at first.
type modLocal struct {
	held  map[backend.FolderRef][]uint32
	count bool // answers HeldCount
}

func (l *modLocal) KnownIDs(context.Context, []string) (map[string]bool, error) {
	return map[string]bool{}, nil
}

func (l *modLocal) HeldRefs(_ context.Context, f backend.FolderRef, refs []backend.MessageRef) (map[backend.MessageRef]bool, error) {
	out := map[backend.MessageRef]bool{}
	for _, ref := range refs {
		_, uid := Decode(string(ref))
		out[ref] = slices.Contains(l.held[f], uid)
	}
	return out, nil
}

func (l *modLocal) Held(_ context.Context, f backend.FolderRef) (map[backend.MessageRef]string, error) {
	out := map[backend.MessageRef]string{}
	for _, u := range l.held[f] {
		out[backend.MessageRef(Encode(1, u))] = ""
	}
	return out, nil
}

func (l *modLocal) Lost(context.Context) ([]string, error) { return nil, nil }

type countingLocal struct{ *modLocal }

func (l countingLocal) HeldCount(_ context.Context, f backend.FolderRef) (int, error) {
	return len(l.held[f]), nil
}

// modRound runs one round and returns its changes, by kind, and the account
// cursor it stored ("" when none).
type modResult struct {
	snapshots []backend.FolderSnapshot
	flags     []backend.FlagsChanged
	gone      []backend.MessageGone
	account   backend.Cursor
}

func modRound(t *testing.T, r *Receiver, req backend.SyncRequest) modResult {
	t.Helper()
	var res modResult
	if _, err := r.Sync(t.Context(), req, func(p backend.Page) error {
		for _, c := range p.Changes {
			switch c := c.(type) {
			case backend.FolderSnapshot:
				res.snapshots = append(res.snapshots, c)
			case backend.FlagsChanged:
				res.flags = append(res.flags, c)
			case backend.MessageGone:
				res.gone = append(res.gone, c)
			}
		}
		if p.Account != "" {
			res.account = p.Account
		}
		return nil
	}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	return res
}

func newModServer() *modServer {
	return &modServer{
		list: []string{"Archive", "INBOX"},
		folders: map[string]*modBox{
			"INBOX": {uids: []uint32{1, 2, 3}, flags: map[uint32]string{1: `\Seen`, 2: "", 3: ""},
				modseqs: map[uint32]uint64{1: 4, 2: 5, 3: 6}, highest: 10},
			"Archive": {uids: []uint32{7}, flags: map[uint32]string{7: `\Seen`}, modseqs: map[uint32]uint64{7: 2}, highest: 3},
		},
	}
}

func modReceiver(t *testing.T, s *modServer) *Receiver {
	r := New(Config{Host: "127.0.0.1", Port: s.serve(t), Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		}})
	t.Cleanup(func() { r.Close() })
	return r
}

func synced(last uint32) backend.FolderState {
	return backend.FolderState{Cursor: backend.Cursor(Encode(1, last)), Synced: true, Filled: time.Unix(0, 0)}
}

// With CONDSTORE, the first round takes whole snapshots and keeps each
// folder's HIGHESTMODSEQ; a round with nothing changed fetches no FLAGS; one
// after a flag change and an expunge fetches only what changed and searches
// for what is gone.
func TestSyncFlagsByModSeq(t *testing.T) {
	for _, counting := range []bool{false, true} {
		t.Run(fmt.Sprintf("HeldCount=%v", counting), func(t *testing.T) {
			s := newModServer()
			r := modReceiver(t, s)
			local := &modLocal{held: map[backend.FolderRef][]uint32{"INBOX": {1, 2, 3}, "Archive": {7}}}
			var loc backend.Local = local
			if counting {
				loc = countingLocal{local}
			}
			req := backend.SyncRequest{Folders: map[backend.FolderRef]backend.FolderState{"INBOX": synced(3), "Archive": synced(7)}, Local: loc}

			first := modRound(t, r, req)
			if len(first.snapshots) != 2 || first.account == "" {
				t.Fatalf("first round: %d snapshots, account %q; want 2 and a cursor", len(first.snapshots), first.account)
			}
			st := decodeModState(first.account)
			if st.Folders["INBOX"].ModSeq != 10 || st.Folders["Archive"].ModSeq != 3 {
				t.Fatalf("cursor = %+v, want INBOX 10, Archive 3", st.Folders)
			}
			s.took()

			req.Account = first.account
			quiet := modRound(t, r, req)
			if len(quiet.snapshots)+len(quiet.flags)+len(quiet.gone) != 0 || quiet.account != "" {
				t.Fatalf("quiet round reported %+v", quiet)
			}
			for _, c := range s.took() {
				// UIDNEXT says nothing is new, the mod-sequence that no flag
				// changed, and the count that nothing is gone.
				if strings.HasPrefix(c, "FETCH") || strings.HasPrefix(c, "SEARCH") {
					t.Fatalf("quiet round sent %q", c)
				}
			}

			b := s.box("INBOX")
			s.mu.Lock()
			b.flags[2], b.modseqs[2] = `\Seen \Flagged`, 11
			b.uids, b.highest = []uint32{1, 2}, 12 // 3 expunged
			s.mu.Unlock()
			busy := modRound(t, r, req)
			if len(busy.snapshots) != 0 {
				t.Fatalf("busy round took %d snapshots, want increments", len(busy.snapshots))
			}
			if len(busy.flags) != 1 || busy.flags[0].Ref != backend.MessageRef(Encode(1, 2)) || !busy.flags[0].Flags.Seen || !busy.flags[0].Flags.Flagged {
				t.Fatalf("flags = %+v, want UID 2 seen and flagged", busy.flags)
			}
			if len(busy.gone) != 1 || busy.gone[0].Ref != backend.MessageRef(Encode(1, 3)) {
				t.Fatalf("gone = %+v, want UID 3", busy.gone)
			}
			if got := decodeModState(busy.account).Folders["INBOX"].ModSeq; got != 12 {
				t.Fatalf("INBOX modseq = %d, want 12", got)
			}
			cmds := s.took()
			if !slices.ContainsFunc(cmds, func(c string) bool {
				return strings.HasPrefix(c, "FETCH INBOX 1:3 ") && strings.Contains(c, "CHANGEDSINCE 10")
			}) {
				t.Fatalf("commands = %q, want a FETCH 1:3 CHANGEDSINCE 10", cmds)
			}
			if !slices.ContainsFunc(cmds, func(c string) bool { return strings.HasPrefix(c, "SEARCH INBOX UID 1:3") }) {
				t.Fatalf("commands = %q, want a UID SEARCH 1:3 for expunges", cmds)
			}
		})
	}
}

// A folder's flags go by increments for fullFlagsEvery at most; then a round
// takes its snapshot again.
func TestSyncFlagsSnapshotAgainAfterADay(t *testing.T) {
	s := newModServer()
	r := modReceiver(t, s)
	local := &modLocal{held: map[backend.FolderRef][]uint32{"INBOX": {1, 2, 3}, "Archive": {7}}}
	req := backend.SyncRequest{Folders: map[backend.FolderRef]backend.FolderState{"INBOX": synced(3), "Archive": synced(7)}, Local: local}
	req.Account = modRound(t, r, req).account
	st := decodeModState(req.Account)
	for name, f := range st.Folders {
		f.Full = time.Now().Add(-fullFlagsEvery - time.Minute).Unix()
		st.Folders[name] = f
	}
	req.Account = st.encode()
	if got := modRound(t, r, req); len(got.snapshots) != 2 {
		t.Fatalf("a day later: %d snapshots, want 2", len(got.snapshots))
	}
}

// The inbox syncs first, whatever LIST order says, and a folder Changed
// reports after it was synced is synced again before the round goes on.
func TestSyncInboxFirstAndAgainWhenChanged(t *testing.T) {
	s := newModServer()
	r := modReceiver(t, s)
	local := &modLocal{held: map[backend.FolderRef][]uint32{"INBOX": {1, 2, 3}, "Archive": {7}}}
	calls := 0
	req := backend.SyncRequest{Folders: map[backend.FolderRef]backend.FolderState{"INBOX": synced(3), "Archive": synced(7)}, Local: local,
		Changed: func() []backend.FolderRef {
			calls++
			if calls == 1 {
				return []backend.FolderRef{"INBOX"}
			}
			return nil
		}}
	modRound(t, r, req)
	var selects []string
	for _, c := range s.took() {
		if strings.HasPrefix(c, "SELECT ") {
			selects = append(selects, strings.TrimPrefix(c, "SELECT "))
		}
	}
	if want := []string{"INBOX", "INBOX", "Archive"}; !slices.Equal(selects, want) {
		t.Fatalf("SELECT order = %q, want %q", selects, want)
	}
}

// Upstream's longer folder cursor (CONDSTORE state in the folder cursor) is
// still read, so a cursor written by an upstream build keeps its UIDVALIDITY
// and last UID here; this build writes the short form (ADR 0061).
func TestFolderCursorEncodeDecode(t *testing.T) {
	legacy := folderCursor{validity: 7, last: 42}
	if got := encodeFolderCursor(legacy); got != "0000000007:0000000042" {
		t.Fatalf("legacy encode = %q", got)
	}
	if got := decodeFolderCursor("0000000007:0000000042"); got != legacy {
		t.Fatalf("legacy decode = %+v, want %+v", got, legacy)
	}

	full := folderCursor{validity: 7, last: 42, modseq: 999, uidnext: 43, count: 12}
	enc := encodeFolderCursor(full)
	if enc != "0000000007:0000000042:999:43:12" {
		t.Fatalf("full encode = %q", enc)
	}
	if got := decodeFolderCursor(enc); got != full {
		t.Fatalf("full decode = %+v, want %+v", got, full)
	}
	if got := decodeFolderCursor("0000000007:0000000042:bad:43:12"); got != legacy {
		t.Fatalf("corrupt modseq fallback = %+v, want %+v", got, legacy)
	}
	if got := decodeFolderCursor(""); got != (folderCursor{}) {
		t.Fatalf("empty decode = %+v", got)
	}
}

func TestFlagsPermanent(t *testing.T) {
	seen := []imap.Flag{imap.FlagSeen}
	for _, tc := range []struct {
		name string
		sel  imap.SelectData
		want bool
	}{
		{"no PERMANENTFLAGS: all permanent", imap.SelectData{}, true},
		{"read-only keeps nothing", imap.SelectData{ReadOnly: true}, false},
		{"listed", imap.SelectData{PermanentFlags: []imap.Flag{imap.FlagSeen}}, true},
		{"not listed", imap.SelectData{PermanentFlags: []imap.Flag{imap.FlagFlagged}}, false},
	} {
		if got := flagsPermanent(&tc.sel, seen); got != tc.want {
			t.Errorf("%s: flagsPermanent = %v, want %v", tc.name, got, tc.want)
		}
	}
}
