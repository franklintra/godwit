# franklintra/godwit fork

This branch, `main`, is upstream Godwit (`godwit-email/godwit`) v1.50.0 plus the fork's features that
upstream does not have, merged for one local build. Upstream PRs come from the `up/*` branches, never
from here. A `build/**` branch at the same commit starts the macOS build.

## Branches

- Base: upstream v1.50.0, merged into the 1.49 fork (no new migration). `store.ForkBase` is 107.
- Merged, in this order: `up/headers`, `up/privacy`, `up/server-drafts`, `up/automation`, `up/openpgp`,
  `up/attached-accounts`, `up/plaintext`.
- Cherry-picked from the earlier fork builds (`build/perf-arch-sl` and the `feat/*` branches merged into
  `main`): IMAP flags by CONDSTORE and the UIDNEXT skip, Backspace on recipient chips, attached accounts in
  the From menu, → choosing the first mail, inline parts and Find counts, a program's draft write reaching
  its compose window, ThreadRows and the targeted refresh, Quick Look on Space, the attachment line above
  the body, extensions for nameless attachments, and `adoptUpdateChecks` (privacy) that the upstream
  rewrite of `up/privacy` left out.
- Upstream 1.43 to 1.45 adopted the rest of the fork, under its own code and ADR numbers: identities,
  identity mailboxes, SimpleLogin, lanes by caller, the body table, compressed bodies, the change journal,
  the reply-status cache, list-before-counts, sidebar arrow keys, opening a draft's attachments, and the
  compose reload on a draft changed elsewhere. The fork's versions of those are gone.
- Upstream 1.46 adopted the menu bar (with Format and Move to), Apple's private relay, sign-in codes and
  confirm links, MCP over HTTP, the missed-UID fill and malformed Message-IDs, and moved to MyGo 1.0. The
  fork keeps on top of them: the Apple relay's OpenPGP refusal and read-receipt clearing, the CONDSTORE
  variant of the UID fill (`fillGapsOf`), and the attachment line above the body.

- Fork only: short MCP results (`mcpserver/compact.go`), so that an agent's context holds less. Lists mark
  each item once and return 20 items by default, a draft write does not repeat the body and the quote,
  `get_message` cuts a long quote (`full` returns it) and `list_accounts` gives the last used aliases
  (`all_aliases` lists them all). `get_message`, `get_draft` and the show tools keep a marker for each field,
  because the views in `web/src/mcp` parse it. When upstream adds a listing tool, use `block` there too.

- Fork only: masked addresses (ADR 0073; `core/masked.go`, `core/masked_send.go`, `app/masked.go`). They replace
  the SimpleLogin and Apple relay rows of the sidebar: when upstream changes `simpleLoginRows` or
  `appleRelayRows`, drop those rows again. The table `masked_drafts` is in `store.ForkMigrations`.

- Fork only: the set-up of an iPhone or iPad by QR code (ADR 0074; `core/devicetransfer*.go`,
  `app/settings_devices.go`, `internal/qr`). `AddAccount` stores the account through `insertAccount`, which the
  set-up shares: when upstream changes the `INSERT INTO accounts` of `AddAccount`, change it there. The table
  `device_routes` is in `store.ForkMigrations`.

- Fork only: the search of the user's mail archive (ADR 0075; `core/archivesearch.go`, `core/archiveserver.go`,
  `app/palette_archive.go`, `app/archived.go`, `app/settings_archive.go`). `NewDraft` goes through `newDraft`, which also
  answers a mail that is not stored: when upstream changes `NewDraft` or `buildDraft`, change it there. `threadHeaders`
  reads the table `archived_drafts`, which is in `store.ForkMigrations`.

- Fork only: snooze (ADR 0076; `core/snooze*.go`, `core/mail/snooze.go`, `core/mailsync/snooze*.go`,
  `backend/imapbackend/claim.go`, `app/snooze.go`). The mail waits in the folder `Godwit En attente` with a state message.
  The sync keeps state messages out of `messages`: when upstream changes what a sync stores or counts of a folder
  (`Held`, `HeldRefs`, `HeldCount`, `KnownIDs`, `applyFlags`, `resetFolder`, `locate`), keep the `snooze_locations` part.
  `mail.DeliveryHeaders` must stay in the `headerFields` of a sync: they tell a state message from a stranger's mail.
  A change of mail follows it between the inbox and the snooze folder: when upstream changes how a move ends (`lostSource`,
  `claim`, `unclaimable`) or `QueueMove`, keep `movePayload.Asked`, `After`, `follow`, `leftInbox`, `putAway` and `rejoin`.
  The tables are in `store.ForkMigrations`. After such a merge, run the storm (`core/snooze_storm_test.go`) with many seeds.

