package core

// Setting up another device of the user's from this one (ADR 0074). The
// sender shows a QR code and hands its accounts, with their credentials, to
// the one device that proves it read the code and that the user allows on the
// sender; the receiver previews them and adds those the user picks.
//
//   - devicetransfer.go: the calls, and the state of an offer
//   - devicetransfer_wire.go: the code, the connection and its encryption
//   - devicetransfer_payload.go: what is handed over, and how it is applied
//   - devicetransfer_routes.go: DeviceRoute and PushRelay

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/godwit-email/godwit/core/events"
)

// DeviceTransfer is an offer to set up another device of the user (ADR 0074).
type DeviceTransfer struct {
	// URL is what the QR code holds: godwit://setup?v=2&h=…&p=…&k=…
	URL       string
	ExpiresAt time.Time
	// Accounts are the accounts it hands over, in the user's order. One with
	// a Problem is named to the other device, without credentials.
	Accounts []DeviceTransferAccount
	// SyncProblem: this device has a Godwit account (ADR 0078) and the code
	// cannot hand it over: a SyncProblem…. "" when it can, or there is none.
	SyncProblem string
}

// DeviceTransferAccount is one account of a transfer, without its credentials.
type DeviceTransferAccount struct {
	AccountID int64 // the sending device's; 0 on the receiving one
	Email     string
	Name      string
	// Host is the receiving server as the other device will reach it.
	Host string
	// SendHost is the sending server, when it is not on Host too.
	SendHost string
	// Problem says why the other device cannot use it as it is: "" none,
	// DeviceProblemLoopback or DeviceProblemCredentials. ApplyDeviceTransfer
	// does not add an account with one.
	Problem string
	// Exists: the receiving device has this address already, and keeps its own.
	Exists bool
}

// Why an account does not work on another device.
const (
	DeviceProblemLoopback    = "loopback"    // its server is on this computer and it has no DeviceRoute
	DeviceProblemCredentials = "credentials" // its password or token cannot be read
)

// DeviceTransferState is where an offered transfer is.
type DeviceTransferState struct {
	// Phase is "" (none), "waiting", "asking", "sending", "taken", "expired" or "failed".
	Phase   string
	Device  string // the name the device that asks for it, or took it, gives itself; "" for none
	Address string // that device's
	// Check is the number of six digits that the device that asks shows too,
	// while the phase is "asking". Another number, or none there, means that a
	// stranger's device asks: ApproveDeviceTransfer takes the number.
	Check string
	// Confirmed: that device said that it has everything. Without it the
	// device may have it all the same, and the code is over either way.
	Confirmed bool
	Error     string // why it failed: DeviceFailedAttempts, DeviceFailedAudit, DeviceFailedRefused or DeviceFailedGone
	// ReceivingCheck is the Check of the transfer that this device is asking
	// another one for (ReceiveDeviceTransfer), until that one's user answers.
	ReceivingCheck string
}

// Where an offered transfer is (DeviceTransferState.Phase).
const (
	DevicePhaseWaiting = "waiting" // the code can be scanned
	DevicePhaseAsking  = "asking"  // a device scanned it, and the user has to allow it
	DevicePhaseSending = "sending" // the user did
	DevicePhaseTaken   = "taken"   // everything left for a device
	DevicePhaseExpired = "expired" // nobody scanned it in time
	DevicePhaseFailed  = "failed"
)

// Why an offered transfer failed (DeviceTransferState.Error).
const (
	DeviceFailedAttempts = "attempts" // too many devices asked for it with a wrong key, or stopped halfway
	DeviceFailedGone     = "gone"     // the device the user was asked about, or allowed, went away before it had everything
	DeviceFailedRefused  = "refused"  // the user refused the device that asked
	DeviceFailedAudit    = "audit"    // the audit row could not be written, so nothing left
)

// DeviceRoute is how the user's other devices reach an account whose server
// is only reachable from this computer (a bridge on localhost). Its servers
// need TLS or STARTTLS. Password is write-only: "" keeps the stored one while
// PasswordSet is true, and the account's own password is used when there is
// none. PasswordSet says that the keychain has one; saving it false with no
// Password deletes it. The sending server takes the same password.
type DeviceRoute struct {
	AccountID    int64
	Receiving    Server
	Sending      Server
	Username     string // "" is the account's
	SendUsername string // "" is Username, or the account's when neither it nor a password is set
	Password     string `json:",omitempty"`
	PasswordSet  bool
}

