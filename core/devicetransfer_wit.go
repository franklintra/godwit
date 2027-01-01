package core

// What a device transfer hands over for Wit, so that it is on a phone what it
// is on the computer (ADR 0077): the user's Wit server, their instructions,
// what masking hides, the sender profiles, their skills and the trust in the
// tools. What sends mail to a model by itself is never part of it.

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/ai/mask"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/skills"
	"github.com/godwit-email/godwit/core/store"
)

// deviceWit is the Wit part of a payload.
type deviceWit struct {
	URL          string                     `json:"url"`
	Key          string                     `json:"key"`
	DefaultModel string                     `json:"default_model"`
	SmallModel   string                     `json:"small_model,omitempty"`
	Models       []string                   `json:"models"`
	Tools        int                        `json:"tools,omitempty"`
	Info         map[string]OwnModel        `json:"info,omitempty"` // the models' names and context windows, as this computer knows them
	Instructions string                     `json:"instructions,omitempty"`
	Profiles     map[string]string          `json:"profiles,omitempty"` // by address, what the user told Wit of themselves as that sender
	Settings     map[string]json.RawMessage `json:"settings,omitempty"` // of deviceWitSettingNames
	SkillsOff    []string                   `json:"skills_off,omitempty"`
	Skills       []deviceSkill              `json:"skills,omitempty"`
	Trust        []deviceTrust              `json:"trust,omitempty"`

	hash string // of all of it as it came, to know the same one again
}

// deviceSkill is a skill of the user's, its prompts only (ADR 0009).
type deviceSkill struct {
	Name  string            `json:"name"`
	Files map[string][]byte `json:"files"`
}

// deviceTrust is a tool the user trusts, as it was defined then: the phone
// trusts the same definition and no other (ADR 0004).
type deviceTrust struct {
	Tool string `json:"tool"`
	Hash string `json:"hash"`
}

const (
	deviceSkillsMax    = 100
	deviceSkillMax     = 1 << 20 // bytes of one skill; a larger one stays behind
	deviceSkillsAllMax = 8 << 20 // and of them all
	deviceTrustMax     = 500
	witInstructionsRow = "wit.instructions" // settings row: the instructions of a device without an external folder
)

// deviceWitSettingNames are the settings Wit follows. Left out on purpose:
// Masking itself, which no code turns off, and every AI feature that runs by
// itself (SummaryMode, QuickReplies, AutoLabel, SecurityAI, RuleAI). The
// languages are deviceSettingNames' too, as a device in use takes only these;
// TranslateMode stays what the user chose there.
var deviceWitSettingNames = []string{"ReplyLanguage", "NoTranslate", "TranslateTo", "AIDelete", "HoldDays",
	"MaskCategories", "MaskWords", "MaskWordsCase", "MaskWordsWhole", "MaskRules", "MaskAllow"}

// gatherWit is what this device hands over for Wit with accounts, nil without
// a server that another device reaches: Wit could not run there.
func (s *Service) gatherWit(ctx context.Context, st Settings, accounts []deviceAccount) (*deviceWit, error) {
	w, _, err := s.witServer(ctx)
	if err != nil || !w.KeySet {
		return nil, err
	}
	if u, err := url.Parse(w.URL); err != nil || deviceLoopback(u.Hostname()) {
		return nil, nil
	}
	out := &deviceWit{URL: w.URL, Key: w.Key, DefaultModel: w.DefaultModel, SmallModel: w.SmallModel, Models: w.Models, Tools: w.Tools,
		Profiles: map[string]string{}, Settings: map[string]json.RawMessage{}}
	for _, a := range accounts {
		if a.Account.AIInstructions != "" {
			out.Profiles[emailKey(a.Account.Email)] = a.Account.AIInstructions
		}
	}
	if out.Info, err = s.witModelInfo(ctx, w.Models); err != nil {
		return nil, err
	}
	if out.Instructions, err = s.witInstructions(ctx); err != nil {
		return nil, err
	}
	all, err := settingsMap(st)
	if err != nil {
		return nil, err
	}
	for _, n := range deviceWitSettingNames {
		if v, ok := all[n]; ok { // an omitempty one has its default
			out.Settings[n] = portableSetting(n, v)
		}
	}
	if out.SkillsOff, err = s.disabledSkills(ctx); err != nil {
		return nil, err
	}
	if out.Skills, err = s.gatherSkills(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx, `SELECT DISTINCT t.tool, t.definition_hash FROM mcp_tool_trust t JOIN mcp_servers m ON m.id = t.server_id
		WHERE m.enabled = 1 AND m.granted_version = m.version ORDER BY t.tool LIMIT ?`, deviceTrustMax)
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Values {
		out.Trust = append(out.Trust, deviceTrust{store.Str(r[0]), store.Str(r[1])})
	}
	return out, nil
}

