package store

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/egoist/mygo/plugins/sqlite"
)

// This file is the franklintra/godwit fork's only change to how the schema
// migrates (FORK.md). Upstream numbers its migrations by PRAGMA user_version;
// the fork never adds a numbered one, so a database it opened keeps
// upstream's number and a later upstream migration of the same number still
// runs. The fork's schema lives in ForkMigrations instead: additive steps
// that every Open applies when their object is missing, after the numbered
// migrations.

// ForkBase is the number of upstream migrations the fork's steps were
// written against: len(Migrations) on the upstream release the fork sits on.
// The steps run only on a database at that version or later, so tests that
// open an older schema (Migrations cut short) see upstream's alone.
// TestMigrationsAreUpstreams fails when len(Migrations) differs: a merged
// branch put a numbered migration in schema.go instead of here.
var ForkBase = 107

// ForkMigration is one fork feature's schema: statements that only add,
// each an ALTER TABLE … ADD COLUMN, a CREATE TABLE or a CREATE [UNIQUE]
// INDEX. Open runs those whose column, table or index is missing, so a step
// is never recorded and a database that lost the object (a downgrade, a
// rollback) gets it back. A step is never removed, even once upstream
// adopts its object: it is what lets upstream's numbered migration skip
// re-creating the object (see skipForkObjects).
type ForkMigration struct {
	Name  string // the feature, unique: "headers", "server-drafts"
	Stmts []string
}

