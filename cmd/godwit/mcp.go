package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"

	"github.com/godwit-email/godwit/app"
	"github.com/godwit-email/godwit/mcphttp"
	"github.com/godwit-email/godwit/mcpserver"
	"github.com/godwit-email/godwit/rpc"
	"github.com/godwit-email/godwit/rpcbind"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpCmd runs `godwit mcp [--data-dir DIR]`: an MCP server on stdin and
// stdout, bridged to the running Godwit as the mcp role, until stdin closes
// or ctx ends. Without a running Godwit it exits 2; losing it, 1. With
// --relay it forwards stdio to MCP over HTTP instead (mcpRelay); `godwit
// mcp token` prints that endpoint's token (mcpTokenCmd).
func mcpCmd(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "token" {
		return mcpTokenCmd(args[1:], stdout, stderr)
	}
	fs := newFlagSet("godwit mcp", stderr)
	dataDir := fs.String("data-dir", "", "")
	relay := fs.Bool("relay", false, "")
	endpoint := fs.String("url", "", "")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return 2
	}
	dir, err := dataDirOr(*dataDir)
	if err != nil {
		fmt.Fprintln(stderr, "godwit:", err)
		return 1
	}
	if *relay {
		if u, err := url.Parse(*endpoint); *endpoint != "" && (err != nil || !mcphttp.LoopbackHost(u.Hostname())) {
			fmt.Fprintln(stderr, "godwit mcp: --url must name this machine (127.0.0.1, ::1 or localhost); the relay sends it the token")
			return 2
		}
		return mcpRelay(ctx, dir, *endpoint, stdin, stdout)
	}
	if *endpoint != "" {
		fmt.Fprintln(stderr, "godwit mcp: --url goes with --relay")
		return 2
	}
	c, err := rpc.Dial(dir, rpc.RoleMCP, "godwit-mcp/"+app.Version, rpcbind.NewCodec())
	if err != nil {
		fmt.Fprintf(stderr, "godwit mcp: Godwit is not running, or its Local API is off (%v)\n", err)
		return 2
	}
	defer c.Close()
	// Godwit quit or restarted (an update): end, so the host shows this server
	// stopped and can start it again, rather than every call failing.
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-c.Done():
			cancel()
		case <-rctx.Done():
		}
	}()
	err = mcpserver.New(c, app.Version).Run(rctx, &mcp.IOTransport{Reader: io.NopCloser(stdin), Writer: nopWriteCloser{stdout}})
	select {
	case <-c.Done():
		if ctx.Err() == nil {
			fmt.Fprintln(stderr, "godwit mcp: lost the connection to Godwit (it quit or restarted)")
			return 1
		}
	default:
	}
	if err != nil && ctx.Err() == nil && !errors.Is(err, io.EOF) {
		fmt.Fprintln(stderr, "godwit mcp:", err)
		return 1
	}
	return 0
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
