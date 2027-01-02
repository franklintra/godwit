// Package archivetest is a made-up godwit-archive on 127.0.0.1 (the contract
// of docs/ios.md): what core's and the interface's tests, and the simulator's
// demo, search instead of the user's own.
package archivetest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
)

// PageSize is how many hits a page holds.
const PageSize = 25

// Mail is an archived mail. Means are words it does not hold and is found by
// all the same, as a search by meaning does.
type Mail struct {
	ID              int64
	MessageID       string // with its angle brackets
	Account         string
	From, FromName  string
	To, Cc, ReplyTo []string
	References      []string
	Subject         string
	Text, HTML      string
	Means           string
	Date            time.Time
	Files           []File
}

// File is an attachment. Says, when not 0, is the size the archive gives in
// place of the true one.
type File struct {
	ID, Name, Type string
	Data           []byte
	Says           int64
}

// Request is a request the server got.
type Request struct {
	Path  string // escaped, as sent
	Query url.Values
	Auth  string
}

// Server is the archive. Its mail never changes once it runs.
type Server struct {
	URL, Key string
	Mails    []Mail

	mu       sync.Mutex
	requests []Request
	words    bool
	answer   http.HandlerFunc
}

// Start runs an archive of mails that takes key.
func Start(t testing.TB, key string, mails ...Mail) *Server {
	t.Helper()
	s := &Server{Key: key, Mails: mails}
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	s.URL = h.URL
	return s
}

// Requests are the requests so far, the oldest first.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// WordsOnly has the archive search by words alone, as when its model is off.
func (s *Server) WordsOnly(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.words = on
}

// Answer has h answer every request from now on, whatever its key; nil gives
// the archive back.
func (s *Server) Answer(h http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer = h
}

func fail(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func answer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, Request{r.URL.EscapedPath(), r.URL.Query(), r.Header.Get("Authorization")})
	custom, words := s.answer, s.words
	s.mu.Unlock()
	if custom != nil {
		custom(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+s.Key {
		fail(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if r.Method != http.MethodGet {
		fail(w, http.StatusBadRequest, "bad_request")
		return
	}
	switch path := r.URL.Path; {
	case path == "/v1/health":
		answer(w, map[string]bool{"ok": true})
	case path == "/v1/search":
		s.search(w, r.URL.Query(), words)
	case strings.HasPrefix(path, "/v1/mail/"):
		id, rest, _ := strings.Cut(strings.TrimPrefix(path, "/v1/mail/"), "/")
		n, _ := strconv.ParseInt(id, 10, 64)
		i := slices.IndexFunc(s.Mails, func(m Mail) bool { return m.ID == n })
		if i < 0 {
			fail(w, http.StatusNotFound, "not_found")
			return
		}
		m := s.Mails[i]
		if rest == "" {
			answer(w, m.json())
			return
		}
		file, ok := strings.CutPrefix(rest, "files/")
		j := slices.IndexFunc(m.Files, func(f File) bool { return f.ID == file })
		if !ok || j < 0 {
			fail(w, http.StatusNotFound, "not_found")
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(m.Files[j].Data)
	default:
		fail(w, http.StatusNotFound, "not_found")
	}
}

func (m Mail) hit() map[string]any {
	snippet := []rune(strings.Join(strings.Fields(m.Text), " "))
	return map[string]any{"id": m.ID, "messageID": m.MessageID, "account": m.Account, "subject": m.Subject, "from": m.From, "fromName": m.FromName,
		"snippet": string(snippet[:min(len(snippet), 160)]), "date": m.Date.Format(time.RFC3339), "attachments": len(m.Files) > 0}
}

func (m Mail) json() map[string]any {
	out := m.hit()
	files := []map[string]any{}
	for _, f := range m.Files {
		size := int64(len(f.Data))
		if f.Says != 0 {
			size = f.Says
		}
		files = append(files, map[string]any{"id": f.ID, "name": f.Name, "type": f.Type, "size": size})
	}
	list := func(l []string) []string { return append([]string{}, l...) }
	out["to"], out["cc"], out["html"], out["text"], out["files"] = list(m.To), list(m.Cc), m.HTML, m.Text, files
	if len(m.ReplyTo) > 0 {
		out["replyTo"] = m.ReplyTo
	}
	if len(m.References) > 0 {
		out["references"] = m.References
	}
	return out
}

func terms(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// score is how well m answers words: 2 when it holds them all, 1 when it is
// only about them, 0 for not at all.
func (m Mail) score(words []string, wordsOnly bool) int {
	all := func(in string) bool {
		have := terms(in)
		return !slices.ContainsFunc(words, func(w string) bool {
			return !slices.ContainsFunc(have, func(h string) bool { return strings.HasPrefix(h, w) })
		})
	}
	own := m.Subject + " " + m.Text + " " + m.HTML + " " + m.FromName + " " + m.From
	switch {
	case all(own):
		return 2
	case !wordsOnly && all(own+" "+m.Means):
		return 1
	}
	return 0
}

func (s *Server) search(w http.ResponseWriter, q url.Values, wordsOnly bool) {
	if id := q.Get("messageID"); id != "" {
		hits := []map[string]any{}
		for _, m := range s.Mails {
			if strings.Trim(m.MessageID, "<>") == id {
				hits = append(hits, m.hit())
			}
		}
		answer(w, map[string]any{"hits": hits, "next": 0, "meaning": false})
		return
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	day := func(k string) (time.Time, bool) {
		if q.Get(k) == "" {
			return time.Time{}, true
		}
		t, err := time.Parse(time.DateOnly, q.Get(k))
		return t, err == nil
	}
	after, ok1 := day("after")
	before, ok2 := day("before")
	if q.Get("q") == "" && q.Get("from") == "" || offset < 0 || !ok1 || !ok2 {
		fail(w, http.StatusBadRequest, "bad_request")
		return
	}
	type found struct {
		m     Mail
		score int
	}
	var all []found
	for _, m := range s.Mails {
		score := m.score(terms(q.Get("q")), wordsOnly)
		if score == 0 || q.Get("from") != "" && !strings.EqualFold(m.From, q.Get("from")) || q.Get("account") != "" && !strings.EqualFold(m.Account, q.Get("account")) ||
			q.Get("attachments") == "1" && len(m.Files) == 0 || m.Date.Before(after) || !before.IsZero() && !m.Date.Before(before) {
			continue
		}
		all = append(all, found{m, score})
	}
	slices.SortStableFunc(all, func(a, b found) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return b.m.Date.Compare(a.m.Date)
	})
	hits, next := []map[string]any{}, 0
	for i := offset; i < len(all) && i < offset+PageSize; i++ {
		hits = append(hits, all[i].m.hit())
	}
	if offset+PageSize < len(all) {
		next = offset + PageSize
	}
	answer(w, map[string]any{"hits": hits, "next": next, "meaning": !wordsOnly && q.Get("q") != ""})
}
