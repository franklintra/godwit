package main

import (
	"time"

	"github.com/godwit-email/godwit/core/events"
)

// trayDirty is what the tray must read again, from the events since its
// last read: only mail and its own settings change what it shows.
type trayDirty struct {
	settings bool
	codes    bool           // new mail, or a shown code ages out
	all      bool           // every account's inbox count
	accounts map[int64]bool // these accounts' inbox counts
}

func (d *trayDirty) add(o trayDirty) {
	d.settings = d.settings || o.settings
	d.codes = d.codes || o.codes
	d.all = d.all || o.all
	for id := range o.accounts {
		if d.accounts == nil {
			d.accounts = map[int64]bool{}
		}
		d.accounts[id] = true
	}
}

func (d trayDirty) empty() bool { return !d.settings && !d.codes && !d.all && len(d.accounts) == 0 }

// trayEventDirty is what event ev makes the tray read again; zero for an
// event that changes nothing it shows.
//
// The tray shows the inbox unread count. It depends on the messages'
// flags, their folders, the deletes waiting and the server copies of
// drafts (folderUnread in core), and every writer of those names its
// account in its messages.changed. A messages.changed that names no
// account comes from writes the count does not read: the security scan
// and the user's classification (security status), reply deadlines and a
// saved view's marks (thread ids only). It reads nothing. The bus may
// drop an event: trayFullEvery bounds how long a count can stay stale.
func trayEventDirty(ev events.Event) trayDirty {
	mail := func(codes bool) trayDirty {
		if ev.AccountID == 0 {
			return trayDirty{all: true, codes: codes}
		}
		return trayDirty{accounts: map[int64]bool{ev.AccountID: true}, codes: codes}
	}
	switch ev.Type {
	case events.MessageReceived:
		return mail(true)
	case events.MessagesChanged:
		if ev.AccountID == 0 {
			return trayDirty{}
		}
		return mail(false)
	case events.SyncFinished: // a sync's end: a new account's folders and roles
		return mail(false)
	case events.SettingsChanged: // also folder roles and accounts: read everything again
		return trayDirty{settings: true, all: true}
	case events.PluginsChanged: // the sign-in codes plugin switched
		return trayDirty{codes: true}
	}
	return trayDirty{}
}

// trayLoadEvery is the shortest time between the starts of two of the
// tray's reads: a sync's burst of events makes one read per interval, not
// one per event.
const trayLoadEvery = 2 * time.Second

// trayFullEvery is how often at most a read of the tray reads every
// account's inbox count, whatever the events named: an event the bus
// dropped leaves a count stale for no longer than this, once mail events
// come again.
const trayFullEvery = time.Minute
