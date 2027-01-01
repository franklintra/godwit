package imapbackend

import (
	"bytes"
	"context"
	"errors"
	netmail "net/mail"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/godwit-email/godwit/backend"
)

var (
	_ backend.FolderCreator = (*Receiver)(nil)
	_ backend.Claimer       = (*Receiver)(nil)
)

// CreateFolder implements backend.FolderCreator. Where a folder may go is the
// server's: at the top; under "Folders" on Proton Mail Bridge, which refuses
// any other place; under INBOX on a server that keeps the user's folders there.
func (r *Receiver) CreateFolder(ctx context.Context, name string) (_ backend.Folder, err error) {
	defer r.trace(&err)
	c, wd, err := r.guarded(ctx)
	if err != nil {
		return backend.Folder{}, err
	}
	defer wd.stop(&err)
	list, err := c.List("", "*", nil).Collect()
	if err != nil {
		return backend.Folder{}, err
	}
	if f, ok := namedFolder(list, name); ok {
		return f, nil
	}
	var refused error
	for _, at := range folderPlaces(list, name) {
		err := c.Create(at, nil).Wait()
		var no *imap.Error
		if err != nil && !errors.As(err, &no) {
			return backend.Folder{}, err
		}
		// Refused, it may be there all the same: another device made it.
		if list, lerr := c.List("", "*", nil).Collect(); lerr != nil {
			return backend.Folder{}, lerr
		} else if f, ok := namedFolder(list, name); ok {
			return f, nil
		}
		refused = errors.Join(refused, err)
	}
	if refused == nil {
		refused = errors.New("the server created no folder")
	}
	return backend.Folder{}, &backend.FolderError{Folder: backend.FolderRef(name), Err: refused}
}

// namedFolder is the first folder of list whose last name segment is name.
func namedFolder(list []*imap.ListData, name string) (backend.Folder, bool) {
	rs := Roles(list)
	for i, d := range list {
		last := d.Mailbox
		if d.Delim != 0 {
			last = last[strings.LastIndex(last, string(d.Delim))+1:]
		}
		if last == name && Selectable(d) {
			return folderOf(d, rs[i]), true
		}
	}
	return backend.Folder{}, false
}

// folderPlaces are the full names to try for a new folder, in order.
func folderPlaces(list []*imap.ListData, name string) []string {
	parent := func(mailbox string) (string, bool) { // a parent that holds no mail itself
		for _, d := range list {
			if d.Mailbox == mailbox && !Selectable(d) && d.Delim != 0 {
				return mailbox + string(d.Delim) + name, true
			}
		}
		return "", false
	}
	if at, ok := parent("Folders"); ok {
		if _, ok := parent("Labels"); ok {
			return []string{at}
		}
	}
	out := []string{name}
	for _, d := range list {
		if strings.EqualFold(d.Mailbox, "INBOX") && d.Delim != 0 {
			out = append(out, d.Mailbox+string(d.Delim)+name)
			break
		}
	}
	return out
}

// AtomicMove implements backend.Claimer: MOVE is one step, and on Gmail a move
// only changes a message's labels. COPY and UID EXPUNGE are two.
func (r *Receiver) AtomicMove(ctx context.Context) (bool, error) {
	_, _, caps, err := r.session(ctx)
	if err != nil {
		return false, err
	}
	return caps.Has(imap.CapMove) || caps.Has(GmailFeature), nil
}

// claimMessage is one stored wish.
type claimMessage struct {
	uid   imap.UID
	date  time.Time // INTERNALDATE: the server's clock
	owner string
}

// Claim implements backend.Claimer. The server gives each APPEND a higher UID
// than the ones before, so the first wish is the lowest UID, and a device that
// looks after its own APPEND sees every one before it.
func (r *Receiver) Claim(ctx context.Context, cl backend.Claim) (won bool, err error) {
	defer r.trace(&err)
	c, wd, err := r.guarded(ctx)
	if err != nil {
		return false, err
	}
	defer wd.stop(&err)
	cmd := c.Append(string(cl.Folder), int64(len(cl.Raw)), &imap.AppendOptions{Flags: []imap.Flag{imap.FlagSeen}})
	if _, err := cmd.Write(cl.Raw); err != nil {
		cmd.Close()
		return false, err
	}
	if err := cmd.Close(); err != nil {
		return false, err
	}
	if _, err := cmd.Wait(); err != nil {
		var refused *imap.Error
		return errors.As(err, &refused), uncertain(cl.Folder, err)
	}
	all, err := claims(c, cl)
	if err != nil {
		return false, uncertain(cl.Folder, err)
	}
	var mine claimMessage
	for _, m := range all {
		if m.owner == cl.Owner && m.uid > mine.uid {
			mine = m
		}
	}
	if mine.uid == 0 {
		return false, nil // not there: nothing is proven
	}
	first := mine
	var drop []imap.UID
	for _, m := range all {
		switch {
		case m.date.Before(mine.date.Add(-cl.Lease)):
			drop = append(drop, m.uid) // its device stopped
		case m.uid < first.uid:
			first = m
		}
	}
	won = first.owner == cl.Owner
	if !won {
		for _, m := range all {
			if m.owner == cl.Owner {
				drop = append(drop, m.uid)
			}
		}
	}
	return won, dropClaims(c, drop)
}