- Fork only: Wit on the phone (ADR 0077; `core/witserver.go`, `core/witnet.go`, `core/devicetransfer_wit.go`, `app/settings_wit_server.go`,
  `core/wittest`). The phone's model service and MCP server are ADR 0041's managed rows with `witManager`, which `syncExternal` leaves alone:
  when upstream changes what it drops or takes over, keep that. `modelTransport` is a method, so that the Wit server has its own connection.
  `externalInstructionsBlock` is `instructionsBlock` here. `snapshot` keeps an ask run's question, and `runLedger.recover` turns it into a
  failed one. `decideAs` connects an MCP server before its call is decided (`reachMCP`).

- Fork only: calendar invitations (ADR 0079; `core/mail/ical.go`, `core/mail/invite.go`, `core/invitations*.go`,
  `app/reader_invitation.go`). An answer is an outbox item without a draft, known by its row in `invitation_answers`: when
  upstream changes `takeBack`, `ResolveOutbox`'s discard, `processOutbox` or `inUndoWindow`, keep the `isAnswer` and
  `answerReplaced` parts. `mail.Outgoing.Reply` adds the calendar part to `Build`. The tables are in `store.ForkMigrations`.

- Fork only: the offer to translate mail in a language the user does not read (`core/lang`, `core/mail/languages.go`,
  `core/maillanguage.go`, `app/reader_language.go`). The language is found on the device. `translationLine` replaces the
  reader's line for a translation: when upstream changes that part of `aiArea`, change it there. `RunSkill("translate")`
  goes to `Settings.TranslateTo`, and `Target.Again` passes over the cache. After a change of what `mail.Languages`
  answers, raise `languageVersion`. The table `message_languages` is in `store.ForkMigrations`.

- Fork only: the mail that Spotlight shows on an iPhone or iPad (`core/deviceindex.go`, `core/mail/codeshown.go`; docs/ios.md). Its condition
  (`indexable`) is made of `notPurgedCond`, `notBinnedCond` and `msgInJunk`: when upstream changes what hides a mail from the lists, it
  follows. The table `device_index` is in `store.ForkMigrations`.

- Fork only: the Godwit account (ADR 0078; `core/syncaccount*.go`, `core/peer.go`, `internal/syncserver`, `cmd/godwit-sync`,
  `cmd/godwit/peercli.go`, `mcpserver/peer.go`, `app/settings_sync.go`). It finds changes by comparing what is stored, so upstream code that
  writes drafts, labels, views, signatures or settings needs no call. Keep, when upstream changes the code around:
  - a new column of `drafts`, or a table of a draft's: add it to `syncDraft`, `draftNow` and `putDraft`, else it does not travel, and a draft that comes
    back from another device loses it. `TestSyncAccountDraftColumns` fails until someone decided.
  - `mayLeave` before `sendItem` in `processOutbox`, and `failOutbox`'s `granted.Delete`: without them two devices send one draft.
  - `checkWritable` in every write of a draft, which is what keeps a draft read-only while another device sends it.
  - `knownCopy` in `notServerDraft`, and `keepsCopies` in the upload of `core/serverdrafts.go`: one device keeps the copies.
  - `SetUIForeground` (`core/ui_state.go`) also asks the account again: the request that waits at the server dies while a phone sleeps.
  - a new setting: `deviceSettingNames` is the list of those that travel, `syncSettingNames` leaves out a device's own.
  The tables are in `store.ForkMigrations`. After such a merge, run its three storms with many seeds, under -race:
  `GODWIT_SYNC_STORM=1-1500 go test -race ./core -run 'TestSyncAccount\w*Storm'`.

Each `up/*` branch stays based on upstream, so it can become an upstream PR on its own. To add one:

1. Merge it with `git merge --no-ff up/<name>`.
2. If it appended a numbered migration to `core/store/schema.go`, move those statements to a new entry in
   `store.ForkMigrations` (`core/store/fork.go`) and remove them from `schema.go`. This step is required,
   even when git merges `schema.go` without a conflict. `TestMigrationsAreUpstreams` fails until it is done.
