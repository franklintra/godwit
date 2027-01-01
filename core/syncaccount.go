package core

// The Godwit account (docs/adr/0078-godwit-account.md): the user's own server
// keeps drafts, signatures, views, labels and settings the same on all their
// Godwits. It stores ciphertext and never sees a key.
//
//   - syncaccount.go: the calls
//   - syncaccount_wire.go: the key, the seal and the server's calls
//   - syncaccount_round.go: one exchange: look, pull, apply, push
//   - syncaccount_items.go: what travels, and how it is applied
//   - syncaccount_drafts.go: drafts, and which device may send one

import (
	"context"
	"errors"
	"time"
)

// SyncAccount is the Godwit account as this device knows it.
type SyncAccount struct {
	On         bool
	URL        string // the server's address, "" for no account
	DeviceName string // what the user's other devices call this one
	// LastSync is when this device last heard from the server, zero for never.
	LastSync time.Time
	// Problem is why it does not hear from it now: "" or one of SyncProblem….
	// With SyncProblemRevoked, On is false: the device stopped, and keeps all
	// it has.
	Problem string
	Pending int // what changed here and is not on the server yet
	// ToConnect are the mail accounts of the user's other devices that this
	// one cannot open: their passwords never travel. A set-up code of a device
	// that has them brings them.
	ToConnect []SyncMailAccount
}

// Why a device does not hear from its account (SyncAccount.Problem).
const (
	SyncProblemUnreachable = "unreachable" // no connection to the server (Tailscale?)
	SyncProblemRevoked     = "revoked"     // another device removed this one
	SyncProblemServer      = "server"      // it answered as no account server does
	SyncProblemFull        = "full"        // the server has no room left
	SyncProblemDamaged     = "damaged"     // something it holds was not written by the user's devices, or is older than it was
)

// SyncMailAccount is a mail account that another device has and this one does not.
type SyncMailAccount struct {
	Email, Name string
	Provider    string // as Account.Provider
}

// SyncDevice is a device of the Godwit account.
type SyncDevice struct {
	ID   string
	Name string
	// Kind is "mac", "windows", "linux", "iphone", "ipad" or "program".
	Kind     string
	LastSeen time.Time
	This     bool
	// Program names the program whose Godwit it is ("Hermes"), "" for a
	// device of the user's. A program's has the accounts' names, the
	// signatures and the drafts, nothing else.
	Program string
}

// SyncInvite is what another device joins with: once, before ExpiresAt.
type SyncInvite struct {
	URL       string
	Key       string // a secret: whoever has it reads the account
	ExpiresAt time.Time
}

var (
	ErrSyncAccountOff         = errors.New("this device has no Godwit account")
	ErrSyncAccountOn          = errors.New("this device has a Godwit account already")
	ErrSyncAccountAddress     = errors.New("the Godwit account needs an https address")
	ErrSyncAccountKey         = errors.New("the key of the Godwit account is wrong, used or expired")
	ErrSyncAccountKeys        = errors.New("this account has devices: the key must come from one of them")
	ErrSyncAccountRevoked     = errors.New("this device was removed from the Godwit account")
	ErrSyncAccountUnreachable = errors.New("the Godwit account's server cannot be reached")
	ErrSyncAccountServer      = errors.New("no Godwit account server answers there")
	ErrSyncAccountFull        = errors.New("the Godwit account's server has no room left")
	// ErrDraftElsewhere: another device is sending the draft (Draft.SendingFrom),
	// so it is read-only here. TakeDraftBack ends that.
	ErrDraftElsewhere = errors.New("another device is sending this draft")
)

// GetSyncAccount is the Godwit account of this device. syncaccount.changed
// announces a change of it or of its devices.
func (s *Service) GetSyncAccount(ctx context.Context) (SyncAccount, error) {
	return SyncAccount{ToConnect: []SyncMailAccount{}}, nil
}

// JoinSyncAccount puts this device in the account at url. key is the one that
// the server's own command gave, for the first device, or a device's
// (InviteSyncDevice). What both have is matched, so nothing doubles, and a
// computer's own settings are kept over those that a phone began with.
// ErrSyncAccountAddress, ErrSyncAccountKey, ErrSyncAccountKeys,
// ErrSyncAccountUnreachable, ErrSyncAccountServer and ErrSyncAccountOn say why not.
func (s *Service) JoinSyncAccount(ctx context.Context, url, key, deviceName string) (SyncAccount, error) {
	return SyncAccount{}, ErrSyncAccountUnreachable
}

// LeaveSyncAccount takes this device out of the account. It keeps all it has.
func (s *Service) LeaveSyncAccount(ctx context.Context) error { return ErrSyncAccountOff }

// ListSyncDevices are the account's devices, this one first.
func (s *Service) ListSyncDevices(ctx context.Context) ([]SyncDevice, error) {
	return nil, ErrSyncAccountOff
}

// RemoveSyncDevice takes another device out of the account: it stops at once,
// and keeps what it had.
func (s *Service) RemoveSyncDevice(ctx context.Context, id string) error { return ErrSyncAccountOff }

// InviteSyncDevice makes a key for another device to join with, by hand; the
// set-up code (StartDeviceTransfer) carries one by itself. With program, the
// key is for a program's own Godwit, which gets the accounts' names, the
// signatures and the drafts, and no more.
func (s *Service) InviteSyncDevice(ctx context.Context, program bool) (SyncInvite, error) {
	return SyncInvite{}, ErrSyncAccountOff
}

// SyncAccountNow exchanges what changed, now. With nothing new it is one small
// request.
func (s *Service) SyncAccountNow(ctx context.Context) error { return ErrSyncAccountOff }

// ForgetSyncMailAccount takes email out of the account's list, so that no
// device offers to connect it. A device that still has it puts it back.
func (s *Service) ForgetSyncMailAccount(ctx context.Context, email string) error {
	return ErrSyncAccountOff
}

// TakeDraftBack makes a draft that another device is sending
// (Draft.SendingFrom) the user's to edit and send here, and stops that other
// one. When it had begun (Draft.SendingStarted) the mail may have left: ask
// the user first.
func (s *Service) TakeDraftBack(ctx context.Context, draftID int64) error { return ErrSyncAccountOff }

// ProgramDrafts is how many drafts a program wrote.
type ProgramDrafts struct {
	Program string // Draft.Program, "" for a program that gave no name
	Count   int
}

// ProgramDraftCounts counts the drafts that programs wrote (Draft.FromProgram),
// by the program's name, those with the most first. Drafts in the outbox do
// not count.
func (s *Service) ProgramDraftCounts(ctx context.Context) ([]ProgramDrafts, error) { return nil, nil }
