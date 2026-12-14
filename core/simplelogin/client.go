// Package simplelogin is a client of the SimpleLogin API (simplelogin.io and
// self-hosted instances), for the endpoints Godwit uses: the user's
// mailboxes and aliases, creating and toggling aliases, and the contacts
// whose reverse aliases mail from an alias is sent to.
//
// The API is documented at
// https://github.com/simple-login/app/blob/master/docs/api.md. Every request
// carries the user's API key in the Authentication header.
package simplelogin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// DefaultBaseURL is SimpleLogin's own service.
const DefaultBaseURL = "https://app.simplelogin.io"

// maxResponse caps a response body: the largest, a page of 20 aliases, is a
// few kilobytes.
const maxResponse = 4 << 20

// maxPages caps the pages of aliases one listing reads (20 aliases each).
const maxPages = 500

// ErrUnauthorized is the API's 401: the key is wrong, revoked or missing.
var ErrUnauthorized = errors.New("simplelogin: the API key was refused")

// Error is a refusal the API explained, such as an alias quota reached or a
// reverse alias that needs a premium plan: the API documents Message as fit
// to show the user as it is.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("simplelogin: HTTP %d", e.Status)
	}
	return fmt.Sprintf("simplelogin: %s (HTTP %d)", e.Message, e.Status)
}

// Client calls one SimpleLogin instance as one user.
type Client struct {
	BaseURL string       // scheme and host, with no trailing slash: DefaultBaseURL or a self-hosted one
	Key     string       // the user's API key
	HTTP    *http.Client // nil: http.DefaultClient; redirects are refused either way
}

// Mailbox is a mailbox of the user's: a real address aliases forward to.
type Mailbox struct {
	ID       int64  `json:"id"`
	Email    string `json:"email"`
	Default  bool   `json:"default"`
	Verified bool   `json:"verified"`
	Aliases  int    `json:"nb_alias"`
}

// AliasMailbox is one of the mailboxes an alias forwards to.
type AliasMailbox struct {
	ID    int64  `json:"id"`
	Email string `json:"email"`
}

// Activity is an alias's latest forward, reply, block or bounce.
type Activity struct {
	Action    string `json:"action"`
	Timestamp int64  `json:"timestamp"`
	Contact   struct {
		Email        string `json:"email"`
		Name         string `json:"name"`
		ReverseAlias string `json:"reverse_alias"`
	} `json:"contact"`
}

// Alias is one of the user's aliases.
type Alias struct {
	ID             int64          `json:"id"`
	Email          string         `json:"email"`
	Name           string         `json:"name"`
	Note           string         `json:"note"`
	Enabled        bool           `json:"enabled"`
	Pinned         bool           `json:"pinned"`
	Created        int64          `json:"creation_timestamp"`
	Forwards       int            `json:"nb_forward"`
	Replies        int            `json:"nb_reply"`
	Blocks         int            `json:"nb_block"`
	Mailboxes      []AliasMailbox `json:"mailboxes"`
	LatestActivity *Activity      `json:"latest_activity"`
}

// Contact is a correspondent of an alias. Mail from the alias to Contact is
// sent to ReverseAliasAddress from one of the alias's mailboxes; SimpleLogin
// rewrites its From to the alias.
type Contact struct {
	ID                  int64  `json:"id"`
	Contact             string `json:"contact"`
	ReverseAlias        string `json:"reverse_alias"`         // a header address: a display name and ReverseAliasAddress
	ReverseAliasAddress string `json:"reverse_alias_address"` // the bare address
	Existed             bool   `json:"existed"`
}

// Suffix is a suffix a custom alias can end with; SignedSuffix is what a
// creation names, so the server knows it offered it.
type Suffix struct {
	Suffix       string `json:"suffix"`
	SignedSuffix string `json:"signed_suffix"`
	Custom       bool   `json:"is_custom"`
	Premium      bool   `json:"is_premium"`
}

// Options is what a new alias can be: whether the user may create one, the
// suffixes a custom one can end with, and a prefix suggested for hostname.
type Options struct {
	CanCreate        bool     `json:"can_create"`
	PrefixSuggestion string   `json:"prefix_suggestion"`
	Suffixes         []Suffix `json:"suffixes"`
}

// CustomAlias is a custom alias to create: Prefix followed by the suffix
// SignedSuffix names, forwarding to MailboxIDs (at least one).
type CustomAlias struct {
	Prefix       string  `json:"alias_prefix"`
	SignedSuffix string  `json:"signed_suffix"`
	MailboxIDs   []int64 `json:"mailbox_ids"`
	Note         string  `json:"note,omitempty"`
	Name         string  `json:"name,omitempty"`
}

// AliasPatch changes the alias's fields that are not nil.
type AliasPatch struct {
	Name       *string `json:"name,omitempty"`
	Note       *string `json:"note,omitempty"`
	MailboxIDs []int64 `json:"mailbox_ids,omitempty"`
}

