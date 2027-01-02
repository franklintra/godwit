package core

// The user's own server that gives Wit its models and context tools on a
// device that has none of its own, a phone (ADR 0077). A computer keeps it
// only to hand it over (devicetransfer_wit.go). witnet.go talks to it.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/store"
	"github.com/zalando/go-keyring"
)

// WitServer is where Wit's models and context tools answer.
type WitServer struct {
	URL    string // https://…
	Key    string `json:",omitempty"` // write-only: the bearer key, kept in the keychain
	KeySet bool
	// DefaultModel answers the user; SmallModel does the short tasks (a
	// summary, a translation), "" for DefaultModel. Both are of Models, what
	// the server listed when it was last asked.
	DefaultModel, SmallModel string
	Models                   []string
	// Tools is how many context tools it had then.
	Tools int
}

// Why the Wit server did not answer, or was not asked. A run that it failed
// ends with an *ai.Error whose Detail is the code of one of these
// (rpcbind): wit_key, wit_model, wit_busy, wit_unavailable or wit_unreachable.
var (
	ErrWitServer      = errors.New("the Wit server needs an https address and a key")
	ErrWitOff         = errors.New("no Wit server is set")
	ErrWitKey         = errors.New("the Wit server refused the key")
	ErrWitModel       = errors.New("the Wit server does not allow this model")
	ErrWitUnreachable = errors.New("the Wit server cannot be reached")
	ErrWitTimeout     = errors.New("the Wit server took too long")
	ErrWitBusy        = errors.New("the Wit server is busy")
	ErrWitUnavailable = errors.New("the Wit server is not available for now")
	ErrWitAnswer      = errors.New("the Wit server did not answer as one does")
)

const (
	// witServiceName is the name of the model service and of the MCP server a phone
	// makes of it, and witManager who manages them (ADR 0041).
	witServiceName = "wit"
	witManager     = "wit-server"
	maxWitList     = 100 // models it may list
)

// witState is the Service's part of the Wit server.
type witState struct {
	mu   sync.Mutex // one change at a time: the row, the key and what is made of them
	door witDoor
}

// isPhone is whether the engine runs in the app of a phone or tablet: no home
// folder, no other process, and the system stops it as it likes.
func (s *Service) isPhone() bool { return onPhone || s.phone }

// witUser is the keychain entry of the Wit server's key.
func (s *Service) witUser() string { return s.installID + "/wit" }

// witRow is the settings row of the Wit server.
type witRow struct {
	URL, DefaultModel, SmallModel string
	Models                        []string
	Tools                         int
	Info                          map[string]OwnModel `json:",omitempty"` // what the computer says of the models
	// Skills are the versions of the skills that came along, by name: one the
	// user changed here since is theirs.
	Skills map[string]string `json:",omitempty"`
	// Handover is the hash of the transfer it came with, "" for one typed here.
	Handover string `json:",omitempty"`
}

func (r witRow) server() WitServer {
	return WitServer{URL: r.URL, DefaultModel: r.DefaultModel, SmallModel: r.SmallModel, Models: r.Models, Tools: r.Tools}
}

// witStored is the Wit server's row, zero for none.
func (s *Service) witStored(ctx context.Context) (r witRow, err error) {
	rows, err := s.db.Query(ctx, "SELECT value FROM settings WHERE key = 'wit_server'")
	if err != nil || len(rows.Values) == 0 {
		return r, err
	}
	if err := json.Unmarshal([]byte(store.Str(rows.Values[0][0])), &r); err != nil {
		return witRow{}, fmt.Errorf("Wit server settings: %w", err)
	}
	return r, nil
}

// witServer is the Wit server with its key, zero for none. One whose key is
// lost is as none, as the archive's.
func (s *Service) witServer(ctx context.Context) (WitServer, witRow, error) {
	r, err := s.witStored(ctx)
	if err != nil || r.URL == "" {
		return WitServer{}, witRow{}, err
	}
	key, err := keychainGet(s.witUser())
	if errors.Is(err, keyring.ErrNotFound) {
		return WitServer{}, witRow{}, nil
	}
	if err != nil {
		return WitServer{}, witRow{}, err
	}
	s.secrets.Add(key) // the tools' header holds it behind "Bearer ", and one could answer it alone
	w := r.server()
	w.Key, w.KeySet = key, true
	return w, r, nil
}

// GetWitServer is the Wit server this device knows, zero for none.
func (s *Service) GetWitServer(ctx context.Context) (WitServer, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return WitServer{}, err
	}
	defer end()
	w, _, err := s.witServer(ctx)
	w.Key = ""
	return w, err
}

