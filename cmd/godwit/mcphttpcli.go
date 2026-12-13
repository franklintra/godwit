package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/mcprelay"
	"github.com/godwit-email/godwit/internal/mcptoken"
)

// mcpTokenCmd runs `godwit mcp token [--data-dir DIR] [--header-json]
// [--rotate]`: it prints the bearer token of MCP over HTTP (ADR 0057),
// creating it if there is none; --rotate replaces it first, and
// --header-json prints {"Authorization":"Bearer …"} for Claude Code's
// headersHelper. It reads and writes <dataDir>/mcp-http-token directly,
// so it works whether or not Godwit runs; a running backend reads the file
// again at its next request.
func mcpTokenCmd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("godwit mcp token", stderr)
	dataDir := fs.String("data-dir", "", "")
	headerJSON := fs.Bool("header-json", false, "")
	rotate := fs.Bool("rotate", false, "")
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
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		fmt.Fprintf(stderr, "godwit mcp token: no Godwit data directory at %s; open Godwit once first\n", dir)
		return 1
	}
	path := mcptoken.Path(dir)
	var tok string
	if *rotate {
		tok, err = mcptoken.Rotate(path)
	} else {
		tok, err = mcptoken.Load(path)
	}
	if err != nil {
		fmt.Fprintln(stderr, "godwit mcp token:", err)
		return 1
	}
	if *headerJSON {
		fmt.Fprintln(stdout, mcptoken.HeaderJSON(tok))
	} else {
		fmt.Fprintln(stdout, tok)
	}
	return 0
}

// mcpRelay runs `godwit mcp --relay [--url URL]`: godwit mcp's tools on
// stdio, forwarded to the backend's MCP endpoint over HTTP (package
// mcprelay), starting the backend in the background when it does not
// answer. It runs no MCP server itself.
func mcpRelay(ctx context.Context, dir, endpoint string, stdin io.Reader, stdout io.Writer) int {
	if endpoint == "" {
		endpoint = "http://127.0.0.1:" + strconv.Itoa(core.DefaultMCPHTTPPort) + "/mcp"
	}
	path := mcptoken.Path(dir)
	r := &mcprelay.Relay{
		URL: endpoint,
		Token: func() (string, error) {
			if _, err := os.Stat(dir); err != nil {
				return "", err
			}
			return mcptoken.Load(path)
		},
		Start:     func() (<-chan struct{}, error) { return startBackgroundBackend(dir) },
		CachePath: filepath.Join(dir, "mcp-relay-cache.json"),
		Out:       stdout,
		DownText: "Godwit does not answer at " + endpoint + ": open Godwit, and turn on MCP over HTTP in Settings › AI apps " +
			"(and Background receiving: Always to keep it after quitting)",
	}
	if err := r.Run(ctx, stdin); err != nil && ctx.Err() == nil {
		return 1
	}
	return 0
}

// startBackgroundBackend starts dataDir's backend as the interface does
// (backendCmd: --headless marked as the interface's, so a later interface
// can stop or replace it, and it follows Settings.LocalAPI), without
// waiting for it; exited is closed when that process ends, at once when a
// backend runs already.
func startBackgroundBackend(dataDir string) (<-chan struct{}, error) {
	cmd, err := backendCmd(dataDir)
	if err != nil {
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil // the relay's stdio is its client's; the backend logs to its own file
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exited := make(chan struct{})
	go func(c *exec.Cmd) {
		_ = c.Wait()
		close(exited)
	}(cmd)
	return exited, nil
}
