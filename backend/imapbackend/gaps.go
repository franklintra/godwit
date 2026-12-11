package imapbackend

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/godwit-email/godwit/backend"
)

// gapRecent is how recent a message found below the cursor must be to count
// as new mail (an arrival: notified, receive rules run); an older one is
// filled in quietly, as a backfill is.
var gapRecent = 24 * time.Hour

// fillGaps imports the messages at or below f's last UID that the server has
// (on) and local storage does not (held), within the sync window. fetchNew
// finds only UIDs above the cursor, so without this a message would never
// come whose UID the server gave out below it (some Exchange gateways do not
// give UIDs out in arrival order) or that a FETCH left out while the cursor moved past it
// (ADR 0065). undeleted says on already leaves out messages marked \Deleted;
// when it does not, or when the window has a date, one UID SEARCH over the
// candidates' span narrows them first. A count window fills only above the
// oldest UID held, since below it is backfill's. A folder whose first sync or
// range backfill is not done is left to them.
func (s *syncer) fillGaps(ctx context.Context, f *folder, on []imap.UID, held map[backend.MessageRef]string, undeleted bool) error {
	if !f.synced || f.last == 0 || !s.windowFilled(f) {
		return nil
	}
	floor := uint32(0)
	if s.req.Window.Newest > 0 {
		floor = math.MaxUint32
		for ref := range held {
			if v, uid := Decode(string(ref)); v == f.validity && uid != 0 {
				floor = min(floor, uid)
			}
		}
	}
	var gaps []imap.UID
	for _, u := range on {
		if _, ok := held[f.ref(uint32(u))]; !ok && uint32(u) <= f.last && uint32(u) > floor {
			gaps = append(gaps, u)
		}
	}
	if len(gaps) == 0 {
		return nil
	}
	slices.Sort(gaps)
	gaps = slices.Compact(gaps)
	if since := s.req.Window.Since; !undeleted || !since.IsZero() {
		var span imap.UIDSet
		span.AddRange(gaps[0], gaps[len(gaps)-1])
		found, err := s.c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{span}, Since: since, NotFlag: []imap.Flag{imap.FlagDeleted}}, nil).Wait()
		if err != nil {
			return err
		}
		keep := map[imap.UID]bool{}
		for _, u := range found.AllUIDs() {
			keep[u] = true
		}
		gaps = slices.DeleteFunc(gaps, func(u imap.UID) bool { return !keep[u] })
		if len(gaps) == 0 {
			return nil
		}
	}
	slog.Info("imap: importing messages the server has below the cursor", "folder", f.name, "count", len(gaps),
		"first", uint32(gaps[0]), "last", uint32(gaps[len(gaps)-1]))
	for page := range slices.Chunk(gaps, s.page) {
		if s.budget <= 0 {
			s.more = true // this round's pages are spent; the next round finds the rest
			return nil
		}
		s.budget--
		msgs, _, located, err := s.fetchImport(ctx, f, imap.UIDSetNum(page...), true)
		if err != nil {
			return err
		}
		cutoff := time.Now().Add(-gapRecent)
		var fresh, old []*imapclient.FetchMessageBuffer
		for _, m := range msgs {
			if m.InternalDate.After(cutoff) {
				fresh = append(fresh, m)
			} else {
				old = append(old, m)
			}
		}
		slices.SortFunc(old, byUID)
		slices.SortFunc(fresh, byUID)
		if len(old)+len(located) > 0 {
			if err := s.appear(f, old, true, located, nil); err != nil {
				return err
			}
		}
		if len(fresh) > 0 {
			if err := s.appear(f, fresh, false, nil, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// windowFilled says whether f's range backfill is done (always, for a count
// window): until then the backfill, in pages, is what imports the window.
func (s *syncer) windowFilled(f *folder) bool {
	if s.req.Window.Newest > 0 {
		return true
	}
	mark := time.Unix(0, 0)
	if !s.req.Window.Since.IsZero() {
		mark = s.req.Window.Since
	}
	return !f.filled.IsZero() && !f.filled.After(mark)
}