// SetWitServer checks and saves the Wit server; one with no URL forgets it.
// Without a Key it keeps the saved one, for the saved address only. Models
// and Tools are what the server answers, whatever w says. DefaultModel "" is
// the model this device uses by default when the server has it, else its
// first; SmallModel "" likewise, else DefaultModel does the short tasks too.
// The server is asked first, unless only the choice of models changes, and
// nothing is saved when it does not answer or refuses: ErrWitServer (the
// address or the key as typed), ErrWitUnreachable, ErrWitTimeout, ErrWitKey,
// ErrWitBusy, ErrWitUnavailable, ErrWitAnswer (something else answers there)
// or ErrModelNotFound (it has no such model). On a phone Wit uses it from
// then on; models.changed, mcp.changed and settings.changed announce it.
func (s *Service) SetWitServer(ctx context.Context, w WitServer) error {
	err := s.setWitServer(ctx, w)
	if err == nil {
		s.hearAccount() // the user's other devices get it too (ADR 0078)
	}
	return err
}

func (s *Service) setWitServer(ctx context.Context, w WitServer) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	s.wit.mu.Lock()
	defer s.wit.mu.Unlock()
	if strings.TrimSpace(w.URL) == "" && strings.TrimSpace(w.Key) == "" {
		return s.forgetWit(ctx)
	}
	cur, row, err := s.witServer(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(w.Key) == "" {
		if u, err := cleanWitURL(w.URL); err != nil || u != cur.URL {
			return ErrWitServer
		}
		w.Key = cur.Key
	}
	if w.URL, w.Key, err = cleanWitServer(w.URL, w.Key); err != nil {
		return err
	}
	keychainValues.Add(w.Key) // for Redact, before it is sent
	if err := s.auditAPI(ctx, "SetWitServer", 0, w.URL); err != nil {
		return err
	}
	same := w.URL == cur.URL && w.Key == cur.Key
	if same && w.DefaultModel != "" && (w.DefaultModel != cur.DefaultModel || w.SmallModel != cur.SmallModel) {
		w.Models, w.Tools = cur.Models, cur.Tools
	} else if w.Models, w.Tools, err = s.askWit(ctx, w); err != nil {
		return err
	}
	if w.DefaultModel, w.SmallModel, err = s.chooseWitModels(ctx, w); err != nil {
		return err
	}
	if !same {
		row.Info = nil
	}
	row.Handover = ""
	return s.saveWit(ctx, w, row)
}

// takeWitServer is setWitServer for the one of the user's other devices, in an
// exchange. One that does not answer is asked again with a later look, not
// with each exchange: they all wait for it, and so does a mail about to leave.
func (s *Service) takeWitServer(ctx context.Context, v syncOwnServer) error {
	a, now := &s.acct, s.clk().Now().Round(0)
	if v == a.witAsked && now.Sub(a.witAt).Abs() < syncLookEvery {
		return ErrWitUnreachable
	}
	a.witAsked, a.witAt = v, now
	url, key, err := cleanWitServer(v.URL, v.Key)
	if err != nil {
		return err
	}
	ask, cancel := context.WithTimeout(ctx, syncClaimTimeout)
	_, _, err = s.askWit(ask, WitServer{URL: url, Key: key})
	cancel()
	if err == nil {
		err = s.setWitServer(ctx, WitServer{URL: url, Key: key})
	}
	if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		return ErrWitTimeout // not the exchange's own end
	}
	return err
}

// CheckWitServer asks the saved Wit server now, keeps what it lists, and
// returns it: its errors are SetWitServer's, or ErrWitOff. On a phone it also
// connects to its tools again.
func (s *Service) CheckWitServer(ctx context.Context) (WitServer, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return WitServer{}, err
	}
	defer end()
	s.wit.mu.Lock()
	defer s.wit.mu.Unlock()
	w, row, err := s.witServer(ctx)
	if err != nil {
		return WitServer{}, err
	}
	if w.URL == "" {
		return WitServer{}, ErrWitOff
	}
	if err := s.auditAPI(ctx, "CheckWitServer", 0, w.URL); err != nil {
		return WitServer{}, err
	}
	models, tools, err := s.askWit(ctx, w)
	if err != nil {
		return WitServer{}, err
	}
	if !slices.Equal(models, w.Models) || tools != w.Tools {
		w.Models, w.Tools = models, tools
		if !slices.Contains(models, w.DefaultModel) {
			w.DefaultModel = ""
		}
		if !slices.Contains(models, w.SmallModel) {
			w.SmallModel = ""
		}
		if w.DefaultModel, w.SmallModel, err = s.chooseWitModels(ctx, w); err != nil {
			return WitServer{}, err
		}
		if err := s.saveWit(ctx, w, row); err != nil {
			return WitServer{}, err
		}
	}
	if s.isPhone() {
		err = s.reconnectWit(ctx)
	}
	w.Key = ""
	return w, err
}