// ForkMigrations are applied in order, after Migrations.
var ForkMigrations = []ForkMigration{{
	Name: "headers",
	Stmts: []string{
		// A draft's own header fields, sent after Godwit's: a JSON array of
		// {"Name","Value"} as mail.CheckHeaders left them, in order.
		`ALTER TABLE drafts ADD COLUMN headers TEXT NOT NULL DEFAULT '[]'`,
		// 1: the message asks for a read receipt to the sending account's own
		// address (Disposition-Notification-To).
		`ALTER TABLE drafts ADD COLUMN read_receipt INTEGER NOT NULL DEFAULT 0`,
	},
}, {
	Name: "server-drafts",
	Stmts: []string{
		// Server drafts (ADR 0050): 1 keeps the account's drafts in its Drafts
		// folder as well as here.
		`ALTER TABLE accounts ADD COLUMN server_drafts INTEGER NOT NULL DEFAULT 0`,
		// One row per copy of a draft in a Drafts folder that Godwit stored or
		// took over. draft_id NULL: its draft was sent or deleted, so the copy
		// goes. token is the draft's X-Godwit-Draft-ID, message_id_hdr the copy's
		// own Message-ID ('' if it has none) and message_id the local message of a
		// copy taken over from another app; either hides the copy from the mail
		// lists. state: appending (the APPEND may have gone through), stored,
		// failed (refused; tried again at the next revision), gone (another app
		// removed it; pushed again at the next revision) or removed (Godwit
		// deleted it; the row goes once the sync drops the local message). seen:
		// a sync stored the copy here once, so its absence means another app
		// removed it.
		`CREATE TABLE server_drafts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			draft_id INTEGER REFERENCES drafts(id) ON DELETE SET NULL,
			token TEXT NOT NULL,
			message_id_hdr TEXT NOT NULL DEFAULT '',
			message_id INTEGER REFERENCES messages(id) ON DELETE SET NULL,
			revision INTEGER NOT NULL,
			folder TEXT NOT NULL,
			server_ref TEXT,
			state TEXT NOT NULL,
			seen INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL)`,
		`CREATE INDEX server_drafts_draft ON server_drafts(draft_id)`,
		`CREATE INDEX server_drafts_account ON server_drafts(account_id, message_id_hdr)`,
	},
}, {
	Name: "identities",
	Stmts: []string{
		// 发件身份 (ADR 0047): the other names and addresses an account sends as
		// (a Gmail send-as address, a shared mailbox, a second name on the same
		// address). signature_id NULL writes with the account's signature;
		// is_default marks the one new mail starts from, none the account's own.
		// A draft's identity_id NULL sends as the account itself.
		`CREATE TABLE identities (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			name TEXT NOT NULL DEFAULT '',
			email TEXT NOT NULL,
			reply_to TEXT NOT NULL DEFAULT '',
			signature_id INTEGER REFERENCES signatures(id) ON DELETE SET NULL,
			is_default INTEGER NOT NULL DEFAULT 0,
			UNIQUE(account_id, email, name))`,
		`ALTER TABLE drafts ADD COLUMN identity_id INTEGER REFERENCES identities(id) ON DELETE SET NULL`,
	},
}, {
	Name: "openpgp",
	Stmts: []string{
		// OpenPGP through the user's GnuPG (ADR 0046): the secret key an account
		// signs with (its fingerprint; '' none) and its defaults for new drafts,
		// and a draft's own choices, NULL while it follows its account's.
		// openpgp_encrypt is off, auto or on.
		`CREATE TABLE account_openpgp (
			account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
			key_fpr TEXT NOT NULL DEFAULT '',
			sign INTEGER NOT NULL DEFAULT 0,
			encrypt INTEGER NOT NULL DEFAULT 0)`,
		`ALTER TABLE drafts ADD COLUMN openpgp_sign INTEGER`,
		`ALTER TABLE drafts ADD COLUMN openpgp_encrypt TEXT`,
	},
}, {
	Name: "plaintext",
	Stmts: []string{
		// A draft's format: 'html' (multipart/alternative) or 'plain' (text/plain,
		// format=flowed). An account's compose_format is what its new drafts
		// start in: '' follows Settings.ComposeFormat.
		`ALTER TABLE drafts ADD COLUMN format TEXT NOT NULL DEFAULT 'html'`,
		`ALTER TABLE accounts ADD COLUMN compose_format TEXT NOT NULL DEFAULT ''`,
	},
}, {
	Name: "perf-indexes",
	Stmts: []string{
		// Unread mail only: the folder, starred and view counts read their
		// rows through it, so they scale with unread mail, not all mail. A
		// query uses it only when its WHERE holds this term as written,
		// instr(m.flags, '\Seen') = 0 (COALESCE or another spelling does
		// not match). An existing database builds it once at its next
		// open: one scan of every message's flags.
		`CREATE INDEX messages_unseen ON messages(account_id, thread_id) WHERE instr(flags, '\Seen') = 0`,
		// Newest threads first across accounts: a unified list walks it and
		// stops at its page instead of sorting every thread.
		`CREATE INDEX threads_last_date ON threads(last_date DESC, id DESC)`,
	},
}, {
	Name: "scan-indexes",
	Stmts: []string{
		// Every message by sender: the contacts gathering (Find, the
		// Contacts page), a sender's From headers (a LIKE on from_addr,
		// which no index range serves: it scans this instead of the
		// table) and a contact's newest mail (ContactAvatar) read it
		// alone, not the message rows that inline bodies spread over
		// the whole file. id is spelled out after date so a sender's
		// mail of one date stays in id order, as a scan of the table
		// gave it: a bare column beside max(m.date) keeps the same row.
		// Building it reads every message's leading columns once.
		`CREATE INDEX messages_from ON messages(from_addr, date, id, account_id, flags)`,
		// The same for mail with a List-Unsubscribe header: a contact's
		// newest list mail. list_unsubscribe sits after the inline bodies,
		// so the test is octet_length, which SQLite answers from the row's
		// header without reading the value: building this reads no more
		// than messages_from. A query uses it only with this term as
		// written; the last column lets it answer the term from the index.
		`CREATE INDEX messages_from_list ON messages(from_addr, date, id, account_id, octet_length(list_unsubscribe)) WHERE octet_length(list_unsubscribe) > 0`,
		// Content-ID first: GROUP BY cid reads the index, not the images.
		`CREATE INDEX signature_images_cid ON signature_images(cid, content_type)`,
	},
}, {
	Name: "linked-mailboxes",
	Stmts: []string{
		// Attached accounts (ADR 0066): the account another one is shown
		// under, one level deep. NULL: a top-level account; removing the
		// parent makes its children top-level again.
		`ALTER TABLE accounts ADD COLUMN parent_id INTEGER REFERENCES accounts(id) ON DELETE SET NULL`,
		// An identity shown as a mailbox (ADR 0052): 'off', 'also' (a row of
		// its own besides the inbox) or 'only' (its mail leaves the inbox).
		`ALTER TABLE identities ADD COLUMN mailbox TEXT NOT NULL DEFAULT 'off'`,
		// The Cc address a draft's From choice added for an identity shown as
		// a mailbox ('' none), so switching From takes out only that one.
		`ALTER TABLE drafts ADD COLUMN group_cc TEXT NOT NULL DEFAULT ''`,
	},
}, {
	Name: "simplelogin",
	Stmts: []string{
		// The SimpleLogin integration (ADR 0053). simplelogin_mailboxes and
		// simplelogin_aliases cache the user's mailboxes and aliases by
		// SimpleLogin's own ids, replaced at each refresh; an alias's mailboxes
		// are a JSON array of {"ID","Email"}, and reverse_domain is the domain of
		// the reverse alias in its latest activity ('' none): the domains mail
		// from a reverse alias of the user's comes from.
		`CREATE TABLE simplelogin_mailboxes (
			id INTEGER PRIMARY KEY,
			email TEXT NOT NULL,
			is_default INTEGER NOT NULL DEFAULT 0,
			verified INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE simplelogin_aliases (
			id INTEGER PRIMARY KEY,
			email TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 1,
			pinned INTEGER NOT NULL DEFAULT 0,
			mailboxes TEXT NOT NULL DEFAULT '[]',
			created_at INTEGER NOT NULL DEFAULT 0,
			forwards INTEGER NOT NULL DEFAULT 0,
			replies INTEGER NOT NULL DEFAULT 0,
			blocks INTEGER NOT NULL DEFAULT 0,
			reverse_domain TEXT NOT NULL DEFAULT '')`,
		`CREATE INDEX simplelogin_aliases_email ON simplelogin_aliases(email)`,
		// The contacts Godwit made or looked up for an alias, by the contact's
		// address (lower case): mail from the alias to contact goes to
		// reverse_alias_address.
		`CREATE TABLE simplelogin_contacts (
			alias_id INTEGER NOT NULL,
			contact TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '',
			reverse_alias TEXT NOT NULL,
			reverse_alias_address TEXT NOT NULL,
			PRIMARY KEY(alias_id, contact))`,
		// Mail SimpleLogin forwarded, by its headers (or, for mail synced before
		// they were fetched, by its From and To), whether or not the integration
		// is on: the alias it was sent to (lower case), the sender SimpleLogin
		// claims ('' unknown) and the reverse alias it came from.
		`CREATE TABLE simplelogin_mail (
			message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
			alias TEXT NOT NULL,
			sender_name TEXT NOT NULL DEFAULT '',
			sender_email TEXT NOT NULL DEFAULT '',
			reverse_alias TEXT NOT NULL DEFAULT '')`,
		`CREATE INDEX simplelogin_mail_alias ON simplelogin_mail(alias)`,
		`CREATE INDEX simplelogin_mail_reverse ON simplelogin_mail(reverse_alias)`,
		// A draft sent from an alias (its address, lower case): it leaves from
		// the account's own address, a mailbox of the alias, to the recipients'
		// reverse aliases.
		`CREATE TABLE simplelogin_drafts (
			draft_id INTEGER PRIMARY KEY REFERENCES drafts(id) ON DELETE CASCADE,
			alias TEXT NOT NULL)`,
		// When an alias last sent: through Godwit (simplelogin_sent, kept across
		// refreshes) or, as SimpleLogin last reported, a reply through it from
		// anywhere (last_reply_at, Unix seconds; 0 none). The From menu lists the
		// aliases used last.
		`ALTER TABLE simplelogin_aliases ADD COLUMN last_reply_at INTEGER NOT NULL DEFAULT 0`,
		`CREATE TABLE simplelogin_sent (alias TEXT PRIMARY KEY, at INTEGER NOT NULL)`,
	},
}, {
	Name: "starred-index",
	Stmts: []string{
		// Starred mail only: the starred thread lists read the threads of
		// their mail from it, not the message rows of every thread, and
		// StarredCounts counts its unread part from it. It holds what
		// notPurgedCond reads (account_id and message_id; id is the rowid)
		// and flags, so neither reads a message row. A query uses it only
		// when its WHERE holds this term as written,
		// instr(m.flags, '\Flagged') > 0. account_id leads, so one
		// account's starred list reads that account's entries only.
		// Building it reads every message row once (the whole file while
		// bodies are inline), so the step builds one index, not a second
		// one for the unread part: starred mail is few, and the unread
		// test reads flags from this index.
		`CREATE INDEX messages_flagged ON messages(account_id, thread_id, message_id, flags) WHERE instr(flags, '\Flagged') > 0`,
	},
}, {
	Name: "apple-relay",
	Stmts: []string{
		// Mail Apple's private relay forwarded (ADR 0058), by its From: the
		// relay address it came from (replies go there), the sender that
		// address spells out, the sender's display name, the user's alias it
		// was sent to ('' when no To or Cc names one) and whether the
		// receiver's authentication results show Apple's signature (1) or
		// not, or not yet (0). Only verified rows are believed.
		`CREATE TABLE apple_relay_mail (
			message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
			relay TEXT NOT NULL,
			alias TEXT NOT NULL DEFAULT '',
			sender_name TEXT NOT NULL DEFAULT '',
			sender_email TEXT NOT NULL DEFAULT '',
			verified INTEGER NOT NULL DEFAULT 0)`,
		`CREATE INDEX apple_relay_mail_relay ON apple_relay_mail(relay)`,
		`CREATE INDEX apple_relay_mail_alias ON apple_relay_mail(alias)`,
		// A reply sent through a relay alias (its address, lower case; ''
		// when the mail it answers named none): it leaves from the account's
		// own address, the one the alias forwards to, to relay addresses only.
		`CREATE TABLE apple_relay_drafts (
			draft_id INTEGER PRIMARY KEY REFERENCES drafts(id) ON DELETE CASCADE,
			alias TEXT NOT NULL DEFAULT '')`,
	},
}, {
	Name: "masked-drafts",
	Stmts: []string{
		// A draft that hides the account's address (ADR 0073): sending it
		// chooses or makes the alias, and nothing sends it without one.
		// recipient is who the alias bound so far was chosen for ('' none);
		// account_id and identity_id the sender to go back to.
		`CREATE TABLE masked_drafts (
			draft_id INTEGER PRIMARY KEY REFERENCES drafts(id) ON DELETE CASCADE,
			recipient TEXT NOT NULL DEFAULT '',
			account_id INTEGER NOT NULL DEFAULT 0,
			identity_id INTEGER NOT NULL DEFAULT 0)`,
	},
}, {
	Name: "device-routes",
	Stmts: []string{
		// How the user's other devices reach an account whose server only this
		// computer does (ADR 0074): the servers and sign-in names that stand in
		// for the account's when a device is set up. password_set: the keychain
		// has the password they take, else it is the account's own.
		`CREATE TABLE device_routes (
			account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
			recv_host TEXT NOT NULL,
			recv_port INTEGER NOT NULL,
			recv_security TEXT NOT NULL,
			recv_path TEXT NOT NULL DEFAULT '',
			send_host TEXT NOT NULL DEFAULT '',
			send_port INTEGER NOT NULL DEFAULT 0,
			send_security TEXT NOT NULL DEFAULT '',
			username TEXT NOT NULL DEFAULT '',
			send_username TEXT NOT NULL DEFAULT '',
			password_set INTEGER NOT NULL DEFAULT 0)`,
	},
}, {
	Name: "archived-drafts",
	Stmts: []string{
		// The mail of the user's archive that a draft answers (ADR 0075), which
		// is not in messages: its Message-ID and its own References, both
		// without angle brackets, for the draft's In-Reply-To and References.
		`CREATE TABLE archived_drafts (
			draft_id INTEGER PRIMARY KEY REFERENCES drafts(id) ON DELETE CASCADE,
			message_id TEXT NOT NULL,
			refs TEXT NOT NULL DEFAULT '')`,
	},
}, {
	Name: "snooze",
	Stmts: []string{
		// Mail put away until a time (ADR 0076). One row per state message in
		// an account's snooze folder, this device's and the others', by its
		// token; the message itself is never in messages. kind is
		// mail.SnoozeState's; of the rows that name a message the one with the
		// highest (seq, created_at, token) counts. until and created_at are Unix
		// seconds (a claim's until is when the server received it), noticed_at
		// this device's clock when it met the row. status: '' (on the server),
		// queued (this device's, still to be stored there), appending (its
		// APPEND may have gone through) or dropped (to be removed there; it no
		// longer counts). checked_at: when it was last
		// looked into whether the row is still of use.
		`CREATE TABLE snoozes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			token TEXT NOT NULL,
			kind TEXT NOT NULL,
			seq INTEGER NOT NULL DEFAULT 0,
			until INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT '',
			server_id TEXT,
			noticed_at INTEGER NOT NULL,
			checked_at INTEGER NOT NULL DEFAULT 0,
			UNIQUE(account_id, token))`,
		`CREATE INDEX snoozes_server_id ON snoozes(account_id, server_id)`,
		// The mail a state names, by Message-ID without angle brackets.
		`CREATE TABLE snooze_mail (
			snooze_id INTEGER NOT NULL REFERENCES snoozes(id) ON DELETE CASCADE,
			message_id_hdr TEXT NOT NULL,
			PRIMARY KEY(snooze_id, message_id_hdr))`,
		`CREATE INDEX snooze_mail_hdr ON snooze_mail(message_id_hdr)`,
		// Where the server has a state message (Gmail: All Mail too). deleted:
		// flagged \\Deleted and not expunged, so it no longer counts.
		`CREATE TABLE snooze_locations (
			folder_id INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
			server_ref TEXT NOT NULL,
			snooze_id INTEGER NOT NULL REFERENCES snoozes(id) ON DELETE CASCADE,
			deleted INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY(folder_id, server_ref))`,
		`CREATE INDEX snooze_locations_snooze ON snooze_locations(snooze_id)`,
		// Mail in a snooze folder that no state names, and since when this
		// device has known: another app put it there, or its state was lost.
		`CREATE TABLE snooze_strays (
			message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
			since INTEGER NOT NULL)`,
	},
}, {
	Name: "invitations",
	Stmts: []string{
		// What the calendar parts read so far say (ADR 0079), so that an older
		// mail of an event knows that a newer one, or a cancellation, came.
		// organizer and attendee are addresses in lower case, recurrence the
		// date of a series ('' none), stamp Unix seconds. attendee is the user as
		// it was invited, or who answers, status his answer. trusted: the mail came
		// from its organizer, as far as anyone can tell, or for a REPLY from the
		// user. Without an event, uid is ''.
		`CREATE TABLE invitation_mail (
			message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
			uid TEXT NOT NULL,
			recurrence TEXT NOT NULL DEFAULT '',
			organizer TEXT NOT NULL DEFAULT '',
			method TEXT NOT NULL DEFAULT '',
			sequence INTEGER NOT NULL DEFAULT 0,
			stamp INTEGER NOT NULL DEFAULT 0,
			starts INTEGER NOT NULL DEFAULT 0,
			ends INTEGER NOT NULL DEFAULT 0,
			attendee TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			trusted INTEGER NOT NULL DEFAULT 0)`,
		`CREATE INDEX invitation_mail_uid ON invitation_mail(uid)`,
		// The answers the user gave here, each with the outbox item that carries
		// it: outbox_id is no reference, as a done item may go. sequence, starts
		// and ends are those of the invitation answered, stamp the answer's own
		// DTSTAMP. An answer taken back, or replaced before it left, is deleted.
		`CREATE TABLE invitation_answers (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			uid TEXT NOT NULL,
			recurrence TEXT NOT NULL DEFAULT '',
			organizer TEXT NOT NULL,
			attendee TEXT NOT NULL,
			status TEXT NOT NULL,
			note TEXT NOT NULL DEFAULT '',
			sequence INTEGER NOT NULL DEFAULT 0,
			starts INTEGER NOT NULL DEFAULT 0,
			ends INTEGER NOT NULL DEFAULT 0,
			stamp INTEGER NOT NULL,
			outbox_id INTEGER NOT NULL)`,
		`CREATE INDEX invitation_answers_uid ON invitation_answers(uid)`,
		`CREATE INDEX invitation_answers_outbox ON invitation_answers(outbox_id)`,
	},
}, {
	Name: "message-languages",
	Stmts: []string{
		// The languages a message is written in, found on this device as it
		// first opens (core.MailLanguage): tags by size with a space between,
		// '' when that is not clear. version is the detector's: a row of an
		// older one is found again.
		`CREATE TABLE message_languages (
			message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
			languages TEXT NOT NULL,
			version INTEGER NOT NULL)`,
	},
}, {
	Name: "device-index",
	Stmts: []string{
		// What the device's own search was given (core/deviceindex.go), one row
		// per message, without a reference: the row of a deleted message says
		// what to take back. stamp is the version given. given 0: the mail holds
		// a sign-in code and was kept out.
		`CREATE TABLE device_index (
			message_id INTEGER PRIMARY KEY,
			thread_id INTEGER NOT NULL,
			stamp INTEGER NOT NULL,
			given INTEGER NOT NULL)`,
		`CREATE INDEX device_index_thread ON device_index(thread_id)`,
	},
}, {
	Name: "sync-account",
	Stmts: []string{
		// The Godwit account (ADR 0078): a row for each thing that travels, by
		// its name on the server. local_id is its row here (0: none, or a kind
		// that has none, known by its name). version is the newest this device
		// knows, base the one the server has; they differ once the server lost
		// some. data is that version, opened; applied 0 while it still has to be
		// put in place here; gone: it says that the thing was deleted.
		// The rest is about what this device has of it: changed is the hash of
		// that now ('-' deleted, '' nothing), since changed_at (this clock's
		// milliseconds), and seen what it was when it and data said the same, so
		// the two differ while there is something to tell. pushes counts the
		// times this device wrote it and pushed is changed at the last one: with
		// them an answer that got lost is no conflict.
		`CREATE TABLE sync_records (
			scope TEXT NOT NULL,
			id TEXT NOT NULL,
			kind TEXT NOT NULL,
			name TEXT NOT NULL,
			local_id INTEGER NOT NULL DEFAULT 0,
			version INTEGER NOT NULL DEFAULT 0,
			base INTEGER NOT NULL DEFAULT 0,
			data TEXT NOT NULL DEFAULT '',
			gone INTEGER NOT NULL DEFAULT 0,
			applied INTEGER NOT NULL DEFAULT 1,
			seen TEXT NOT NULL DEFAULT '',
			changed TEXT NOT NULL DEFAULT '',
			changed_at INTEGER NOT NULL DEFAULT 0,
			pushes INTEGER NOT NULL DEFAULT 0,
			pushed TEXT NOT NULL DEFAULT '',
			PRIMARY KEY(scope, id))`,
		`CREATE UNIQUE INDEX sync_records_local ON sync_records(kind, local_id) WHERE local_id != 0`,
		// A draft's row has more. text is the hash of what its reader would read.
		// While this device's outbox holds it: the item, a nonce of its own and
		// leave, whether it may be sent: '' not asked, 'free' (no other device
		// ever had it), 'asked', 'granted', or 'forced' (the user said so).
		// held: another device is sending it, and who (JSON).
		`ALTER TABLE sync_records ADD COLUMN text TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sync_records ADD COLUMN outbox_id INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE sync_records ADD COLUMN nonce TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sync_records ADD COLUMN leave TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sync_records ADD COLUMN held TEXT NOT NULL DEFAULT ''`,
		// The name on the server of a draft's file, and the files it has.
		`CREATE TABLE sync_files (
			attachment_id INTEGER PRIMARY KEY REFERENCES draft_attachments(id) ON DELETE CASCADE,
			blob TEXT NOT NULL)`,
		`CREATE TABLE sync_blobs (blob TEXT PRIMARY KEY)`,
		// The program that wrote a draft, as it calls itself ('' none, or none given).
		`ALTER TABLE drafts ADD COLUMN program TEXT NOT NULL DEFAULT ''`,
		// What the draft is called on every device and on its copies on a mail
		// server (X-Godwit-Draft-ID), '' until something asks.
		`ALTER TABLE drafts ADD COLUMN uid TEXT NOT NULL DEFAULT ''`,
	},
}}

