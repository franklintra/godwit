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
- **One row in the sidebar** opens the page. The rows under each inbox are gone; the mailbox mode (ADR 0053,
  0058) stays in Settings.
- **The reader's badge opens a card**: who writes to the address, how much, rename, copy, on or off. Apple has
  no API, so its addresses link to the Apple account.
- **Rename writes the note**, never SimpleLogin's name: people the user writes to see the name.
- **Compose has one switch.** On, the draft leaves from the alias the recipient's site already has. With none,
  the draft is marked in `masked_drafts` and the send makes the alias, so an abandoned draft makes none.
  Every send goes through `prepareSimpleLoginSend`, which settles the alias, and `simpleLoginOutgoing`
  refuses a draft still marked: no path sends it from the account's own address. Picking a From clears it.

## Egress

`CreateMaskedAddress`, `RenameSimpleLoginAlias` and the send of a masked draft reach the SimpleLogin
instance the user set up, and are audited with its host as in ADR 0053. `MaskedSites`, `MaskedMail`,
`MaskFor` and `SetDraftMasked` read or write stored data only. The `mcp` role gets none of them.
