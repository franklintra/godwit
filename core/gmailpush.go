package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/jwt"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
)

// Gmail reports new mail to an IDLE 5 to 30 seconds after it has it, and to
// Google Pub/Sub within a few. With a Pull subscription to the topic an
// account's mailbox is watched on (users.watch, which another program of the
// user keeps up), Godwit syncs on that signal; IDLE and the full rounds stay
// for when it fails. A signal is only a reason to sync: nothing in it is read.
//
// This is a fork feature with no settings: it is on for the accounts that
// gmailPushFile in the data directory names.
const gmailPushFile = "gmail-push.json"

// gmailPushConfig is gmailPushFile. It holds a private key: mode 0600.
type gmailPushConfig struct {
	// Subscriptions maps an account's address to the Pub/Sub subscription
	// ("projects/…/subscriptions/…") that hears of its mailbox.
	Subscriptions map[string]string `json:"subscriptions"`
	// Credentials is the JSON key of a service account that may pull them.
	Credentials struct {
		ClientEmail  string `json:"client_email"`
		PrivateKey   string `json:"private_key"`
		PrivateKeyID string `json:"private_key_id"`
	} `json:"credentials"`
}

// Tests point the URLs at a server of their own and lower the waits.
var (
	pubsubURL      = "https://pubsub.googleapis.com/v1/"
	pubsubTokenURL = "https://oauth2.googleapis.com/token"
	// gmailPushSpacing is the shortest time between two wakes: Gmail also
	// signals each flag and label change, and a burst of them is one sync.
	gmailPushSpacing  = 5 * time.Second
	gmailPushRetryMin = 5 * time.Second
	gmailPushRetryMax = 5 * time.Minute
)

// gmailPushSubscription is the subscription of the account email, "" for none,
// and a client on t that may pull it.
func (s *Service) gmailPushSubscription(ctx context.Context, email string, t *http.Transport) (string, *http.Client, error) {
	raw, err := os.ReadFile(filepath.Join(s.dataDir, gmailPushFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	var c gmailPushConfig
	if json.Unmarshal(raw, &c) != nil { // its error may quote the key
		return "", nil, fmt.Errorf("%s is not valid JSON", gmailPushFile)
	}
	sub := c.Subscriptions[strings.ToLower(email)]
	if sub == "" {
		return "", nil, nil
	}
	if !strings.HasPrefix(sub, "projects/") || strings.ContainsAny(sub, ":?#%") || strings.Contains(sub, "..") {
		return "", nil, fmt.Errorf("%s: a subscription is projects/<project>/subscriptions/<name>", gmailPushFile)
	}
	conf := &jwt.Config{Email: c.Credentials.ClientEmail, PrivateKey: []byte(c.Credentials.PrivateKey), PrivateKeyID: c.Credentials.PrivateKeyID,
		Scopes: []string{"https://www.googleapis.com/auth/pubsub"}, TokenURL: pubsubTokenURL}
	return sub, conf.Client(context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: t, Timeout: 30 * time.Second})), nil
}

// followGmailPush has the worker behind l sync the inbox and the live folders
// at each signal of the account's subscription, until ctx ends.
func (s *Service) followGmailPush(ctx context.Context, id int64, l *liveFolders) {
	acc, err := s.account(ctx, id)
	if err != nil {
		return
	}
	t := conn.HTTPTransport()
	defer t.CloseIdleConnections()
	sub, client, err := s.gmailPushSubscription(ctx, acc.Email, t)
	if err != nil {
		slog.Warn("Gmail push is off", "account", id, "err", err)
		return
	}
	if sub == "" {
		return
	}
	slog.Info("Gmail push is on", "account", id)
	wait := gmailPushRetryMin
	for ctx.Err() == nil {
		signals, err := pullSignals(ctx, client, sub)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Info("Gmail push failed; trying again later", "account", id, "err", err, "wait", wait)
			if !waitOrWake(ctx, wait, nil) {
				return
			}
			wait = min(2*wait, gmailPushRetryMax)
			continue
		}
		wait = gmailPushRetryMin
		if signals == 0 { // the long poll ended with nothing, perhaps on a connection a sleep cut
			t.CloseIdleConnections()
			continue
		}
		refs, err := s.liveFolderRefs(ctx, id)
		if err != nil {
			refs = nil
		}
		l.pushed(append(refs, backend.FolderRef("INBOX")))
		if !waitOrWake(ctx, gmailPushSpacing, nil) {
			return
		}
	}
}

// pullSignals waits for signals of sub, acknowledges them and returns how
// many came: 0 when the server ended the wait first.
func pullSignals(ctx context.Context, client *http.Client, sub string) (int, error) {
	var got struct {
		ReceivedMessages []struct {
			AckID string `json:"ackId"`
		} `json:"receivedMessages"`
	}
	pullCtx, cancel := context.WithTimeout(ctx, 2*time.Minute) // the server ends an idle pull within 90 s
	defer cancel()
	err := pubsubCall(pullCtx, client, sub+":pull", map[string]any{"maxMessages": 100}, &got)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return 0, nil
	}
	if err != nil || len(got.ReceivedMessages) == 0 {
		return 0, err
	}
	var acks []string
	for _, m := range got.ReceivedMessages {
		acks = append(acks, m.AckID)
	}
	ackCtx, cancelAck := context.WithTimeout(ctx, 30*time.Second)
	defer cancelAck()
	if err := pubsubCall(ackCtx, client, sub+":acknowledge", map[string]any{"ackIds": acks}, nil); err != nil {
		slog.Info("Gmail push: signals not acknowledged; they come again", "err", err)
	}
	return len(acks), nil
}

// pubsubCall's errors name no address of the user's: the URL holds only the
// subscription, and the server's text is left out.
func pubsubCall(ctx context.Context, client *http.Client, method string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, pubsubURL+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		var refused *oauth2.RetrieveError
		if errors.As(err, &refused) {
			return errors.New("pubsub: the service account's key was refused")
		}
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("pubsub: HTTP %d", res.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}
