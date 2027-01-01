---
status: accepted (fork)
---

# Wit on the phone: the user's server gives the models and the tools

Wit runs in the engine (`core/wit.go`, pi on moejs, ADR 0024), and the engine runs in the phone's app. What a phone lacks is
what the computer puts around it: a gateway on localhost for the models, a program that serves the context tools over stdio,
and a folder (`~/.godwit/external`, ADR 0041) that says so. An iPhone has no such folder and starts no process.

`godwit-wit` is a small door on the user's own server to the same models and the same read tools. Its contract is in
docs/ios.md.

## Decision

- **The phone runs Wit itself.** Only the models and the context tools are remote. Mail, approvals, drafts, masking and the
  audit stay on the device, under the same rules as on the computer.
- **`WitServer` is one address and one key**, set as the archive's (ADR 0075): the address in the settings row `wit_server`, the key in the
  keychain, https only (http for a loopback host, for the tests and the demo), no redirect, `ui` role only.
  `GetWitServer` never returns the key.
- **On a phone it becomes one managed model service and one managed MCP server**, both named `wit` and managed by `wit-server`. They
  are the rows of ADR 0041, so the rest of the engine does not know the difference. The user changes them through
  `SetWitServer` only. Changing it updates both, and removing it removes both.
- **A computer only keeps it, to hand it over.** It has its own models, and nothing on it asks the server but the check in the settings.
- **The MCP server is granted at once.** The user typed the server or accepted it in the preview, which names it. A grant
  only lets the engine connect. Each call still asks for approval, unless the user trusts that definition of the tool, and even then
  once the run has read mail (ADR 0004).

The external folder's rule did not change: its model services must be on localhost, because any program can write there. The Wit server is not
on localhost, but only the user can set it.

## What goes along in a transfer

With the server, the set-up code (ADR 0074) hands over what Wit follows on the computer:

| Sent | How the phone takes it |
|---|---|
| The models' names and context windows | The server lists IDs alone |
| `AGENTS.md` | Kept in the settings row `wit.instructions` |
| `ReplyLanguage`, `NoTranslate`, `AIDelete`, `HoldDays` | Replace the phone's |
| Masking: categories, words, patterns, values left alone | Replace the phone's. Masking itself is not sent: it stays on |
| The accounts' profiles (`AIInstructions`) | Also for accounts that the phone has already |
| The user's skills: `SKILL.md` and `references/`, and the list of disabled ones | One that the user changed on the phone stays as it is |
| The trusted tools, each with the hash of its definition | The same definition is trusted, and no other |

- **Nothing that runs by itself is sent**: summaries on opening or on arrival, quick replies, automatic labels, the security scan, AI
  in rules. They are turned off as Wit comes to a phone (ADR 0010). The user can turn one on there, and a later code leaves it on.
- **A second code adds Wit to a phone in use.** It touches nothing else of it. The same code again brings nothing.
- **The preview tells what gets looser**: `Masking` when less would be hidden than now, `AIDelete` when Wit could delete more, or sooner.
- It is part of what is all or nothing: when one piece cannot be saved, the phone's Wit is as it was. The skills come last, and one
  that cannot be written is left out.
- An older sender has no Wit part, and an older receiver does not read it. Neither needs a new version of the code.

## Tools that a phone does not offer

`open_link_in_browser`: the engine cannot open another app, and links in an answer can be tapped. `propose_rule` and `list_rules`: the
rules stay on the computer, or both devices would run them. The system's translation and the recognition model are not there either, and
nothing asks for them: the model translates.

`SuggestReplies` is `QuickReplies` for a button. `Settings.QuickReplies` is about replies that come by themselves, so with it off the
first call still answers.

## The network

- The connection has a transport of its own (`core/witnet.go`), direct when the host is a `ts.net` name or a Tailscale address, as the archive's.
  Other model services keep theirs. The MCP client of other servers refuses private addresses, Tailscale's among them, and still does.
- Not connected after 10 s is "out of reach". The SDK behind the run tries twice more, so the transport answers the same for 4 s without
  trying: the user waits for one timeout and not three.
- A server out of reach is tried again at the next question, its tools too. Elsewhere a failed MCP server waits for the user.
- A failed run says which refusal it was in `ai.Error.Detail`, with the codes of `SetWitServer`'s errors: `wit_key`, `wit_model`, `wit_busy`,
  `wit_unavailable`, `wit_unreachable`. A failed question keeps it as `ai:<code>:<detail>`.

## When iOS stops the app

- **Suspended.** iOS may close the connections without a word, and a read then waits for ever. Nothing tells the engine, but a clock that
  jumps does: while a request is under way, a look every 2 s that comes 20 s late means a suspension. New requests then connect again. TCP keep-alive
  ends a dead connection in 20 s, and a model that thinks in silence keeps its own. An answer that still does not move 40 s after the app went on
  is given up. Both end with `ai.CodeCut`. Connections that rested for 30 s are not used again.
- **Ended or killed.** The question of a run is kept with the run until it first stops. The next start shows it as a failed one, `ai:cut`, which the
  user asks again with one tap. Before, it was lost. This holds on the computer too.
- **A call that waits for the user** waits across a restart. The engine connects to its server before it runs the call. Before, a tool that was not
  connected yet passed for one that had changed. When the server is out of reach, the call goes on waiting.

## Memory

Measured with the test model (`TestWitRunStaysSmall`), 10 requests and 17 mails of 60 KB each: 70 to 86 MB of Go heap at most, of which about 30 MB are
the engine's JavaScript, compiled once. The first question costs 0.35 s more for that, and the next ones about 25 ms besides the model. moejs is an
interpreter on every platform, so the missing JIT of iOS changes nothing.

## Considered

- **Wit on the server**, the phone as a window to it. The server would need the mail, or ask the phone for it, and approvals would leave the device.
- **The app calls the server itself** in Swift. Masking, approvals, trust and history would have to be written twice.
- **Trusting the server's tools by name.** A definition that changed would keep a trust that the user gave to another one.
- **A notice from the app when it goes to the background.** The clock needs no help from the interface, and also sees a suspension that iOS announced too late.