// witModelInfo is what this device knows of models, by whatever service it
// reaches them through: the server lists their IDs alone.
func (s *Service) witModelInfo(ctx context.Context, models []string) (map[string]OwnModel, error) {
	list, err := s.ListModelServices(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]OwnModel{}
	for _, svc := range list {
		for _, m := range models {
			if !slices.Contains(svc.Models, m) {
				continue
			}
			i := svc.ownModels[m]
			if c, ok := s.catalogModel(svc.BaseURL, m); ok {
				if i.Name == "" {
					i.Name = c.Name
				}
				if i.Context == 0 {
					i.Context = c.Context
				}
			}
			if _, had := out[m]; !had && i != (OwnModel{}) {
				out[m] = i
			}
		}
	}
	return out, nil
}

// gatherSkills are the user's skills and those of an agent gateway. One that
// is too large, or that cannot be read whole, stays behind.
func (s *Service) gatherSkills() ([]deviceSkill, error) {
	ok, _, err := s.loadSkills()
	if err != nil {
		return nil, err
	}
	var out []deviceSkill
	total := 0
	for _, name := range slices.Sorted(maps.Keys(ok)) {
		sk := ok[name]
		if sk.Builtin {
			continue
		}
		files, err := sk.Prompts()
		size := 0
		for _, b := range files {
			size += len(b)
		}
		if err != nil || size > deviceSkillMax || total+size > deviceSkillsAllMax || len(out) == deviceSkillsMax {
			slog.Warn("device transfer: skill left behind", "skill", name, "bytes", size, "err", err)
			continue
		}
		total += size
		out = append(out, deviceSkill{Name: name, Files: files})
	}
	return out, nil
}

// fitWit checks w and leaves in it only what this device takes over, as
// fitDevicePayload does. nil: this device has all of it already.
func (s *Service) fitWit(ctx context.Context, w *deviceWit) (*deviceWit, []string, error) {
	hash := entryHash(w)
	var err error
	if w.URL, w.Key, err = cleanWitServer(w.URL, w.Key); err != nil {
		return nil, nil, err
	}
	if w.Models = cleanWitModels(w.Models); !slices.Contains(w.Models, w.DefaultModel) || w.SmallModel != "" && !slices.Contains(w.Models, w.SmallModel) {
		return nil, nil, fmt.Errorf("%w: %s", ErrModelNotFound, w.DefaultModel)
	}
	w.Tools = max(w.Tools, 0)
	maps.DeleteFunc(w.Info, func(m string, i OwnModel) bool {
		return !slices.Contains(w.Models, m) || len(i.Name) > 200 || i.Context < 0 || i.Context > 100_000_000
	})
	if !s.isPhone() { // it keeps the server to hand it over, and has a Wit of its own
		w.Instructions, w.Profiles, w.Settings, w.SkillsOff, w.Skills, w.Trust = "", nil, nil, nil, nil, nil
	}
	cur, row, err := s.witServer(ctx)
	if err != nil {
		return nil, nil, err
	}
	if cur.KeySet && row.Handover == hash {
		return nil, nil, nil
	}
	w.Instructions = cutInstructions(w.Instructions)
	st, err := s.storedSettings(ctx)
	if err != nil {
		return nil, nil, err
	}
	next, err := w.settings(st)
	if err != nil {
		return nil, nil, err
	}
	if err := next.validate(next.MaskRules); err != nil {
		return nil, nil, err
	}
	var lowered []string
	if masksLess(st, next) {
		lowered = append(lowered, "Masking")
	}
	if aiDeleteRank(next.AIDelete) > aiDeleteRank(st.AIDelete) || aiDeleteRank(next.AIDelete) > 0 && holdDays(next) < holdDays(st) {
		lowered = append(lowered, "AIDelete")
	}
	w.SkillsOff = slices.DeleteFunc(w.SkillsOff, func(n string) bool { return !skills.ValidName(n) })
	w.Skills = slices.DeleteFunc(w.Skills, func(sk deviceSkill) bool {
		err := sk.check()
		if err != nil {
			slog.Warn("device transfer: skill not added", "err", err)
		}
		return err != nil
	})
	w.Skills, w.Trust = w.Skills[:min(len(w.Skills), deviceSkillsMax)], w.Trust[:min(len(w.Trust), deviceTrustMax)]
	w.hash = hash
	return w, lowered, nil
}