// schemaObject is what an additive statement creates.
type schemaObject struct {
	kind  string // "column", "table", "index" or "trigger"
	table string // the column's table; "" for a table or an index
	name  string
}

func (o schemaObject) key() string {
	return o.kind + ":" + strings.ToLower(o.table) + "." + strings.ToLower(o.name)
}

var (
	addColumnRE     = regexp.MustCompile(`(?is)^\s*ALTER\s+TABLE\s+"?(\w+)"?\s+ADD\s+(?:COLUMN\s+)?"?(\w+)"?`)
	createTableRE   = regexp.MustCompile(`(?is)^\s*CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?"?(\w+)"?`)
	createIndexRE   = regexp.MustCompile(`(?is)^\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:IF\s+NOT\s+EXISTS\s+)?"?(\w+)"?`)
	createTriggerRE = regexp.MustCompile(`(?is)^\s*CREATE\s+TRIGGER\s+(?:IF\s+NOT\s+EXISTS\s+)?"?(\w+)"?`)
)

// additiveObject is the object stmt creates, if it is one of the statements
// a ForkMigration may hold.
func additiveObject(stmt string) (schemaObject, bool) {
	if m := addColumnRE.FindStringSubmatch(stmt); m != nil {
		return schemaObject{"column", m[1], m[2]}, true
	}
	if m := createTableRE.FindStringSubmatch(stmt); m != nil {
		return schemaObject{"table", "", m[1]}, true
	}
	if m := createIndexRE.FindStringSubmatch(stmt); m != nil {
		return schemaObject{"index", "", m[1]}, true
	}
	return schemaObject{}, false
}

