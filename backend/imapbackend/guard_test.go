package imapbackend

import (
	"bufio"
	"context"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
)

// An APPEND whose upload outlasts StallTimeout is not cut: the literal goes
// out in one Write, which notes no traffic until it ends (and on Windows ends
// before the server has read it), so the watchdog sits out the APPEND.
func TestApplyAppendOutlastsStallTimeout(t *testing.T) {
	old := StallTimeout
	StallTimeout = 100 * time.Millisecond
	t.Cleanup(func() { StallTimeout = old })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.(*net.TCPConn).SetReadBuffer(256 << 10) // well above a loopback MSS: a smaller window trickles at one delayed ACK per segment on Linux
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
			tag := f[0]
			switch strings.ToUpper(f[1]) {
			case "LOGIN":
				c.Write([]byte(tag + " OK [CAPABILITY IMAP4rev1 UIDPLUS] logged in\r\n"))
			case "APPEND":
				n, _ := strconv.ParseInt(strings.Trim(f[len(f)-1], "{}"), 10, 64)
				c.Write([]byte("+ go ahead\r\n"))
				time.Sleep(4 * StallTimeout) // a slow uplink: the client's Write, or on Windows its wait for the reply, blocks meanwhile
				if _, err := io.CopyN(io.Discard, r, n); err != nil {
					return
				}
				if _, err := r.ReadString('\n'); err != nil {
					return
				}
				c.Write([]byte(tag + " OK [APPENDUID 1 7] appended\r\n"))
			default:
				c.Write([]byte(tag + " OK done\r\n"))
			}
		}
	}()
	r := New(Config{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Security: conn.None,
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice", Password: "secret"}, nil
		}})
	defer r.Close()
	raw := make([]byte, 16<<20) // more than the socket buffers hold, so the Write waits for the server
	res, err := r.Apply(t.Context(), backend.Append{To: "Drafts", Raw: raw})
	if err != nil {
		t.Fatalf("Apply(Append) err = %v", err)
	}
	if res.Outcome != backend.Done {
		t.Fatalf("Apply(Append) outcome = %q, want %q", res.Outcome, backend.Done)
	}
}
