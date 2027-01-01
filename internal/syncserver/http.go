package syncserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Limits of one request.
const (
	maxRecord = 8 << 20 // a draft's text, or a signature with its images
	maxBatch  = 24 << 20
	maxWrites = 200
	maxBlob   = 32 << 20 // a file of 25 MB, sealed
	maxWait   = 55 * time.Second
	maxPolls  = 4 // at once, of one device: each holds a connection
	// maxJump is how far a version may go at once: more than one where the
	// server lost some, and never to the last there is.
	maxJump = 1 << 24
	// How many files and batches of one device are in memory at once: the rest
	// wait. A device sends one of each, and a mail about to leave another.
	maxFiles, maxBatches = 3, 2
)

// Rates: how many requests may come at once, and how many a second after. The
// keys to join with cannot be guessed; the limit saves the work of refusing.
const (
	deviceBurst, deviceRate     = 300, 20
	strangerBurst, strangerRate = 30, 1
)

// Server answers the devices. Its zero value is not usable: NewServer.
type Server struct {
	store *Store
	mux   *http.ServeMux

	mu    sync.Mutex
	moved chan struct{} // closed when a record or the devices change
	polls map[string]int
	rates map[string]*bucket
	slots map[string]chan struct{}
}

type bucket struct {
	left float64
	at   time.Time
}

// NewServer serves store. ctx ends its housekeeping.
func NewServer(ctx context.Context, store *Store) *Server {
	s := &Server{store: store, mux: http.NewServeMux(), moved: make(chan struct{}), polls: map[string]int{}, rates: map[string]*bucket{}, slots: map[string]chan struct{}{}}
	s.mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, http.StatusOK, map[string]any{"ok": true, "service": "godwit-sync"})
	})
	s.mux.HandleFunc("POST /v1/join", s.join)
	for pattern, h := range map[string]func(http.ResponseWriter, *http.Request, Device) error{
		"GET /v1/devices": s.devices, "DELETE /v1/devices/{id}": s.remove, "POST /v1/invites": s.invite,
		"GET /v1/changes": s.changes, "POST /v1/records": s.records,
		"GET /v1/blobs/{scope}/{id}": s.getBlob, "PUT /v1/blobs/{scope}/{id}": s.putBlob,
	} {
		s.mux.HandleFunc(pattern, s.known(h))
	}
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			if err := store.sweep(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("sweeping files", "err", err)
			}
			select {
			case <-t.C:
			case <-ctx.Done():
				return
			}
		}
	}()
	return s
}

// ServeHTTP logs what was asked by its pattern alone: no id, name or address.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start, rec := time.Now(), &recorder{ResponseWriter: w, status: http.StatusOK}
	s.mux.ServeHTTP(rec, r)
	slog.Debug("request", "what", r.Pattern, "status", rec.status, "ms", time.Since(start).Milliseconds())
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// fail answers err by its code.
func fail(w http.ResponseWriter, err error) {
	status, code := http.StatusServiceUnavailable, "unavailable"
	var big *http.MaxBytesError
	switch {
	case errors.Is(err, errUnknown):
		status, code = http.StatusUnauthorized, "unauthorized"
	case errors.Is(err, errCode):
		status, code = http.StatusForbidden, "bad_code"
	case errors.Is(err, errKeys):
		status, code = http.StatusConflict, "needs_keys"
	case errors.Is(err, errMissing):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, errFull), diskFull(err):
		status, code = http.StatusInsufficientStorage, "full"
	case errors.Is(err, errBad):
		status, code = http.StatusBadRequest, "bad_request"
	case errors.Is(err, errBusy):
		status, code = http.StatusTooManyRequests, "busy"
		w.Header().Set("Retry-After", "5")
	case errors.As(err, &big):
		status, code = http.StatusRequestEntityTooLarge, "too_large"
	case errors.Is(err, context.Canceled):
	default:
		slog.Error("the database", "err", err)
	}
	answer(w, status, map[string]string{"error": code})
}

var (
	errBad  = errors.New("bad_request")
	errBusy = errors.New("busy")
)

// allow takes one request of who, if it has any left.
func (s *Server) allow(who string, burst, rate float64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	b := s.rates[who]
	if b == nil {
		b = &bucket{left: burst, at: now}
		s.rates[who] = b
	}
	b.left, b.at = min(burst, b.left+now.Sub(b.at).Seconds()*rate), now
	if b.left < 1 {
		return false
	}
	b.left--
	return true
}

