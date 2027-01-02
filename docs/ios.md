# Godwit for iPhone and iPad

A SwiftUI app over Godwit's own engine, which runs inside the app. Fork only (FORK.md). iOS 26 and later,
French interface, bundle `org.tranie.godwit`.

## Decisions (the user's, 2026-12-31)

- The engine runs on the phone. The app works with the Mac off and offline; it keeps recent mail only.
- Everything on screen is native SwiftUI. Web views show the body of a mail and nothing else.
- First version: unified and per-account mailboxes, conversations, search, compose, reply, attachments, swipes,
  undo send, three columns and a keyboard menu on the iPad, the user's views, labels, sign-in codes, masked
  addresses, widgets, share sheet, Shortcuts, Apple notifications. Wit came with the third round (below).
- Another Godwit sets the phone up with one QR code (ADR 0074).
- Mail behind DavMail and Proton Bridge is reached over Tailscale with TLS. Plaintext stays loopback-only.

## Parts

| Path | What |
|---|---|
| `cmd/godwit-ios` | The engine as a C archive. JSON-RPC (package rpc, `ui` role) over function calls: iOS starts no second process, and the container's path is too long for a socket. |
| `ios/gen` | `go run ./ios/gen` writes `GodwitKit/Sources/GodwitKit/Generated` from core. Never edit those files. |
| `ios/GodwitKit` | Types (`Core.*`), calls (`Engine`), JSON-RPC client. No UIKit. |
| `ios/Godwit/App` | `AppModel` (engine, shared state, events), `Router` (where the user is), `MailActions` (actions with undo), root views. |
| `ios/Godwit/{Sidebar,List,Search,Reader,Compose,Wit,Settings,Pairing,System}` | One folder per area. |
| `ios/Shared` | Compiled into the app and its extensions. |
| `ios/Widgets`, `ios/Share`, `ios/Notify` | The extensions. |
| `ios/project.yml` | The Xcode project (XcodeGen). |

## Rules

- Read the engine's doc comments (`Generated/Service.swift`, then core) before a call. The desktop interface
  (`app/`) shows how each call is meant to be used: follow its order of calls and its handling of errors.
- Swift 6 with full concurrency checks. State is `@Observable @MainActor`. No Combine, no view model per view when
  `@State` does, no third-party package.
- System components first: `NavigationSplitView`, `List`, `Form`, `swipeActions`, `searchable`, `refreshable`,
  `contextMenu`, `ToolbarItem`, SF Symbols, Liquid Glass as the system applies it. Semantic colours and fonts
  only, so dark mode and Dynamic Type work. Touch targets of 44 pt. An `accessibilityLabel` on every icon button.
- Texts are French literals, short and simple, as Apple Mail words them. "Boîte de réception", "Archiver".
- The width is `\.windowWidth`: inside a split view, `horizontalSizeClass` is the column's, compact on an iPad too.
- A row that is one message (a search, sent mail, no grouping) opens with `Router.open(_:)` and its message: the
  reader then acts on that message alone. `Router.thread` alone opens the whole conversation.
- A mail of the archive opens with `Router.open(archived:)`. It shows in the reader's place while `Router.place` is
  nil, so no action on mail can reach it.
- A search's filters become queries in `SearchFilters` (GodwitKit), the engine's and the archive's. The archive is
  asked only by `MailSearch.askArchive`, from the user's tap.
- Each window has its own `Router`, from the environment. `Router.shared` is that of the main window in front: only code
  without a view uses it (a notification, a shortcut, a link), and `Windows.raise` brings that window forward.
- A mail is written with `router.sheet = .compose(…)`, always: the window decides whether it is a sheet or a window of its own.
- A row of the middle column takes `.rowFrame()`, which gives it the iPad's margins and leaves the iPhone's alone.
- A sheet hides the lists' toast: `.showsFailures()` on its content shows there what goes wrong.
- A list reloads with `.task(id: model.changes)`, keeps its rows while it does, and never jumps.
- Errors: a sentence the user understands, and what to do. Never `print` mail, an address or a secret.
- Each area edits only its own folder. A change that another folder needs goes in the report, unless it is a
  small addition to `App/` that breaks nobody.

## Checking

