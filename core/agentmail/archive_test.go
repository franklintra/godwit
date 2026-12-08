package agentmail

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/sqlite"
)

// The fixtures are msgvault-shaped databases built from the schema of the
// tables Archive reads (ported from mail-send-mcp's tests/test_msgvault.py).
// No test reaches a real msgvault, local or over ssh.

const fixtureSchema = `
CREATE TABLE sources (id INTEGER PRIMARY KEY, source_type TEXT NOT NULL, identifier TEXT NOT NULL, display_name TEXT);
CREATE TABLE participants (id INTEGER PRIMARY KEY, email_address TEXT, phone_number TEXT, display_name TEXT, domain TEXT);
CREATE TABLE messages (id INTEGER PRIMARY KEY, source_id INTEGER REFERENCES sources(id), source_message_id TEXT,
	rfc822_message_id TEXT, message_type TEXT NOT NULL, sent_at DATETIME, sender_id INTEGER REFERENCES participants(id),
	subject TEXT, snippet TEXT);
CREATE TABLE message_bodies (message_id INTEGER PRIMARY KEY REFERENCES messages(id), body_text TEXT, body_html TEXT);
CREATE TABLE message_recipients (id INTEGER PRIMARY KEY, message_id INTEGER NOT NULL REFERENCES messages(id),
	participant_id INTEGER NOT NULL REFERENCES participants(id), recipient_type TEXT NOT NULL, display_name TEXT, email_address TEXT);
CREATE TABLE message_raw (message_id INTEGER PRIMARY KEY REFERENCES messages(id), raw_data BLOB NOT NULL,
	raw_format TEXT NOT NULL, compression TEXT DEFAULT 'zlib', encryption_version INTEGER DEFAULT 0);
CREATE TABLE attachments (id INTEGER PRIMARY KEY, message_id INTEGER NOT NULL REFERENCES messages(id), filename TEXT,
	mime_type TEXT, size INTEGER, content_hash TEXT, storage_path TEXT NOT NULL);
INSERT INTO sources (id, source_type, identifier, display_name) VALUES
	(1, 'gmail', 'franklin@gmail.com', NULL),
	(2, 'imap', 'imap+starttls://franklin@tranie.org@host:1143', 'tranie'),
	(3, 'apple-mail', 'ftranie@ethz.ch', NULL),
	(4, 'apple_messages', '+15551234567', NULL);
INSERT INTO participants (id, email_address, display_name) VALUES
	(1, 'sender@example.com', 'Original Sender'),
	(2, 'franklin@gmail.com', 'Franklin'),
	(3, 'someone@example.com', 'Someone')`

type fixture struct {
	bodyText    *string // nil: NULL
	noBodyRow   bool
	raw         []byte
	rawFormat   string // "mime" when ""
	compression string // "zlib" when ""
}

func ptr(s string) *string { return &s }