// DeviceTransferPreview is a transfer this device received and did not apply yet.
type DeviceTransferPreview struct {
	ID       string
	From     string // the name of the device it comes from
	Accounts []DeviceTransferAccount
	// What else comes along, for the user to read before they accept.
	Signatures, Views, Labels int
	// The other servers this device would use from then on, as host or
	// host:port: its proxy, SimpleLogin's, the push relay and the mail archive.
	// "" is none, or the one it has already. PushReplaces and ArchiveReplaces
	// are the relay and the archive it would forget.
	ProxyHost, SimpleLoginHost, PushHost, PushReplaces string
	ArchiveHost, ArchiveReplaces                       string
	// WitHost is the server that would answer for Wit, its models and its
	// context tools (ADR 0077), and WitReplaces the one it has now. With it come
	// the user's instructions, WitSkills skills of theirs, what masking hides and
	// what Wit may delete. Nothing that runs by itself is turned on.
	WitHost, WitReplaces string
	WitInstructions      bool
	WitSkills            int
	// SyncHost is the server of the Godwit account that this device would
	// join, SyncReplaces that of the one it would leave.
	SyncHost, SyncReplaces string
	// Lowered names the Settings that would protect less than this device's
	// do now: "SecurityWarnings" (off), "RemoteImages" (load for more senders),
	// "Masking" (hides less from the models), "AIDelete" (Wit deletes more, or sooner).
	Lowered []string
}

// DeviceTransferResult is what ApplyDeviceTransfer did, account by account.
type DeviceTransferResult struct {
	Added   []Account
	Skipped []string // addresses this device had already
	Failed  []DeviceTransferFailure
	// SyncJoined: the device is in the Godwit account now. SyncProblem is why
	// not, when the code held one: it tries again for a while by itself.
	SyncJoined  bool
	SyncProblem string
}

// DeviceTransferFailure is an account that was not added.
type DeviceTransferFailure struct {
	Email string
	// Code is a DeviceProblem, DeviceFailureSettings, DeviceFailureKeychain, or "".
	Code  string
	Error string // in English, for a log
}

// Why an account was not added, when it has no DeviceProblem.
const (
	DeviceFailureSettings = "settings" // this device cannot use its servers or its way to sign in
	DeviceFailureKeychain = "keychain" // its credentials could not be saved here
)

// PushRelay is the user's own server that tells the phone about new mail.
type PushRelay struct {
	URL string // https://…
	Key string // the bearer token it takes
}

const (
	deviceTransferTTL   = 3 * time.Minute  // how long an offer waits
	deviceApproveTTL    = 2 * time.Minute  // how long the user has to allow a device
	deviceTransferTries = 5                // wrong keys, and devices that stop halfway, an offer ends after
	deviceTransferKeep  = 10 * time.Minute // how long a received transfer waits for ApplyDeviceTransfer
)

// deviceSetup is the Service's part of setting up another device.
type deviceSetup struct {
	mu       sync.Mutex
	offer    *deviceOffer // the last one, which state is about; it may be over
	state    DeviceTransferState
	check    string // ReceivingCheck
	received *receivedTransfer
	startMu  sync.Mutex // one StartDeviceTransfer or StopDeviceTransfer at a time
	applyMu  sync.Mutex // one ApplyDeviceTransfer at a time
	routeMu  sync.Mutex // a route's, the relay's or the archive's row and keychain entry change together
}

// receivedTransfer is a payload waiting for ApplyDeviceTransfer.
type receivedTransfer struct {
	id      string
	name    string // what this device called itself to the other
	payload devicePayload
	stop    func() bool // the timer that forgets it
}

func (s *Service) publishDeviceTransfer() {
	s.bus.Publish(events.Event{Type: events.DeviceTransferChanged})
}

