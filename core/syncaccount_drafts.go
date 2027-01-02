package core

// Drafts in the Godwit account (ADR 0078). Two rules hold whatever fails:
//
//   - No text is lost. A draft that changed on two devices becomes two drafts.
//   - No draft is sent by two devices. Before a mail leaves, its device asks
//     the account for the draft, and the account gives it to one. Without an
//     answer nothing leaves, unless no other device ever had the draft, or the
//     user says so.

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// A mail's leave to go (sync_records.leave).
const (
	leaveFree    = "free"    // no other device ever had its draft
	leaveAsked   = "asked"   // asked for; the answer may have been lost
	leaveGranted = "granted" // given
	leaveForced  = "forced"  // the user sends it without
)

func randText() string { return rand.Text() }

// syncDraft is a draft as it travels.
type syncDraft struct {
	Account    string          `json:"account"`
	Identity   *syncSender     `json:"identity,omitempty"`
	Mode       string          `json:"mode"`
	Source     *syncSource     `json:"source,omitempty"`
	To         []string        `json:"to,omitempty"`
	Cc         []string        `json:"cc,omitempty"`
	Bcc        []string        `json:"bcc,omitempty"`
	ReplyTo    string          `json:"reply_to,omitempty"`
	Subject    string          `json:"subject,omitempty"`
	HTML       string          `json:"html,omitempty"`
	Headers    []mail.Header   `json:"headers,omitempty"`
	Receipt    bool            `json:"receipt,omitempty"`
	Format     string          `json:"format,omitempty"`
	Sign       *int64          `json:"sign,omitempty"`
	Encrypt    *string         `json:"encrypt,omitempty"`
	GroupCc    string          `json:"group_cc,omitempty"`
	ByProgram  bool            `json:"by_program,omitempty"`
	Program    string          `json:"program,omitempty"`
	Alias      string          `json:"alias,omitempty"`       // SimpleLogin's
	AppleAlias *string         `json:"apple_alias,omitempty"` // a reply through Apple's relay
	Mask       *syncMask       `json:"mask,omitempty"`
	Files      []syncDraftFile `json:"files,omitempty"`
	// Updated is when it was last changed, in Unix seconds, as its own device
	// saw it. It is no change by itself.
	Updated int64     `json:"updated,omitempty"`
	Hold    *syncHold `json:"hold,omitempty"`
	// Of one that was deleted: it was sent, and the hash of its text.
	Sent bool   `json:"sent,omitempty"`
	Text string `json:"text,omitempty"`
}