3. Renumber its ADR if the number is taken, and fix the references (`git grep 'ADR 00xx'`). Upstream 1.45
   uses 0046 OpenPGP, 0047 send-as identities, 0048 plain-text drafts, 0049 network privacy, 0050 server
   drafts, 0051 change journal, 0052 identity mailboxes, 0053 SimpleLogin, 0054 lanes, 0055 the body table
   and 0056 compressed bodies; upstream 1.46 adds 0057 MCP over HTTP, 0058 Apple's private relay and 0065
   the UID fill (several are the fork's, adopted). The fork-only ADRs are 0059 targeted refresh, 0060
   draft header fields, 0061 IMAP flags by CONDSTORE, 0063 agent mail tools, 0064 MCP file attachments,
   0066 open from outside (automation, 0057 before 1.46) and 0067 attached accounts (0058 before 1.46). Older fork commits use other numbers: map fork 0046→0049, 0047→0050,
   0048→0047, 0049→0057, 0050→0046, 0051→0048, 0052→0054, 0053→0055, 0054→0058, 0055→0052, 0056→0053,
   0057→0051, 0058→0056.
4. Regenerate the generated files, in this order: `go tool mygo generate` (it writes the i18n catalog,
   then may fail on a stale client), `go generate ./uiclient`, `go tool mygo generate` again. Commit
   `uiclient/client_gen.go`, and `mcpserver/views/draft.html` (`cd web && bun run views`) if its inputs
   changed. Then run the checks in "Checks".

## Fork migrations

Upstream records its schema version in `PRAGMA user_version`, which is the number of entries in
`store.Migrations`. A fork migration appended there would take the number of upstream's next migration.
A database that recorded that number would then skip upstream's own migration, and stock Godwit would
refuse to open the database ("schema is newer").

The fork therefore never adds a numbered migration:

- `store.Migrations` is upstream's list only. `store.ForkBase` pins its length. Update it when the fork
  moves to a newer upstream release.
- `store.ForkMigrations` holds the fork's schema as named steps. A step holds only additive statements:
  `ALTER TABLE … ADD COLUMN`, `CREATE TABLE` and `CREATE [UNIQUE] INDEX` (`CheckForkMigrations`).
- After the numbered migrations, every `Open` runs each fork statement whose column, table or index is
  missing. No step is recorded. A second open changes nothing. A column lost to a rollback, a downgrade
  or an upstream table rebuild comes back (empty).
- A fork database keeps upstream's `user_version`. The next upstream release runs all of its own
  migrations on it, and stock Godwit of the same release still opens it. Stock Godwit ignores the extra columns and tables.
- If upstream adopts a fork feature with the same names, its migration skips each statement that creates
  an object a fork step declares and the database already has (`skipForkObjects`). It runs its other
  statements as written. Statements for objects that no fork step declares are never skipped.

Rules:

- Never remove a fork step, even after upstream adopts its object. The step is what lets upstream's
  migration skip the object.
- When upstream adopts a feature with a different column type, default or table shape, write the change
  as a new fork step or a fork-only fix in `schema.go`. Do not rely on the skip.
- Before moving to a newer upstream release, read its new migrations. A migration that rebuilds a table
  that holds fork columns (`CREATE TABLE x_new …; INSERT … SELECT …; DROP TABLE x; ALTER TABLE x_new
  RENAME TO x`) drops their data. An `INSERT INTO x_new SELECT * FROM x` fails on the extra columns. Patch
  such a migration in the fork to carry the fork columns over.
- Data changes (backfills) cannot be fork steps. If one is needed, add it to `forkBackfills`
  (`core/forkbridge.go`), which runs after upstream's `store.Backfills` with the same runner, or make it
  idempotent and run it from `applyFork` with its own guard.

Tests: `core/store/fork_test.go`.

## Retired fork rewrites

The fork once ran two data rewrites of its own, `fork.bodies` (bodies to `message_bodies`) and
`fork.bodies_zstd` (compressed HTML), with a `godwit fork-undo` command to reverse them. Upstream 1.43
adopted both as migrations 90 and 91 and the backfills `bodies_move` and `bodies_zstd`, with the same
tables, triggers and zstd framing (a frame in a BLOB, level 3, no dictionary, read by
`store.BodyString`). The fork's rewrite code (`core/store/rewrite.go`, `core/forkrewrite.go`,
`cmd/godwit/forkundo.go`) is gone, and so is `fork-undo`.

