// Command godwit-sync is the server of the Godwit account (ADR 0078): it keeps
// what the user's devices sealed, and never has a key. It listens on loopback;
// Tailscale (or any proxy with a certificate) gives it its https address.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/godwit-email/godwit/internal/syncserver"
)

const usage = `usage: godwit-sync [--dir DIR] COMMAND

  serve [--listen 127.0.0.1:18453] [--max-mb 2048] [--verbose]   answer the devices
  enrol           print a key that the first device joins with, once, within 15 minutes
  devices         list the devices: when each joined and was last seen, never its name
  remove ID       take a device out
  backup FILE     write a copy of everything to FILE, while the server runs or not
  reset --yes     forget everything: the next device that joins starts the account again

DIR is $GODWIT_SYNC_DIR, else $STATE_DIRECTORY (systemd), else ~/.local/share/godwit-sync.
To restore a copy, stop the server and put it in DIR as sync.db, without the sync.db-wal there.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("godwit-sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usage) }
	dir := fs.String("dir", defaultDir(), "")
	if err := fs.Parse(args); err != nil || fs.NArg() == 0 {
		if err == nil {
			fs.Usage()
		}
		return 2
	}
	name, rest := fs.Arg(0), fs.Args()[1:]
	sub := flag.NewFlagSet(name, flag.ContinueOnError)
	sub.SetOutput(stderr)
	sub.Usage = fs.Usage
	listen := sub.String("listen", "127.0.0.1:18453", "")
	maxMB := sub.Int64("max-mb", 2048, "")
	verbose := sub.Bool("verbose", false, "")
	yes := sub.Bool("yes", false, "")
	if err := sub.Parse(rest); err != nil {
		return 2
	}
	commands := map[string]struct {
		args int
		run  func(*syncserver.Store) error
	}{
		"serve": {0, func(s *syncserver.Store) error {
			if *verbose {
				slog.SetLogLoggerLevel(slog.LevelDebug)
			}
			return serve(ctx, s, *listen)
		}},
		"enrol": {0, func(s *syncserver.Store) error {
			if keyed, err := s.Keyed(ctx); err != nil {
				return err
			} else if keyed { // no device would get in with what this prints
				return errors.New("this account has devices: make the key on one of them, in Settings › Godwit account.\nIf none is left, \"godwit-sync reset --yes\" empties the account, and the first device to join puts back what it has")
			}
			code, expires, err := s.Enrol(ctx, syncserver.Scopes, false)
			if err == nil {
				fmt.Fprintf(stdout, "%s%s\n", syncserver.KeyPrefix, code)
				fmt.Fprintf(stderr, "Use it once, before %s: Godwit › Settings › Godwit account.\n", expires.Local().Format("15:04"))
			}
			return err
		}},
		"devices": {0, func(s *syncserver.Store) error {
			l, err := s.Devices(ctx)
			w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
			for _, d := range l {
				kind := d.Kind
				if d.Program {
					kind = "program"
				}
				fmt.Fprintf(w, "%s\t%s\tjoined %s\tseen %s\n", d.ID, kind, minute(d.Joined), minute(d.LastSeen))
			}
			return errors.Join(err, w.Flush())
		}},
		"remove": {1, func(s *syncserver.Store) error { return s.Remove(ctx, sub.Arg(0)) }},
		"backup": {1, func(s *syncserver.Store) error { return s.Backup(ctx, sub.Arg(0)) }},
		"reset": {0, func(s *syncserver.Store) error {
			if !*yes {
				return errors.New("reset forgets every device, draft and setting here: add --yes")
			}
			return s.Reset(ctx)
		}},
	}
	c, ok := commands[name]
	if !ok || sub.NArg() != c.args {
		fs.Usage()
		return 2
	}
	store, err := syncserver.Open(ctx, *dir, *maxMB<<20)
	if err == nil {
		err = errors.Join(c.run(store), store.Close())
	}
	if err != nil {
		fmt.Fprintln(stderr, "godwit-sync:", err)
		return 1
	}
	return 0
}

func minute(unix int64) string { return time.Unix(unix, 0).Format("2006-01-02 15:04") }

func defaultDir() string {
	for _, v := range []string{"GODWIT_SYNC_DIR", "STATE_DIRECTORY"} {
		if d := os.Getenv(v); d != "" {
			return d
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "godwit-sync")
}

// serve answers on addr until ctx ends. Loopback only: the tokens must not
// cross a network in the clear.
func serve(ctx context.Context, store *syncserver.Store, addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("--listen %s: give a loopback address; a proxy gives it https", addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	if os.Getenv("GOMEMLIMIT") == "" { // the unit's MemoryMax is 256 MB (docs/godwit-account.md)
		debug.SetMemoryLimit(128 << 20)
	}
	// A phone with a poor line takes its time over a file: 10 minutes at most.
	srv := &http.Server{Handler: syncserver.NewServer(ctx, store), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 11 * time.Minute,
		WriteTimeout: 11 * time.Minute, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx }} // the waiting end with the server
	slog.Info("serving", "address", ln.Addr().String())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return srv.Shutdown(stop)
}