- `ios/Tools/typecheck-remote.sh [Godwit|Widgets|Share|Notify]`: types against the iOS SDK, about 15 s. Run it
  after each file. It is the only Swift check for the app before GitHub's. `Godwit:debug` also checks `App/Demo.swift`.
- GodwitKit: `docker run --rm --memory 1800m --cpus 3 -u $(id -u):$(id -g) -e HOME=/tmp -v $PWD/ios/GodwitKit:/w -w /w swift:6.2 swift test -j 2`.
  Put logic worth a test there (it has no UIKit).
- `.github/workflows/fork-ios.yml` builds the app and starts it in the simulator.

## Set-up from another device (contract; ADR 0074)

`core/devicetransfer.go` holds the API. The QR code holds `godwit://setup?v=2&h=<host,host>&p=<port>&k=<key>`:
32 random bytes in base64url. The sender listens on the computer's private addresses for 3 minutes, serves
one transfer to a device that proves it has the key, and stops as the last byte leaves. Each connection adds an
ephemeral X25519 secret, and the payload is AES-256-GCM. It carries accounts with their credentials, signatures,
identities, labels, views, the settings that make sense on a phone, SimpleLogin and the push relay. Rules stay on the
computer, or both devices would run them. The app takes a code only from its scanner or its paste field: it refuses a
link opened from outside. Its preview shows every server that the phone would use.
An account on localhost needs a `DeviceRoute`.

## Notifications (contract)

