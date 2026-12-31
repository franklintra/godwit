package core

import (
	"context"
	"errors"
	"time"
)

// DeviceTransfer is an offer to set up another device of the user (ADR 0074).
type DeviceTransfer struct {
	// URL is what the QR code holds: godwit://setup?v=1&h=…&p=…&k=…
	URL       string
	ExpiresAt time.Time
	// Accounts are the accounts it hands over, in the user's order.
	Accounts []DeviceTransferAccount
}

// DeviceTransferAccount is one account of a transfer, without its credentials.
type DeviceTransferAccount struct {
	AccountID int64 // the sending device's; 0 on the receiving one
	Email     string
	Name      string
	// Host is the receiving server as the other device will reach it.
	Host string
	// Problem says why the other device cannot use it as it is: "" none,
	// DeviceProblemLoopback or DeviceProblemCredentials.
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
	// Phase is "" (none), "waiting", "taken", "expired" or "failed".
	Phase  string
	Device string // the name of the device that took it
	Error  string
}

// DeviceRoute is how the user's other devices reach an account whose server
// is only reachable from this computer (a bridge on localhost). Password and
// SendPassword are write-only; PasswordSet says that the keychain has one.
type DeviceRoute struct {
	AccountID    int64
	Receiving    Server
	Sending      Server
	Username     string // "" is the account's
	SendUsername string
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
	SimpleLogin, Push         bool
}

// DeviceTransferResult is what ApplyDeviceTransfer did, account by account.
type DeviceTransferResult struct {
	Added   []Account
	Skipped []string // addresses this device had already
	Failed  []DeviceTransferFailure
}

// DeviceTransferFailure is an account that was not added.
type DeviceTransferFailure struct {
	Email, Error string
}

// PushRelay is the user's own server that tells the phone about new mail.
type PushRelay struct {
	URL string // https://…
	Key string // the bearer token it takes
}

var errTransferTODO = errors.New("not implemented")

// StartDeviceTransfer offers this device's configuration, once and for a few
// minutes, to the device that scans URL. A second call replaces the first.
func (s *Service) StartDeviceTransfer(ctx context.Context) (DeviceTransfer, error) {
	return DeviceTransfer{}, errTransferTODO
}

// StopDeviceTransfer takes the offer back.
func (s *Service) StopDeviceTransfer(ctx context.Context) error { return errTransferTODO }

// DeviceTransferStatus is where the offer is; device_transfer.changed announces a move.
func (s *Service) DeviceTransferStatus(ctx context.Context) (DeviceTransferState, error) {
	return DeviceTransferState{}, errTransferTODO
}

// ReceiveDeviceTransfer fetches and decrypts what url offers. Nothing is saved
// until ApplyDeviceTransfer.
func (s *Service) ReceiveDeviceTransfer(ctx context.Context, url, deviceName string) (DeviceTransferPreview, error) {
	return DeviceTransferPreview{}, errTransferTODO
}

// ApplyDeviceTransfer adds the accounts of emails and the settings of the
// transfer id. One account's failure does not stop the others.
func (s *Service) ApplyDeviceTransfer(ctx context.Context, id string, emails []string) (DeviceTransferResult, error) {
	return DeviceTransferResult{}, errTransferTODO
}

// DeviceRoutes are the routes the user set.
func (s *Service) DeviceRoutes(ctx context.Context) ([]DeviceRoute, error) {
	return nil, errTransferTODO
}

// SetDeviceRoute sets r's account's route; one with no host removes it.
func (s *Service) SetDeviceRoute(ctx context.Context, r DeviceRoute) error { return errTransferTODO }

// PushRelay is the relay this device knows, zero for none.
func (s *Service) PushRelay(ctx context.Context) (PushRelay, error) {
	return PushRelay{}, errTransferTODO
}

// SetPushRelay saves the relay, its key in the keychain; a zero one forgets it.
func (s *Service) SetPushRelay(ctx context.Context, r PushRelay) error { return errTransferTODO }
