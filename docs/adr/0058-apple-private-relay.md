---
status: proposed
---

# Apple's private relay: shown, answered and listed like SimpleLogin's mail

"Sign in with Apple" gives each service an address at `privaterelay.appleid.com`, and iCloud's "Hide My Email" makes aliases at `icloud.com`. Both forward to the user's real address. A forwarded mail comes From a relay address that spells out the sender (`no-reply_at_shop_example_k3v9q2xw7p_a1b2c3d4@privaterelay.appleid.com` stands for `no-reply@shop.example`), signed by Apple (DKIM `d=privaterelay.appleid.com`, selector `prv2019`). Mail that the forwarding address sends to that relay address reaches the sender from the alias. Godwit showed this mail as coming from an unreadable address, and a reply from an identity or another account was dropped by Apple without a bounce the user would connect to it. A user who signs in with Apple at many services can have thousands of such mails, through dozens of aliases.

SimpleLogin (ADR 0053) solves the same problem with an API. Apple has none: Godwit cannot list the user's aliases, cannot make one, and cannot send a new mail from one. So this ADR keeps SimpleLogin's model (the real sender shown "via" the alias, replies through the alias, a mailbox per alias) and builds it from the mail alone.

## Decision

- **Detection and trust come from the mail.** At import, a mail whose From is a relay address that spells out a sender gets a row in `apple_relay_mail`: the relay address, the sender it decodes to, the sender's display name, the alias the mail names and `verified`. `verified` is 1 only when the receiver's own `Authentication-Results` (the topmost group, `ReceiverAuthenticationResults`) show a passing DKIM signature of `privaterelay.appleid.com` or DMARC for it, and no failing one. Anyone can write such a From; only Apple can sign for its domain. Results that Apple adds about the original sender lie below the receiver's and are not read. A display name plays no part. Only verified rows are believed anywhere: the badge, the mailbox, the people in lists and the reply binding.
- **Late results.** The security refresh that fills `auth_results` for older mail also decides `verified` again. A backfill, 90 s after start, records the relay mail that was synced before this version (found through the sender index) and decides the rows not yet verified.
- **Decoding.** The local part ends with `_<alias id>_<sender id>` (lower-case alphanumerics, then hex). Godwit removes that suffix, splits at the last `_at_`, turns `_` into `.` in the domain, and keeps the result only if it parses as an address. An address that does not decode (the user's own alias at the relay domain, for example) is not a sender.
- **The alias** is the first To, then Cc, address at `privaterelay.appleid.com`, `icloud.com`, `me.com` or `mac.com` that does not itself decode to a sender. When the mail names none, the alias is unknown (`''`): the mail is still shown as relayed, and its reply still goes through the relay.
- **Display.** `MessageSummary.Via` (SimpleLogin's type, with `Relay: "apple"`) carries the alias and the real sender; `FromName` is the sender's name. `From` stays the relay address, so replies, blocks and avatars keep using it. Relay addresses in To and Cc, and in conversation participants, show as the people they stand for. The reader's badge reads "via <alias>" (or "via Apple") and its tooltip says that Apple cannot send new mail from an alias.
- **Replies.** Reply and reply-all to a verified relayed mail of the same account bind the draft to the alias (`apple_relay_drafts`). So does a reply whose recipients are all relay addresses that the account received verified mail from (a follow-up in the same conversation). The alias leaves To and Cc, because it is the user. The draft starts unsigned and unencrypted. Compose shows the alias as From. What leaves is From the account's own address, the address the alias forwards to, with no Reply-To and no read receipt, which would name that address. A forward is not bound: it goes to new people, and Apple relays nothing to them.
- **Refusals at send.**
  - On a bound draft, every recipient must be a relay address (`ErrAppleRelayRecipient`): another recipient would get the user's real address.
  - On a bound draft, OpenPGP signing or forced encryption is refused (`ErrAppleRelayOpenPGP`): the key names the real address.
  - On any draft, mail to a relay address must leave from the account's own address, not an identity, and that account must hold mail from each such address (`ErrAppleRelayAccount`). Apple drops anything else. Unverified mail counts here: it binds nothing, and refusing its replies would refuse every reply at a server that writes no `Authentication-Results`.
  - A From picked by hand, or a SimpleLogin alias, ends the binding.
- **Mailbox.** Under each account's inbox, one "Apple relay" row and, while it is open, one row per alias, with their unread counts. The modes are those of SimpleLogin's mailbox (also, only, off; settings key `apple_relay`, default also), set from the row's menu or from the SimpleLogin settings page. `mailboxCounts` counts both services in its single pass over unread inbox mail, and `inboxHidden` hides both when they are "only". Relay mail with an unknown alias counts in the whole row and has no row of its own.
- **No new mail from an alias.** Apple has no API for it, so Godwit offers none. Compose and the reader's tooltip say so.

## Alternatives

- **Trust the From domain alone.** Simple, but anyone can send from a made-up `…@privaterelay.appleid.com`, and a forged mail would then get a trusted "via" badge and the real sender's name. Rejected.
- **Verify DKIM locally** (`VerifyMessageDKIM`) instead of reading the receiver's results. It would need the raw message and a DNS lookup per mail. The receiver already did it, and Godwit already believes its results for the security badge. It could be added later for servers that write no `Authentication-Results`.
- **Generalize SimpleLogin's tables** with a `service` column. Their trust rule depends on SimpleLogin's alias cache and reverse-alias domains, which Apple has no equivalent of. Separate tables keep SimpleLogin's code and data untouched. Only the shared parts (the `Via` type, the people lookup, the mailbox counter and the inbox filter) were generalized.
- **Rewrite From to the decoded sender.** A reply would then go straight to the sender's real address, which Apple cannot relay, and the user's real address would leak. Rejected, as in ADR 0053.

## Consequences

- Mail from Apple's relay reads as its real sender, and replies reach the sender from the alias instead of being dropped.
- Some providers file much of this mail as spam even though Apple's signature passes. Godwit only sees what reaches the folders it syncs, so a server-side "never spam" filter can still be needed.
- Mail at servers that write no `Authentication-Results` is never verified. It shows and is answered as any other mail.
- A relay address from which an account received no mail cannot be written to from that account. This also blocks a first message to a relay address that the user copied by hand, which Apple would drop anyway.
- Schema: one migration with two tables and two indexes, and one settings key.
