package core

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/core/store"
)

// IDLE covers one folder per connection, and Watch spends its own on the
// inbox. Mail a server's filter files elsewhere would wait for the next full
// round, up to idleMax, so the folders such mail lands in get a connection
// each: live folders.
const (
	// liveFoldersMax bounds an account's live folders. A server caps the
	// connections of an account (Gmail: 15, all the user's programs together).
	liveFoldersMax = 4
	// liveFolderDays is how far back mail makes its folder a live one.
	liveFolderDays = 90
)

// The wait before a live folder whose watch failed is dialed again, doubled
// per failure. The full rounds cover it meanwhile. Tests lower them.
var (
	liveRetryMin = 30 * time.Second
	liveRetryMax = 15 * time.Minute
)

// liveFolders are the watches of an account's live folders. Only its worker
// calls it; the watches themselves call changed.
type liveFolders struct {
	updates chan struct{} // buffered 1: a live folder changed
	watches map[backend.FolderRef]*liveWatch
	mu      sync.Mutex
	seen    []backend.FolderRef // changed since the last take
	signal  bool                // a push signal is among what set updates last
}

type liveWatch struct {
	stop context.CancelFunc
	done chan struct{}
}

func (l *liveFolders) init() {
	l.updates = make(chan struct{}, 1)
	l.watches = map[backend.FolderRef]*liveWatch{}
}

func (l *liveFolders) changed(ref backend.FolderRef) {
	l.mu.Lock()
	if !slices.Contains(l.seen, ref) {
		l.seen = append(l.seen, ref)
	}
	l.mu.Unlock()
	select {
	case l.updates <- struct{}{}:
	default:
	}
}

// pushed is changed for a signal from outside the watches (Gmail push).
func (l *liveFolders) pushed(refs []backend.FolderRef) {
	l.mu.Lock()
	l.signal = true
	l.mu.Unlock()
	for _, ref := range refs {
		l.changed(ref)
	}
}

// signaled reports, once, that a push signal was in the last wake. Signals
// come spaced already (gmailPushSpacing), so they are no chatter.
func (l *liveFolders) signaled() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	on := l.signal
	l.signal = false
	return on
}

// take returns the folders that changed since the last call.
func (l *liveFolders) take() []backend.FolderRef {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.seen
	l.seen = nil
	return out
}

func (l *liveFolders) pending() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.seen) > 0
}

// follow watches the account's live folders as they are now, and no others.
func (l *liveFolders) follow(ctx context.Context, s *Service, id int64) {
	want, err := s.liveFolderRefs(ctx, id)
	if err != nil {
		return // the watches stay as they are until the next full round
	}
	for ref := range l.watches {
		if !slices.Contains(want, ref) {
			l.end(ref)
		}
	}
	for _, ref := range want {
		if l.watches[ref] != nil {
			continue
		}
		wctx, stop := context.WithCancel(ctx)
		w := &liveWatch{stop: stop, done: make(chan struct{})}
		l.watches[ref] = w
		go func() {
			defer close(w.done)
			s.watchLiveFolder(wctx, id, ref, func() { l.changed(ref) })
		}()
	}
}

func (l *liveFolders) end(ref backend.FolderRef) {
	w := l.watches[ref]
	delete(l.watches, ref)
	w.stop()
	<-w.done
}

// close ends every watch, and forgets what they reported: a full round
// follows wherever it is called.
func (l *liveFolders) close() {
	for _, w := range l.watches {
		w.stop()
	}
	for ref := range l.watches {
		l.end(ref)
	}
	l.take()
}

// liveFolderRefs are the account's folders that got mail of the last
// liveFolderDays straight from the server's filters, most mail first: the
// user's own and junk. Mail that is in the inbox too arrives through it, and
// nothing new lands in sent mail, drafts, the trash or an archive. Gmail's
// system folders only mark mail that is elsewhere. Mail fetched more than a
// day after its date came with an import, not as it arrived.
func (s *Service) liveFolderRefs(ctx context.Context, accountID int64) ([]backend.FolderRef, error) {
	rows, err := s.db.Query(ctx, `SELECT f.server_ref FROM folders f CROSS JOIN message_locations l ON l.folder_id = f.id
		WHERE f.account_id = ? AND f.server_ref IS NOT NULL
			AND (COALESCE(NULLIF(f.role_override, ''), f.role, '') = 'junk'
				OR COALESCE(NULLIF(f.role_override, ''), f.role, '') IN ('', 'none') AND f.name NOT LIKE '[Gmail]/%' AND f.name NOT LIKE '[Google Mail]/%')
			AND l.shown IN (0, 1) AND l.date > ? AND l.entered_at - l.date < 86400
			AND NOT EXISTS (SELECT 1 FROM message_locations i JOIN folders b ON b.id = i.folder_id WHERE i.message_id = l.message_id AND b.role = 'inbox')
		GROUP BY f.id ORDER BY count(*) DESC, f.id LIMIT ?`, accountID, s.clk().Now().AddDate(0, 0, -liveFolderDays).Unix(), liveFoldersMax)
	if err != nil {
		return nil, err
	}
	var out []backend.FolderRef
	for _, r := range rows.Values {
		out = append(out, backend.FolderRef(store.Str(r[0])))
	}
	return out, nil
}

// watchLiveFolder watches ref until ctx ends, dialing again after a failure.
// None is the account's: the inbox's watch and the rounds report those, and a
// server out of connections for this one may still have theirs.
func (s *Service) watchLiveFolder(ctx context.Context, id int64, ref backend.FolderRef, changed func()) {
	wait := liveRetryMin
	for {
		began := time.Now()
		err := s.watchFolder(ctx, id, ref, changed)
		if ctx.Err() != nil || errors.Is(err, backend.ErrUnsupported) {
			return
		}
		if time.Since(began) > liveRetryMax {
			wait = liveRetryMin
		}
		slog.Info("live folder watch ended; dialing again later", "account", id, "folder", string(ref), "kind", conn.Classify(err), "wait", wait)
		if !waitOrWake(ctx, wait, nil) {
			return
		}
		wait = min(2*wait, liveRetryMax)
	}
}

// watchFolder watches ref on a session of its own. Unlike dialAccount it
// leaves the account's status alone.
func (s *Service) watchFolder(ctx context.Context, id int64, ref backend.FolderRef, changed func()) error {
	acc, err := s.account(ctx, id)
	if err != nil {
		return err
	}
	recv := newReceiver(acc.Receiving, acc.Email, func(ctx context.Context) (backend.Credentials, error) {
		cr, _, err := s.slotCredentials(ctx, acc, false, "")
		return cr, err
	})
	defer recv.Close()
	fw, ok := recv.(backend.FolderWatcher)
	if !ok {
		return backend.ErrUnsupported
	}
	defer context.AfterFunc(ctx, func() { recv.Close() })()
	return fw.WatchFolder(ctx, ref, changed)
}