A database the fork rewrote (user_version 88 plus fork steps) meets migrations 89 to 94 with those
objects already there. The bridge (`core/store/forkbridge.go`) handles it:

- `skipForkObjects` skips upstream's `CREATE TABLE` for `message_bodies` and `message_bodies_plain`, and
  drops each of the rewrites' triggers before upstream's `CREATE TRIGGER`, so upstream's definitions are
  the ones kept.
- `bridgeRetired`, after the numbered migrations and the fork steps, maps the rewrites' state in `meta`
  to upstream's: `fork.bodies = done` makes `bodies_move` done, `fork.bodies_zstd = done` makes
  `bodies_zstd` done, and a zstd pass that was moving hands its cursor and end to upstream's. It then
  deletes the `fork.bodies*` keys. Any other state leaves upstream's backfill pending, and it moves or
  compresses what is left.
- The fork's `simplelogin_mail` lacks upstream's `auth_failed`: the bridge adds it and marks the
  background pass `fork.simplelogin_auth` (`core/forkbridge.go`), which sets it from each message's From
  and Authentication-Results as upstream's sync does, then deletes its key.

Every step is guarded by what the database holds, so a second open, or a database the fork never
rewrote, changes nothing. Tests: `core/store/forkbridge_test.go`.

Stock Godwit 1.45 opens a bridged database. A fork build older than this one does not (it refuses
user_version 94), so going back to the `build/perf-arch-sl` app needs the database backup taken before
the first open of this build.

Upstream 1.46's migration 96 creates `apple_relay_mail` and `apple_relay_drafts`, which the fork step
`apple-relay` made first with the same definitions: `skipForkObjects` skips them on a fork database at
94. Stock 1.46 has no such skip and fails on that database; this build moves it to 97. A 1.45 fork build
refuses the database once it is at 97, so going back needs the backup taken before the first open.

## The macOS build

`.github/workflows/fork-macos.yml` runs on a push to `franklin/integration` or any `build/**` branch (and by hand once it is on
the default branch). It runs the steps of `ci.yml`'s `package` job for `darwin/arm64` without a DMG,
signing or notarization, on `macos-15-intel` with the newest Xcode (it cross-compiles; the hosted arm64
pool kept acquiring no runner), and keeps `Godwit.app` as the artifact `Godwit-macOS-arm64-<sha>` for 14 days:

```sh
gh run list -R franklintra/godwit -w fork-macos.yml
gh run download <run-id> -R franklintra/godwit -D <dir>
ditto -x -k <dir>/Godwit-macOS-arm64.zip <dir>
```

The app is signed ad hoc, so macOS treats it as a different app from the release: Keychain items that
the release made can ask for permission again, and privacy permissions (notifications, contacts, full
disk access) can need a new grant. The release's updater still runs in this build. Turn off
**Settings → Network privacy → Check for updates automatically** (or set `"automaticChecks": false` in
`~/Library/Application Support/Godwit/updater.json` before the first launch), or the next upstream
release replaces the fork build.

## Checks

Heavy work runs on the VPS (`.worktrees/vps-test <worktree> '<command>'`), not on the Mac. `go test ./app`
and `go test ./core` as a whole go over the job's 3 GB cap: run them with `-run`.

```sh
(cd web && bun install --frozen-lockfile)
go tool mygo generate; go generate ./uiclient && go tool mygo generate
test -z "$(gofmt -l $(git ls-files '*.go'))"
go tool mygo i18n check
go build ./... && go vet ./...
go test ./core/store ./core/mail ./core/mailsync ./core/events ./rpcbind ./mcpserver ./webui ./uiclient ./internal/... ./backend/... ./cmd/godwit
go test ./core -run 'Draft|Header|Server|Network|Setting|Identit|OpenPGP|Open|Send|ThreadRows|Find|Program|Sync|Attach|Account|Mailbox|SimpleLogin|Plain|Bod|Backfill|Fork|Change|Reply|Count|Thread'
go test ./app -run 'Sidebar|Refresh|Shell|Draft|Reader|Attach|Download|Settings|Network|Compose|Boot|Mailbox|SimpleLogin|Account|Plain|OpenPGP|Find'
cd web && bun run typecheck && bun run lint && bunx vitest run
```
