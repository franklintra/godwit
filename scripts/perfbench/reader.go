package main

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/uiclient"
)

// This file replays what the interface's reader asks (app/reader.go,
// app/reader_prefetch.go) for the window part: one OpenThread before a
// mail shows, its read flag at once, the calls beside it once it has
// painted, and the rows beside it read ahead one at a time. It is a model
// of the reader: the reader's page needs WebKit, which Linux does not
// have. The tray is not modelled: the backend runs its own (withTray).

// prefetcher replays the reader's prefetch: once a mail shows, the open
// of the row ahead (the way the user goes), then, once that is read and
// the user has rested prefetchRest, the open of the row behind; one read
// at a time. An open taken is shown with no call when its read has
// finished; a move stops the reads under way and the wait. Events drop
// what they may have changed, as prefetchEvent does.
type prefetcher struct {
	c    *uiclient.Client
	mu   sync.Mutex
	pre  map[int64]*benchPrefetch // by thread
	gen  int                      // bumped by each want and take: a stale step does nothing
	rest *time.Timer
}

type benchPrefetch struct {
	cancel  context.CancelFunc
	ot      *core.OpenedThread // set once read
	changed []int64            // messages events named while it was read
}

// prefetchRest is how long the reader rests on a mail before it reads the
// row behind it (prefetchIdle in app/reader_prefetch.go).
const prefetchRest = time.Second

func newPrefetcher(c *uiclient.Client) *prefetcher {
	return &prefetcher{c: c, pre: map[int64]*benchPrefetch{}}
}

// want reads the opens of threads in turn (the row ahead first), dropping
// the others.
func (p *prefetcher) want(ctx context.Context, threads ...int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wantLocked(ctx, threads)
}

// wantLocked is want with p.mu held.
func (p *prefetcher) wantLocked(ctx context.Context, threads []int64) {
	p.gen++
	if p.rest != nil {
		p.rest.Stop()
		p.rest = nil
	}
	for tid, pf := range p.pre {
		if !slices.Contains(threads, tid) {
			pf.cancel()
			delete(p.pre, tid)
		}
	}
	p.next(ctx, p.gen, slices.Clone(threads), time.Now())
}

// wantAfter is want once d has passed, unless the user moved first (take
// or want): prefetchAfterPaint in app/reader_prefetch.go, so the calls
// beside the body reach the database first.
func (p *prefetcher) wantAfter(ctx context.Context, d time.Duration, threads ...int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.rest != nil {
		p.rest.Stop()
	}
	gen := p.gen
	p.rest = time.AfterFunc(d, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if gen == p.gen {
			p.rest = nil
			p.wantLocked(ctx, threads)
		}
	})
}

// benchPrefetchAfter is prefetchAfterPaint in app/reader_prefetch.go.
const benchPrefetchAfter = 100 * time.Millisecond

// next starts the first of queue not read yet, unless a read is under way.
// The second one waits for prefetchRest after from. p.mu is held.
func (p *prefetcher) next(ctx context.Context, gen int, queue []int64, from time.Time) {
	if gen != p.gen {
		return
	}
	for _, pf := range p.pre {
		if pf.ot == nil {
			return // one read at a time: the one under way calls next when it lands
		}
	}
	for n, tid := range queue {
		if tid == 0 || p.pre[tid] != nil {
			continue
		}
		if wait := time.Until(from.Add(prefetchRest)); n > 0 && wait > 0 {
			p.rest = time.AfterFunc(wait, func() {
				p.mu.Lock()
				defer p.mu.Unlock()
				p.next(ctx, gen, queue, from)
			})
			return
		}
		rctx, cancel := context.WithCancel(ctx)
		pf := &benchPrefetch{cancel: cancel}
		p.pre[tid] = pf
		go func() {
			ot, err := p.c.OpenThread(rctx, tid, 0)
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.pre[tid] != pf {
				return
			}
			if err != nil || slices.ContainsFunc(ot.Thread.Messages, func(m core.MessageSummary) bool { return slices.Contains(pf.changed, m.ID) }) {
				delete(p.pre, tid)
			} else {
				pf.ot = &ot
			}
			p.next(ctx, gen, queue, from)
		}()
		return
	}
}

// take is thread tid's open if its read finished; the reads under way stop.
func (p *prefetcher) take(tid int64) (core.OpenedThread, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gen++
	if p.rest != nil {
		p.rest.Stop()
		p.rest = nil
	}
	pf := p.pre[tid]
	delete(p.pre, tid)
	for id, o := range p.pre {
		if o.ot == nil {
			o.cancel()
			delete(p.pre, id)
		}
	}
	if pf == nil || pf.ot == nil {
		if pf != nil {
			pf.cancel()
		}
		return core.OpenedThread{}, false
	}
	return *pf.ot, true
}

// stop drops every open and stops the reads and waits: the user left the
// reader (the reader's sync with no thread, dropPrefetched).
func (p *prefetcher) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gen++
	if p.rest != nil {
		p.rest.Stop()
		p.rest = nil
	}
	for tid, pf := range p.pre {
		pf.cancel()
		delete(p.pre, tid)
	}
}

