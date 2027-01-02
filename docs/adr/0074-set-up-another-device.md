---
status: accepted (fork)
---

# Set up another device: one QR code, one transfer

The iPhone and iPad app (docs/ios.md) runs its own engine, so it needs every account with its servers and its
credentials. Typing ten accounts on a phone is not acceptable, and the user's own Google client cannot sign in
there without its secret. ADR 0039 plans an encrypted sync between devices; it is not built, and a first set-up
does not need it. The export file (`ExportAccounts`) leaves the credentials out on purpose.

## Decision

- **One device shows a QR code, the other scans it, once.** A computer, an iPhone or an iPad shows one; an iPhone
  or an iPad scans it. Below, "the computer" is the device that shows it. `StartDeviceTransfer` listens on a free TCP port of
  the computer's private IPv4 addresses, and the code holds the addresses, the port and 32 random bytes:
  `godwit://setup?v=2&h=<host,host>&p=<port>&k=<key, base64url>`. Nothing goes through a server.
- **The user allows the device that scanned it, on the one that shows the code.** Until then that device gets nothing,
  so a photo of the code is not enough to take the accounts. Both show the same six digits, and the user compares them: a name proves
  nothing, since anyone can call their phone what they want. A refusal ends the offer, because whoever had the code
  was not the user. No answer in 2 minutes ends it too.
- **Once the user was asked about a device, the offer is for that device or for nobody.** When its connection breaks, before
  or after the user's yes, the code is over. Otherwise someone with a photo of the code could prove it too, wait,
  and cut the phone off while the user compares: the dialog would ask the same question about his device, and the
  user's click would be for that one.
- **Allowing asks for Touch ID, Face ID or the password.** An unlocked computer or phone in other hands must not hand
  out every password. macOS and iOS ask. Where there is nothing to check (Windows, Linux, a Mac or iPhone
  without a password), the button alone decides.
- **An offer is short.** It lives 3 minutes, serves one device, and ends after 5 wrong proofs or devices that asked and
  stopped halfway. A new offer replaces
  it, and closing the dialog takes it back.
- **The offer ends when the last byte of the payload leaves**, whatever the phone answers. The dialog says which device took
  the accounts, with its address. When that device did not confirm, the dialog says so: the user changes nothing if it
  was his phone, makes a new code to try again, or changes his passwords if it was not.
- **The phone previews, then the user picks** (`ReceiveDeviceTransfer`, `ApplyDeviceTransfer`). The payload stays in
  memory for 10 minutes. Nothing is saved before the second call.
- **The preview shows every server the phone would use**: those of each account, the proxy, SimpleLogin, the push
  relay, the mail archive and the Wit server. It also shows the security settings that would protect less. A name and addresses prove nothing: anyone who
  knows the user can write them into a payload.
- **Only a code scanned or pasted in Godwit counts.** The app refuses a `godwit://setup` link that another app or a web
  page opens, and does not contact its host. Such a link could lead to a stranger's computer on a shared network.
- **What accounts share is all or nothing.** The phone checks the settings, the proxy, SimpleLogin and the relay before
  the preview. If one of them cannot be saved, all of them go back to what they were and no account is added.
- **An address the phone has is skipped, never overwritten.** An account is added without asking its server, which
  may be out of reach at that moment (Tailscale off). Its row and its keychain entries are written together or not
  at all, and one failure does not stop the others.

## The connection

