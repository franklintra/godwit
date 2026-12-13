---
status: proposed
---

# The backend serves MCP over HTTP

`godwit mcp` is a stdio process: each MCP client starts its own copy, which dials the running backend's Local API as the `mcp` role ([0002](0002-single-owner-local-api.md)). That fits clients that start a local command. It does not fit clients that only speak MCP's streamable HTTP transport, clients that share one server between many sessions, or clients on another machine that reach this one through a forwarded port or a stdio bridge. Users put a proxy in front of `godwit mcp` for those: a local HTTP server that starts one `godwit mcp` child and forwards to it. The proxy is one more process to install and keep running, and it cannot know when the backend restarts.

We let the backend serve the same tools over HTTP itself.

## Decision

- **Where.** The backend process ([0038](0038-backend-process-owns-the-engine.md)) runs the listener, so the endpoint answers while the backend runs: with the window closed, and after the user quits Godwit when 后台收信 is 一直继续 (`BackgroundReceiveAlways`). The window's process serves nothing.
- **What.** Stateless streamable HTTP (the go-sdk's `StreamableHTTPHandler` with `Stateless` and JSON responses) at `POST /mcp`, with `/godwit/mcp` as an alias for the address existing proxy setups use. `GET /health` answers `{"ok":true,"version":"…"}`.
- **Same tools, same rules.** The handler runs `mcpserver.New` on an `mcp`-role connection that it dials to its own Local API socket, exactly as `godwit mcp` does, and dials again once that connection ends. So the role's allowlist (`rpc.MCPAllowed`), the access scope ([0045](0045-mcp-access-scope.md)), 通过 MCP 发送 ([0023](0023-mcp-send-setting.md)), the audit rows of the `mcp` source and the `<untrusted_email>` markers hold over HTTP with no code of their own. An in-process shortcut would have been faster by one socket hop, but it would be a second path into core that each of those rules has to remember.
- **Who may connect.** The listener binds `127.0.0.1` only. Every request except `GET /health` must carry `Authorization: Bearer <token>`, compared in constant time. A request whose `Host`, or `Origin` when it has one, is not a loopback name (`127.0.0.0/8`, `::1`, `localhost`) is refused with 403 before anything else, so a web page cannot reach the endpoint through DNS rebinding.
- **The token.** 32 random bytes in unpadded URL-safe base64, in `<dataDir>/mcp-http-token`, mode 0600. Unlike `api-token` it survives restarts, because HTTP clients keep it in their own configuration. Whoever needs it first creates it (a link of a finished temporary file, so racing processes never see half a token); a rotation renames a new file over it. The backend checks the file's identity at each request and reads it again when it changed, so a rotation from any process applies at the next request and a deleted file is replaced by a new token, never the old one.
- **Settings.** `Settings.MCPHTTP` (off by default) and `Settings.MCPHTTPPort` (default 47620, 1024 to 65535; 0 means the default). The listener follows `settings.changed`: it starts, moves or stops without a restart of the backend. It runs only while the Local API's external access is on (允许外部应用和脚本接入, or always for the user's own `--headless`), because it is one more way in for external programs and that switch is the one that says whether any may connect. Turning `MCPHTTP` on from a `full`-role program is audited, as widening 通过 MCP 发送 is.
- **Status.** The backend reports the listener's state to core through `Options.MCPHTTPStatus` (`off`, `local_api_off`, `listening` with its URL, `port_in_use`, `failed`), which `MCPHTTPStatus` returns to the interface and to `full`-role programs. Each change publishes `mcp_http.changed`, which the interface reads again and the change journal ignores.
- **The token over the Local API.** `MCPHTTPToken` and `RotateMCPHTTPToken` exist for the interface's 复制令牌 and 更换令牌 and are `uiOnly`. Programs read the file: `godwit mcp token` prints it (`--header-json` prints `{"Authorization":"Bearer …"}` for Claude Code's `headersHelper`, `--rotate` replaces it first). The command reads and writes the file directly rather than asking the backend, so it works while Godwit is not running (a client's `headersHelper` and the relay below need the token before they can start anything), and it gives nothing a process of the same user cannot already read from the data directory, which is the trust boundary of [0002](0002-single-owner-local-api.md).
- **A relay for stdio clients.** `godwit mcp --relay [--url URL]` forwards stdio to the endpoint, one JSON-RPC message per POST, with no MCP server in its process. It sends the token with each one, so `URL` must name a loopback address. While the endpoint does not answer, it starts the backend in the background as the interface does (`--headless --ui-started`, so a later interface can stop or replace it, and it follows 允许外部应用和脚本接入) and waits up to 45 s for `/health`. If the endpoint stays down, `initialize` and the list methods answer from the last good replies (kept in `<dataDir>/mcp-relay-cache.json`), a tool call returns a tool error saying what to turn on, and a `/health` poll sends `notifications/*/list_changed` once the endpoint is back.

## Egress

None. The listener only answers requests from this machine; it makes no request of its own. What the tools can do is what `godwit mcp` can do, under the same settings. Turning the endpoint on is persistent state that lets more clients use those tools unattended, which is why a `full`-role program doing it is audited.

## Considered options

- **Keep a separate proxy.** It works today, but it is another process to install, its own token and port settings, and it learns of a backend restart only when its child dies.
- **Serve over the Local API socket instead of TCP.** Clients that speak streamable HTTP expect a URL, and most cannot dial a Unix socket.
- **Reuse `api-token`.** It changes at every start and every time external access is turned on, so a client configuration holding it would break each time. It also authorizes the `full` role; the HTTP token reaches only the `mcp` role's tools.
- **Bind every interface, or let the user choose the address.** The endpoint carries the user's mail. Remote clients can reach it through an SSH forward or a stdio bridge with the relay, which keeps the exposure a decision made outside Godwit.
- **Stateful sessions.** Nothing in `mcpserver` keeps per-session state, and stateless requests survive a backend restart without clients noticing more than one failed call.
- **The relay asks the backend for the token over the Local API.** It would fail exactly when it is needed, before the backend runs.

## Consequences

- Any process of the user that reads `mcp-http-token` can call the `mcp` role's tools, as any that reads `api-token` can already call every `full` method. The settings say the token is to be kept like a password; 更换令牌 cuts off every client that holds the old one.
- A client that used the separate proxy's `/godwit/mcp` URL keeps working after it points at Godwit's port with Godwit's token.
- The interface shows the listener's state under 通过 MCP 发送: a port another app holds says so, and so does a switch that is on while 允许外部应用和脚本接入 is off.