// slot waits until fewer than n requests of who are in hand.
func (s *Server) slot(ctx context.Context, who string, n int) (release func(), err error) {
	s.mu.Lock()
	in := s.slots[who]
	if in == nil {
		in = make(chan struct{}, n)
		s.slots[who] = in
	}
	s.mu.Unlock()
	select {
	case in <- struct{}{}:
		return func() { <-in }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func bearer(r *http.Request) string {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") || len(token) < 20 || len(token) > 200 {
		return ""
	}
	return token
}

// known is h for a device whose token is good.
func (s *Server) known(h func(http.ResponseWriter, *http.Request, Device) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		err := errUnknown
		if t := bearer(r); t != "" {
			var d Device
			if d, err = s.store.device(r.Context(), t); err == nil {
				if err = errBusy; s.allow(d.ID, deviceBurst, deviceRate) {
					err = h(w, r, d)
				}
			}
		}
		if errors.Is(err, errUnknown) && !s.allow("", strangerBurst, strangerRate) {
			err = errBusy
		}
		if err != nil {
			fail(w, err)
		}
	}
}

func read(w http.ResponseWriter, r *http.Request, limit int64, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(v); err != nil {
		if big := (*http.MaxBytesError)(nil); errors.As(err, &big) {
			return err
		}
		return fmt.Errorf("%w: %w", errBad, err)
	}
	return nil
}

// move wakes the devices that wait.
func (s *Server) move() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.moved)
	s.moved = make(chan struct{})
}

func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	var in joinRequest
	t := bearer(r)
	err := errBusy
	if s.allow("", strangerBurst, strangerRate) {
		if err = read(w, r, 16<<10, &in); err == nil && (t == "" || in.Code == "" || len(in.Name) > 2000 || len(in.Kind) > 20 || len(in.Keys) > len(Scopes)) {
			err = errBad
		}
	}
	var d Device
	if err == nil {
		d, err = s.store.join(r.Context(), t, in)
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.move()
	answer(w, http.StatusOK, map[string]any{"device": d.ID, "scopes": d.Scopes, "program": d.Program})
}

func (s *Server) devices(w http.ResponseWriter, r *http.Request, d Device) error {
	l, err := s.store.Devices(r.Context())
	if err == nil {
		answer(w, http.StatusOK, map[string]any{"this": d.ID, "devices": l})
	}
	return err
}

// remove lets a device of the user's take out any, and a program only itself.
func (s *Server) remove(w http.ResponseWriter, r *http.Request, d Device) error {
	id := r.PathValue("id")
	if id == "self" {
		id = d.ID
	}
	if id != d.ID && d.Program {
		return errMissing
	}
	out := s.store.Remove
	if id == d.ID {
		out = func(ctx context.Context, id string) error { return s.store.leave(ctx, id) }
	}
	err := out(r.Context(), id)
	if err == nil {
		s.move() // it hears at once that it is out
		w.WriteHeader(http.StatusNoContent)
	}
	return err
}

// invite makes a key for another device, which gets no more than d has.
func (s *Server) invite(w http.ResponseWriter, r *http.Request, d Device) error {
	var in struct {
		Scopes  []string `json:"scopes"`
		Program bool     `json:"program"`
	}
	if err := read(w, r, 4<<10, &in); err != nil {
		return err
	}
	if len(in.Scopes) == 0 || d.Program || slices.ContainsFunc(in.Scopes, func(scope string) bool { return !d.may(scope) }) {
		return errBad
	}
	code, expires, err := s.store.Enrol(r.Context(), slices.Compact(slices.Sorted(slices.Values(in.Scopes))), in.Program)
	if err == nil {
		answer(w, http.StatusOK, map[string]any{"code": code, "expires_at": expires.Unix()})
	}
	return err
}