// event drops what ev may have changed.
func (p *prefetcher) event(ev events.Event) {
	switch ev.Type {
	case events.SyncStarted, events.SyncFailed, events.RunsChanged, events.MCPSendsChanged, events.ImportProgress,
		events.OutboxChanged, events.DraftConflict, events.SkillsChanged, events.ModelsChanged, events.MCPChanged:
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for tid, pf := range p.pre {
		switch {
		case len(ev.ThreadIDs) == 0 && len(ev.MessageIDs) == 0, slices.Contains(ev.ThreadIDs, tid):
			pf.cancel()
			delete(p.pre, tid)
		case pf.ot == nil:
			pf.changed = append(pf.changed, ev.MessageIDs...)
		case slices.ContainsFunc(pf.ot.Thread.Messages, func(m core.MessageSummary) bool { return slices.Contains(ev.MessageIDs, m.ID) }):
			pf.cancel()
			delete(p.pre, tid)
		}
	}
}

// follow feeds the user client's events to p until ctx ends.
func (p *prefetcher) follow(ctx context.Context) {
	ch, stop := p.c.Subscribe()
	go func() {
		defer stop()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				p.event(ev)
			}
		}
	}()
}

// mailOpen is what one opened mail cost, once every call it made answered.
type mailOpen struct {
	all, deadline time.Duration // selection to the last answer; its ThreadDeadline alone
	failed        []string      // the background calls that failed
	prefetched    bool          // shown from a prefetched open, with no call
}

// benchPaint stands for the time the reader's page takes to paint a body
// once it is read (WebKit, on the Mac): the calls beside the body wait for
// the paint (whenPainted in app/reader.go).
const benchPaint = 50 * time.Millisecond

// openMail asks what the reader asks when a row is selected
// (app/reader.go): its open (OpenThread), or nothing when pf holds it read
// ahead; then at once the read flag (SetFlags). Once the body has painted
// (benchPaint), the calls beside it start: the skill menu (ListSkills,
// ListActions), the reply date (ThreadDeadline; ViewWhy only in a saved
// view), cards and tags, how it unsubscribes, OpenPGP and the avatar
// (SenderAvatar, the open's ImagesAllowed reused; ListAddressBooks first
// when images ask); benchPrefetchAfter later, the prefetch of near (the
// row ahead first). It
// returns when the body is read, as the reader switches then; the rest
// goes on, and done gets its times once all answered. Models are off: no
// summary, gist or quick replies.
func openMail(ctx context.Context, c *uiclient.Client, pf *prefetcher, tid int64, near []int64, done func(mailOpen)) (thread, shown time.Duration, err error) {
	t0 := time.Now()
	ot, hit := pf.take(tid)
	if !hit {
		if ot, err = c.OpenThread(ctx, tid, 0); err != nil {
			return 0, 0, err
		}
	}
	thread = time.Since(t0)
	shown = thread
	if len(ot.Thread.Messages) == 0 || ot.MessageID == 0 {
		return thread, shown, errNoMessages(tid)
	}
	last := ot.MessageID
	var unread []int64
	for _, m := range ot.Thread.Messages {
		if !slices.Contains(m.Flags, `\Seen`) {
			unread = append(unread, m.ID)
		}
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var failed []string
	var deadline time.Duration
	call := func(name string, f func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f(); err != nil {
				mu.Lock()
				failed = append(failed, name)
				mu.Unlock()
			}
		}()
	}
	if len(unread) > 0 {
		call("SetFlags", func() error { return c.SetFlags(ctx, unread, []string{`\Seen`}, nil) })
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(benchPaint)
		call("ListSkills", func() error { _, err := c.ListSkills(ctx); return err })
		call("ListActions", func() error { _, err := c.ListActions(ctx, "message"); return err })
		call("ThreadDeadline", func() error {
			t := time.Now()
			_, err := c.ThreadDeadline(ctx, tid)
			mu.Lock()
			deadline = time.Since(t)
			mu.Unlock()
			return err
		})
		call("PluginCards", func() error { _, err := c.PluginCards(ctx, last); return err })
		call("PluginTags", func() error { _, err := c.PluginTags(ctx, last); return err })
		call("avatar", func() error {
			if !ot.ImagesAllowed {
				books, err := c.ListAddressBooks(ctx)
				if err != nil {
					return err
				}
				if !slices.ContainsFunc(books, func(ab core.AddressBook) bool {
					return slices.ContainsFunc(ab.Collections, func(col core.AddressBookCollection) bool { return col.Enabled && col.CardCount > 0 })
				}) {
					return nil
				}
			}
			_, err := c.SenderAvatar(ctx, last, false)
			return err
		})
		call("UnsubscribeMethod", func() error { _, err := c.UnsubscribeMethod(ctx, last); return err })
		call("OpenPGPMessage", func() error { _, err := c.OpenPGPMessage(ctx, last); return err })
		pf.wantAfter(ctx, benchPrefetchAfter, near...)
	}()
	go func() {
		wg.Wait()
		done(mailOpen{all: time.Since(t0), deadline: deadline, failed: failed, prefetched: hit})
	}()
	return thread, shown, nil
}

type errNoMessages int64

func (e errNoMessages) Error() string { return "the thread has no message to open" }

// withTray is env with the backend's own menu-bar tray on
// (cmd/godwit/perftray.go): its reads are the tray's real ones.
func withTray(env []string) []string {
	return append(slices.Clone(env), "GODWIT_PERF_TRAY=1")
}