The relay (`vps/godwit-push` in the user's chezmoi repo) sees new mail on the server and pushes it to Apple.
`PushRelay` gives the app its URL and bearer key.

- `PUT <url>/v1/devices/<token hex>` `{"environment":"development","key":"<base64, 32 bytes>","name":"iPhone","accounts":["a@b.c"]}` → 204.
  `DELETE` the same path → 204. `GET <url>/v1/health` → `{"ok":true}`. All with `Authorization: Bearer <key>`.
- Push: `{"aps":{"alert":{"title":"Nouveau message"},"mutable-content":1,"sound":"default","category":"MAIL"},"e":"<base64>"}`.
  `e` is AES-256-GCM in CryptoKit's combined form (12-byte nonce, ciphertext, 16-byte tag) under the device's key, of
  `{"from":"","fromName":"","subject":"","snippet":"","account":"a@b.c","messageID":"<id@host>","date":"RFC 3339"}`,
  with `"code":"482913"` when the mail holds one sign-in code: iOS reads it in the notification and offers it above the keyboard.
  At most 4096 bytes in all: the relay cuts the snippet. Apple sees only "Nouveau message".
- The app finds the mail by `messageID` and `from` together: a sender chooses the Message-ID, so another
  person's mail can carry the same one. A reply that would go to any other address than `from` stays a draft.
- `Notify` decrypts and fills in the notification. Without the key it leaves the title as it is.
- Actions of the category `MAIL`: `ARCHIVE`, `REPLY` (text input), `READ`.

## Sharing with the extensions

No App Group: only the account holder can create one. The app and its extensions share a keychain access group,
`$(AppIdentifierPrefix)org.tranie.godwit.shared`, for small values (unread count, the newest mail for the widget,
the push key), and a named pasteboard of the team for shared files. The engine's secrets stay in the app's own group.

## Second round (the user's choices, 2026-12-31, after a first use on his iPhone)

- **Archive.** Only mail, only on demand: a button « Chercher dans l'archive » under the results, on the Mac and the phone.
  Nothing goes to the server without that tap. `core/archivesearch.go` holds the API, ADR 0075 the reasons.
- **Snooze** (« Mettre en attente »), on the Mac and the phone. `core/snooze.go`, ADR 0076.
  `SnoozeTimes(zone, "fr")` gives the times to offer with their labels. `Snoozed` is the list « En attente ». The folder
  of role `snoozed` gets no row. In a list, `Returned` marks a conversation that came back, and `LastDate` already
  sorts it. After `Snooze`, `UndoSnooze`, `Unsnooze` and `UndoUnsnooze`, and on a `snoozed.changed` of the kind `returned`,
  call `SyncSnoozed()` inside a background task: until then the mail is still where it was on the other devices. It
  costs no connection when there is nothing to tell. Keep what `Unsnooze` returns for `UndoUnsnooze`. A `snoozed.changed`
  with an error is for the user: of the kind `moved`, he had moved the mail on another device before, and it stays there;
  else the server refused, and the mail is back.
- **Mailboxes screen.** He loves the top. The accounts below stay sections that open in place, but well made: a real
  logo that shows on black and on white, a clear name (not a grey header that looks off), the unread count, and an
  account's trouble in plain words.
- **Swipes** he can choose, as in Mail's settings.
- **6 months of mail** on the phone, not 3, with one setting for all accounts. 3 months took 240 MB for his 8 accounts.
- **Search filters** on the phone: person, account, date, unread, starred, attachment, label.

### How the phone does it

- `AccountMark` draws an account everywhere, and `MarkStore` reads each uploaded image once. `LogoTone` measures
  its pixels and picks a white or a dark tile. The widgets get the marks as PNG through `SharedStore`.
- Swipes (`SwipeChoices`) stay on the device. The mailbox's role can change what a choice does: "Archiver" in the
  trash puts the mail back.
- `Snoozes` follows `snoozed.changed` and plans a local notification for each return. iOS keeps 64 for an app and
  drops the rest in silence, so only the next 48 are planned. iOS wakes nobody when another device changes a snooze:
  a suspended app corrects its notifications at its next refresh.
- "De retour" is the engine's `Returned`, on a conversation and on a single message. The times to offer are the
  engine's too (`SnoozeTimes`).
- `Snoozes.push` syncs an account after a snooze, its undo or a return, and holds a background task (`Awake`) meanwhile.
- The push relay announces no Message-ID twice, so a return shows the iPhone's own notification alone.
- A full swipe does only its own choice. Where the mailbox has no such action, it shows the buttons and does nothing.
- `ArchiveTrouble` and `EngineMessage` go by the error's code (`ErrorCode`). A new code needs a French sentence there.
- `KeptRange` moves the accounts with exactly 3 months to 6, once. A shorter range never deletes stored mail
  (`backfill` in `backend/imapbackend/sync.go`), and an Exchange account does not fetch older mail for a longer one.

### godwit-archive (contract)

`vps/godwit-archive` in the user's chezmoi repo: a read-only door to msgvault, mail sources only, on the tailnet at
`https://personal-vps.tail2293cd.ts.net:18451`. All calls are GET with `Authorization: Bearer <key>`, answers are JSON.

- `/v1/health` → `{"ok":true}`
- `/v1/search?q=&from=&account=&after=&before=&attachments=1&offset=` → `{"hits":[{"id":1,"messageID":"<id@host>","account":"a@b.c",
  "subject":"","from":"a@b.c","fromName":"","snippet":"","date":"RFC 3339","attachments":true}],"next":25,"meaning":true}`.
  25 hits a page; `next` 0 for no more, else any larger number, to send back as it is; `after` (included) and `before` (not) are `YYYY-MM-DD`, in UTC.
  `meaning` is false when the search was by words alone. That is no fault when `q` is empty: a sender has no meaning
  to search, so show no warning then.
- `/v1/mail/<id>` → the hit's fields, and `"to":[],"cc":[],"html":"","text":"","files":[{"id":"","name":"","type":"","size":0}]`.
  Two optional fields serve an answer: `"replyTo":["a@b.c"]`, who asks to be answered in place of `from`, and
  `"references":["<id@host>"]`, the thread's earlier Message-IDs, the oldest first.
- `/v1/mail/<id>/files/<file id>` → the bytes. A file of another mail is 404.
- Errors: `{"error":"<code>"}` with 400 `bad_request`, 401 `unauthorized`, 404 `not_found`, 503 `unavailable`.
- Time: an answer (a file: its start) comes within 25 s. A search that has no meaning after 12 s is done by words.
  The engine waits 35 s (`archiveTimeout`). An archive that it reached and that took longer is `archive_timeout`. One
  that it cannot connect to within 10 s is `archive_unreachable`: only that one is about the network or Tailscale.
  Cancel the call when the user leaves the search: the server then stops its work, and only two searches run at once.
- `GET /v1/search?messageID=<id@host>` → a page with the mail that has exactly this Message-ID, or none. An agent's Godwit answers a mail by it (ADR 0078).
  Without it, only the archive's own ids work there (`archive_message_id`).
- Messages whose Message-ID starts with `godwit-snooze.` (ADR 0076) never come out of a search or a read.

## Third round (the user's choices, 2027-01-01, after a first use on his iPad)

- **iPad spacing.** "Not enough room between the blue dot of unread mail and the sidebar."
- **Wit, whole.** Questions about mail, drafts, triage with his approval, rewriting in compose, summary, translation, reply
  suggestions. It reaches the same models as on his Mac, the read tools of msgvault (people, mail, chats) and Hermes.
  Every AI feature runs **on demand only**: a button, never on opening a mail. Automatic ones stay off by default.
- **A Godwit account** (« Compte Godwit »): his own server keeps views, labels, signatures, settings and drafts the same on all
  his Godwits, without a new QR code. **Drafts that Hermes opens show on every device**, in a place of their own, live.
- **A real iPad app**: drag mail to a mailbox, compose in its own window, attachments out to other apps, the Mac's shortcuts.
- **Spotlight and Siri**: mail in the iPhone's search, « Demander à Wit » from Siri and Shortcuts. The index stays on the device.
- **Calendar invitations**: a card with the date, accept or decline, add to the calendar. On the Mac too.

### Wit on the phone (contract; ADR 0077)

- The engine in the app runs Wit itself (`core/wit.go`, pi on moejs). Only the models and the context tools are remote.
- The door is `vps/godwit-wit` in the user's chezmoi repo, `https://personal-vps.tail2293cd.ts.net:18452`, with
  `Authorization: Bearer <key>` on every path:
  - `GET /v1/health` → `{"ok":true,"models":["gpt-6.2-sol",…],"tools":13}`
  - `GET /v1/models`, `POST /v1/responses` → the user's model gateway (OpenAI Responses, streamed), for the models it lists and no other.
  - `/mcp` → an MCP server over streamable HTTP with the 12 read tools of `wit-context-mcp` and `ask_hermes`.
  - Errors are `{"error":"<code>"}`: 401 `unauthorized`, 403 `model_not_allowed`, 404 `not_found`, 429 `busy`, 503 `unavailable`.
- core: `WitServer{URL, Key, KeySet, DefaultModel, SmallModel, Models}` with `GetWitServer`, `SetWitServer` and `CheckWitServer`, ui role only, kept as
  `ArchiveServer` is (`core/archiveserver.go`). The computer stores it only to hand it over. On a phone it makes one managed model
  service and one managed MCP server, granted, whose tools have the trust that they have on the computer.
- The set-up code carries it, with the user's instructions (`AGENTS.md`), masking settings and account profiles. The preview names the host.
- `WitServer` also has `Tools`, their number. `SetWitServer` asks the server, except for another choice among its `Models`. `CheckWitServer` returns what
  is saved after it asked, and connects to the tools again.
- `FollowConversationStream(id)` gives the conversation, then each event of its runs, none missed and none twice. Use it, not
  `GetConversation` and `SubscribeConversation` side by side. `SuggestReplies(messageID)` is the button's `QuickReplies`, and `RunSkill` the reader's summary and translation.
- A failed run's `Err` has a `Code` (`ai.Code`) and a `Detail`: `wit_key`, `wit_model`, `wit_busy`, `wit_unavailable` or `wit_unreachable`. A failed question's
  `Failed` is `ai:<code>` or `ai:<code>:<detail>`. `cut` is an answer that iOS, a quit or the network stopped: offer to ask again.
- `ResolveApproval` of a context tool can fail with one of these codes: the call still waits, and the user tries again.
- Files: `core/witserver.go` (the server), `core/witnet.go` (its connection), `core/devicetransfer_wit.go` (what goes along). The demo's questions and
  what it answers are in `core/internal/testmail/demo/wit.go`.

### How the phone shows Wit

- `GodwitKit/Wit` is what the engine says, read and tested without a screen. `WitTalk` turns the events of a run and the saved
  conversation into turns and their parts. `WitText` reads an answer's Markdown as it comes. `WitCard` reads an approval. The tests replay events of the real engine:
  after a change of a run's events, write `Fixtures/wit.json` again (`core/wit_sequences_test.go`).
- `Wit.shared` holds the conversations on screen, so an answer goes on while its view is away. `WitSession` is one conversation: it follows it (`FollowConversationStream`), then asks.
  Every entry point shows `WitSetup` while `Wit.isReady` is false.
- Places: the mailbox `.wit` has the list and the page. `Router.showsWit` is the column beside the mail, and `AppSheet.wit` the sheet on a narrow window.
  `Wit.openPanel` chooses between the two. All windows share its one conversation; `Router.reads` is the mail of each, and the window in front puts its own in the question. `Wit.ask(_:_:)` asks a question from a shortcut, once the engine is ready.
- The engine sorts mail at once (`archive_mail` and the like) and records it. The phone shows what was done with « Annuler » (`UndoCleanup`). Only `unstar_mail` asks first.
- A rule stays on the computer: its card copies the words for the Mac, or has Wit do it once here.
- Compose: `WitWriter` stores what is typed, locks the text, and starts the run at that revision. The user accepts a change before it is written, but for the first text of an
  empty draft. `UndoLastAssist` works until something is typed. A selection goes as a range of bytes of the stored HTML (`WitSelection`): when the two texts do not match, nothing is rewritten.
- The reader runs `RunSkill("summarize")`, `RunSkill("translate")` with `Target.Lang`, and `SuggestReplies`, each from a tap. `summaryMode` and `quickReplies` do the same as mail opens, when the user turned them on.
- Away: `WitAway` asks for a `BGContinuedProcessingTask` as the user sends the question, because iOS takes one only while the app is on screen. Each has an identifier of its own under
  `org.tranie.godwit.wit.*`: registering one twice ends the app. Without it iOS gives about 30 s.

### The Godwit account (contract; ADR 0078)

- Server: `cmd/godwit-sync`, one Go binary over SQLite, on the VPS at `https://personal-vps.tail2293cd.ts.net:18453`. It stores ciphertext and
  versions and never sees a key. Each device has its own token, which the user can revoke from any other device.
- Two scopes, each with its own 32-byte key: `shared` (accounts without credentials, identities, signatures, drafts) and `private`
  (views, labels, settings, trusted and blocked senders, each account's AI profile, the servers of push, archive and Wit). Hermes's Godwit has
  only `shared`. A server of the user's is one entry of `syncServers` (`core/syncaccount_items.go`): Wit's has to be added there.
- **Passwords and tokens of mail accounts never go to it**, in any scope. An account added on one device shows on the others as
  « À connecter », with the QR code as the way to do it.
- core: `GetSyncAccount() → SyncAccount{On, URL, DeviceName, LastSync, Problem, Pending, ToConnect}`, `JoinSyncAccount(url, key, deviceName) → SyncAccount`,
  `LeaveSyncAccount()`, `ListSyncDevices() → [SyncDevice{ID, Name, Kind, LastSeen, This, Program}]`, `RemoveSyncDevice(id)`,
  `InviteSyncDevice(program) → SyncInvite{URL, Key, ExpiresAt}`, `ForgetSyncMailAccount(email)`, `SyncAccountNow()`; ui role only.
  - `Problem`: "" or `unreachable`, `revoked` (no longer in the account; `On` is false), `server`, `full`, `damaged`. `Pending` counts what waits to go.
  - `ToConnect` are the mail accounts of the other devices that this one does not have (« À connecter »): `{Email, Name, Provider}`.
    `ForgetSyncMailAccount` hides one on this device alone.
  - `Kind` is `mac`, `windows`, `linux`, `iphone`, `ipad` or `program`.
  - The event `syncaccount.changed` says to read all of it again.
- The set-up code enrols the new device by itself: it is the normal way in. `DeviceTransfer.SyncProblem` says on the device that shows the code why
  it does not, `DeviceTransferPreview.SyncHost` and `SyncReplaces` what the phone would join and leave, `DeviceTransferResult.SyncJoined` and
  `SyncProblem` what came of it. The mail accounts are added whatever came of it.
- **Sending** (ADR 0078): one device sends a draft. On the others it has `SendingFrom` (that device's name), `SendingAt` and `SendingStarted`, and is read-only
  (`draft_elsewhere`). `TakeDraftBack(draftID)` (ui) gives it back; when `SendingStarted`, ask first, since the mail may have left. `stale_draft` from it means
  that something moved: read the draft again. An outbox item that failed with `Reason` `unconfirmed` did not leave: « Renvoyer »
  (`ResolveOutbox` "resend") sends it although another device may have.
- `drafts.conflict` has four more kinds: `device_newer` and `device_older` (`DraftID` is the other version, kept as a draft of its own), `sent_elsewhere`
  (`DraftID` is what was written here since, 0 for nothing) and `taken_back`. With the first two, `OwnDraftID` is the version written here.
- A draft carries `Program` (who wrote it: "Hermes"; "" the user) next to the existing mark of ADR 0043. `ListDrafts` has it, and a device shows
  these drafts under « Préparés par Hermes ». `ProgramDraftCounts() → [{Program, Count}]` is for the sidebar. Only the user sends, from a device (ADR 0003, 0043).
- Hermes's side: the same engine, headless on the VPS (`godwit --headless --peer`), with the accounts' names and signatures and no credentials, so it
  fetches and sends no mail. Hermes writes drafts through its MCP tools, and reads the mail it answers through godwit-archive.
- To run both on a server: docs/godwit-account.md.

How the phone does it:

- `GodwitAccount` (System) holds the account's state, the programs with drafts that wait and the drafts with two versions. It follows the events
  and announces a prepared draft once (`PreparedDrafts` in GodwitKit): one notification for all that the user has not seen, none while he looks at the drafts.
  « Brouillons préparés » in the notification settings turns it off on this device.
- **Time.** In front, the engine's own request waits at the server, so a change shows within seconds. `SetUIForeground(true)` asks again, since that request may have
  died while the phone slept. Behind, `BackgroundRefresh` makes one round beside the mail's, and `handOver` one as the user leaves. iOS chooses when a
  refresh runs, and the relay's push does not start the app (no `content-available`): a draft prepared while Godwit is closed can be announced late.
- **Nothing jumps.** A program's drafts keep the order they came in, however often they are written again. A list changes only when a row does.
- **Compose** sends a program's draft with `ApproveDraft`, and no other screen sends one. A draft that another device sends is read-only there, with « Reprendre ici ».
  Text typed in a draft that was sent or deleted elsewhere meanwhile can go on as a draft of its own (`DraftSession.Clash`).
- **Two versions** show as a section of their own at the top of Brouillons, until one of them is gone.
- A mail account « À connecter » (`ToConnectRow`) leads to the scanner, from Boîtes and from the settings.
- A key made on the phone (`InviteSyncDevice`) needs Face ID or the device's code, as the set-up code does. So do joining an account by hand, and
  taking over what a set-up code brings when the phone has accounts already: it can give it other servers. The Mac asks for a key and a join too.

### Invitations (contract; ADR 0079)

- core: `core/mail/invite.go` reads `text/calendar`; `GetInvitation(messageID, lang) → Invitation?{UID, Method, Summary, Start, End, AllDay, Zone, ZoneOffset,
  Location, Link, LinkHost, Organizer, Attendees, Mine, Status, Answer, Recurrence, Rule, Cancelled, Changed, Outdated, Others, Warning, CanAnswer, …}`, nil
  for a mail without one. `AnswerInvitation(messageID, answer, note, organizer) → InvitationAnswer` takes "accepted", "tentative" or "declined". With a
  `Warning`, `organizer` is the address that the user confirmed, else "". `InvitationFile(messageID)` is a file for a calendar app.
- The answer is a mail (iTIP REPLY) that leaves through the outbox, after the user's tap. Its `OutboxItem` has `Invitation` and no draft. `CancelOutbox`
  takes it back, and the card asks again. Read the invitation again on `outbox.changed`.
- `Invitation` on a `ThreadSummary`, a `ViewRow` and a `MessageSummary` marks a mail with a calendar part: the list shows a calendar for the paperclip.
- The phone: `ReaderInvitation` is the card, and `InvitationWords` and `CalendarRule` (GodwitKit) its words and the rule that EventKit takes.
  `EKEventEditViewController` runs outside the app: no usage text and no permission.

### Translating foreign mail (contract)

- The user reads French and English. A mail in any other language shows a button, « Traduire en anglais », over its text, on the Mac and
  the phone. The language is found **on the device**: nothing leaves it before the tap.
- Settings: `NoTranslate` (the languages he reads, `fr` and `en` for him), `TranslateTo` ("" the reading language; `en` for him), and
  `TranslateMode`: "offer" (the button, the default), "auto" (translates when the mail opens) or "off". The first two follow him to his other devices.
  The mode stays each device's own, and a set-up code hands "auto" over as "offer": only the user turns on AI that runs unasked. The target language, the reading language and the
  interface's count as read without being in `NoTranslate`.
- core: `MailLanguage(messageID) → MailLanguage{Lang, Offer, Auto, To}`, from the mail's text, stored with the message. `Lang` is "" when it
  is not sure. `Offer`: show the button. `Auto`: translate now, without a tap ("auto", never for junk). `To` is the language to ask for.
- The button is `RunSkill("translate", Target{Kind: "message", ID, PreserveHTML: true, Lang: To})`. « Traduire à nouveau » adds `Again: true`,
  which passes over the cache. « Ne plus proposer pour l'allemand » adds `Lang` to `NoTranslate`, with undo. Ask `MailLanguage` again after
  `settings.changed`, and after `LoadFullBody`. A mail that a program opened is not translated by "auto".
- A mail with a good part in a language he reads (a Swiss company's German and French) has no button.

### The iPad, Spotlight and Siri

- **Margins.** In the list's column, the title, the search field and the shape of the row chosen share the system's margin (16 pt), as
  in the sidebar. What a row says is 12 pt inside that shape, so the dot is 28 pt from the edge. Every list has one line for its text.
- **Windows** (`App/Windows.swift`). Three kinds: main, a mail (`MailWindow`), a draft (`DraftWindow`, by its number). iOS keeps the value
  and opens the window again after a restart. `OpenDrafts` has one `DraftSession` for each draft, whatever shows it, so nothing is
  saved twice. A window closed with a draft in its sheet ends that view of it (`Router.writes`). A mail is written in a window of its own where Godwit does not fill the screen, or always, by a setting.
- **Keys** are the Mac's (`cmd/godwit/menubar.go`, `app/settings_shortcuts.go`). The menu asks with `Router.perform`: the list does it to the
  rows chosen (`listCommand`), else the reader to its mail (`readerCommand`).
- **Drags.** `MailDrag` holds the mail while it is dragged, and `MailDrop` refuses what `canDropOnFolder` refuses on the desktop. Another app
  gets a `.eml` (several mails: a zip of them) and their text. iOS says nothing of the end of a drag: the item provider's own end tells it.
  The sidebar's rows use UIKit's drop interaction, which can refuse before the drop.
- **Spotlight.** The engine keeps what the device's search was given in the table `device_index` and returns the difference in steps
  (`core/deviceindex.go`): `NextDeviceIndex`, then `DeviceIndexed` once iOS has it. So a pass that is cut short goes on, and mail that left
  is always taken back. The index is closed while the device is locked (`.complete`), so it waits for the unlock to change. An item
  has an end date in 30 days unless it is given one. A restored device has the mail and no index: the index's client state tells.
  The whole text of a mail is read for a sign-in code only when its subject or snippet speaks of one: reading every text took 20 ms a mail.
- **Siri and Shortcuts** (`System/MailIntents.swift`) ask to unlock, and none sends mail. Apple's mail schemas (`.mail.message`, `.mail.archiveMail`) are not
  used: an app must take all of them or none, and `sendDraft` sends. An app has 10 shortcuts at most; 9 are taken. iOS ends an
  intent after about 30 s: a longer answer of Wit goes on in its conversation. `WitLink.open` is the one tie to Wit's interface.

### Who works where

One branch each, merged into `feat/ios` by the main session. Shared files (`Router`, `GodwitApp`, `Demo`, `SettingsView`, `ReaderView`, `MailActions`,
`rpcbind/bind.go`, `core/store/fork.go`, `devicetransfer_payload.go`) get small additions, in a place of their own, never a reformat.
Generated files (`ios/GodwitKit/…/Generated`, `uiclient`, i18n) conflict by nature: regenerate them, never merge them by hand.
