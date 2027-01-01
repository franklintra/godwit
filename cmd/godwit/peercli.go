package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/rpc"
	"github.com/godwit-email/godwit/rpcbind"
)

// peerCmd runs `godwit peer COMMAND`: it sets up the program's own Godwit
// (ADR 0078) that runs on the data directory, as Settings does on a device of
// the user's. A key is read on stdin, never an argument: other processes see those.
//
//	join --url URL [--name NAME]  join the Godwit account with a key for a program
//	archive --url URL             answer mail of the user's archive, with its key
//	status                        the account as JSON, and the mail accounts
//	leave                         leave the Godwit account
func peerCmd(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := newFlagSet("godwit peer", stderr)
	dataDir := fs.String("data-dir", "", "")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return 2
	}
	sub := newFlagSet("godwit peer "+fs.Arg(0), stderr)
	url, name := sub.String("url", "", ""), sub.String("name", "", "")
	if code, ok := parse(sub, fs.Args()[1:]); !ok {
		return code
	}
	needsURL := fs.Arg(0) == "join" || fs.Arg(0) == "archive"
	if sub.NArg() > 0 || needsURL != (*url != "") {
		fs.Usage()
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "godwit peer:", err)
		return 1
	}
	dir, err := dataDirOr(*dataDir)
	if err != nil {
		return fail(err)
	}
	key := ""
	if needsURL {
		line, err := bufio.NewReader(io.LimitReader(stdin, 4096)).ReadString('\n')
		if key = strings.TrimSpace(line); key == "" {
			return fail(fmt.Errorf("no key on stdin (%v)", err))
		}
	}
	c, err := rpc.Dial(dir, rpc.RoleUI, "godwit-peer", rpcbind.NewCodec())
	if err != nil {
		return fail(fmt.Errorf("no Godwit runs on %s: start godwit --headless --peer first (%w)", dir, err))
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	switch fs.Arg(0) {
	case "join":
		var out core.SyncAccount
		err = c.Call(ctx, "JoinSyncAccount", &out, *url, key, *name)
		if err == nil {
			err = c.Call(ctx, "SyncAccountNow", nil)
		}
	case "archive":
		err = c.Call(ctx, "SetArchiveServer", nil, core.ArchiveServer{URL: *url, Key: key})
	case "leave":
		err = c.Call(ctx, "LeaveSyncAccount", nil)
	case "status":
		var acct core.SyncAccount
		var accs []core.Account
		var archive core.ArchiveServer
		if err = c.Call(ctx, "GetSyncAccount", &acct); err == nil {
			err = c.Call(ctx, "ListAccounts", &accs)
		}
		if err == nil {
			err = c.Call(ctx, "GetArchiveServer", &archive)
		}
		if err == nil {
			mails := []string{}
			for _, a := range accs {
				mails = append(mails, a.Email)
			}
			b, _ := json.MarshalIndent(map[string]any{"on": acct.On, "url": acct.URL, "name": acct.DeviceName, "last_sync": acct.LastSync,
				"problem": acct.Problem, "pending": acct.Pending, "accounts": mails, "archive": archive.URL}, "", "  ")
			fmt.Fprintln(stdout, string(b))
		}
	default:
		fs.Usage()
		return 2
	}
	if err != nil {
		return fail(err)
	}
	if fs.Arg(0) != "status" {
		fmt.Fprintln(stdout, "ok")
	}
	return 0
}