// syncSender is one of an account's identities.
type syncSender struct {
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

// syncSource is the mail that a draft answers, by its Message-ID.
type syncSource struct {
	ID   string `json:"id"`
	Refs string `json:"refs,omitempty"`
}

type syncMask struct {
	Recipient string      `json:"recipient,omitempty"`
	Account   string      `json:"account,omitempty"`
	Identity  *syncSender `json:"identity,omitempty"`
}

// syncDraftFile is one of a draft's files: an attachment, an image of its
// body (CID), or one of its signature's (Signature).
type syncDraftFile struct {
	Blob      string `json:"blob"`
	Name      string `json:"name,omitempty"`
	Type      string `json:"type,omitempty"`
	CID       string `json:"cid,omitempty"`
	Size      int64  `json:"size"`
	Signature bool   `json:"signature,omitempty"`
}

// syncHold says that a device's outbox has the draft.
type syncHold struct {
	By    string `json:"by"`
	Nonce string `json:"nonce"`
	// Started: it may have left already.
	Started bool  `json:"started,omitempty"`
	At      int64 `json:"at,omitempty"` // when it is due, if later, in Unix milliseconds
}

// nonceSince is the first of this device's writes that says nonce (syncRow.pushes).
func nonceSince(nonce string) int64 {
	_, n, _ := strings.Cut(nonce, ".")
	since, err := strconv.ParseInt(n, 10, 64)
	if err != nil {
		return 1 << 62
	}
	return since
}

// textHash is the hash of what the draft's reader would read.
func (d *syncDraft) textHash() string {
	files := []string{}
	for _, f := range d.Files {
		if !f.Signature {
			files = append(files, f.Blob+"\n"+f.Name+"\n"+f.CID)
		}
	}
	slices.Sort(files)
	list := func(l []string) []string { return append([]string{}, l...) }
	b, _ := json.Marshal([]any{list(d.To), list(d.Cc), list(d.Bcc), d.ReplyTo, d.Subject, d.HTML, files})
	return syncHash(b)
}

// claimData is was, a draft as the others know it, held as now is: this device sends
// it, and has files for it that take a while to reach the server.
func claimData(was, now json.RawMessage) json.RawMessage {
	d := syncData[map[string]json.RawMessage](was)
	if d["hold"] = syncData[map[string]json.RawMessage](now)["hold"]; d["hold"] == nil {
		delete(d, "hold")
	}
	b, _ := json.Marshal(d)
	return b
}

func sentData(text string) json.RawMessage {
	b, _ := json.Marshal(syncDraft{Sent: true, Text: text})
	return b
}

// draftItem is what a look knows of a draft besides what travels.
type draftItem struct {
	d      syncDraft
	rev    int64
	outbox int64 // the item that holds it
	failed bool  // which did not leave, and will not by itself
	nonce  string
	text   string
	files  []syncFile
}

// note keeps in the draft's row what only its own device needs.
func (i *draftItem) note(row *syncRow) *sqlite.Statement {
	row.outbox, row.nonce, row.text = i.outbox, i.nonce, i.text
	if (i.outbox == 0 || i.failed) && row.leave != "" { // taken back, or to be asked for anew
		stmt := row.setLeave("")
		return &stmt
	}
	return nil
}

// draftUID is what draft id is called on every device.
func (s *Service) draftUID(ctx context.Context, id int64) (string, error) {
	rows, err := s.db.Query(ctx, "SELECT uid, IFNULL((SELECT token FROM server_drafts WHERE draft_id = d.id ORDER BY id DESC LIMIT 1), '') FROM drafts d WHERE id = ?", id)
	if err != nil || len(rows.Values) == 0 {
		return "", err
	}
	if uid := store.Str(rows.Values[0][0]); uid != "" {
		return uid, nil
	}
	uid := cmp.Or(store.Str(rows.Values[0][1]), strings.ToLower(randText()))
	if _, err := s.db.Execute(ctx, "UPDATE drafts SET uid = ? WHERE id = ? AND uid = ''", uid, id); err != nil {
		return "", err
	}
	rows, err = s.db.Query(ctx, "SELECT uid FROM drafts WHERE id = ?", id)
	if err != nil || len(rows.Values) == 0 {
		return "", err
	}
	return store.Str(rows.Values[0][0]), nil
}

// answerArrived is the condition on drafts alias d that the mail it answers
// was not here as the draft came, and is now.
const answerArrived = `d.source_message_id IS NULL AND EXISTS (SELECT 1 FROM archived_drafts x JOIN messages m ON m.message_id = x.message_id
	WHERE x.draft_id = d.id AND m.account_id = d.account_id AND ` + notServerDraft + `)`

// linkAnswers gives such drafts their mail: its conversation then shows them.
func (s *Service) linkAnswers(ctx context.Context) error {
	r, err := s.db.Execute(ctx, `UPDATE drafts AS d SET source_message_id = (SELECT m.id FROM archived_drafts x JOIN messages m ON m.message_id = x.message_id
		WHERE x.draft_id = d.id AND m.account_id = d.account_id AND `+notServerDraft+` ORDER BY m.id LIMIT 1) WHERE `+answerArrived)
	if err == nil && r.Changes > 0 {
		s.bus.Publish(events.Event{Type: events.DraftsChanged})
	}
	return err
}

func listSyncDrafts(ctx context.Context, r *syncRound) ([]*syncItem, error) {
	if err := r.s.linkAnswers(ctx); err != nil {
		return nil, err
	}
	rows, err := r.s.db.Query(ctx, "SELECT id FROM drafts ORDER BY id")
	if err != nil {
		return nil, err
	}
	var out []*syncItem
	for _, v := range rows.Values {
		it, err := r.draftItem(ctx, store.Int(v[0]))
		if err != nil {
			return nil, err
		}
		if it != nil {
			out = append(out, it)
		}
	}
	return out, nil
}

// draftItem is draft id as it is now, nil for one that is gone, or that the
// user only opened: it is nobody's business yet.
func (r *syncRound) draftItem(ctx context.Context, id int64) (*syncItem, error) {
	s := r.s
	uid, err := s.draftUID(ctx, id)
	if err != nil || uid == "" {
		return nil, err
	}
	s.editMu.Lock() // all of it at one revision
	defer s.editMu.Unlock()
	return r.draftNow(ctx, id, uid)
}

// draftNow is draftItem under editMu.
func (r *syncRound) draftNow(ctx context.Context, id int64, uid string) (*syncItem, error) {
	s := r.s
	rows, err := s.db.Query(ctx, `SELECT a.email, d.mode, d.to_addrs, d.cc_addrs, d.bcc_addrs, d.reply_to, d.subject, d.body_html, d.headers, d.read_receipt, d.format,
		d.openpgp_sign, d.openpgp_encrypt, d.group_cc, d.from_program, d.program, d.updated_at, d.revision,
		i.name, i.email, d.source_message_id, x.message_id, x.refs, sl.alias, ap.alias, mk.recipient, ma.email, mi.name, mi.email,
		IFNULL(o.id, 0), IFNULL(o.send_at, 0), IFNULL(sr.outbox_id, 0), IFNULL(sr.nonce, ''), IFNULL(sr.leave, ''), IFNULL(sr.version, 0), sr.id, mk.draft_id, IFNULL(sr.pushes, 0), IFNULL(o.state, '')
		FROM drafts d JOIN accounts a ON a.id = d.account_id LEFT JOIN identities i ON i.id = d.identity_id AND i.account_id = d.account_id
		LEFT JOIN archived_drafts x ON x.draft_id = d.id
		LEFT JOIN simplelogin_drafts sl ON sl.draft_id = d.id LEFT JOIN apple_relay_drafts ap ON ap.draft_id = d.id
		LEFT JOIN masked_drafts mk ON mk.draft_id = d.id LEFT JOIN accounts ma ON ma.id = mk.account_id LEFT JOIN identities mi ON mi.id = mk.identity_id
		LEFT JOIN outbox o ON o.draft_id = d.id LEFT JOIN sync_records sr ON sr.kind = 'draft' AND sr.local_id = d.id
		WHERE d.id = ? ORDER BY o.id DESC LIMIT 1`, id)
	if err != nil || len(rows.Values) == 0 {
		return nil, err
	}
	v := rows.Values[0]
	was := syncHash([]byte(fmt.Sprint(v...)))
	if c, ok := s.acct.looked[id]; ok && c.was == was {
		return c.item, nil
	}
	d := syncDraft{Account: emailKey(store.Str(v[0])), Mode: store.Str(v[1]), To: jsonList(store.Str(v[2])), Cc: jsonList(store.Str(v[3])), Bcc: jsonList(store.Str(v[4])),
		ReplyTo: store.Str(v[5]), Subject: store.Str(v[6]), HTML: store.Str(v[7]), Headers: decodeHeaders(store.Str(v[8])), Receipt: store.Int(v[9]) != 0, Format: cmp.Or(store.Str(v[10]), FormatHTML),
		GroupCc: store.Str(v[13]), ByProgram: store.Int(v[14]) != 0, Program: store.Str(v[15]), Alias: store.Str(v[23])}
	if v[11] != nil {
		d.Sign = new(store.Int(v[11]))
	}
	if v[12] != nil {
		d.Encrypt = new(store.Str(v[12]))
	}
	sender := func(name, email any) *syncSender {
		if email == nil {
			return nil
		}
		return &syncSender{store.Str(name), store.Str(email)}
	}
	d.Identity = sender(v[18], v[19])
	if src := store.Str(v[21]); src != "" {
		d.Source = &syncSource{src, store.Str(v[22])}
	}
	if v[20] != nil {
		rows, err := s.db.Query(ctx, "SELECT message_id, refs FROM messages WHERE id = ? AND message_id != ''", v[20])
		if err != nil {
			return nil, err
		}
		if len(rows.Values) > 0 {
			d.Source = &syncSource{store.Str(rows.Values[0][0]), store.Str(rows.Values[0][1])}
		}
	}
	if v[24] != nil {
		d.AppleAlias = new(store.Str(v[24]))
	}
	if v[36] != nil {
		d.Mask = &syncMask{Recipient: store.Str(v[25]), Account: emailKey(store.Str(v[26])), Identity: sender(v[27], v[28])}
	}
	// As it would be sent: what stands for a masked value or a link here means
	// nothing on another device (serverDraftRaw).
	x := Draft{Subject: d.Subject, HTML: d.HTML, ReplyTo: d.ReplyTo, To: d.To, Cc: d.Cc, Bcc: d.Bcc, Headers: d.Headers}
	if s.expandDraft(ctx, &x) == nil {
		d.Subject, d.HTML, d.ReplyTo, d.To, d.Cc, d.Bcc, d.Headers = x.Subject, x.HTML, x.ReplyTo, x.To, x.Cc, x.Bcc, x.Headers
	}
	di := &draftItem{rev: store.Int(v[17]), outbox: store.Int(v[29]), failed: store.Str(v[38]) == "failed"}
	whole := true
	if d.Files, di.files, whole, err = r.draftFiles(ctx, id, d.HTML); err != nil {
		return nil, err
	}
	if v[35] == nil && di.rev == 1 && !d.ByProgram && untouched(d) && di.outbox == 0 {
		return nil, nil
	}
	di.text = d.textHash()
	var hold *syncHold
	if di.outbox != 0 {
		di.nonce = store.Str(v[32])
		if store.Int(v[31]) != di.outbox || di.nonce == "" {
			di.nonce = strings.ToLower(randText()) + "." + strconv.FormatInt(store.Int(v[37])+1, 10)
		}
		leave := store.Str(v[33])
		hold = &syncHold{By: r.me(), Nonce: di.nonce, Started: !di.failed && (leave == leaveAsked || leave == leaveGranted || leave == leaveForced), At: store.Int(v[30])}
	}
	it := syncThing(id, uid, d)
	if d.Hold = hold; hold != nil { // apart, so that being sent is no change of the draft (written)
		b, _ := json.Marshal(hold)
		it.hash += "/" + syncHash(b)
	}
	d.Updated = store.Int(v[16])
	it.data, _ = json.Marshal(d) // not in the hash
	it.unsaid, it.draft, di.d = it.unsaid || !whole, di, d
	if whole {
		s.acct.looked[id] = lookedDraft{was, it}
	}
	return it, nil
}

// lookedDraft is a draft as the last look had it, so the next reads its files
// again only when something of it changed. was is the hash of its rows.
type lookedDraft struct {
	was  string
	item *syncItem
}

// untouched is whether the user wrote nothing in a draft yet.
func untouched(d syncDraft) bool {
	ed, _, _ := mail.SplitDraft(d.HTML)
	return strings.TrimSpace(mail.HTMLToText(ed)) == "" && len(mail.CIDs(ed)) == 0 &&
		(d.Mode != "new" || len(d.To)+len(d.Cc)+len(d.Bcc)+len(d.Files) == 0 && d.Subject == "")
}

// draftFiles are the files of draft id whose body is html, and where they are
// here; whole is false while one is still being written.
func (r *syncRound) draftFiles(ctx context.Context, id int64, html string) (out []syncDraftFile, from []syncFile, whole bool, err error) {
	s, key := r.s, r.keys[scopeShared]
	rows, err := s.db.Query(ctx, `SELECT a.id, a.filename, a.content_type, a.size, a.cid, a.path, f.blob FROM draft_attachments a LEFT JOIN sync_files f ON f.attachment_id = a.id WHERE a.draft_id = ? ORDER BY a.id`, id)
	if err != nil {
		return nil, nil, false, err
	}
	own := map[string]bool{}
	for _, v := range rows.Values {
		f := syncDraftFile{Blob: store.Str(v[6]), Name: store.Str(v[1]), Type: store.Str(v[2]), Size: store.Int(v[3]), CID: store.Str(v[4])}
		own[f.CID] = true
		path := store.Str(v[5])
		if path == "" {
			return nil, nil, false, nil
		}
		if f.Blob == "" {
			data, err := os.ReadFile(path)
			if errors.Is(err, fs.ErrNotExist) {
				return nil, nil, false, nil
			} else if err != nil {
				return nil, nil, false, err
			}
			f.Blob = fileName(key, data)
			if _, err := s.db.Execute(ctx, "INSERT OR REPLACE INTO sync_files(attachment_id, blob) VALUES (?, ?)", v[0], f.Blob); err != nil {
				return nil, nil, false, err
			}
		}
		out, from = append(out, f), append(from, syncFile{blob: f.Blob, path: path})
	}
	// Its signature's images: the device it goes to may not have them, or not
	// these any more.
	cids := slices.DeleteFunc(mail.CIDs(html), func(c string) bool { return own[c] })
	imgs, err := s.signatureImages(ctx, cids, true)
	if err != nil {
		return nil, nil, false, err
	}
	for _, cid := range slices.Sorted(maps.Keys(imgs)) {
		img := imgs[cid]
		f := syncDraftFile{Blob: fileName(key, img.Data), Type: img.ContentType, Size: int64(len(img.Data)), CID: cid, Signature: true}
		out, from = append(out, f), append(from, syncFile{blob: f.Blob, data: img.Data})
	}
	return out, from, true, nil
}

// fileName names a file for the server by what is in it: the same file is
// sent once.
func fileName(key *scopeKey, data []byte) string {
	sum := sha256.Sum256(data)
	return key.id("file", hex.EncodeToString(sum[:]))
}

// blobName is whether name is one that fileName gives. Any other may be a path
// out of syncFilesDir, from whoever else has the shared key (a program's Godwit).
func blobName(name string) bool {
	return len(name) == draftUIDSize && strings.Trim(name, "abcdefghijklmnopqrstuvwxyz234567") == ""
}

// draftBlobs are the files that row's record names, each from where it is
// here: a server put back to before it had them wants them again.
func (r *syncRound) draftBlobs(row *syncRow) (out []syncFile) {
	here := map[string]syncFile{}
	for _, it := range r.items[row.kind] {
		if it.draft != nil && it.local == row.local {
			for _, f := range it.draft.files {
				here[f.blob] = f
			}
		}
	}
	for _, f := range syncData[struct{ Files []syncDraftFile }](row.env.Data).Files {
		file := here[f.Blob]
		file.blob = f.Blob
		out = append(out, file)
	}
	return out
}

// leftFrom tells a draft that was sent from here from one that was deleted:
// row's draft is gone, and its outbox item knows.
func (r *syncRound) leftFrom(ctx context.Context, row *syncRow) error {
	if row.outbox == 0 {
		return nil
	}
	rows, err := r.s.db.Query(ctx, "SELECT 1 FROM outbox WHERE id = ? AND draft_id IS NULL AND state IN ('sent', 'send_uncertain', 'archiving', 'archive_uncertain', 'done')", row.outbox)
	if err == nil && len(rows.Values) > 0 {
		row.changed = syncSent
	}
	return err
}

// settleSyncDraft decides about a draft that changed elsewhere, and here too
// or is on its way out here.
func settleSyncDraft(ctx context.Context, r *syncRound, ch *syncChange) (syncVerdict, error) {
	row, env := ch.row, ch.row.env
	theirs := syncData[syncDraft](env.Data)
	if ch.item == nil || ch.item.draft == nil { // deleted here, or sent
		if env.Gone {
			return verdictAgree, nil
		}
		return verdictPut, nil // changed elsewhere since: it is back
	}
	mine := ch.item.draft
	same := mine.text == theirs.textHash() || mine.text == r.asStored(ctx, theirs).textHash()
	if env.Gone {
		same = theirs.Sent && theirs.Text == mine.text
	}
	// Nothing was written here that theirs was not made from.
	same = same || written(row.changed) == written(row.seen) || env.Seen[r.me()] >= row.pushes && written(row.changed) == written(row.pushed)
	if row.outbox != 0 {
		// Another device sends it, sent it, or saw that this one does and had
		// the user take it back: this one stops.
		taken := !env.Gone && theirs.Hold == nil && env.Seen[r.me()] >= nonceSince(row.nonce)
		if env.Gone && theirs.Sent || theirs.Hold != nil || taken {
			stopped, err := r.s.stopSend(ctx, row.outbox)
			if err != nil || !stopped { // it is leaving: what comes of it is settled then
				return verdictWait, err
			}
			ev := events.Event{Type: events.DraftConflict, AccountID: r.emails[mine.d.Account], Kind: DraftTakenBack}
			if !taken {
				if ev.Kind = DraftSentElsewhere; !same {
					ev.DraftID = row.local
				}
			}
			r.s.bus.Publish(ev)
			return verdictAgain, nil
		}
		if env.Gone || mine.text == theirs.textHash() {
			return verdictKeep, nil // deleted elsewhere, and sent here
		}
		// What he sends is what he saw. It takes the record, so that any other
		// device that sends the same stops, and theirs goes on beside it.
		if kept, err := r.keepTheirs(ctx, row); err != nil || !kept {
			return verdictWait, err
		}
		return verdictKeep, nil
	}
	switch {
	case same:
		return verdictPut, nil
	case env.Gone && theirs.Sent:
		// Written here since it left: a draft of its own, or the next device
		// would take it for the one that was sent.
		id, account := row.local, r.emails[mine.d.Account]
		v, err := r.part(ctx, ch)
		r.s.acct.parted.Delete(row.id)
		if err == nil {
			r.s.bus.Publish(events.Event{Type: events.DraftConflict, AccountID: account, Kind: DraftSentElsewhere, DraftID: id})
		}
		return v, err
	case env.Gone:
		return verdictKeep, nil // it comes back
	}
	return r.part(ctx, ch)
}

// sameDrafts are the drafts here that say what row's says, for a device that
// comes back to the account: its drafts got names of their own as it left.
func (r *syncRound) sameDrafts(ctx context.Context, row *syncRow) (out []*syncItem) {
	theirs := syncData[syncDraft](row.env.Data)
	if row.gone || theirs.Hold != nil {
		return nil
	}
	answers := func(d syncDraft) string {
		if d.Source == nil {
			return ""
		}
		return d.Source.ID
	}
	text, stored := theirs.textHash(), r.asStored(ctx, theirs).textHash()
	for _, it := range r.items[kindDraft] {
		if m := it.draft; m != nil && m.outbox == 0 && m.d.Account == theirs.Account && m.d.Mode == theirs.Mode && answers(m.d) == answers(theirs) && (m.text == text || m.text == stored) {
			out = append(out, it)
		}
	}
	return out
}

// written is the part of a draft's hash that says what is in it, without
// whether it is being sent.
func written(hash string) string { w, _, _ := strings.Cut(hash, "/"); return w }

// asStored is d as this device would keep it.
func (r *syncRound) asStored(ctx context.Context, d syncDraft) *syncDraft {
	cids, err := r.s.signatureCIDs(ctx)
	if err != nil {
		return &d
	}
	for _, f := range d.Files {
		if f.CID != "" {
			cids[f.CID] = true
		}
	}
	d.HTML = mail.SanitizeDraft(d.HTML, cids)
	return &d
}

// Kinds of drafts.conflict that a draft on several devices can have.
const (
	DraftDeviceNewer   = "device_newer"
	DraftDeviceOlder   = "device_older"
	DraftSentElsewhere = "sent_elsewhere"
	DraftTakenBack     = "taken_back"
)

// partedDraft is a draft that part made, and when it was last changed.
type partedDraft struct{ id, changedAt int64 }

// part makes what is here a draft of its own, under the row it has: a window
// open on it goes on. The account's version then comes as another draft. So a
// draft that two devices changed is two drafts on both, and nothing is merged
// or compared by clocks.
func (r *syncRound) part(ctx context.Context, ch *syncChange) (syncVerdict, error) {
	row, id := ch.row, ch.row.local
	uid := strings.ToLower(randText())
	own := *row
	own.env, own.data, own.version, own.base, own.gone, own.applied, own.seen = nil, "", 0, 0, false, true, ""
	own.pushes, own.pushed, own.leave, own.held = 0, "", "", ""
	own.name, own.id = uid, r.keys[scopeShared].id(kindDraft, uid)
	row.local, row.changed, row.seen, row.outbox, row.nonce, row.text = 0, "", "", 0, "", ""
	stmts := []sqlite.Statement{row.save()}
	if row.leave != "" {
		stmts = append(stmts, row.setLeave(""))
	}
	stmts = append(stmts, own.save(),
		sqlite.Statement{SQL: "UPDATE drafts SET uid = ? WHERE id = ?", Args: []any{uid, id}},
		sqlite.Statement{SQL: "UPDATE server_drafts SET token = ? WHERE draft_id = ?", Args: []any{uid, id}})
	if _, err := r.exec(ctx, stmts...); err != nil {
		return verdictWait, err
	}
	r.s.acct.parted.Store(row.id, partedDraft{id, own.changedAt}) // putDraft tells the user, once the other is here
	return verdictAgain, nil
}

// keepTheirs makes what the account has for row a draft of its own, here and
// then everywhere. Its name follows from what it is, so that two devices that
// do this at once make one draft. kept is false while its files are on their way.
func (r *syncRound) keepTheirs(ctx context.Context, row *syncRow) (kept bool, err error) {
	s, key := r.s, r.keys[scopeShared]
	env := *row.env
	uid := key.id("kept", row.id, strconv.FormatInt(row.version, 10), env.By)
	id := key.id(kindDraft, uid)
	if old, err := r.row(ctx, scopeShared, id); err != nil || old != nil {
		return err == nil, err
	}
	env.Name, env.Seen = uid, nil // each record counts for itself
	d := syncData[syncDraft](env.Data)
	d.Hold = nil
	env.Data, _ = json.Marshal(d)
	// Never free to leave (mayLeave): another device may have made it too.
	own := &syncRow{scope: scopeShared, id: id, kind: kindDraft, name: uid, pushes: 1}
	own.setEnv(&env)
	before := len(r.files)
	if err := r.putDraft(ctx, &syncChange{row: own}); err != nil {
		return false, err
	}
	if own.local == 0 || len(r.files) > before {
		return false, nil
	}
	own.seen = syncOther
	s.acct.parted.Delete(row.id)
	s.bus.Publish(events.Event{Type: events.DraftConflict, AccountID: r.emails[emailKey(d.Account)], Kind: DraftDeviceNewer, DraftID: own.local, OwnDraftID: row.local})
	r.rows[kindDraft] = append(r.rows[kindDraft], own)
	return true, s.exec(ctx, own.save())
}

// stopSend takes an outbox item back, and reports whether it could: one that
// is on its way cannot be.
func (s *Service) stopSend(ctx context.Context, outbox int64) (bool, error) {
	for _, state := range []string{"queued", "failed"} {
		err := s.takeBackItem(ctx, outbox, state)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, ErrInvalidState) && !errors.Is(err, ErrNoOutboxDraft) && !errors.Is(err, errOutboxGone) {
			return false, err
		}
		if errors.Is(err, errOutboxGone) {
			return false, nil
		}
	}
	return false, nil
}