// CheckForkMigrations reports the first fork statement that is not
// additive, or a name used twice.
func CheckForkMigrations() error {
	names := map[string]bool{}
	for _, m := range ForkMigrations {
		if m.Name == "" || names[m.Name] {
			return fmt.Errorf("store: fork migration name %q empty or used twice", m.Name)
		}
		names[m.Name] = true
		for _, s := range m.Stmts {
			if _, ok := additiveObject(s); !ok {
				return fmt.Errorf("store: fork migration %s: not an ADD COLUMN, CREATE TABLE or CREATE INDEX: %.60s", m.Name, strings.TrimSpace(s))
			}
		}
	}
	return nil
}

func (db *DB) exists(ctx context.Context, o schemaObject) (bool, error) {
	var (
		q    string
		args []any
	)
	switch o.kind {
	case "column":
		q, args = "SELECT 1 FROM pragma_table_info(?) WHERE name = ? COLLATE NOCASE", []any{o.table, o.name}
	default:
		q, args = "SELECT 1 FROM sqlite_master WHERE type = ? AND name = ? COLLATE NOCASE", []any{o.kind, o.name}
	}
	rows, err := db.Query(ctx, q, args...)
	if err != nil {
		return false, err
	}
	return len(rows.Values) > 0, nil
}

// applyFork runs the fork statements whose object is missing, one
// transaction per ForkMigration.
func (db *DB) applyFork(ctx context.Context) error {
	if len(Migrations) < ForkBase {
		return nil
	}
	if err := CheckForkMigrations(); err != nil {
		return err
	}
	for _, m := range ForkMigrations {
		var stmts []sqlite.Statement
		for _, s := range m.Stmts {
			o, _ := additiveObject(s)
			ok, err := db.exists(ctx, o)
			if err != nil {
				return err
			}
			if !ok {
				stmts = append(stmts, sqlite.Statement{SQL: s})
			}
		}
		if len(stmts) == 0 {
			continue
		}
		if _, err := db.Transaction(ctx, stmts); err != nil {
			return fmt.Errorf("store: fork migration %s: %w", m.Name, err)
		}
	}
	return db.bridgeRetired(ctx)
}