// changes answers what changed after since. With wait (seconds), it first
// waits until another device changed something; with peek, it only says so.
func (s *Server) changes(w http.ResponseWriter, r *http.Request, d Device) error {
	q := r.URL.Query()
	since, err := strconv.ParseInt(q.Get("since"), 10, 64)
	if err != nil || since < 0 {
		return errBad
	}
	if secs, _ := strconv.Atoi(q.Get("wait")); secs > 0 {
		dev, _ := strconv.ParseInt(q.Get("devices"), 10, 64)
		fresh, err := s.wait(r, d, since, dev, min(time.Duration(secs)*time.Second, maxWait))
		if err != nil {
			return err
		}
		if q.Get("peek") != "" { // it asks for the rest as it can take it
			c, err := s.store.peek(r.Context())
			if c.Fresh = fresh; err == nil {
				answer(w, http.StatusOK, c)
			}
			return err
		}
	}
	c, err := s.store.changes(r.Context(), d, since)
	if err == nil {
		answer(w, http.StatusOK, c)
	}
	return err
}

func (s *Server) wait(r *http.Request, d Device, since, dev int64, limit time.Duration) (bool, error) {
	s.mu.Lock()
	if s.polls[d.ID] >= maxPolls {
		s.mu.Unlock()
		return false, errBusy
	}
	s.polls[d.ID]++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.polls[d.ID]--; s.polls[d.ID] <= 0 {
			delete(s.polls, d.ID)
		}
	}()
	end := time.NewTimer(limit)
	defer end.Stop()
	for {
		s.mu.Lock()
		moved := s.moved
		s.mu.Unlock()
		// The command line may have taken the device out meanwhile.
		if _, err := s.store.device(r.Context(), bearer(r)); err != nil {
			return false, err
		}
		if ok, err := s.store.fresh(r.Context(), d, since, dev); ok || err != nil {
			return ok, err
		}
		select {
		case <-moved:
		case <-end.C:
			return false, nil
		case <-r.Context().Done():
			return false, r.Context().Err()
		}
	}
}

var idRE = regexp.MustCompile(`^[a-z0-9]{16,64}$`)

func (s *Server) records(w http.ResponseWriter, r *http.Request, d Device) error {
	var in struct {
		Writes []Write `json:"writes"`
	}
	release, err := s.slot(r.Context(), "batch "+d.ID, maxBatches)
	if err != nil {
		return err
	}
	defer release()
	if err := read(w, r, maxBatch, &in); err != nil {
		return err
	}
	if len(in.Writes) == 0 || len(in.Writes) > maxWrites {
		return errBad
	}
	for _, x := range in.Writes {
		if !d.may(x.Scope) || !idRE.MatchString(x.ID) || x.Base < 0 || x.Version <= x.Base || x.Version-x.Base > maxJump || len(x.Data) == 0 || len(x.Data) > maxRecord ||
			len(x.Blobs) > 200 || slices.ContainsFunc(x.Blobs, func(b string) bool { return !idRE.MatchString(b) }) {
			return errBad
		}
	}
	out, seq, err := s.store.write(r.Context(), d, in.Writes)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(out, func(x Result) bool { return !x.Conflict && len(x.Missing) == 0 }) {
		s.move()
	}
	answer(w, http.StatusOK, map[string]any{"now": s.store.now().UnixMilli(), "seq": seq, "results": out})
	return nil
}

func blobPath(r *http.Request, d Device) (scope, id string, err error) {
	scope, id = r.PathValue("scope"), r.PathValue("id")
	if !d.may(scope) || !idRE.MatchString(id) {
		return "", "", errMissing
	}
	return scope, id, nil
}

func (s *Server) getBlob(w http.ResponseWriter, r *http.Request, d Device) error {
	scope, id, err := blobPath(r, d)
	if err != nil {
		return err
	}
	release, err := s.slot(r.Context(), "file "+d.ID, maxFiles)
	if err != nil {
		return err
	}
	defer release()
	data, err := s.store.blob(r.Context(), scope, id)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
	return nil
}

func (s *Server) putBlob(w http.ResponseWriter, r *http.Request, d Device) error {
	scope, id, err := blobPath(r, d)
	if err != nil {
		return err
	}
	release, err := s.slot(r.Context(), "file "+d.ID, maxFiles)
	if err != nil {
		return err
	}
	defer release()
	// Of its size from the start: to grow would take three times as much.
	data := bytes.NewBuffer(make([]byte, 0, max(0, min(r.ContentLength, maxBlob))+bytes.MinRead))
	if _, err := data.ReadFrom(http.MaxBytesReader(w, r.Body, maxBlob)); err != nil {
		return err
	}
	if err := s.store.putBlob(r.Context(), d, scope, id, data.Bytes()); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