- Listeners are bound to the private addresses themselves (RFC 1918, then Tailscale's 100.64.0.0/10), never to all
  interfaces. A receiver refuses a code that names any other address, a name or IPv6.
- Raw TCP, frames with a length. The sender speaks first with an X25519 public key, new for each connection. The
  receiver answers with its own, its name and an HMAC-SHA256. No byte of the payload leaves before that proof is
  checked. The sender then proves the code to the receiver in the same way.
- **The six digits** are made from the connection's key and one random number of each side. The sender sends the hash
  of its number first, then the receiver its own, then the sender shows the number it hashed (Bluetooth's numeric
  comparison). Otherwise someone with a photo of the code, between the two devices, could try numbers until both showed the same digits.
  As it is, they have one chance in a million.
- After the user's yes, and not before, come the audit row and the payload.
- An iPhone never listens on its mobile network (`pdp_ip0`), whose private addresses other customers may reach.
- HKDF-SHA256 makes two keys, one to authenticate and one to encrypt, from the code's key and the X25519 secret, salted
  with both public keys. So a recorded request fails on the next connection, and a proof covers both public keys. A
  recording stays closed even to someone who gets the code later, because the private keys are gone.
- The payload is AES-256-GCM under a random key, and that key goes last, sealed with the connection's. AES-GCM can be
  read as it arrives, without its tag. With the connection's key alone, a receiver that stops just before the end would
  have most of the passwords, and the offer would go on.
- A connection that says nothing is not an attempt: the phone tries every address at once and drops all but one.
- The code's key is added to what `Redact` hides as soon as it exists, on both sides. It is never in an audit row, a
  log or an error.
- The phone looks for the computer for 10 seconds, and retries a host that fails: iOS refuses the first connections
  while it asks the user to allow the local network.

## What is sent

| Sent | Left on the computer |
|---|---|
| Each mail account: servers, user names, sync range, polling, server drafts, label keywords, AI instructions, format, icon (up to 1 MB), parent, order, muted or not | Local archives, automatic purges, OpenPGP keys, address books |
| Its password or API token, its sending password, or its refresh token with the user's own client ID and secret | Access tokens |
| Identities, signatures with their images, labels, saved views | **Rules**: both devices would run them |
| Folders that a view names or to which the user gave a role | Every other folder: the first sync brings them |
| Trusted and blocked senders | |
| SimpleLogin's key and address, how its mailbox and Apple's show | Its cached aliases: read again |
| The user's own proxy with its password | The system proxy's settings |
| The push relay, the mail archive (ADR 0075) | |
| The Wit server with what Wit follows (ADR 0077) | Every AI feature that runs by itself |
| Settings: language (interface, reading), conversations, folding, quotes, label and row display, notifications and their preview, remote images, avatars, security warnings, signature delimiter, compose format | Theme, sizes, sidebar, window, menu bar and start-up settings, background receiving, Local API, MCP, models, masking, plugins, updates, msgvault, experiments |

A server on localhost, a proxy or a SimpleLogin on localhost is never sent as it is.

**Ids differ between devices**, so the receiver maps each one: accounts by address, folders by the server's own
reference, signatures by name and text, labels by slug. A label the user made has a slug built from its row's id
(`u12`), so it gets a new one. A view whose account or folder did not come along is left out, because it would show
nothing, or something else.

**A device with no account takes over the other one's labels, views and settings. A device that has accounts keeps
its own**, and only gets the labels, views and SimpleLogin it does not have. So a second code adds a forgotten account
and changes nothing else, with one exception: **another push relay, mail archive or Wit server, or another key, replaces the phone's** once the
user accepts the preview, which names both. Without that, a leaked key could not be changed. The phone's settings can also
forget the relay and turn off the proxy.

**A phone keeps at most 6 months.** A range of 1 to 6 months stays. Any other becomes 6 months, also a number of
messages: the newest 2000 of a quiet folder go back years.

## OAuth refresh tokens are copied

The phone does not sign in again: it gets the computer's refresh token, and both devices use the same grant.

- **Google does not rotate refresh tokens.** Both devices go on with the same one. Revoking the grant, or changing
  the Google password, signs both out.
- **Microsoft returns a new refresh token with each refresh**, and `saveRotated` keeps it. Microsoft documents that
  the old one is not revoked by this, so each device goes on with a chain of its own. If a tenant's policy revokes it,
  the device that comes second gets `token_revoked` and asks for a sign-in.
- The other providers of the table sign in with a password.

The user's OAuth accounts are both Google's, with his own client. A phone account that lost its grant is signed in on
the phone, or removed there and sent again: a code never overwrites it.

## Accounts behind a bridge: DeviceRoute

Proton Bridge and DavMail listen on localhost, so their accounts do not work elsewhere. A `DeviceRoute` says how other
devices reach one: host, ports, TLS or STARTTLS (never plaintext), user name and password. It replaces those of the
payload; the account on the computer does not change. Without a password of its own, it uses the account's. Without a
route, the account goes as a name with the problem `loopback`, so the phone can say why it is missing.

Routes are in the table `device_routes` (`store.ForkMigrations`), and their passwords in the keychain under the
installation's id. Both go with the account. The computer does not test a route: it may not reach that address itself.

## Egress

The transfer hands every credential to another machine, so it follows ADR 0003.

- The methods are `uiOnly`: neither `full` nor `mcp` has them. The user clicks, sees what leaves and shows the code.
- `HandOverDevice` is written before the first byte of the payload, with the phone's address and name. If the row
  cannot be written, nothing leaves and the offer ends. `StartDeviceTransfer`, `ApproveDeviceTransfer`,
  `RefuseDeviceTransfer`, `ReceiveDeviceTransfer`, `ApplyDeviceTransfer`, `SetDeviceRoute` and `SetPushRelay` write rows too, the last ones with the hosts that a
  device will sign in to later.
- What this does not stop: a program of the same user can present the interface's token (ADR 0002) and ask for a
  code, and allow its own device: the check of the user is in the interface. The audit row is then the trace.
- Whoever photographs the code within 3 minutes, and is on the same network before the phone, makes the computer ask
  the user. They get the mail only if the user allows a number that his phone does not show. A photo is worth nothing later, even with a recording of the
  connection.

## Considered

- **HTTPS with a self-signed certificate.** The code would have to carry the certificate's hash, for the same result
  with more parts.
- **SRP or a short code to type.** The camera reads 32 random bytes, so a key exchange made for weak passwords adds
  nothing. The X25519 exchange is there for another reason: a code read from a picture later.
- **An offer that lives until the phone confirms.** Whoever has the code could then take everything, hang up without a
  word, and leave the user with a dialog that says that his phone took it.
- **Testing each account before it is added**, as `AddAccount` does. Every account behind Tailscale would fail when
  the phone is off it.