// skipForkObjects drops from an upstream migration the statements that
// create an object a fork step declares and the database already has:
// upstream adopted a fork feature under the same name, and its migration
// would otherwise fail on a column or table the fork made first. Objects no
// fork step declares are never skipped, so upstream's own migrations run
// exactly as upstream wrote them.
//
// It does the same for the objects of the retired fork rewrites
// (forkbridge.go): a table such a rewrite made is skipped, and a trigger it
// made is dropped first, so upstream's definition replaces it.
func (db *DB) skipForkObjects(ctx context.Context, version int, stmts []string) ([]string, error) {
	declared := map[string]bool{}
	for _, m := range ForkMigrations {
		for _, s := range m.Stmts {
			if o, ok := additiveObject(s); ok {
				declared[o.key()] = true
			}
		}
	}
	out := make([]string, 0, len(stmts))
	for _, s := range stmts {
		if o, ok := additiveObject(s); ok && (declared[o.key()] || (o.kind == "table" && retiredTables[strings.ToLower(o.name)])) {
			has, err := db.exists(ctx, o)
			if err != nil {
				return nil, err
			}
			if has {
				slog.Default().Info("skipping a migration statement the fork already applied", "version", version, "object", o.key())
				continue
			}
		}
		if m := createTriggerRE.FindStringSubmatch(s); m != nil && retiredTriggers[strings.ToLower(m[1])] {
			has, err := db.exists(ctx, schemaObject{"trigger", "", m[1]})
			if err != nil {
				return nil, err
			}
			if has {
				slog.Default().Info("replacing a trigger a retired fork rewrite made", "version", version, "trigger", m[1])
				out = append(out, "DROP TRIGGER "+m[1])
			}
		}
		out = append(out, s)
	}
	return out, nil
}