// Twin implements backend.Claimer. The marks are moveWithToken's: random
// keywords that only the user's devices set, on a message before they copy it.
func (r *Receiver) Twin(ctx context.Context, at backend.Location, folders []backend.FolderRef, messageID string, size int64, begun bool) (_ backend.FolderRef, err error) {
	defer r.trace(&err)
	c, wd, err := r.guarded(ctx)
	if err != nil {
		return "", err
	}
	defer wd.stop(&err)
	uid, err := selectAt(c, at)
	if errors.Is(err, backend.ErrFolderReset) {
		return "", nil // as the move will find
	}
	if err != nil {
		return "", uncertain(at.Folder, err)
	}
	here, err := c.Fetch(imap.UIDSetNum(uid), &imap.FetchOptions{UID: true, Flags: true}).Collect()
	if err != nil || len(here) == 0 {
		if noSuchMessage(err) {
			err = nil
		}
		return "", uncertain(at.Folder, err)
	}
	marks := slices.DeleteFunc(slices.Clone(here[0].Flags), func(f imap.Flag) bool { return !strings.HasPrefix(strings.ToLower(string(f)), copyTokenPrefix) })

	sec := &imap.FetchItemBodySection{Peek: true}
	read := func(uids ...imap.UID) ([]*imapclient.FetchMessageBuffer, error) { // in the selected folder
		return c.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, Flags: true, BodySection: []*imap.FetchItemBodySection{sec}}).Collect()
	}
	var raw []byte // the message at at, read once there is one to compare
	in := func(folder backend.FolderRef) (bool, error) {
		refs, err := find(c, folder, messageID, size)
		if err != nil {
			return false, err
		}
		var uids []imap.UID
		for _, ref := range refs {
			if _, u := Decode(string(ref)); folder != at.Folder || imap.UID(u) != uid {
				uids = append(uids, imap.UID(u))
			}
		}
		if len(uids) == 0 {
			return false, nil
		}
		found, err := read(uids...)
		if err != nil {
			return false, err
		}
		if raw == nil {
			if _, err := selectAt(c, at); err != nil {
				return false, err
			}
			msgs, err := read(uid)
			if err != nil || len(msgs) == 0 {
				return false, err
			}
			raw = msgs[0].FindBodySection(sec)
		}
		return len(raw) > 0 && slices.ContainsFunc(found, func(m *imapclient.FetchMessageBuffer) bool {
			return !isDeleted(m.Flags) && bytes.Equal(m.FindBodySection(sec), raw)
		}), nil
	}
	look := slices.Clone(folders)
	if begun || len(marks) > 0 {
		list, err := c.List("", "*", nil).Collect()
		if err != nil {
			return "", err
		}
		for _, d := range list {
			if f := backend.FolderRef(d.Mailbox); Selectable(d) && !slices.Contains(look, f) {
				look = append(look, f)
			}
		}
	}
	for i, folder := range look {
		twin, err := in(folder)
		var refused *imap.Error
		if i >= len(folders) && errors.As(err, &refused) {
			continue // one that does not open must not keep the mail away
		}
		if err != nil {
			return "", uncertain(folder, err)
		}
		if !twin {
			continue
		}
		if _, err := selectAt(c, at); err != nil {
			return "", uncertain(at.Folder, err)
		}
		return folder, storeFlags(c, uid, imap.StoreFlagsDel, marks)
	}
	return "", nil
}

// Release implements backend.Claimer.
func (r *Receiver) Release(ctx context.Context, cl backend.Claim) (err error) {
	defer r.trace(&err)
	c, wd, err := r.guarded(ctx)
	if err != nil {
		return err
	}
	defer wd.stop(&err)
	all, err := claims(c, cl)
	if err != nil {
		return err
	}
	var drop []imap.UID
	for _, m := range all {
		if m.owner == cl.Owner {
			drop = append(drop, m.uid)
		}
	}
	return dropClaims(c, drop)
}

// maxClaim is more than the message of a wish takes: a larger one is a mail.
const maxClaim = 64 << 10

// claims selects cl's folder and lists every device's wish of the same thing.
// The whole message is read, for cl.Own to tell a wish from a mail that a
// stranger gave the same Message-ID: what is listed here may be removed.
func claims(c *imapclient.Client, cl backend.Claim) ([]claimMessage, error) {
	if _, err := c.Select(string(cl.Folder), nil).Wait(); err != nil {
		return nil, err
	}
	found, err := c.UIDSearch(&imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: "Message-ID", Value: cl.MessageID}},
		NotFlag: []imap.Flag{imap.FlagDeleted}, Smaller: maxClaim}, nil).Wait()
	if err != nil {
		return nil, err
	}
	uids := found.AllUIDs()
	if len(uids) == 0 {
		return nil, nil
	}
	sec := &imap.FetchItemBodySection{Peek: true}
	msgs, err := c.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, InternalDate: true, BodySection: []*imap.FetchItemBodySection{sec}}).Collect()
	if err != nil {
		return nil, err
	}
	var out []claimMessage
	for _, m := range msgs {
		raw := m.FindBodySection(sec)
		h, err := netmail.ReadMessage(bytes.NewReader(raw))
		if err != nil || strings.Trim(strings.TrimSpace(h.Header.Get("Message-Id")), "<>") != cl.MessageID || !cl.Own(raw) {
			continue
		}
		out = append(out, claimMessage{m.UID, m.InternalDate, strings.TrimSpace(h.Header.Get(backend.ClaimHeader))})
	}
	return out, nil
}

// dropClaims expunges uids from the selected folder, best effort: one left
// behind ends with its lease.
func dropClaims(c *imapclient.Client, uids []imap.UID) error {
	if len(uids) == 0 {
		return nil
	}
	set := imap.UIDSetNum(slices.Compact(slices.Sorted(slices.Values(uids)))...)
	err := c.Store(set, &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close()
	if err == nil && c.Caps().Has(imap.CapUIDPlus) {
		err = c.UIDExpunge(set).Close()
	}
	var no *imap.Error
	if errors.As(err, &no) {
		return nil
	}
	return err
}
