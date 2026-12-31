// Package simplelogintest is a fake SimpleLogin API for tests: a user with
// mailboxes, aliases and contacts, served over HTTP on loopback.
package simplelogintest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	netmail "net/mail"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/godwit-email/godwit/core/simplelogin"
)

// ReverseDomain is the domain the fake's reverse aliases are at.
const ReverseDomain = "rev.sl.example"

// Server is a fake SimpleLogin instance with one user, whose API key is Key.
// A contact whose address starts with "premium" is refused, as SimpleLogin
// refuses reverse aliases to a free plan.
type Server struct {
	URL string
	Key string

	mu        sync.Mutex
	mailboxes []simplelogin.Mailbox
	aliases   []simplelogin.Alias
	contacts  map[int64][]simplelogin.Contact
	requests  []string
	nextID    int64
}

// Start serves a fake with key and mailboxes (the first the default, each
// verified) and no alias.
func Start(t testing.TB, key string, mailboxes ...string) *Server {
	t.Helper()
	s := &Server{Key: key, contacts: map[int64][]simplelogin.Contact{}, nextID: 100}
	for i, m := range mailboxes {
		s.mailboxes = append(s.mailboxes, simplelogin.Mailbox{ID: int64(i + 1), Email: m, Default: i == 0, Verified: true})
	}
	srv := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

// AddAlias gives the user an alias forwarding to the mailboxes (addresses)
// and returns its id. Its latest activity is a forward from a contact
// whose reverse alias is at ReverseDomain, as SimpleLogin reports one.
func (s *Server) AddAlias(email, name string, mailboxes ...string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	a := simplelogin.Alias{ID: s.nextID, Email: email, Name: name, Enabled: true, Created: 1700000000, Forwards: 1}
	for _, m := range mailboxes {
		for _, mb := range s.mailboxes {
			if mb.Email == m {
				a.Mailboxes = append(a.Mailboxes, simplelogin.AliasMailbox{ID: mb.ID, Email: mb.Email})
			}
		}
	}
	a.LatestActivity = &simplelogin.Activity{Action: "forward", Timestamp: 1700000000}
	a.LatestActivity.Contact.Email = "someone@example.org"
	a.LatestActivity.Contact.ReverseAlias = `"someone at example.org" <someone_at_example_org_x@` + ReverseDomain + `>`
	s.aliases = append(s.aliases, a)
	return a.ID
}

// ReverseAlias is the reverse alias the fake gives contact addr of an alias.
func ReverseAlias(aliasID int64, addr string) string {
	return fmt.Sprintf("%s_%d@%s", strings.NewReplacer("@", "_at_", ".", "_").Replace(strings.ToLower(addr)), aliasID, ReverseDomain)
}

// Requests are the requests served so far, as "METHOD /path?query".
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// Alias is the alias id as the fake holds it.
func (s *Server) Alias(id int64) (simplelogin.Alias, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.aliases {
		if a.ID == id {
			return a, true
		}
	}
	return simplelogin.Alias{}, false
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.Method+" "+r.URL.RequestURI())
	if r.Header.Get("Authentication") != s.Key {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":"Wrong api key"}`)
		return
	}
	reply := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v2/mailboxes":
		reply(200, map[string]any{"mailboxes": s.mailboxes})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v2/aliases":
		page, _ := strconv.Atoi(r.URL.Query().Get("page_id"))
		out := []simplelogin.Alias{}
		for i := page * 20; i < len(s.aliases) && i < (page+1)*20; i++ {
			out = append(out, s.aliases[i])
		}
		reply(200, map[string]any{"aliases": out})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v5/alias/options":
		reply(200, simplelogin.Options{CanCreate: true, PrefixSuggestion: r.URL.Query().Get("hostname"),
			Suffixes: []simplelogin.Suffix{{Suffix: "@own.example", SignedSuffix: "@own.example.SIGNED", Custom: true},
				{Suffix: ".cat@sl.example", SignedSuffix: ".cat@sl.example.SIGNED"}, {Suffix: ".dog@other.example", SignedSuffix: ".dog@other.example.SIGNED"}}})
	case r.Method == http.MethodPost && r.URL.Path == "/api/alias/random/new":
		s.nextID++
		a := simplelogin.Alias{ID: s.nextID, Email: fmt.Sprintf("random%d@sl.example", s.nextID), Enabled: true,
			Note: str(body["note"]), Mailboxes: []simplelogin.AliasMailbox{{ID: s.mailboxes[0].ID, Email: s.mailboxes[0].Email}}}
		s.aliases = append(s.aliases, a)
		reply(201, a)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v3/alias/custom/new":
		suffix := strings.TrimSuffix(str(body["signed_suffix"]), ".SIGNED")
		s.nextID++
		a := simplelogin.Alias{ID: s.nextID, Email: str(body["alias_prefix"]) + suffix, Name: str(body["name"]), Note: str(body["note"]), Enabled: true}
		ids, _ := body["mailbox_ids"].([]any)
		for _, id := range ids {
			for _, mb := range s.mailboxes {
				if float64(mb.ID) == id {
					a.Mailboxes = append(a.Mailboxes, simplelogin.AliasMailbox{ID: mb.ID, Email: mb.Email})
				}
			}
		}
		s.aliases = append(s.aliases, a)
		reply(201, a)
	case len(parts) >= 3 && parts[0] == "api" && parts[1] == "aliases":
		id, _ := strconv.ParseInt(parts[2], 10, 64)
		i := -1
		for j := range s.aliases {
			if s.aliases[j].ID == id {
				i = j
			}
		}
		if i < 0 {
			reply(404, map[string]string{"error": "Alias not found"})
			return
		}
		a := &s.aliases[i]
		switch {
		case len(parts) == 3 && r.Method == http.MethodGet:
			reply(200, a)
		case len(parts) == 3 && r.Method == http.MethodPatch:
			if n, ok := body["name"].(string); ok {
				a.Name = n
			}
			if n, ok := body["note"].(string); ok {
				a.Note = n
			}
			if ids, ok := body["mailbox_ids"].([]any); ok {
				a.Mailboxes = nil
				for _, id := range ids {
					for _, mb := range s.mailboxes {
						if float64(mb.ID) == id {
							a.Mailboxes = append(a.Mailboxes, simplelogin.AliasMailbox{ID: mb.ID, Email: mb.Email})
						}
					}
				}
			}
			reply(200, map[string]bool{"ok": true})
		case len(parts) == 4 && parts[3] == "toggle" && r.Method == http.MethodPost:
			a.Enabled = !a.Enabled
			reply(200, map[string]bool{"enabled": a.Enabled})
		case len(parts) == 4 && parts[3] == "contacts" && r.Method == http.MethodPost:
			c, err := netmail.ParseAddress(str(body["contact"]))
			if err != nil {
				reply(400, map[string]string{"error": "invalid contact email"})
				return
			}
			if strings.HasPrefix(c.Address, "premium") {
				reply(403, map[string]string{"error": "Please upgrade to create a reverse-alias"})
				return
			}
			for _, have := range s.contacts[id] {
				if strings.EqualFold(have.Contact, c.Address) {
					have.Existed = true
					reply(200, have)
					return
				}
			}
			ra := ReverseAlias(id, c.Address)
			got := simplelogin.Contact{ID: int64(len(s.contacts[id]) + 1), Contact: c.Address,
				ReverseAlias: `"` + strings.Replace(c.Address, "@", " at ", 1) + `" <` + ra + `>`, ReverseAliasAddress: ra}
			s.contacts[id] = append(s.contacts[id], got)
			reply(201, got)
		default:
			http.NotFound(w, r)
		}
	default:
		http.NotFound(w, r)
	}
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
