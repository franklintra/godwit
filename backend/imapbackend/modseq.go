package imapbackend

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/backend"
)

// fullFlagsEvery is how long a folder's flags go on CONDSTORE increments
// before a round takes its whole FLAGS snapshot again: without QRESYNC, an
// expunge is found by counting (see flags), and the snapshot bounds what a
// miscount could hide.
var fullFlagsEvery = 24 * time.Hour

// modState is the account cursor of an IMAP account (ADR 0061): each
// folder's HIGHESTMODSEQ as of its last flags pass, under the UIDVALIDITY it
// was read in, and when its last whole snapshot was taken. Folder cursors
// keep their UIDVALIDITY:UID form, so a build that ignores this cursor reads
// them unchanged.
type modState struct {
	Folders map[string]modFolder `json:"modseq"`
}

type modFolder struct {
	Validity uint32 `json:"v"`
	ModSeq   uint64 `json:"m"`
	Full     int64  `json:"f"` // unix seconds of the last whole snapshot
}

// decodeModState reads an account cursor; one it does not know (another
// backend's, or none) reads as empty, so every folder starts with a snapshot.
func decodeModState(c backend.Cursor) modState {
	var st modState
	if c != "" {
		_ = json.Unmarshal([]byte(c), &st)
	}
	if st.Folders == nil {
		st.Folders = map[string]modFolder{}
	}
	return st
}

func (st modState) encode() backend.Cursor {
	b, _ := json.Marshal(st)
	return backend.Cursor(b)
}

// heldCounter is a backend.Local that can count a folder's locations without
// listing them. A Local without it is counted through Held.
type heldCounter interface {
	HeldCount(ctx context.Context, folder backend.FolderRef) (int, error)
}

func (s *syncer) heldCount(ctx context.Context, f *folder) (int, error) {
	if s.req.Local == nil {
		return 0, nil
	}
	if c, ok := s.req.Local.(heldCounter); ok {
		return c.HeldCount(ctx, f.fref())
	}
	held, err := s.held(ctx, f)
	return len(held), err
}

// flags reports f's flag changes and expunged locations since the last
// round. With CONDSTORE and a HIGHESTMODSEQ from that round under the same
// UIDVALIDITY, it fetches only the FLAGS changed since (none when the
// mod-sequence did not move), and finds expunges by count: when local
// storage holds as many locations as the mailbox has messages, none is gone;
// otherwise a UID SEARCH lists what the server still has. Without them, or
// once fullFlagsEvery has passed, it takes the whole snapshot as before.
func (s *syncer) flags(ctx context.Context, f *folder, sel *imap.SelectData) error {
	hi := sel.HighestModSeq
	prev, known := s.mod.Folders[f.name]
	now := s.now()
	whole := !s.condstore || hi == 0 || !known || prev.Validity != f.validity || prev.ModSeq == 0 ||
		hi < prev.ModSeq || now.Sub(time.Unix(prev.Full, 0)) >= fullFlagsEvery
	if whole {
		if err := s.snapshot(ctx, f); err != nil {
			return err
		}
		if hi != 0 && s.condstore {
			s.setMod(f, modFolder{Validity: f.validity, ModSeq: hi, Full: now.Unix()})
		} else {
			// NOMODSEQ (or no CONDSTORE) now: a mod-sequence kept from
			// before would let a later round skip changes made meanwhile.
			s.forgetMod(f)
		}
		s.stats.snapshots++
		return nil
	}
	s.stats.increments++
	if f.last == 0 {
		if err := s.emptied(ctx, f); err != nil {
			return err
		}
		s.setMod(f, modFolder{Validity: f.validity, ModSeq: hi, Full: prev.Full})
		return nil
	}
	var changes []backend.Change
	search := false // a changed UID local storage lacks: the count cannot be trusted
	if hi != prev.ModSeq {
		var set imap.UIDSet
		set.AddRange(1, imap.UID(f.last))
		bufs, err := s.c.Fetch(set, &imap.FetchOptions{UID: true, Flags: true, ChangedSince: prev.ModSeq}).Collect()
		if err != nil {
			return err
		}
		var live []backend.MessageRef
		for _, b := range bufs {
			if b.UID != 0 && uint32(b.UID) <= f.last {
				changes = append(changes, backend.FlagsChanged{Location: backend.Location{Folder: f.fref(), Ref: f.ref(uint32(b.UID))},
					Flags: s.syncFlags(b.Flags)})
				if !isDeleted(b.Flags) {
					live = append(live, f.ref(uint32(b.UID)))
				}
			}
		}
		// A server that replaces a message under a new UID below UIDNEXT
		// (an Exchange gateway) keeps the count: the new UID changed, but
		// local storage does not hold it.
		held, err := s.heldRefs(ctx, f, live)
		if err != nil {
			return err
		}
		search = slices.ContainsFunc(live, func(ref backend.MessageRef) bool { return !held[ref] })
	}
	gone, err := s.expunged(ctx, f, search)
	if err != nil {
		return err
	}
	changes = append(changes, gone...)
	if len(changes) > 0 {
		// With f's state, so that local storage keeps a snapshot due when
		// a pending flags op holds back a change the mod-sequence now
		// moves past (its STORE may then succeed without a new one).
		if err := s.put(f, changes, true); err != nil {
			return err
		}
	}
	s.setMod(f, modFolder{Validity: f.validity, ModSeq: hi, Full: prev.Full})
	return nil
}