func exec1(t *testing.T, db *sqlite.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Execute(context.Background(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// makeDB is a database holding message 100 from source 1, to franklin@gmail.com and cc someone@example.com.
func makeDB(t *testing.T, f fixture) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "msgvault.db")
	db, err := sqlite.Open(context.Background(), path, sqlite.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range strings.Split(fixtureSchema, ";") {
		exec1(t, db, stmt)
	}
	exec1(t, db, `INSERT INTO messages (id, source_id, rfc822_message_id, message_type, sent_at, sender_id, subject)
		VALUES (100, 1, '<original-100@example.com>', 'email', '2026-08-14 15:47:36', 1, 'Original subject')`)
	if !f.noBodyRow {
		var body any
		if f.bodyText != nil {
			body = *f.bodyText
		}
		exec1(t, db, "INSERT INTO message_bodies (message_id, body_text) VALUES (100, ?)", body)
	}
	exec1(t, db, "INSERT INTO message_recipients (message_id, participant_id, recipient_type) VALUES (100, 2, 'to'), (100, 3, 'cc')")
	if f.raw != nil {
		format, compression := cmpOr(f.rawFormat, "mime"), cmpOr(f.compression, "zlib")
		data := f.raw
		if compression == "zlib" && !bytes.HasPrefix(f.raw, []byte("not really")) {
			var b bytes.Buffer
			w := zlib.NewWriter(&b)
			w.Write(f.raw)
			w.Close()
			data = b.Bytes()
		}
		exec1(t, db, "INSERT INTO message_raw (message_id, raw_data, raw_format, compression) VALUES (100, ?, ?, ?)", data, format, compression)
	}
	// The short-form cases of the old lookup_message tests.
	exec1(t, db, `INSERT INTO messages (id, source_id, rfc822_message_id, message_type) VALUES
		(10, 1, '<gmail-id@example.com>', 'email'), (11, 2, '<imap-id@example.com>', 'email'),
		(12, 3, '<ethz-id@example.com>', 'email'), (13, 1, NULL, 'email'), (14, 4, '<imessage-id@example.com>', 'imessage')`)
	return path
}

func mime(headers, body string) []byte {
	return []byte(strings.Trim(headers, "\n") + "\n\n" + body)
}

var plainRaw = mime(`
From: Original Sender <sender@example.com>
To: franklin@gmail.com
Subject: Original subject
Message-ID: <original-100@example.com>
In-Reply-To: <parent@example.com>
References: <root@example.com> <parent@example.com>
Content-Type: text/plain; charset=utf-8
`, "Recovered from the raw plain part.\n")

func lookup(t *testing.T, db string, id int64) Original {
	t.Helper()
	o, err := Archive{DB: db}.Lookup(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func lookupErr(t *testing.T, a Archive, id int64, want string) {
	t.Helper()
	_, err := a.Lookup(context.Background(), id)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Lookup(%d) = %v, want an error with %q", id, err, want)
	}
}

func TestLookupSourceEmail(t *testing.T) {
	db := makeDB(t, fixture{})
	for id, want := range map[int64][2]string{
		10: {"<gmail-id@example.com>", "franklin@gmail.com"},
		11: {"<imap-id@example.com>", "franklin@tranie.org"},
		12: {"<ethz-id@example.com>", "ftranie@ethz.ch"},
	} {
		o := lookup(t, db, id)
		if o.RFC822ID != want[0] || o.SourceEmail != want[1] {
			t.Errorf("Lookup(%d) = %q, %q; want %q", id, o.RFC822ID, o.SourceEmail, want)
		}
	}
	lookupErr(t, Archive{DB: db}, 9999, "no message with msgvault id")
	lookupErr(t, Archive{DB: db}, 13, "no RFC822 Message-ID")
	lookupErr(t, Archive{DB: db}, 14, "not an email source")
	lookupErr(t, Archive{DB: filepath.Join(t.TempDir(), "nope.db")}, 1, "msgvault database not found")
	lookupErr(t, Archive{}, 1, "not set up")
}

func TestLookupFull(t *testing.T) {
	o := lookup(t, makeDB(t, fixture{bodyText: ptr("stored body"), raw: plainRaw}), 100)
	want := Original{
		MsgvaultID: 100, RFC822ID: "<original-100@example.com>", Subject: "Original subject", SentAt: "2026-08-14 15:47:36",
		FromEmail: "sender@example.com", FromName: "Original Sender", To: []string{"franklin@gmail.com"}, Cc: []string{"someone@example.com"},
		Body: "stored body", SourceEmail: "franklin@gmail.com",
		InReplyTo: "<parent@example.com>", References: "<root@example.com> <parent@example.com>",
	}
	if !reflect.DeepEqual(o, want) {
		t.Fatalf("Lookup =\n%#v\nwant\n%#v", o, want)
	}
}

func TestLookupHeaderAddresses(t *testing.T) {
	cases := []struct {
		name, headers string
		replyTo       []string
		deliveredTo   []string
	}{
		{"display name, folded", `
From: "Z.ai Team" <notifications@account.z.ai>
To: <z.hazy152@simplelogin.com>
Reply-To: "Z.ai Team - notifications at account.z.ai"
 <notifications_at_account_z_ai_irjjqdj@simplelogin.co>
Content-Type: text/plain; charset=utf-8
`, []string{"notifications_at_account_z_ai_irjjqdj@simplelogin.co"}, nil},
		{"several", `
From: shop@example.com
Reply-To: contact@lanalusa.com, "Uptown" <uptown@lanalusa.com>
Content-Type: text/plain; charset=utf-8
`, []string{"contact@lanalusa.com", "uptown@lanalusa.com"}, nil},
		{"delivered-to deduplicated", `
From: sender@example.com
To: alias@privaterelay.appleid.com
X-Original-To: franklin@tranie.org
Delivered-To: franklin@tranie.org
Delivered-To: lists.vis.ethz.ch-master@lists.vseth.ethz.ch
Content-Type: text/plain; charset=utf-8
`, nil, []string{"franklin@tranie.org", "lists.vis.ethz.ch-master@lists.vseth.ethz.ch"}},
		{"absent", string(plainRaw[:bytes.Index(plainRaw, []byte("\n\n"))]), nil, nil},
	}
	for _, c := range cases {
		o := lookup(t, makeDB(t, fixture{raw: mime(c.headers, "hello\n")}), 100)
		if !reflect.DeepEqual(o.ReplyTo, c.replyTo) || !reflect.DeepEqual(o.DeliveredTo, c.deliveredTo) {
			t.Errorf("%s: ReplyTo %q DeliveredTo %q; want %q %q", c.name, o.ReplyTo, o.DeliveredTo, c.replyTo, c.deliveredTo)
		}
	}
}

func TestLookupSimpleLoginEnvelope(t *testing.T) {
	raw := mime("From: a@b.example\nX-SimpleLogin-Envelope-To: Shop.X1@Alias.example\nContent-Type: text/plain\n", "hi\n")
	o := lookup(t, makeDB(t, fixture{raw: raw}), 100)
	if !reflect.DeepEqual(o.SLEnvelopeTo, []string{"Shop.X1@Alias.example"}) {
		t.Fatalf("SLEnvelopeTo = %q", o.SLEnvelopeTo)
	}
}

func TestLookupBody(t *testing.T) {
	htmlOnly := mime("From: sender@example.com\nContent-Type: multipart/alternative; boundary=\"b1\"\n",
		"--b1\nContent-Type: text/plain; charset=utf-8\n\n   \n--b1\nContent-Type: text/html; charset=utf-8\n\n"+
			"<html><head><style>p{color:red}</style></head><body><p>Bonjour Fran&ccedil;ois</p><p>Deuxi&#232;me ligne</p></body></html>\n--b1--\n")
	cases := []struct {
		name     string
		f        fixture
		body     string // compared trimmed
		fromHTML bool
		exact    bool
	}{
		{"stored verbatim", fixture{bodyText: ptr("Stored body\n\nline two"), raw: plainRaw}, "Stored body\n\nline two", false, true},
		{"null stored", fixture{raw: plainRaw}, "Recovered from the raw plain part.", false, false},
		{"empty stored", fixture{bodyText: ptr(""), raw: plainRaw}, "Recovered from the raw plain part.", false, false},
		{"blank stored", fixture{bodyText: ptr("   \n\t \n"), raw: plainRaw}, "Recovered from the raw plain part.", false, false},
		{"no body row", fixture{noBodyRow: true, raw: plainRaw}, "Recovered from the raw plain part.", false, false},
		{"plain over html", fixture{raw: mime("From: sender@example.com\nContent-Type: multipart/alternative; boundary=\"b1\"\n",
			"--b1\nContent-Type: text/html; charset=utf-8\n\n<p>the html one</p>\n--b1\nContent-Type: text/plain; charset=utf-8\n\nthe plain one\n--b1--\n")},
			"the plain one", false, false},
		{"html only", fixture{bodyText: ptr(""), raw: htmlOnly}, "Bonjour François\n\nDeuxième ligne", true, true},
		{"quoted-printable latin-1", fixture{raw: []byte("From: sender@example.com\nContent-Type: text/plain; charset=iso-8859-1\n" +
			"Content-Transfer-Encoding: quoted-printable\n\nEnvoy=E9 de mon iPhone\n")}, "Envoyé de mon iPhone", false, false},
		{"unknown charset", fixture{raw: []byte("From: sender@example.com\nContent-Type: text/plain; charset=x-nonexistent-charset\n\nplain despite the bogus charset\n")},
			"plain despite the bogus charset", false, false},
		{"calendar invite", fixture{raw: mime("From: organizer@example.com\nContent-Type: multipart/alternative; boundary=\"b1\"\n",
			"--b1\nContent-Type: text/plain; charset=utf-8\n\n\n--b1\nContent-Type: text/calendar; method=REQUEST; charset=utf-8\n\n"+
				"BEGIN:VCALENDAR\nBEGIN:VEVENT\nSUMMARY:Sync\nEND:VEVENT\nEND:VCALENDAR\n--b1--\n")}, "", false, true},
		{"pdf only", fixture{raw: mime("From: sender@example.com\nContent-Type: multipart/mixed; boundary=\"b1\"\n",
			"--b1\nContent-Type: application/pdf; name=\"scan.pdf\"\nContent-Transfer-Encoding: base64\n"+
				"Content-Disposition: attachment; filename=\"scan.pdf\"\n\nJVBERi0xLjQK\n--b1--\n")}, "", false, true},
		{"html shell", fixture{raw: mime("From: sender@example.com\nContent-Type: text/html; charset=utf-8\n",
			"<html><head></head><body dir=\"auto\"><div><br></div></body></html>\n")}, "", false, true},
		{"attached text", fixture{raw: mime("From: sender@example.com\nContent-Type: multipart/mixed; boundary=\"b1\"\n",
			"--b1\nContent-Type: text/plain; name=\"ATT00001.txt\"\nContent-Disposition: attachment; filename=\"ATT00001.txt\"\n\nOne line from Apple Mail\n--b1--\n")},
			"One line from Apple Mail", false, false},
		{"no raw row", fixture{bodyText: ptr("stored only")}, "stored only", false, true},
		{"no raw, no body", fixture{noBodyRow: true}, "", false, true},
		{"not mime", fixture{raw: []byte(`{"text": "an imessage"}`), rawFormat: "imessage_json"}, "", false, true},
		{"uncompressed", fixture{raw: plainRaw, compression: "none"}, "Recovered from the raw plain part.", false, false},
		{"corrupt zlib", fixture{bodyText: ptr("stored"), raw: []byte("not really zlib")}, "stored", false, true},
	}
	for _, c := range cases {
		o := lookup(t, makeDB(t, c.f), 100)
		got := o.Body
		if !c.exact {
			got = strings.TrimSpace(got)
		}
		if got != c.body || o.BodyFromHTML != c.fromHTML {
			t.Errorf("%s: body %q (from HTML %v), want %q (%v)", c.name, o.Body, o.BodyFromHTML, c.body, c.fromHTML)
		}
	}
	for _, f := range []fixture{{bodyText: ptr("stored only")}, {raw: []byte(`{}`), rawFormat: "imessage_json"}, {bodyText: ptr("s"), raw: []byte("not really zlib")}} {
		if o := lookup(t, makeDB(t, f), 100); o.InReplyTo != "" || o.References != "" || o.ReplyTo != nil || o.DeliveredTo != nil {
			t.Errorf("headers read from no usable raw: %#v", o)
		}
	}
	if o := lookup(t, makeDB(t, fixture{raw: plainRaw, compression: "none"}), 100); o.InReplyTo != "<parent@example.com>" {
		t.Errorf("uncompressed raw: InReplyTo %q", o.InReplyTo)
	}
}

func TestFindByMessageID(t *testing.T) {
	a := Archive{DB: makeDB(t, fixture{})}
	for _, id := range []string{"<imap-id@example.com>", "imap-id@example.com", " <imap-id@example.com> "} {
		if got, err := a.FindByMessageID(context.Background(), id); err != nil || got != 11 {
			t.Errorf("FindByMessageID(%q) = %d, %v", id, got, err)
		}
	}
	if got, err := a.FindByMessageID(context.Background(), "nope@example.com"); err != nil || got != 0 {
		t.Errorf("unknown id = %d, %v", got, err)
	}
}

// --- attachments ------------------------------------------------------------

func addAttachment(t *testing.T, path, filename, hash, storage string) {
	t.Helper()
	db, err := sqlite.Open(context.Background(), path, sqlite.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if storage == "" {
		storage = hash[:2] + "/" + hash
	}
	exec1(t, db, `INSERT INTO attachments (message_id, filename, mime_type, size, content_hash, storage_path)
		VALUES (100, ?, 'application/pdf', 4, ?, ?)`, filename, hash, storage)
}

func storeFile(t *testing.T, store, storage string, data []byte) {
	t.Helper()
	p := filepath.Join(store, storage)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func attachments(t *testing.T, a Archive) []string {
	t.Helper()
	paths, cleanup, err := a.Attachments(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	return paths
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAttachmentsFromTheLooseStore(t *testing.T) {
	db := makeDB(t, fixture{})
	hash := strings.Repeat("a", 64)
	addAttachment(t, db, "invoice.pdf", hash, "")
	store := filepath.Join(t.TempDir(), "attachments")
	storeFile(t, store, hash[:2]+"/"+hash, []byte("%PDF"))
	paths := attachments(t, Archive{DB: db, AttachmentDir: store})
	if len(paths) != 1 || filepath.Base(paths[0]) != "invoice.pdf" || read(t, paths[0]) != "%PDF" {
		t.Fatalf("paths %q", paths)
	}
	if st, err := os.Lstat(paths[0]); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("not a link: %v", err)
	}
	// The store beside the database is the default.
	storeFile(t, filepath.Join(filepath.Dir(db), "attachments"), hash[:2]+"/"+hash, []byte("%PDF2"))
	if p := attachments(t, Archive{DB: db}); read(t, p[0]) != "%PDF2" {
		t.Fatal("default store not used")
	}
	// Each call has its own directory, removed by cleanup.
	first, cleanup, err := Archive{DB: db, AttachmentDir: store}.Attachments(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	second := attachments(t, Archive{DB: db, AttachmentDir: store})
	if filepath.Dir(first[0]) == filepath.Dir(second[0]) {
		t.Fatal("two calls share a directory")
	}
	cleanup()
	if _, err := os.Stat(filepath.Dir(first[0])); !os.IsNotExist(err) {
		t.Fatalf("cleanup left %s", first[0])
	}
	// A message without attachments has none, and no directory.
	if p, _, err := (Archive{DB: db}).Attachments(context.Background(), 10); err != nil || p != nil {
		t.Fatalf("no attachments: %q %v", p, err)
	}
}

func TestAttachmentNames(t *testing.T) {
	for in, want := range map[string]string{
		"../../outside.pdf": ".._.._outside.pdf",
		`..\outside.pdf`:    ".._outside.pdf",
		"..":                "attachment",
		".\x00hidden.pdf":   "._hidden.pdf",
		"":                  "attachment",
		"a:b.pdf":           "a_b.pdf",
	} {
		db := makeDB(t, fixture{})
		hash := strings.Repeat("d", 64)
		addAttachment(t, db, in, hash, "")
		store := filepath.Join(t.TempDir(), "attachments")
		storeFile(t, store, hash[:2]+"/"+hash, []byte("safe"))
		p := attachments(t, Archive{DB: db, AttachmentDir: store})
		if filepath.Base(p[0]) != want || read(t, p[0]) != "safe" || !strings.HasPrefix(filepath.Base(filepath.Dir(p[0])), "godwit-msgvault-100-") {
			t.Errorf("%q: %s, want %s", in, p[0], want)
		}
	}
	db := makeDB(t, fixture{})
	store := filepath.Join(t.TempDir(), "attachments")
	for i, name := range []string{"a.pdf", "a (1).pdf", "a.pdf"} {
		hash := strings.Repeat(fmt.Sprint(i+1), 64)
		addAttachment(t, db, name, hash, "")
		storeFile(t, store, hash[:2]+"/"+hash, []byte(fmt.Sprint(i+1)))
	}
	var got []string
	for _, p := range attachments(t, Archive{DB: db, AttachmentDir: store}) {
		got = append(got, filepath.Base(p)+"="+read(t, p))
	}
	if want := []string{"a.pdf=1", "a (1).pdf=2", "a (2).pdf=3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("names %q, want %q", got, want)
	}
}

func TestAttachmentsExportPackedFiles(t *testing.T) {
	db := makeDB(t, fixture{})
	hash := strings.Repeat("b", 64)
	addAttachment(t, db, "packed.pdf", hash, "")
	store := filepath.Join(t.TempDir(), "attachments")
	os.MkdirAll(store, 0o755)
	log := fake(t, fakeOutcome{Stdout: "packed bytes"})
	paths := attachments(t, Archive{DB: db, AttachmentDir: store})
	if len(paths) != 1 || filepath.Base(paths[0]) != "packed.pdf" || read(t, paths[0]) != "packed bytes" {
		t.Fatalf("paths %q", paths)
	}
	want := []string{"--home", filepath.Dir(db), "--local", "export-attachment", hash, "--output", paths[0]}
	if calls := log(); len(calls) != 1 || !reflect.DeepEqual(calls[0].Args, want) {
		t.Fatalf("msgvault ran with %+v, want %q", calls, want)
	}
	// The store directory may be missing altogether.
	fake(t, fakeOutcome{Stdout: "recovered"})
	if p := attachments(t, Archive{DB: db, AttachmentDir: filepath.Join(t.TempDir(), "missing")}); read(t, p[0]) != "recovered" {
		t.Fatal("not recovered")
	}
	// A failed export is an error that says why, and leaves nothing behind.
	fake(t, fakeOutcome{Stderr: "attachment unavailable", Code: 1})
	if _, _, err := (Archive{DB: db, AttachmentDir: store}).Attachments(context.Background(), 100); err == nil || !strings.Contains(err.Error(), "attachment unavailable") {
		t.Fatalf("failed export: %v", err)
	}
	MsgvaultCommand = filepath.Join(t.TempDir(), "no-msgvault")
	if _, _, err := (Archive{DB: db, AttachmentDir: store}).Attachments(context.Background(), 100); err == nil || !strings.Contains(err.Error(), "could not launch msgvault") {
		t.Fatalf("missing binary: %v", err)
	}
}

// --- ssh ----------------------------------------------------------------------

func TestRemoteUsesOneControlMaster(t *testing.T) {
	log := fake(t, fakeOutcome{Answer: `{"rows": [[1, "x", {"b64": "AAE="}, null]]}`})
	c, err := dialRemote(context.Background(), "personal")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.query(context.Background(), "SELECT 1")
	c.close()
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(rows); got != "[[1 x [0 1] <nil>]]" {
		t.Fatalf("rows %s", got)
	}
	calls := log()
	if len(calls) != 1 {
		t.Fatalf("%d ssh runs", len(calls))
	}
	args := calls[0].Args
	if args[len(args)-1] != "msgvault-tool sqlite-ro" || args[len(args)-2] != "personal" {
		t.Fatalf("args %q", args)
	}
	joined := strings.Join(args, " ")
	for _, opt := range []string{"BatchMode=yes", "ControlMaster=auto", "ControlPath=~/.ssh/cm-godwit-msgvault-%C", "ControlPersist=10m", "ServerAliveInterval=30"} {
		if !strings.Contains(joined, opt) {
			t.Errorf("no %s in %q", opt, joined)
		}
	}
	if calls[0].Env["SSH_AUTOMATION"] != "1" || calls[0].Env["PERSONAL_NO_TS_GUARD"] != "1" {
		t.Errorf("env %v", calls[0].Env)
	}
	var req map[string]any
	if err := json.Unmarshal([]byte(calls[0].Stdin), &req); err != nil || req["sql"] != "SELECT 1" {
		t.Errorf("request %q", calls[0].Stdin)
	}
}

func TestRemoteRetriesAnAuthFailureOnce(t *testing.T) {
	for _, stderr := range []string{"dev@personal: Permission denied (publickey).", "sign_and_send_pubkey: signing failed: communication with agent failed"} {
		log := fake(t, fakeOutcome{Code: 255, Stderr: stderr}, fakeOutcome{Answer: `{"rows": [[1]]}`})
		c, err := dialRemote(context.Background(), "personal")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.query(context.Background(), "SELECT 1"); err != nil {
			t.Fatal(err)
		}
		c.close()
		if n := len(log()); n != 2 {
			t.Fatalf("%d ssh runs, want 2", n)
		}
	}
}

func TestRemoteNeverRetriesTwice(t *testing.T) {
	denied := fakeOutcome{Code: 255, Stderr: "Permission denied (publickey)."}
	log := fake(t, denied, denied, denied)
	c, err := dialRemote(context.Background(), "personal")
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	_, err = c.query(context.Background(), "SELECT 1")
	if err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("err %v", err)
	}
	if _, err := c.query(context.Background(), "SELECT 1"); err == nil {
		t.Fatal("second query passed")
	}
	if n := len(log()); n != 2 {
		t.Fatalf("%d ssh runs, want 2", n)
	}
}

func TestRemoteDoesNotRetryOtherFailures(t *testing.T) {
	log := fake(t, fakeOutcome{Code: 255, Stderr: "ssh: connect to host: timed out"})
	c, err := dialRemote(context.Background(), "personal")
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	if _, err := c.query(context.Background(), "SELECT 1"); err == nil {
		t.Fatal("no error")
	}
	if n := len(log()); n != 1 {
		t.Fatalf("%d ssh runs, want 1", n)
	}
	if _, err := dialRemote(context.Background(), "-oProxyCommand=x"); err == nil {
		t.Fatal("an option passed as a host")
	}
}

func TestRemoteAnswerErrors(t *testing.T) {
	fake(t, fakeOutcome{Answer: `{"error": "no such table: x"}`})
	c, _ := dialRemote(context.Background(), "personal")
	defer c.close()
	if _, err := c.query(context.Background(), "SELECT * FROM x"); err == nil || !strings.Contains(err.Error(), "no such table") {
		t.Fatalf("err %v", err)
	}
}

func TestRemoteLookupAndExport(t *testing.T) {
	// A whole lookup over the fake ssh, which answers from a fixture database.
	db := makeDB(t, fixture{bodyText: ptr("stored body"), raw: plainRaw})
	hash := strings.Repeat("ab", 32)
	addAttachment(t, db, "a.pdf", hash, "")
	log := fake(t, fakeOutcome{ServeDB: db}, fakeOutcome{ServeDB: db}, fakeOutcome{Code: 255, Stdout: "partial", Stderr: "Permission denied (publickey)."}, fakeOutcome{Stdout: "%PDF"})
	a := Archive{Host: "personal"}
	o, err := a.Lookup(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if o.Body != "stored body" || o.InReplyTo != "<parent@example.com>" || o.SourceEmail != "franklin@gmail.com" {
		t.Fatalf("remote lookup %#v", o)
	}
	paths := attachments(t, a)
	if len(paths) != 1 || read(t, paths[0]) != "%PDF" {
		t.Fatalf("remote export %q", paths)
	}
	calls := log()
	if len(calls) != 4 {
		t.Fatalf("%d ssh runs, want 4", len(calls))
	}
	if got := calls[3].Args[len(calls[3].Args)-1]; got != "msgvault-cli export-attachment "+hash+" -o -" || !strings.Contains(strings.Join(calls[2].Args, " "), "ControlMaster=auto") {
		t.Fatalf("export ran %q", calls[3].Args)
	}
}
