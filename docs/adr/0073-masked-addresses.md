---
status: accepted (fork)
---

# Masked addresses: one place for SimpleLogin and Apple aliases, by site

ADR 0053 and 0058 show aliases by account and by address: a SimpleLogin row and an Apple relay row under
each inbox, a badge in the reader that does nothing, and one long list in Settings. A user with a hundred
aliases, who mostly receives on them, looks for a **site** ("what did I give Northdata?") and wants to turn
an address off from the mail that annoys them.

## Decision

- **A site, not an address, is the unit.** `MaskedSites` groups SimpleLogin's cached aliases and the Apple
  aliases that verified mail names. The site comes from the note SimpleLogin's extension writes ("Used on
  shop.example"), else the alias's prefix, else its main sender. The counts are of stored mail:
  SimpleLogin's own cover only its recent activity.
- **One row in the sidebar** opens the page, with the unread mail of every masked address. The rows under
  each inbox are gone. The mailbox mode (ADR 0053, 0058) now only says whether the mail stays in the inbox
  too: the page lists it either way, wherever it is filed.
- **The reader's badge opens a card**: who writes to the address, how much, rename, copy, on or off. Apple has
  no API, so its addresses link to the Apple account.
- **Rename writes the first line of the note**, never SimpleLogin's name, which the people written to see. The
  other lines stay, among them the site the alias was made for.
- **The user can choose a new address**: what it starts with (the site's name until typed over), the domain,
  among those SimpleLogin offers, and on the page the mailbox it forwards to. In compose, "Choose the address"
  makes it at once, and the draft leaves from it whoever it is for.
- **Compose has one switch**, and hiding the address is a state of the draft (`masked_drafts`), not a choice
  of alias. The alias follows the first recipient: at the switch, the one their site has; at the send, the
  same, or a new one when the recipient changed or has none. So an abandoned draft makes no alias, and one
  site never sees another's. The alias of a site serves the domain it was made for or heard from: delta.com's
  is not delta.nl's. A new alias takes one of SimpleLogin's own domains, not the user's, which would name them,
  unless the user picks the address.

## The address never leaves

- The mark is written in the transaction that changes the sender (`maskStmt`). A copy of the draft (a
  conflict with another mail app) gets it in the transaction that inserts it, and the server copy of a draft
  carries it in `X-Godwit-Draft-Masked` for another computer.
- Every send goes through `prepareSimpleLoginSend`, which settles the alias (`chooseMask`, one draft at a
  time), and `simpleLoginOutgoing` refuses a masked draft with no alias.
- A program (`mcp`, a plugin, Wit) cannot change the sender of a masked draft or send it (`ErrDraftMasked`):
  the user hid the address, and an approval card could not name an alias not chosen yet.
- Another From picked by the user ends it, and the switch turned off gives back the sender it replaced.

## Egress

`SimpleLoginAliasOptions` (asked as the dialog opens), `CreateMaskedAddress`, `RenameSimpleLoginAlias` and
the send of a masked draft reach the SimpleLogin instance the user set up, and are audited with its host as in
ADR 0053. `MaskedSites`, `MaskedMail`,
`MaskFor` and `SetDraftMasked` read or write stored data only. The `mcp` role gets none of them.