// expunged reports the locations local storage holds in f that the server
// no longer has. The selected mailbox's message count, kept current by the
// server's EXISTS and EXPUNGE responses, is compared with what local storage
// holds; only a difference costs a UID SEARCH, whose UIDs local storage
// lacks are imported (fillGaps). search skips the count and always asks.
func (s *syncer) expunged(ctx context.Context, f *folder, search bool) ([]backend.Change, error) {
	mb := s.c.Mailbox()
	if mb == nil {
		return nil, nil
	}
	if !search {
		have, err := s.heldCount(ctx, f)
		if err != nil {
			return nil, err
		}
		if have == int(mb.NumMessages) {
			return nil, nil
		}
	}
	held, err := s.held(ctx, f)
	if err != nil {
		return nil, err
	}
	// A message this device moved here itself is above the cursor until a fetch
	// passes it. One that left again before that is never fetched, so only this
	// tells.
	top := f.last
	for ref := range held {
		if v, uid := Decode(string(ref)); v == f.validity {
			top = max(top, uid)
		}
	}
	s.stats.searches++
	var upto imap.UIDSet
	upto.AddRange(1, imap.UID(top))
	found, err := s.c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{upto}}, nil).Wait()
	if err != nil {
		return nil, err
	}
	on := map[uint32]bool{}
	for _, u := range found.AllUIDs() {
		on[uint32(u)] = true
	}
	var gone []backend.Change
	for ref := range held {
		if v, uid := Decode(string(ref)); v == f.validity && uid != 0 && !on[uid] {
			gone = append(gone, backend.MessageGone{Location: backend.Location{Folder: f.fref(), Ref: ref}})
		}
	}
	// The count also differs when the server has a message local storage
	// lacks: one whose UID came below the cursor.
	return gone, s.fillGapsOf(ctx, f, found.AllUIDs(), held, false)
}

// forgetMod drops f's mod-sequence, so its next round takes a whole snapshot.
func (s *syncer) forgetMod(f *folder) {
	if _, ok := s.mod.Folders[f.name]; ok {
		delete(s.mod.Folders, f.name)
		s.modChanged = true
	}
}

func (s *syncer) setMod(f *folder, m modFolder) {
	if s.mod.Folders[f.name] != m {
		s.mod.Folders[f.name] = m
		s.modChanged = true
	}
}

func (s *syncer) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}
