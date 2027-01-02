# Run the Godwit account

For the person who installs it. What it is and why: ADR 0078. Two programs run on the user's server:

- `godwit-sync`, the account's server. It keeps sealed records.
- `godwit --headless --peer`, an agent's own Godwit (Hermes). Only for an agent that writes drafts.

## The account's server

Build one static file (11 MB, no other file needed):

    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" ./cmd/godwit-sync

| Command | What |
|---|---|
| `godwit-sync serve [--listen 127.0.0.1:18453] [--max-mb 2048] [--verbose]` | Answers the devices. Loopback addresses only |
| `godwit-sync enrol` | Prints the first device's key, good once, for 15 minutes. Refuses once the account has a device: later keys come from a device |
| `godwit-sync devices` | Lists ids, kinds and when each joined and was last seen. Names are sealed |
| `godwit-sync remove ID` | Takes a device out, and voids the keys to join with that nobody used yet |
| `godwit-sync backup FILE` | Copies everything to FILE, which must not exist. The server may run |
| `godwit-sync reset --yes` | Empties the account. Each device then has to join again |

The data is in `--dir`, else `$GODWIT_SYNC_DIR`, else `$STATE_DIRECTORY`, else `~/.local/share/godwit-sync`. Each command works while the
server runs, as the same user and with the same directory.

A systemd unit, with a user of its own (`useradd --system --home-dir /var/lib/godwit-sync godwit-sync`):

    [Service]
    User=godwit-sync
    ExecStart=/usr/local/bin/godwit-sync serve
    StateDirectory=godwit-sync
    StateDirectoryMode=0700
    UMask=0077
    MemoryMax=256M
    Restart=on-failure
    ProtectSystem=strict
    ProtectHome=yes
    PrivateTmp=yes
    NoNewPrivileges=yes
    RestrictAddressFamilies=AF_INET AF_INET6

The other commands then run as that user:

    sudo -u godwit-sync godwit-sync --dir /var/lib/godwit-sync enrol

- **https**: the devices refuse plain http, except on loopback. On a tailnet:
  `tailscale serve --bg --https=18453 http://127.0.0.1:18453`. A proxy must let a request wait 60 s and a body have 32 MB.
- **Log**: the address at the start, and faults of the database. `--verbose` adds each request's pattern and status. Never an id, a name or a key.
- **Backup**: copy what `backup` wrote. Do not copy `sync.db` alone while the server runs: part of it is in `sync.db-wal`.
- **Restore**: stop the server, put the copy in the directory as `sync.db`, remove `sync.db-wal` and `sync.db-shm`, start. The devices
  put back what is newer.
- **Lost for good**: start an empty one. On each device: leave the account, then join. The first one brings everything.
- **Check**: `curl -s http://127.0.0.1:18453/v1/health` answers `{"ok":true,"service":"godwit-sync"}`.
- It takes 13 MB of memory at rest, and up to 200 MB while a device sends files of 25 MB (three at once).

## The first device

`godwit-sync enrol` prints `gs1.…`. On the computer: Settings › Godwit account, the https address, that key. Then the page makes the
keys of other computers and programs. An iPhone or iPad gets one in its set-up code (ADR 0074).

A key from the page holds the account's own keys: whoever has it, and reaches the server within 15 minutes, can read the account.

## An agent's Godwit

It needs the `godwit` binary for Linux **and** `libSqlitecore.so` beside it, or `MYGO_NATIVE_SQLITECORE` with the path of that file. `mygo build` puts both in
its package; `go build` leaves the library in `~/.cache/mygo/natives/`. Without it the program says
`Sqlitecore has no build for linux-amd64`.

    godwit --headless --peer --program Hermes --mcp-port 18454 --data-dir /var/lib/godwit-hermes

- `--program`: the name on every draft written there. Without it, the name that the MCP client gives.
- `--mcp-port`: MCP over HTTP on `http://127.0.0.1:PORT/mcp`.
- `--data-dir`: short. It holds a Unix socket, whose whole path has room for about 100 characters.
- **Keychain**: a server has none, so give it a file. `GODWIT_KEYRING_FILE` is the file it makes, `GODWIT_KEYRING_KEY_FILE` a file with the key,
  64 hexadecimal characters, mode 0600: `umask 077; openssl rand -hex 32 > keyring.key`. Every `godwit` command below needs the same two variables.

Set it up once, while it runs. A key is read on stdin, so that no process list shows it:

    godwit peer --data-dir DIR join --url https://HOST:18453 --name Hermes     # the key: the Mac's page, « a program »
    godwit peer --data-dir DIR archive --url https://HOST:PORT                  # godwit-archive's key: needed to answer a mail
    godwit peer --data-dir DIR status                                           # JSON: on, problem, pending, last_sync, accounts, archive
    godwit peer --data-dir DIR leave

Then give the agent the endpoint and the token that `godwit mcp token --data-dir DIR` prints, as `Authorization: Bearer <token>`. Its tools:
`list_accounts`, `list_drafts`, `get_draft`, `create_draft`, `draft_reply`, `draft_forward`, `update_draft`, `delete_draft`, `add_draft_attachment`, `add_draft_image`.
None sends. Use the HTTP endpoint: `godwit mcp` (stdio) lists the tools of a user's Godwit, and most of them fail here.

- `draft_reply` and `draft_forward` name the mail by `archive_id` (msgvault's message id) or `rfc822_message_id`. The second needs
  `GET /v1/search?messageID=` in godwit-archive (docs/ios.md).
- `add_draft_attachment` reads files as the program's user. Give that user nothing that must not be attached.
- It takes 60 MB of memory at rest, 19 MB of them its own.

It never has a password, and it cannot be given one: an account's row says only its name and address.