func putSyncDrafts(ctx context.Context, r *syncRound, changes []*syncChange) error {
	for _, ch := range changes {
		if err := r.putDraft(ctx, ch); err != nil {
			return err
		}
	}
	return nil
}

// putDraft makes this device's draft what the record says, in one
// transaction with the record's row, or leaves all as it was: a file or an
// account that is missing makes it wait, never half a draft.
func (r *syncRound) putDraft(ctx context.Context, ch *syncChange) error {
	s, row := r.s, ch.row
	if row.gone {
		return r.dropDraft(ctx, ch)
	}
	d := syncData[syncDraft](row.env.Data)
	account := r.emails[emailKey(d.Account)]
	if account == 0 || !draftModes[d.Mode] {
		return nil
	}
	if i := slices.IndexFunc(d.Files, func(f syncDraftFile) bool { return !blobName(f.Blob) }); i >= 0 {
		slog.Warn("a draft of the Godwit account names a file as no device does: it is left out")
		return nil
	}
	identity := func(account int64, i *syncSender) (any, bool, error) {
		if i == nil {
			return nil, true, nil
		}
		rows, err := s.db.Query(ctx, "SELECT id FROM identities WHERE account_id = ? AND lower(email) = lower(?) ORDER BY name != ?, id LIMIT 1", account, i.Email, i.Name)
		if err != nil || len(rows.Values) == 0 {
			return nil, false, err // from another address than its writer chose: never
		}
		return rows.Values[0][0], true, nil
	}
	from, ok, err := identity(account, d.Identity)
	if err != nil || !ok {
		return err
	}
	headers, err := mail.CheckHeaders(d.Headers)
	if err != nil {
		headers = nil
	}
	if !draftFormats[d.Format] {
		d.Format = FormatHTML
	}

	id := row.local
	have := map[string]int64{} // the files it has, by what they are
	hash := func(f syncDraftFile) string { return f.Blob + "\n" + f.Name + "\n" + f.Type + "\n" + f.CID }
	var old [][]any
	if id != 0 {
		rows, err := s.db.Query(ctx, "SELECT a.id, a.filename, a.content_type, IFNULL(a.cid, ''), IFNULL(a.path, ''), IFNULL(f.blob, '') FROM draft_attachments a LEFT JOIN sync_files f ON f.attachment_id = a.id WHERE a.draft_id = ?", id)
		if err != nil {
			return err
		}
		old = rows.Values
		for _, v := range old {
			have[hash(syncDraftFile{Blob: store.Str(v[5]), Name: store.Str(v[1]), Type: store.Str(v[2]), CID: store.Str(v[3])})] = store.Int(v[0])
		}
	}
	sigs, err := s.signatureCIDs(ctx)
	if err != nil {
		return err
	}
	var fetch []syncFile
	kept := map[int64]bool{}
	var add []syncDraftFile
	cids := maps.Clone(sigs)
	for _, f := range d.Files {
		if f.CID != "" {
			cids[f.CID] = true
		}
		if f.Signature && sigs[f.CID] {
			continue
		}
		if at := have[hash(f)]; at != 0 && !f.Signature && !kept[at] {
			kept[at] = true
			continue
		}
		add = append(add, f)
		if _, err := os.Stat(filepath.Join(s.syncFilesDir(), f.Blob)); err != nil {
			fetch = append(fetch, syncFile{scope: scopeShared, blob: f.Blob, fetch: true})
		}
	}
	if len(fetch) > 0 {
		r.files = append(r.files, fetch...)
		return nil
	}

	if id == 0 {
		rows, err := s.db.Query(ctx, "SELECT max(COALESCE((SELECT seq FROM sqlite_sequence WHERE name = 'drafts'), 0), COALESCE((SELECT max(id) FROM drafts), 0)) + 1")
		if err != nil {
			return err
		}
		id = store.Int(rows.Values[0][0])
	}
	var staged []string
	committed := false
	defer func() {
		if !committed {
			for _, p := range staged {
				os.Remove(p)
			}
		}
	}()
	var files []sqlite.Statement
	for _, f := range add {
		data, err := os.ReadFile(filepath.Join(s.syncFilesDir(), f.Blob))
		if err != nil {
			return err
		}
		if f.Signature { // no signature of this device's own: kept while a draft shows it
			files = append(files, sqlite.Statement{SQL: "INSERT OR IGNORE INTO signature_images(signature_id, cid, content_type, data) VALUES (0, ?, ?, ?)", Args: []any{f.CID, f.Type, data}})
			continue
		}
		path := filepath.Join(s.draftDir(id), strings.ToLower(randText()))
		if err := store.WriteFileAtomic(path, data); err != nil {
			return err
		}
		staged = append(staged, path)
		files = append(files, sqlite.Statement{SQL: "INSERT INTO draft_attachments(draft_id, filename, content_type, size, cid, path) VALUES (?, ?, ?, ?, ?, ?)",
			Args: []any{id, cmp.Or(f.Name, "attachment"), cmp.Or(f.Type, "application/octet-stream"), len(data), nullText([]byte(f.CID)), path}},
			sqlite.Statement{SQL: "INSERT INTO sync_files(attachment_id, blob) VALUES (last_insert_rowid(), ?)", Args: []any{f.Blob}})
	}

	var source any
	if d.Source != nil {
		rows, err := s.db.Query(ctx, "SELECT m.id FROM messages m WHERE m.account_id = ? AND m.message_id = ? AND "+notServerDraft+" ORDER BY m.id LIMIT 1", account, d.Source.ID)
		if err != nil {
			return err
		}
		if len(rows.Values) > 0 {
			source = rows.Values[0][0]
		}
	}

	s.sigMu.Lock() // no signature change cleans up the images it is about to show
	defer s.sigMu.Unlock()
	s.editMu.Lock()
	defer s.editMu.Unlock()
	now, err := r.sameAsLooked(ctx, ch)
	if err != nil || !now {
		return err
	}
	args := []any{account, d.Mode, source, encodeList(d.To), encodeList(d.Cc), encodeList(d.Bcc), d.ReplyTo, d.Subject, mail.SanitizeDraft(d.HTML, cids),
		cmp.Or(encodeHeaders(headers), any("[]")), b2i(d.Receipt), d.Format, anyOf(d.Sign), anyOf(d.Encrypt), from, d.GroupCc, b2i(d.ByProgram), cleanProgram(d.Program),
		cmp.Or(d.Updated, s.clk().Now().Unix()), row.name, id}
	var stmts []sqlite.Statement
	if row.local == 0 {
		stmts = append(stmts, sqlite.Statement{SQL: `INSERT INTO drafts(account_id, mode, source_message_id, to_addrs, cc_addrs, bcc_addrs, reply_to, subject, body_html,
			headers, read_receipt, format, openpgp_sign, openpgp_encrypt, identity_id, group_cc, from_program, program, updated_at, uid, id) VALUES (` + placeholders(len(args)) + ")", Args: args})
	} else {
		stmts = append(stmts, unlessAt(row, id, ch.item.draft.rev),
			sqlite.Statement{SQL: `UPDATE drafts SET account_id = ?, mode = ?, source_message_id = ?, to_addrs = ?, cc_addrs = ?, bcc_addrs = ?, reply_to = ?, subject = ?, body_html = ?,
				headers = ?, read_receipt = ?, format = ?, openpgp_sign = ?, openpgp_encrypt = ?, identity_id = ?, group_cc = ?, from_program = ?, program = ?, updated_at = ?,
				uid = ?, revision = revision + 1 WHERE id = ?`, Args: args})
	}
	for _, t := range []string{"archived_drafts", "simplelogin_drafts", "apple_relay_drafts", "masked_drafts"} {
		stmts = append(stmts, sqlite.Statement{SQL: "DELETE FROM " + t + " WHERE draft_id = ?", Args: []any{id}})
	}
	if d.Source != nil && source == nil && validMessageID(d.Source.ID) {
		stmts = append(stmts, sqlite.Statement{SQL: "INSERT INTO archived_drafts(draft_id, message_id, refs) VALUES (?, ?, ?)", Args: []any{id, d.Source.ID, d.Source.Refs}})
	}
	if d.Alias != "" {
		stmts = append(stmts, sqlite.Statement{SQL: "INSERT INTO simplelogin_drafts(draft_id, alias) VALUES (?, ?)", Args: []any{id, d.Alias}})
	}
	if d.AppleAlias != nil {
		stmts = append(stmts, sqlite.Statement{SQL: "INSERT INTO apple_relay_drafts(draft_id, alias) VALUES (?, ?)", Args: []any{id, *d.AppleAlias}})
	}
	if m := d.Mask; m != nil {
		back := cmp.Or(r.emails[emailKey(m.Account)], account)
		as, _, err := identity(back, m.Identity)
		if err != nil {
			return err
		}
		stmts = append(stmts, sqlite.Statement{SQL: "INSERT INTO masked_drafts(draft_id, recipient, account_id, identity_id) VALUES (?, ?, ?, ?)", Args: []any{id, m.Recipient, back, cmp.Or(as, any(int64(0)))}})
	}
	var gone []string
	for _, v := range old {
		if !kept[store.Int(v[0])] {
			gone = append(gone, store.Str(v[4]))
			stmts = append(stmts, sqlite.Statement{SQL: "DELETE FROM draft_attachments WHERE id = ?", Args: []any{v[0]}})
		}
	}
	stmts = append(stmts, files...)
	isNew := row.local == 0
	row.local, row.held = id, r.heldBy(d.Hold)
	row.applied, row.seen = true, syncOther // until what is here now is hashed, just below
	stmts = append(stmts, row.save())
	if _, err := s.db.DurableTransaction(ctx, stmts); err != nil {
		if isNew {
			row.local = 0
		}
		row.applied = false
		if changedSince(err) {
			r.again = true
			return nil
		}
		return err
	}
	committed, r.moved = true, true
	for _, f := range add {
		os.Remove(filepath.Join(s.syncFilesDir(), f.Blob))
	}
	if err := r.agreed(ctx, row); err != nil {
		return err
	}
	for _, p := range gone {
		os.Remove(p)
	}
	s.bus.Publish(events.Event{Type: events.DraftsChanged, DraftID: id})
	if v, ok := s.acct.parted.LoadAndDelete(row.id); ok {
		here, kind := v.(partedDraft), DraftDeviceNewer
		if r.serverTime(here.changedAt) > row.env.At {
			kind = DraftDeviceOlder
		}
		s.bus.Publish(events.Event{Type: events.DraftConflict, AccountID: account, Kind: kind, DraftID: id, OwnDraftID: here.id})
	}
	return nil
}