// StartDeviceTransfer offers this device's configuration, once and for a few
// minutes, to the device that scans URL and that ApproveDeviceTransfer then
// allows. deviceName is what the other device calls this one, "" the
// computer's own name. A second call replaces the first.
// The offer is what the accounts are now: a change (a new DeviceRoute) needs
// another call. ErrDeviceTransferNetwork: no local network to offer it on.
func (s *Service) StartDeviceTransfer(ctx context.Context, deviceName string) (DeviceTransfer, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return DeviceTransfer{}, err
	}
	defer end()
	s.devices.startMu.Lock()
	defer s.devices.startMu.Unlock()
	if err := s.auditAPI(ctx, "StartDeviceTransfer", 0); err != nil {
		return DeviceTransfer{}, err
	}
	p, accounts, err := s.gatherDevicePayload(ctx)
	if err != nil {
		return DeviceTransfer{}, err
	}
	p.From = cmp.Or(cleanDeviceName(deviceName), p.From)
	syncProblem := s.inviteByTransfer(ctx, &p)
	payload, err := json.Marshal(p)
	if err != nil {
		return DeviceTransfer{}, err
	}
	if len(payload) > devicePayloadMax-1024 {
		return DeviceTransfer{}, fmt.Errorf("device transfer of %d bytes: %w", len(payload), ErrTooLarge)
	}
	hosts, err := deviceHosts()
	if err != nil {
		return DeviceTransfer{}, err
	}
	s.stopDeviceOffer()
	lns, on, port, err := listenDevices(hosts)
	if err != nil {
		return DeviceTransfer{}, err
	}
	key := make([]byte, deviceKeySize)
	rand.Read(key)
	keychainValues.Add(base64.RawURLEncoding.EncodeToString(key)) // for Redact, before anything can print it
	out := DeviceTransfer{URL: deviceLink{hosts: on, port: port, key: key}.String(), ExpiresAt: s.clk().Now().Add(deviceTransferTTL), Accounts: accounts, SyncProblem: syncProblem}

	// The offer outlives the call and ends with the Service.
	octx, oend, err := s.begin(context.Background(), 0)
	if err != nil {
		for _, ln := range lns {
			ln.Close()
		}
		return DeviceTransfer{}, err
	}
	o := &deviceOffer{s: s, key: key, payload: payload, lns: lns, conns: map[net.Conn]struct{}{}, serve: make(chan struct{}, 1), ended: make(chan struct{})}
	for _, a := range accounts {
		if a.Problem == "" {
			o.count++
		}
	}
	d := &s.devices
	d.mu.Lock()
	o.arm(deviceTransferTTL)
	d.offer, d.state = o, DeviceTransferState{Phase: DevicePhaseWaiting}
	d.mu.Unlock()
	o.run(octx, oend)
	s.publishDeviceTransfer()
	return out, nil
}

// stopDeviceOffer ends the offer, if any, and returns once nothing of it
// runs. Under startMu.
func (s *Service) stopDeviceOffer() {
	d := &s.devices
	d.mu.Lock()
	o := d.offer
	d.mu.Unlock()
	if o != nil {
		o.hangUp()
		<-o.ended
	}
}

// StopDeviceTransfer takes the offer back. After one that was taken, expired
// or failed it clears the state.
func (s *Service) StopDeviceTransfer(ctx context.Context) error {
	_, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	s.devices.startMu.Lock()
	defer s.devices.startMu.Unlock()
	s.stopDeviceOffer()
	d := &s.devices
	d.mu.Lock()
	changed := d.state != DeviceTransferState{}
	d.state = DeviceTransferState{}
	d.mu.Unlock()
	if changed {
		s.publishDeviceTransfer()
	}
	return nil
}

// DeviceTransferStatus is where the offer is; device_transfer.changed announces a move.
func (s *Service) DeviceTransferStatus(ctx context.Context) (DeviceTransferState, error) {
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	st := s.devices.state
	st.ReceivingCheck = s.devices.check
	return st, nil
}

// ApproveDeviceTransfer hands everything to the device that asks for it, whose
// Check the user read on both. ErrDeviceTransferCode: that device went away,
// which ended the offer.
func (s *Service) ApproveDeviceTransfer(ctx context.Context, check string) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	if err := s.auditAPI(ctx, "ApproveDeviceTransfer", 0); err != nil {
		return err
	}
	d := &s.devices
	d.mu.Lock()
	o := d.offer
	ok := o != nil && !o.over && !o.late() && o.asks != nil && d.state.Phase == DevicePhaseAsking && check == d.state.Check
	if ok {
		o.stop() // the connection has its own limit from here
		o.asks.answer <- true
		o.asks = nil
		d.state.Phase, d.state.Check = DevicePhaseSending, ""
	}
	d.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: no such device asks", ErrDeviceTransferCode)
	}
	s.publishDeviceTransfer()
	return nil
}