// cleanWitURL is raw as the Wit server's address, under the archive's rules:
// https, or http to this computer (a test's), with a host and maybe a path.
func cleanWitURL(raw string) (string, error) {
	u, err := cleanArchiveURL(raw)
	if err != nil {
		return "", ErrWitServer
	}
	return u, nil
}

func cleanWitServer(rawURL, rawKey string) (u, key string, err error) {
	a, err := cleanArchiveServer(ArchiveServer{URL: rawURL, Key: rawKey})
	if err != nil {
		return "", "", ErrWitServer
	}
	return a.URL, a.Key, nil
}

// cleanWitModels is the models a server lists, each once, without what is no
// model ID.
func cleanWitModels(in []string) []string {
	out := []string{}
	for _, m := range in {
		if m != "" && len(m) <= 200 && !strings.ContainsFunc(m, unicode.IsControl) && !slices.Contains(out, m) && len(out) < maxWitList {
			out = append(out, m)
		}
	}
	return out
}

// chooseWitModels is w's choice of models, checked against what it lists. An
// empty one is what this device uses now, when w has it: a computer's choice
// goes along to the phone.
func (s *Service) chooseWitModels(ctx context.Context, w WitServer) (def, small string, err error) {
	st, err := s.loadSettings(ctx)
	if err != nil {
		return "", "", err
	}
	pick := func(chosen, ref string) (string, error) {
		if chosen != "" {
			if !slices.Contains(w.Models, chosen) {
				return "", fmt.Errorf("%w: %s", ErrModelNotFound, chosen)
			}
			return chosen, nil
		}
		if _, m, _ := strings.Cut(ref, "/"); slices.Contains(w.Models, m) {
			return m, nil
		}
		return "", nil
	}
	if def, err = pick(w.DefaultModel, st.DefaultModel); err != nil {
		return "", "", err
	}
	if small, err = pick(w.SmallModel, st.SmallModel); err != nil {
		return "", "", err
	}
	return cmp.Or(def, w.Models[0]), small, nil
}

// saveWit stores w, not asking it: a device being set up may be out of its
// reach. keep holds the rest of the row. On a phone Wit then uses it.
// s.wit.mu is held.
func (s *Service) saveWit(ctx context.Context, w WitServer, keep witRow) error {
	had, err := s.witStored(ctx)
	if err != nil {
		return err
	}
	if had.URL == "" && s.isPhone() { // before the row: a stop in between must not leave them on with a model
		if err := s.quietWit(ctx); err != nil {
			return err
		}
	}
	s.secrets.Add(w.Key)
	keep.URL, keep.DefaultModel, keep.SmallModel, keep.Models, keep.Tools = w.URL, w.DefaultModel, w.SmallModel, w.Models, w.Tools
	if err := s.writeSecret(s.witUser(), w.Key, false, func() error { return s.writeWitRow(ctx, keep) }); err != nil {
		return err
	}
	s.loadWit(ctx)
	if !s.isPhone() {
		return nil
	}
	return s.useWit(ctx, w, keep.Info)
}