func anyOf[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// agreed hashes the draft that was just put in place, under the same editMu:
// what this device keeps of it may be written otherwise than it came.
func (r *syncRound) agreed(ctx context.Context, row *syncRow) error {
	it, err := r.draftNow(ctx, row.local, row.name)
	if err != nil || it == nil {
		return err
	}
	it.draft.note(row)
	row.changed = it.hash
	row.agree()
	return r.s.exec(ctx, row.save())
}

// sameAsLooked is whether the draft is still as the look found it. Under editMu.
func (r *syncRound) sameAsLooked(ctx context.Context, ch *syncChange) (bool, error) {
	if ch.row.local == 0 {
		return true, nil
	}
	it, err := r.draftNow(ctx, ch.row.local, ch.row.name)
	if err != nil {
		return false, err
	}
	if it == nil || ch.item == nil || it.hash != ch.item.hash || it.draft.rev != ch.item.draft.rev {
		r.again = true
		return false, nil
	}
	return true, nil
}

// unlessAt fails its transaction when draft id is not at revision rev any
// more: Wit writes drafts without editMu.
func unlessAt(row *syncRow, id, rev int64) sqlite.Statement {
	return sqlite.Statement{SQL: "UPDATE sync_records SET kind = NULL WHERE scope = ? AND id = ? AND (SELECT revision FROM drafts WHERE id = ?) IS NOT ?", Args: []any{row.scope, row.id, id, rev}}
}

func changedSince(err error) bool {
	return err != nil && strings.Contains(err.Error(), "sync_records.kind")
}

// dropDraft deletes the draft that was deleted, or sent, on another device.
func (r *syncRound) dropDraft(ctx context.Context, ch *syncChange) error {
	s, row, id := r.s, ch.row, ch.row.local
	done := func() {
		row.local, row.changed, row.held, row.outbox, row.nonce, row.text = 0, syncGone, "", 0, "", ""
		row.agree()
	}
	if id == 0 {
		done()
		return s.exec(ctx, row.save())
	}
	release, err := s.stopDraftRuns(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	s.editMu.Lock()
	defer s.editMu.Unlock()
	if same, err := r.sameAsLooked(ctx, ch); err != nil || !same {
		return err
	}
	copies := s.serverDraftAccounts(ctx, id)
	was := *row
	guard := unlessAt(row, id, ch.item.draft.rev)
	done()
	if _, err := s.db.DurableTransaction(ctx, []sqlite.Statement{guard, {SQL: "DELETE FROM drafts WHERE id = ?", Args: []any{id}}, row.save()}); err != nil {
		*row = was
		if changedSince(err) {
			r.again = true
			return nil
		}
		return err
	}
	r.moved = true
	s.bus.Publish(events.Event{Type: events.DraftsChanged, DraftID: id, Kind: "deleted"})
	s.serverDraftFlush.Delete(id)
	s.draftGone(copies)
	return os.RemoveAll(s.draftDir(id))
}

// heldBy is h as sync_records.held keeps it, "" for this device's own, or none.
func (r *syncRound) heldBy(h *syncHold) string {
	if h == nil || h.By == r.me() {
		return ""
	}
	held := draftHeld{Device: h.By, At: h.At, Started: h.Started}
	for _, d := range r.cfg.Roster {
		if d.ID == h.By {
			held.Name = d.Name
		}
	}
	held.Name = cmp.Or(held.Name, "Godwit")
	b, _ := json.Marshal(held)
	return string(b)
}

// draftHeld says which device is sending a draft.
type draftHeld struct {
	Device, Name string
	At           int64
	Started      bool
}

// heldDraft is who else sends draft id, nil for nobody.
func (s *Service) heldDraft(ctx context.Context, id int64) (*draftHeld, error) {
	rows, err := s.db.Query(ctx, "SELECT held FROM sync_records WHERE kind = 'draft' AND local_id = ? AND held != ''", id)
	if err != nil || len(rows.Values) == 0 {
		return nil, err
	}
	h := new(draftHeld)
	return h, json.Unmarshal([]byte(store.Str(rows.Values[0][0])), h)
}

// leavePatience is how long a mail waits for the account before the user is
// asked, and leaveRetry how often it tries meanwhile. grantFresh is how long
// a leave holds without asking again: the user may take the draft back on
// another device while this one sleeps.
const (
	leavePatience = 30 * time.Second
	leaveRetry    = 3 * time.Second
	grantFresh    = time.Minute
)

// mayLeave is whether the item o may be sent now. Its draft may be on other
// devices, and one alone may send it. false: it waits, was taken back, or
// failed as OutboxUnconfirmed.
func (s *Service) mayLeave(ctx context.Context, o outboxRow) (bool, error) {
	if o.draftID == nil {
		return true, nil
	}
	cfg, keys, _, err := s.syncIdentity()
	if errors.Is(err, ErrSyncAccountOff) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	id := store.Int(o.draftID)
	uid, err := s.draftUID(ctx, id)
	if err != nil {
		return false, err
	}
	if uid == "" {
		return true, nil // gone: sendItem finds the item gone too
	}
	// One that no other device ever had needs nobody's leave. From here the
	// exchanges keep it here (push). A device that just joined does not know yet.
	row := &syncRow{scope: scopeShared, id: keys[scopeShared].id(kindDraft, uid), kind: kindDraft, name: uid, local: id, applied: true, outbox: o.id, leave: leaveFree}
	res, err := s.db.DurableTransaction(ctx, []sqlite.Statement{
		{SQL: "INSERT OR IGNORE INTO sync_records(" + syncCols + ") VALUES (" + placeholders(20) + ")", Args: row.args()},
		{SQL: "UPDATE sync_records SET leave = 'free' WHERE scope = ? AND id = ? AND version = 0 AND pushes = 0 AND ?", Args: []any{row.scope, row.id, b2i(!cfg.Fresh)}}})
	if err != nil {
		return false, err
	}
	if res[1].Changes > 0 {
		return true, nil
	}
	now := s.clk().Now()
	if at, ok := s.acct.granted.Load(o.id); ok && now.Round(0).Sub(at.(time.Time)).Abs() < grantFresh {
		return true, nil
	}
	leave, err := s.askLeave(ctx, id, o.id)
	switch {
	case err == nil && leave:
		s.acct.granted.Store(o.id, now.Round(0)) // the wall clock: the other one stops while a phone sleeps
		s.acct.waiting.Delete(o.id)
		return true, nil
	case err == nil:
		return false, nil
	case ctx.Err() != nil:
		return false, ctx.Err()
	}
	rows, qerr := s.syncRows(ctx, "scope = ? AND id = ?", row.scope, row.id)
	if qerr != nil {
		return false, qerr
	}
	if len(rows) > 0 && rows[0].leave == leaveForced {
		return true, nil // the user said so
	}
	if errors.Is(err, ErrSyncAccountOff) {
		return true, nil // on its own from now on
	}
	if errors.Is(err, ErrSyncAccountRevoked) {
		s.syncFailed(ctx, cfg.Device, err) // which has the user decide about this item
		return false, nil
	}
	first, _ := s.acct.waiting.LoadOrStore(o.id, now)
	if now.Sub(first.(time.Time)) < leavePatience {
		_, err = s.moveOutbox(ctx, o, "queued", []string{"queued"}, "next_attempt_at = ?", now.Add(leaveRetry).UnixMilli())
		return false, err
	}
	s.acct.waiting.Delete(o.id)
	return false, s.failOutbox(ctx, o, "send: the Godwit account did not answer", OutboxFailure{Reason: OutboxUnconfirmed})
}

// askLeave asks the account for draft id, which outbox item item holds. false:
// another device has it, and the item was taken back.
func (s *Service) askLeave(ctx context.Context, id, item int64) (bool, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return false, err
	}
	defer end()
	ctx, cancel := context.WithTimeout(ctx, 2*syncClaimTimeout)
	defer cancel()
	unlock, err := s.syncTurn(ctx)
	if err != nil {
		return false, ErrSyncAccountUnreachable // the exchange in its way does not get through either
	}
	defer unlock()
	for range 6 {
		r, err := s.newSyncRound([]*syncKind{draftKind()})
		if err != nil {
			return false, err
		}
		if err := r.look(ctx); err != nil {
			return false, err
		}
		row := r.ownRow(kindDraft, id)
		if row == nil || row.outbox != item {
			return false, nil
		}
		if !row.applied {
			if _, err := r.apply(ctx); err != nil {
				return false, err
			}
			if err := s.fetchNow(ctx, r); err != nil {
				return false, err
			}
			continue
		}
		if row.leave == leaveGranted && !row.due() || row.leave == "" {
			// Asked anew each time: the last word may have been another's.
			if err := s.exec(ctx, row.setLeave(leaveAsked)); err != nil {
				return false, err
			}
			if err := r.lookAt(ctx, draftKind()); err != nil {
				return false, err
			}
			if row = r.ownRow(kindDraft, id); row == nil {
				return false, nil
			}
		}
		if !row.dirty() {
			row.seen = syncOther // what it says is known: it is the version that counts
		}
		r.claims = row
		again, err := r.push(ctx, syncClaimTimeout, func(o *syncRow) bool { return o == row })
		if err != nil {
			return false, err
		}
		if len(r.files) > 0 {
			if err := s.fetchNow(ctx, r); err != nil {
				return false, err
			}
			continue
		}
		if !again && r.claimed && row.applied && row.base == row.version {
			return true, nil
		}
	}
	return false, ErrSyncAccountUnreachable
}

// fetchNow sends and fetches what r wants while it holds the turn: a mail
// waits for it.
func (s *Service) fetchNow(ctx context.Context, r *syncRound) error {
	for _, f := range r.files {
		if err := s.moveSyncFile(ctx, r.srv, r.keys, f); err != nil {
			return err
		}
	}
	return nil
}

func draftKind() *syncKind { return syncKinds[len(syncKinds)-1] }

// TakeDraftBack makes a draft that another device is sending
// (Draft.SendingFrom) the user's to edit and send here, and stops that other
// one. When it had begun (Draft.SendingStarted) the mail may have left: ask
// the user first. ErrStaleDraft: it was sent, began to be, or changed since
// this device heard last, so read it again.
func (s *Service) TakeDraftBack(ctx context.Context, draftID int64) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	if err := s.auditAPI(ctx, "TakeDraftBack", draftID); err != nil {
		return err
	}
	shown, err := s.heldDraft(ctx, draftID)
	if err != nil {
		return err
	}
	if err := s.exchange(ctx, nil, true); err != nil {
		return err
	}
	h, err := s.heldDraft(ctx, draftID)
	if err != nil || h == nil {
		return err
	}
	if h.Started && (shown == nil || !shown.Started) {
		return ErrStaleDraft // the user was not told that it may have left
	}
	again, err := s.takeDraft(ctx, draftID)
	if err != nil {
		return err
	}
	if err := s.exchange(ctx, nil, true); err != nil {
		return err
	}
	if h, err := s.heldDraft(ctx, draftID); err != nil || again || h != nil {
		return cmp.Or(err, ErrStaleDraft)
	}
	return nil
}