// settings is st with w's. Masking stays on, and a rule under a built-in
// kind, which an older Godwit took, masks under a kind of its own.
func (w *deviceWit) settings(st Settings) (Settings, error) {
	next, err := mergeSettings(st, w.Settings, deviceWitSettingNames)
	if err != nil {
		return st, err
	}
	next.Masking = true
	next.MaskRules = slices.Clone(next.MaskRules)
	for i, r := range next.MaskRules {
		if mask.Category(r.Kind) != "" || r.Kind == mask.TermKind {
			next.MaskRules[i].Kind = "OWN_" + r.Kind
		}
	}
	return next, nil
}

// masksLess is whether next hides less from a model than st does.
func masksLess(st, next Settings) bool {
	rank := func(c MaskCategory) int {
		switch {
		case !c.On:
			return 0
		case c.Action == MaskWarn:
			return 1
		case c.Action == MaskBlock:
			return 3
		}
		return 2
	}
	was := map[string]int{}
	for n, c := range st.MaskCategories.All() {
		was[n] = rank(*c)
	}
	for n, c := range next.MaskCategories.All() {
		if rank(*c) < was[n] {
			return true
		}
	}
	missing := func(all []string) func(string) bool {
		return func(v string) bool { return !slices.Contains(all, v) }
	}
	return slices.ContainsFunc(next.MaskAllow, missing(st.MaskAllow)) || slices.ContainsFunc(st.MaskWords, missing(next.MaskWords)) ||
		len(st.MaskWords) > 0 && (next.MaskWordsCase && !st.MaskWordsCase || next.MaskWordsWhole && !st.MaskWordsWhole) ||
		slices.ContainsFunc(st.MaskRules, func(r mask.Rule) bool { return !slices.Contains(next.MaskRules, r) })
}

// check is what is wrong with sk, which comes from outside: a file it may not
// have, or a SKILL.md that does not load.
func (sk deviceSkill) check() error {
	size := 0
	for p, b := range sk.Files {
		if !skills.PromptPath(p) {
			return fmt.Errorf("skill %q has a file it may not have", sk.Name)
		}
		size += len(b)
	}
	if size > deviceSkillMax {
		return fmt.Errorf("skill %q: %w", sk.Name, ErrTooLarge)
	}
	_, err := skills.ParseContent(sk.Name, sk.Files["SKILL.md"])
	return err
}

// adoptWit makes w this device's: the server, and on a phone what Wit
// follows. The skills and the profiles come after the accounts (witParts).
func (s *Service) adoptWit(ctx context.Context, w deviceWit) error {
	s.wit.mu.Lock()
	defer s.wit.mu.Unlock()
	if s.isPhone() {
		st, err := s.storedSettings(ctx)
		if err != nil {
			return err
		}
		next, err := w.settings(st)
		if err != nil {
			return err
		}
		if _, err := s.SetSettings(ctx, next); err != nil {
			return err
		}
		if err := s.setWitInstructions(ctx, w.Instructions); err != nil {
			return err
		}
	}
	row, err := s.witStored(ctx)
	if err != nil {
		return err
	}
	done := w.hash
	if s.isPhone() { // not before the rest is here (witParts), or the same code could not bring it
		done = ""
	}
	if err := s.saveWit(ctx, WitServer{URL: w.URL, Key: w.Key, DefaultModel: w.DefaultModel, SmallModel: w.SmallModel, Models: w.Models, Tools: w.Tools},
		witRow{Info: w.Info, Skills: row.Skills, Handover: done}); err != nil || !s.isPhone() {
		return err
	}
	srv, err := s.witTools(ctx)
	if err != nil || srv == nil {
		return err
	}
	stmts := []sqlite.Statement{{SQL: "DELETE FROM mcp_tool_trust WHERE server_id = ?", Args: []any{srv.ID}}}
	for _, t := range w.Trust {
		stmts = append(stmts, sqlite.Statement{SQL: "INSERT OR REPLACE INTO mcp_tool_trust(server_id, tool, definition_hash) VALUES (?, ?, ?)", Args: []any{srv.ID, t.Tool, t.Hash}})
	}
	if _, err := s.db.Transaction(ctx, stmts); err != nil {
		return err
	}
	s.disconnectMCP(srv.ID, "") // the next question reads the trust with the tools
	return nil
}