func (s *Service) writeWitRow(ctx context.Context, r witRow) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.exec(ctx, sqlite.Statement{SQL: `INSERT INTO settings(key, value) VALUES ('wit_server', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, Args: []any{string(b)}})
}

// quietWit turns off what would send mail to a model by itself, as Wit comes
// to a phone: there every AI feature waits for the user's tap. What they turn
// on later stays.
func (s *Service) quietWit(ctx context.Context) error {
	st, err := s.storedSettings(ctx)
	if err != nil {
		return err
	}
	st.SummaryMode, st.QuickReplies, st.AutoLabel, st.SecurityAI, st.RuleAI = SummaryOff, false, false, false, false
	_, err = s.SetSettings(ctx, st)
	return err
}

// useWit makes w the phone's managed model service and MCP server, or brings
// them up to date. The user accepted w, so its tools are granted at once; each
// call still asks for approval as any MCP server's (mcpToolDesc).
func (s *Service) useWit(ctx context.Context, w WitServer, info map[string]OwnModel) error {
	have, err := s.managedServices(ctx)
	if err != nil {
		return err
	}
	own := map[string]OwnModel{}
	for _, m := range w.Models {
		if i, ok := info[m]; ok {
			own[m] = i
		}
	}
	in := ModelServiceInput{Name: witServiceName, Kind: ai.KindResponses, BaseURL: w.URL + "/v1", APIKey: w.Key, KeyAction: KeyReplace, Models: w.Models,
		Provider: ProviderOther, managedBy: witManager, ownModels: own}
	in.managedHash = entryHash([]any{in.BaseURL, w.Key, w.Models, own})
	row, exists := have[witServiceName]
	switch {
	case !exists:
		m, err := s.AddModelService(ctx, in)
		if err != nil {
			return err
		}
		row = managedRow{id: m.ID, by: witManager, slug: m.Slug}
	case row.hash != in.managedHash:
		if _, err := s.updateManagedService(ctx, row.id, in); err != nil {
			return err
		}
	}
	if err := s.setFileModel(ctx, row, w.DefaultModel); err != nil {
		return err
	}
	if err := s.loadExtModels(ctx); err != nil {
		return err
	}
	s.bus.Publish(events.Event{Type: events.ModelsChanged})

	st, err := s.storedSettings(ctx)
	if err != nil {
		return err
	}
	small := ""
	if w.SmallModel != "" {
		small = row.slug + "/" + w.SmallModel
	}
	if st.SmallModel != small {
		st.SmallModel = small
		if _, err := s.SetSettings(ctx, st); err != nil {
			return err
		}
	}
	return s.useWitTools(ctx, w)
}

// useWitTools is useWit's MCP server.
func (s *Service) useWitTools(ctx context.Context, w WitServer) error {
	srv, err := s.witTools(ctx)
	if err != nil {
		return err
	}
	hashes, err := s.mcpHashes(ctx)
	if err != nil {
		return err
	}
	in := MCPServerInput{Name: witServiceName, Transport: "http", URL: w.URL + "/mcp", Headers: map[string]string{"Authorization": "Bearer " + w.Key}, managedBy: witManager}
	hash := entryHash([]string{in.URL, w.Key})
	switch {
	case srv == nil:
		_, err = s.AddMCPServer(ctx, in)
	case hashes[srv.ID] != hash:
		_, err = s.UpdateMCPServer(ctx, srv.ID, in) // the trust in its tools goes, as they may be others
	default:
		return nil
	}
	if err != nil {
		return err
	}
	// Enabled without connecting, which the first question does (mcpTools). The
	// hash comes with it: a start after a stop before this does it again.
	err = s.exec(ctx, sqlite.Statement{SQL: "UPDATE mcp_servers SET granted_version = version, enabled = 1, managed_hash = ? WHERE managed_by = ?", Args: []any{hash, witManager}})
	s.bus.Publish(events.Event{Type: events.MCPChanged})
	return err
}

// witTools is the phone's MCP server made of the Wit server, nil for none.
func (s *Service) witTools(ctx context.Context) (*MCPServer, error) {
	list, err := s.mcpRows(ctx, 0)
	if err != nil {
		return nil, err
	}
	for _, srv := range list {
		if srv.ManagedBy == witManager {
			return &srv, nil
		}
	}
	return nil, nil
}

// reconnectWit lists the phone's tools again.
func (s *Service) reconnectWit(ctx context.Context) error {
	srv, err := s.witTools(ctx)
	if err != nil || srv == nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, witConnectBudget)
	defer cancel()
	return witErr(s.RefreshMCPTools(ctx, srv.ID))
}

// forgetWit forgets the Wit server, and on a phone what was made of it. The
// user's instructions, skills and masking stay: they are theirs, whoever
// answers. s.wit.mu is held.
func (s *Service) forgetWit(ctx context.Context) error {
	if err := s.exec(ctx, sqlite.Statement{SQL: "DELETE FROM settings WHERE key = 'wit_server'"}); err != nil {
		return err
	}
	s.loadWit(ctx)
	return errors.Join(deleteSecret(s.witUser()), s.dropWit(ctx))
}

// dropWit removes the model service and the MCP server made of the Wit server.
func (s *Service) dropWit(ctx context.Context) error {
	have, err := s.managedServices(ctx)
	if err != nil {
		return err
	}
	var errs []error
	if row, ok := have[witServiceName]; ok && row.by == witManager {
		errs = append(errs, s.dropManagedService(ctx, row), s.loadExtModels(ctx))
		s.bus.Publish(events.Event{Type: events.ModelsChanged})
		if st, err := s.storedSettings(ctx); err != nil {
			errs = append(errs, err)
		} else if strings.HasPrefix(st.SmallModel, row.slug+"/") {
			st.SmallModel = ""
			_, err = s.SetSettings(ctx, st)
			errs = append(errs, err)
		}
	}
	srv, err := s.witTools(ctx)
	errs = append(errs, err)
	if srv != nil {
		errs = append(errs, s.removeMCPServer(ctx, srv.ID, witManager))
	}
	return errors.Join(errs...)
}

// witConnectBudget is how long a question waits for the tools to answer
// before it goes on without them.
const witConnectBudget = 15 * time.Second