func (s *Service) takeDraft(ctx context.Context, draftID int64) (lost bool, err error) {
	unlock, err := s.syncTurn(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	r, err := s.newSyncRound([]*syncKind{draftKind()})
	if err != nil {
		return false, err
	}
	if err := r.look(ctx); err != nil {
		return false, err
	}
	row := r.ownRow(kindDraft, draftID)
	if row == nil || row.held == "" || !row.applied {
		return true, nil
	}
	// What is here differs from the record by the other device's hold alone.
	row.held, row.seen = "", syncOther
	for range 2 {
		lost, err = r.push(ctx, syncCallTimeout, func(o *syncRow) bool { return o == row })
		if err != nil || len(r.files) == 0 {
			break
		}
		if err = s.fetchNow(ctx, r); err != nil { // its files, which the server may not have any more
			break
		}
		r.files = nil
	}
	lost = lost || row.dirty()
	if err == nil && !lost {
		s.bus.Publish(events.Event{Type: events.DraftsChanged, DraftID: draftID})
	}
	return lost, err
}

// maxProgram is the longest name a program may give itself.
const maxProgram = 40

// cleanProgram is a program's name as the interface shows it.
func cleanProgram(name string) string {
	name = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r >= 0x80 && r < 0xa0 || r >= 0x200b && r <= 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return ' '
		}
		return r
	}, name)), " ")
	if r := []rune(name); len(r) > maxProgram {
		name = strings.TrimSpace(string(r[:maxProgram]))
	}
	return name
}