func (c *Client) client() *http.Client {
	h := http.DefaultClient
	if c.HTTP != nil {
		h = c.HTTP
	}
	// The key travels in Authentication, a header Go's redirects carry to any
	// host: no redirect is followed.
	cp := *h
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cp
}

// do sends one request and decodes a 2xx response's JSON into out (nil:
// ignored). A 3xx is an error: the key never follows a redirect.
func (c *Client) do(ctx context.Context, method, path string, q url.Values, body, out any) error {
	u := strings.TrimRight(c.BaseURL, "/") + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authentication", c.Key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.client().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(raw) > maxResponse {
		return fmt.Errorf("simplelogin: %s %s: response over %d bytes", method, path, maxResponse)
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return ErrUnauthorized
	case res.StatusCode < 200 || res.StatusCode > 299:
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return &Error{Status: res.StatusCode, Message: strings.TrimSpace(e.Error)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("simplelogin: %s %s: %w", method, path, err)
	}
	return nil
}

func hostQuery(hostname string) url.Values {
	if hostname == "" {
		return nil
	}
	return url.Values{"hostname": {hostname}}
}

// Mailboxes lists the user's mailboxes, unverified ones included.
func (c *Client) Mailboxes(ctx context.Context) ([]Mailbox, error) {
	var out struct {
		Mailboxes []Mailbox `json:"mailboxes"`
	}
	err := c.do(ctx, http.MethodGet, "/api/v2/mailboxes", nil, nil, &out)
	return out.Mailboxes, err
}

// Aliases lists every alias of the user, reading page after page until one
// comes back empty.
func (c *Client) Aliases(ctx context.Context) ([]Alias, error) {
	var all []Alias
	for page := 0; page < maxPages; page++ {
		var out struct {
			Aliases []Alias `json:"aliases"`
		}
		if err := c.do(ctx, http.MethodGet, "/api/v2/aliases", url.Values{"page_id": {strconv.Itoa(page)}}, nil, &out); err != nil {
			return nil, err
		}
		if len(out.Aliases) == 0 {
			return all, nil
		}
		all = append(all, out.Aliases...)
	}
	return nil, fmt.Errorf("simplelogin: more than %d pages of aliases", maxPages)
}

// Alias reads one alias.
func (c *Client) Alias(ctx context.Context, id int64) (Alias, error) {
	var out Alias
	err := c.do(ctx, http.MethodGet, "/api/aliases/"+strconv.FormatInt(id, 10), nil, nil, &out)
	return out, err
}

// Options is what a new alias for hostname ("" for none) can be.
func (c *Client) Options(ctx context.Context, hostname string) (Options, error) {
	var out Options
	err := c.do(ctx, http.MethodGet, "/api/v5/alias/options", hostQuery(hostname), nil, &out)
	return out, err
}

// CreateCustom creates a custom alias, used on hostname ("" for none).
func (c *Client) CreateCustom(ctx context.Context, a CustomAlias, hostname string) (Alias, error) {
	var out Alias
	err := c.do(ctx, http.MethodPost, "/api/v3/alias/custom/new", hostQuery(hostname), a, &out)
	return out, err
}

// CreateRandom creates a random alias forwarding to the default mailbox.
// mode is "word", "uuid" or "" for the user's setting.
func (c *Client) CreateRandom(ctx context.Context, note, mode, hostname string) (Alias, error) {
	q := hostQuery(hostname)
	if mode != "" {
		if q == nil {
			q = url.Values{}
		}
		q.Set("mode", mode)
	}
	body := map[string]string{}
	if note != "" {
		body["note"] = note
	}
	var out Alias
	err := c.do(ctx, http.MethodPost, "/api/alias/random/new", q, body, &out)
	return out, err
}

// Update changes the alias's fields p sets.
func (c *Client) Update(ctx context.Context, id int64, p AliasPatch) error {
	return c.do(ctx, http.MethodPatch, "/api/aliases/"+strconv.FormatInt(id, 10), nil, p, nil)
}

// Toggle switches the alias on or off and returns whether it is now on.
func (c *Client) Toggle(ctx context.Context, id int64) (bool, error) {
	var out struct {
		Enabled bool `json:"enabled"`
	}
	err := c.do(ctx, http.MethodPost, "/api/aliases/"+strconv.FormatInt(id, 10)+"/toggle", nil, nil, &out)
	return out.Enabled, err
}

// CreateContact adds contact ("Name <address>" or a bare address) to the
// alias, or returns the existing one (Existed).
func (c *Client) CreateContact(ctx context.Context, aliasID int64, contact string) (Contact, error) {
	var out Contact
	err := c.do(ctx, http.MethodPost, "/api/aliases/"+strconv.FormatInt(aliasID, 10)+"/contacts", nil,
		map[string]string{"contact": contact}, &out)
	return out, err
}
