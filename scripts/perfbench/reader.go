//go:build linux

package main

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/uiclient"
)

// This file replays what the interface's reader asks (app/reader.go,
// app/reader_ai.go, app/reader_avatar.go) for the window part: a model of
// the reader, whose page needs WebKit, which Linux does not have. The tray
// is not modelled: the backend runs its own (withTray).

// mailOpen is what one opened mail cost, once every call it made answered.
type mailOpen struct {
	all, deadline time.Duration // selection to the last answer; its ThreadDeadline alone
	failed        []string      // the background calls that failed
}

// openMail asks what the reader asks when a row is selected, in its order
// and with its concurrency: load reads the thread (GetThread, then
// ThreadLabels); once read, expand(newest) starts its plugin cards and tags
// and loadBody (GetMessageLazyImages, then ImagesAllowed), markRead flags
// the unread \Seen (SetFlags), startAI reads the skill menu (ListSkills,
// ListActions) and loadWhy the reply deadline (ThreadDeadline; ViewWhy only
// in a saved view); once the body is read, loadAvatar (ImagesAllowed,
// ListAddressBooks, SenderAvatar) and loadUnsubscribe. It returns when the
// body is read, as the reader switches then; the rest goes on, and done
// gets its times once all answered. Models are off in the fixture: no
// summary, gist or quick replies.
func openMail(ctx context.Context, c *uiclient.Client, tid int64, done func(mailOpen)) (thread, shown time.Duration, err error) {
	t0 := time.Now()
	th, err := c.GetThread(ctx, tid)
	if err != nil {
		return 0, 0, fmt.Errorf("GetThread: %w", err)
	}
	if _, err := c.ThreadLabels(ctx, []int64{tid}); err != nil {
		return 0, 0, fmt.Errorf("ThreadLabels: %w", err)
	}
	thread = time.Since(t0)
	if len(th.Messages) == 0 {
		return 0, 0, fmt.Errorf("thread %d has no messages", tid)
	}
	last := th.Messages[len(th.Messages)-1].ID
	var unread []int64
	for _, m := range th.Messages {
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
	call("PluginCards", func() error { _, err := c.PluginCards(ctx, last); return err })
	call("PluginTags", func() error { _, err := c.PluginTags(ctx, last); return err })
	body := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := c.GetMessageLazyImages(ctx, last, false)
		if err == nil {
			_, err = c.ImagesAllowed(ctx, last)
		}
		body <- err
		if err != nil {
			return
		}
		call("avatar", func() error {
			trusted, err := c.ImagesAllowed(ctx, last)
			if err != nil {
				return err
			}
			if !trusted {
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
			_, err = c.SenderAvatar(ctx, last, false)
			return err
		})
		call("UnsubscribeMethod", func() error { _, err := c.UnsubscribeMethod(ctx, last); return err })
	}()
	if len(unread) > 0 {
		call("SetFlags", func() error { return c.SetFlags(ctx, unread, []string{`\Seen`}, nil) })
	}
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
	err = <-body
	shown = time.Since(t0)
	if err != nil {
		wg.Wait()
		return thread, shown, fmt.Errorf("body of %d: %w", last, err)
	}
	go func() {
		wg.Wait()
		done(mailOpen{all: time.Since(t0), deadline: deadline, failed: failed})
	}()
	return thread, shown, nil
}

// withTray is env with the backend's own menu-bar tray on
// (cmd/godwit/perftray.go): its reads are the tray's real ones.
func withTray(env []string) []string {
	return append(slices.Clone(env), "GODWIT_PERF_TRAY=1")
}