// restoreWit brings what Wit uses back to the row and the key, which a failed
// transfer put back.
func (s *Service) restoreWit(ctx context.Context) error {
	s.wit.mu.Lock()
	defer s.wit.mu.Unlock()
	s.loadWit(ctx)
	if !s.isPhone() {
		return nil
	}
	w, row, err := s.witServer(ctx)
	switch {
	case err != nil:
		return err
	case w.URL == "":
		return s.dropWit(ctx)
	}
	return s.useWit(ctx, w, row.Info)
}

// witParts adds the user's skills, and their profile to the accounts that
// were here already: the added ones came with theirs. A skill that the user
// changed or made here stays as it is.
func (m *deviceMap) witParts(ctx context.Context, p devicePayload, added []int64) error {
	s := m.s
	if p.Wit == nil || !s.isPhone() {
		return nil
	}
	for _, a := range p.Accounts {
		if id, text := m.accounts[a.ID], p.Wit.Profiles[emailKey(a.Account.Email)]; id != 0 && text != "" && !slices.Contains(added, id) {
			if _, err := s.db.Execute(ctx, "UPDATE accounts SET ai_instructions = ? WHERE id = ?", text, id); err != nil {
				return err
			}
		}
	}
	s.wit.mu.Lock()
	defer s.wit.mu.Unlock()
	s.skillsMu.Lock()
	defer s.skillsMu.Unlock()
	row, err := s.witStored(ctx)
	if err != nil {
		return err
	}
	have, broken, err := s.loadSkills()
	if err != nil {
		return err
	}
	versions := maps.Clone(row.Skills)
	if versions == nil {
		versions = map[string]string{}
	}
	for _, sk := range p.Wit.Skills {
		in, err := skills.ParseContent(sk.Name, sk.Files["SKILL.md"])
		if err != nil {
			continue // checked as it came
		}
		if old, ok := have[sk.Name]; ok && !old.Builtin && old.Version != versions[sk.Name] && old.Version != in.Version || broken[sk.Name] != nil {
			continue
		}
		if err := s.writeSkill(sk); err != nil {
			slog.Warn("device transfer: skill not added", "skill", sk.Name, "err", err)
			continue
		}
		versions[sk.Name] = in.Version
	}
	for _, n := range p.Wit.SkillsOff {
		if err := s.setSkillEnabled(ctx, n, false); err != nil {
			return err
		}
	}
	s.bus.Publish(events.Event{Type: events.SkillsChanged})
	row.Skills, row.Handover = versions, p.Wit.hash
	return s.writeWitRow(ctx, row)
}

// writeSkill puts sk in the data directory, in place of one of its name.
func (s *Service) writeSkill(sk deviceSkill) error {
	dir := filepath.Join(s.dataDir, "skills")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tmp := ".tmp-" + rand.Text() // no skill is loaded from a hidden folder
	defer root.RemoveAll(tmp)
	for p, b := range sk.Files {
		if err := root.MkdirAll(path.Join(tmp, path.Dir(p)), 0o700); err != nil {
			return err
		}
		if err := root.WriteFile(path.Join(tmp, p), b, 0o600); err != nil {
			return err
		}
	}
	if err := root.RemoveAll(sk.Name); err != nil {
		return err
	}
	return root.Rename(tmp, sk.Name)
}

// witInstructions are the user's standing instructions for Wit: AGENTS.md of
// the external folder on a computer, what came with a transfer on a phone.
func (s *Service) witInstructions(ctx context.Context) (string, error) {
	if s.opts.ExternalDir != "" {
		return s.externalInstructions(), nil
	}
	rows, err := s.db.Query(ctx, "SELECT value FROM settings WHERE key = ?", witInstructionsRow)
	if err != nil || len(rows.Values) == 0 {
		return "", err
	}
	return cutInstructions(store.Str(rows.Values[0][0])), nil
}

// setWitInstructions keeps text as the instructions, "" for none.
func (s *Service) setWitInstructions(ctx context.Context, text string) error {
	if text == "" {
		return s.exec(ctx, sqlite.Statement{SQL: "DELETE FROM settings WHERE key = ?", Args: []any{witInstructionsRow}})
	}
	return s.exec(ctx, sqlite.Statement{SQL: `INSERT INTO settings(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, Args: []any{witInstructionsRow, text}})
}

// cutInstructions is text as Wit reads it: trimmed, of at most maxInstructions
// bytes, cut before a character it would split.
func cutInstructions(text string) string {
	n := min(len(text), maxInstructions)
	for n > 0 && !utf8.ValidString(text[:n]) {
		n--
	}
	return strings.TrimSpace(text[:n])
}