// RefuseDeviceTransfer refuses the device that asks, and ends the offer: who
// has its code is not who should. Without one it does nothing.
func (s *Service) RefuseDeviceTransfer(ctx context.Context) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	if err := s.auditAPI(ctx, "RefuseDeviceTransfer", 0); err != nil {
		return err
	}
	d := &s.devices
	d.mu.Lock()
	o := d.offer
	if o == nil || o.over || o.asks == nil {
		d.mu.Unlock()
		return nil
	}
	a := o.asks
	o.asks = nil
	st := DeviceTransferState{Phase: DevicePhaseFailed, Error: DeviceFailedRefused, Device: d.state.Device, Address: d.state.Address}
	d.mu.Unlock()
	if o.end(st, a.c) {
		s.publishDeviceTransfer()
	}
	a.answer <- false // talk tells the device, and hangs up
	return nil
}

// ReceiveDeviceTransfer fetches and decrypts what url offers. Nothing is saved
// until ApplyDeviceTransfer, which has ten minutes. deviceName is what the
// other device calls this one. It returns once the other device's user has
// allowed this one, which may take two minutes; meanwhile
// DeviceTransferStatus has the ReceivingCheck to show, and
// device_transfer.changed announces it. ErrDeviceTransferRefused: they did
// not. It looks for the other device for ten seconds:
// iOS asks the user to allow the local network at the first call, which may
// take longer, so an ErrDeviceTransferUnreachable is worth another call with
// the same url. ErrDeviceTransferCode is a code that is wrong, used or
// expired, ErrDeviceTransferVersion one of another version of Godwit.
func (s *Service) ReceiveDeviceTransfer(ctx context.Context, url, deviceName string) (DeviceTransferPreview, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return DeviceTransferPreview{}, err
	}
	defer end()
	link, err := parseDeviceLink(url)
	if err != nil {
		return DeviceTransferPreview{}, err
	}
	hosts := make([]string, len(link.hosts))
	for i, h := range link.hosts {
		hosts[i] = h.String()
	}
	if err := s.auditAPI(ctx, "ReceiveDeviceTransfer", 0, hosts...); err != nil {
		return DeviceTransferPreview{}, err
	}
	raw, err := takeDevice(ctx, link, cleanDeviceName(deviceName), s.showReceivingCheck)
	if err != nil {
		return DeviceTransferPreview{}, err
	}
	r := &receivedTransfer{id: rand.Text(), name: cleanDeviceName(deviceName)}
	if err := json.Unmarshal(raw, &r.payload); err != nil {
		return DeviceTransferPreview{}, fmt.Errorf("%w: its payload cannot be read", ErrDeviceTransferVersion)
	}
	r.payload.redact()
	lowered, err := s.fitDevicePayload(ctx, &r.payload)
	if err != nil {
		return DeviceTransferPreview{}, err
	}
	out, err := s.previewDevicePayload(ctx, r, lowered)
	if err != nil {
		return DeviceTransferPreview{}, err
	}
	d := &s.devices
	d.mu.Lock()
	if d.received != nil {
		d.received.stop()
	}
	r.stop = s.clk().AfterFunc(deviceTransferKeep, func() { s.forgetReceived(r) })
	d.received = r
	d.mu.Unlock()
	return out, nil
}

// showReceivingCheck sets the number this device shows while the other one's
// user decides, "" once they did.
func (s *Service) showReceivingCheck(check string) {
	d := &s.devices
	d.mu.Lock()
	d.check = check
	d.mu.Unlock()
	s.publishDeviceTransfer()
}

// forgetReceived drops r, if it is still the one waiting.
func (s *Service) forgetReceived(r *receivedTransfer) {
	d := &s.devices
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.received == r {
		r.stop()
		d.received = nil
	}
}

// deviceHostname is what this computer is called, without the local domain
// macOS adds.
func deviceHostname() string {
	h, _ := os.Hostname()
	return cmp.Or(cleanDeviceName(strings.TrimSuffix(h, ".local")), "Godwit")
}
