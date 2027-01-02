package managed

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/example/archway/internal/budget"
	"github.com/example/archway/internal/config"
	"github.com/example/archway/internal/router"
)

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

type encKey struct {
	Blob string `json:"blob"`
	Hint string `json:"hint"` // last 4 characters, for recognising a key in the UI
}

type provider struct {
	Execution     string   `json:"execution,omitempty"`
	Name          string   `json:"name"`
	BaseURL       string   `json:"base_url"`
	RPM           int      `json:"rpm"`
	MaxConcurrent int      `json:"max_concurrent"`
	DailyRequests int      `json:"daily_requests"`
	DailyTokens   int64    `json:"daily_tokens"`
	Keys          []encKey `json:"keys"`
}

type fileData struct {
	Providers []provider        `json:"providers"`
	Combos    []config.Combo    `json:"combos"`
	Aliases   map[string]string `json:"aliases,omitempty"`
	Budget    *config.Budget    `json:"budget,omitempty"`
}

// ProviderInput is what the UI sends. Keys nil or empty means "keep stored keys"
// (or none for a new provider); ClearKeys removes them.
type ProviderInput struct {
	Execution     string   `json:"execution,omitempty"`
	Name          string   `json:"name"`
	BaseURL       string   `json:"base_url"`
	Keys          []string `json:"keys"`
	ClearKeys     bool     `json:"clear_keys"`
	RPM           int      `json:"rpm"`
	MaxConcurrent int      `json:"max_concurrent"`
	DailyRequests int      `json:"daily_requests"`
	DailyTokens   int64    `json:"daily_tokens"`
}

type ProviderView struct {
	Execution     string   `json:"execution,omitempty"`
	Name          string   `json:"name"`
	BaseURL       string   `json:"base_url"`
	Source        string   `json:"source"` // "file" or "ui"
	RPM           int      `json:"rpm"`
	MaxConcurrent int      `json:"max_concurrent"`
	DailyRequests int      `json:"daily_requests"`
	DailyTokens   int64    `json:"daily_tokens"`
	KeyHints      []string `json:"key_hints"` // "...abcd" for UI-managed keys
	KeyEnvs       []string `json:"key_envs"`  // env var names for file providers
}

type ComboView struct {
	Name     string          `json:"name"`
	Strategy string          `json:"strategy"`
	Source   string          `json:"source"`
	Targets  []config.Target `json:"targets"`
}

type View struct {
	KeyStorage bool              `json:"key_storage"` // false when ARCHWAY_MASTER_KEY is not set
	Providers  []ProviderView    `json:"providers"`
	Combos     []ComboView       `json:"combos"`
	Presets    []Preset          `json:"presets"`
	Aliases    map[string]string `json:"aliases"`
	Budget     *config.Budget    `json:"budget"`
}

// Manager merges config.json (read-only) with UI-managed entries and applies
// every change atomically: validate, persist, then hot reload the router.
type Manager struct {
	mu     sync.Mutex
	path   string
	master []byte
	base   *config.Config
	data   fileData
	rt     *router.Router
	budget *budget.Guard
}

func Open(dataDir string, base *config.Config, master []byte) (*Manager, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	m := &Manager{path: filepath.Join(dataDir, "managed.json"), master: master, base: base}
	b, err := os.ReadFile(m.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &m.data); err != nil {
			return nil, fmt.Errorf("parse %s: %w", m.path, err)
		}
	}
	if _, err := m.effective(m.data); err != nil {
		return nil, err
	}
	return m, nil
}

// Attach connects the router that receives hot reloads.
func (m *Manager) Attach(rt *router.Router) { m.rt = rt }

// AttachBudget connects the budget guard that receives cap reloads.
func (m *Manager) AttachBudget(g *budget.Guard) { m.budget = g }

func (m *Manager) KeyStorage() bool { return len(m.master) == 32 }

// Effective is the merged config the router should run.
func (m *Manager) Effective() *config.Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, _ := m.effective(m.data)
	return c
}

func (m *Manager) effective(d fileData) (*config.Config, error) {
	c := *m.base
	c.Providers = append([]config.Provider(nil), m.base.Providers...)
	c.Combos = append([]config.Combo(nil), m.base.Combos...)
	// Aliases merge: config.json entries stay, UI adds or overrides by pattern.
	if len(d.Aliases) > 0 {
		c.Aliases = map[string]string{}
		for k, v := range m.base.Aliases {
			c.Aliases[k] = v
		}
		for k, v := range d.Aliases {
			c.Aliases[k] = v
		}
	}
	// Budget overlay: when the UI saved one, it replaces the file's wholesale.
	if d.Budget != nil {
		c.Budget = *d.Budget
	}
	for _, p := range d.Providers {
		cp := config.Provider{Name: p.Name, Execution: p.Execution, Type: "openai", BaseURL: p.BaseURL, RPM: p.RPM, MaxConcurrent: p.MaxConcurrent,
			DailyRequests: p.DailyRequests, DailyTokens: p.DailyTokens, StaticKeys: []string{}}
		for _, k := range p.Keys {
			if !m.KeyStorage() {
				return nil, errors.New("stored provider keys exist but ARCHWAY_MASTER_KEY is not set")
			}
			pt, err := Decrypt(m.master, k.Blob, p.Name)
			if err != nil {
				return nil, fmt.Errorf("provider %s: %w", p.Name, err)
			}
			cp.StaticKeys = append(cp.StaticKeys, pt)
		}
		if len(p.Keys) == 0 {
			cp.StaticKeys = []string{""} // keyless provider such as Ollama
		}
		c.Providers = append(c.Providers, cp)
	}
	c.Combos = append(c.Combos, d.Combos...)
	c.ApplyDefaults()
	return &c, c.Validate()
}

func (m *Manager) isFileProvider(name string) bool {
	for _, p := range m.base.Providers {
		if p.Name == name {
			return true
		}
	}
	return false
}

func (m *Manager) isFileCombo(name string) bool {
	for _, c := range m.base.Combos {
		if c.Name == name {
			return true
		}
	}
	return false
}

// commit validates the candidate, writes it, then reloads the router.
func (m *Manager) commit(d fileData) error {
	eff, err := m.effective(d)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, m.path); err != nil {
		return err
	}
	m.data = d
	if m.rt != nil {
		m.rt.Reload(eff)
	}
	if m.budget != nil {
		m.budget.SetCaps(eff.Budget)
	}
	return nil
}

func clone(d fileData) fileData {
	out := fileData{Providers: append([]provider(nil), d.Providers...), Combos: append([]config.Combo(nil), d.Combos...)}
	return out
}

func (m *Manager) UpsertProvider(in ProviderInput) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	in.Name = strings.TrimSpace(in.Name)
	in.BaseURL = strings.TrimSpace(in.BaseURL)
	if !nameRe.MatchString(in.Name) {
		return errors.New("name must be 1-40 characters: lowercase letters, digits, - or _")
	}
	if m.isFileProvider(in.Name) {
		return fmt.Errorf("%q is defined in config.json; edit the file to change it", in.Name)
	}
	if in.RPM < 0 || in.MaxConcurrent < 0 || in.DailyRequests < 0 || in.DailyTokens < 0 {
		return errors.New("limits must not be negative")
	}
	d := clone(m.data)
	idx := -1
	for i, p := range d.Providers {
		if p.Name == in.Name {
			idx = i
		}
	}
	np := provider{Name: in.Name, Execution: in.Execution, BaseURL: in.BaseURL, RPM: in.RPM, MaxConcurrent: in.MaxConcurrent,
		DailyRequests: in.DailyRequests, DailyTokens: in.DailyTokens}
	if idx >= 0 {
		np.Keys = d.Providers[idx].Keys
		if np.Execution == "" {
			np.Execution = d.Providers[idx].Execution
		}
	}
	if in.ClearKeys {
		np.Keys = nil
	}
	var fresh []string
	for _, k := range in.Keys {
		if k = strings.TrimSpace(k); k != "" {
			if len(k) > 512 || strings.ContainsAny(k, " \t\r\n") {
				return errors.New("a key looks malformed (spaces or too long)")
			}
			fresh = append(fresh, k)
		}
	}
	if idx >= 0 && len(np.Keys) > 0 && len(fresh) == 0 && !sameOrigin(d.Providers[idx].BaseURL, in.BaseURL) {
		return errors.New("provider origin changed: explicitly replace or clear stored keys before saving")
	}
	if len(fresh) > 0 {
		if !m.KeyStorage() {
			return errors.New("cannot store keys: set ARCHWAY_MASTER_KEY first (run: archway keygen)")
		}
		np.Keys = nil
		for _, k := range fresh {
			blob, err := Encrypt(m.master, k, in.Name)
			if err != nil {
				return err
			}
			hint := k
			if len(hint) > 4 {
				hint = hint[len(hint)-4:]
			}
			np.Keys = append(np.Keys, encKey{Blob: blob, Hint: "..." + hint})
		}
	}
	if idx >= 0 {
		d.Providers[idx] = np
	} else {
		d.Providers = append(d.Providers, np)
	}
	return m.commit(d)
}

func (m *Manager) DeleteProvider(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.isFileProvider(name) {
		return fmt.Errorf("%q is defined in config.json; edit the file to remove it", name)
	}
	d := clone(m.data)
	found := false
	var keep []provider
	for _, p := range d.Providers {
		if p.Name == name {
			found = true
			continue
		}
		keep = append(keep, p)
	}
	if !found {
		return errors.New("no such provider")
	}
	d.Providers = keep
	all := append(append([]config.Combo(nil), m.base.Combos...), d.Combos...)
	for _, c := range all {
		for _, t := range c.Targets {
			if t.Provider == name {
				return fmt.Errorf("combo %q still uses this provider; remove it from the combo first", c.Name)
			}
		}
	}
	return m.commit(d)
}

// ErrComboExists is returned by the create-only admin operation.
var ErrComboExists = errors.New("combo already exists")

func (m *Manager) UpsertCombo(c config.Combo) error { return m.saveCombo(c, false) }
func (m *Manager) CreateCombo(c config.Combo) error { return m.saveCombo(c, true) }
func (m *Manager) saveCombo(c config.Combo, createOnly bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.Name = strings.TrimSpace(c.Name)
	if !nameRe.MatchString(c.Name) {
		return errors.New("combo name must be 1-40 characters: lowercase letters, digits, - or _")
	}
	if createOnly && c.Name == "auto" {
		return ErrComboExists
	}
	if m.isFileCombo(c.Name) {
		if createOnly {
			return ErrComboExists
		}
		return fmt.Errorf("%q is defined in config.json; edit the file to change it", c.Name)
	}
	if c.Strategy == "" {
		c.Strategy = "priority"
	}
	for i := range c.Targets {
		c.Targets[i].Model = strings.TrimSpace(c.Targets[i].Model)
	}
	d := clone(m.data)
	replaced := false
	for i := range d.Combos {
		if d.Combos[i].Name == c.Name {
			if createOnly {
				return ErrComboExists
			}
			d.Combos[i], replaced = c, true
		}
	}
	if !replaced {
		d.Combos = append(d.Combos, c)
	}
	return m.commit(d)
}

func (m *Manager) DeleteCombo(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.isFileCombo(name) {
		return fmt.Errorf("%q is defined in config.json; edit the file to remove it", name)
	}
	d := clone(m.data)
	var keep []config.Combo
	found := false
	for _, c := range d.Combos {
		if c.Name == name {
			found = true
			continue
		}
		keep = append(keep, c)
	}
	if !found {
		return errors.New("no such combo")
	}
	d.Combos = keep
	return m.commit(d)
}

// SetAliases replaces the UI-managed alias set. Patterns are validated with
// path.Match, targets must be non-empty.
func (m *Manager) SetAliases(aliases map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	clean := map[string]string{}
	for pat, target := range aliases {
		pat, target = strings.TrimSpace(pat), strings.TrimSpace(target)
		if pat == "" || target == "" {
			return fmt.Errorf("alias %q -> %q: pattern and target are required", pat, target)
		}
		if _, err := path.Match(pat, ""); err != nil {
			return fmt.Errorf("alias pattern %q is not valid", pat)
		}
		clean[pat] = target
	}
	d := clone(m.data)
	d.Aliases = clean
	return m.commit(d)
}

// SetBudget saves the budget overlay. Zero values keep the global defaults.
func (m *Manager) SetBudget(b config.Budget) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b.DailyUSD < 0 || b.MonthlyUSD < 0 || b.WarningPct < 0 {
		return errors.New("budget caps cannot be negative")
	}
	for id, l := range b.Keys {
		if id == "" || l.DailyUSD < 0 || l.MonthlyUSD < 0 {
			return fmt.Errorf("budget.keys[%q] is not valid", id)
		}
	}
	for name, l := range b.Combos {
		if name == "" || l.DailyUSD < 0 || l.MonthlyUSD < 0 {
			return fmt.Errorf("budget.combos[%q] is not valid", name)
		}
	}
	d := clone(m.data)
	dc := b
	d.Budget = &dc
	return m.commit(d)
}

// Aliases returns the merged alias view (file entries plus UI entries).
func (m *Manager) Aliases() map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]string{}
	for k, v := range m.base.Aliases {
		out[k] = v
	}
	for k, v := range m.data.Aliases {
		out[k] = v
	}
	return out
}

// Budget returns the effective budget settings.
func (m *Manager) Budget() config.Budget {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data.Budget != nil {
		return *m.data.Budget
	}
	return m.base.Budget
}

// AliasSource says which side owns a pattern: "file" or "ui".
func (m *Manager) AliasSource(pattern string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.data.Aliases[pattern]; ok {
		return "ui"
	}
	return "file"
}

func (m *Manager) View() View {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := View{KeyStorage: m.KeyStorage(), Presets: Presets, Providers: []ProviderView{}, Combos: []ComboView{},
		Aliases: map[string]string{}}
	for k, val := range m.base.Aliases {
		v.Aliases[k] = val
	}
	for k, val := range m.data.Aliases {
		v.Aliases[k] = val
	}
	if m.data.Budget != nil {
		b := *m.data.Budget
		v.Budget = &b
	} else {
		b := m.base.Budget
		v.Budget = &b
	}
	for _, p := range m.base.Providers {
		v.Providers = append(v.Providers, ProviderView{Name: p.Name, Execution: p.Execution, BaseURL: p.BaseURL, Source: "file", RPM: p.RPM,
			MaxConcurrent: p.MaxConcurrent, DailyRequests: p.DailyRequests, DailyTokens: p.DailyTokens, KeyEnvs: p.KeyEnvs, KeyHints: []string{}})
	}
	for _, p := range m.data.Providers {
		pv := ProviderView{Name: p.Name, Execution: p.Execution, BaseURL: p.BaseURL, Source: "ui", RPM: p.RPM, MaxConcurrent: p.MaxConcurrent,
			DailyRequests: p.DailyRequests, DailyTokens: p.DailyTokens, KeyHints: []string{}, KeyEnvs: []string{}}
		for _, k := range p.Keys {
			pv.KeyHints = append(pv.KeyHints, k.Hint)
		}
		v.Providers = append(v.Providers, pv)
	}
	for _, c := range m.base.Combos {
		v.Combos = append(v.Combos, ComboView{Name: c.Name, Strategy: c.Strategy, Source: "file", Targets: c.Targets})
	}
	for _, c := range m.data.Combos {
		v.Combos = append(v.Combos, ComboView{Name: c.Name, Strategy: c.Strategy, Source: "ui", Targets: c.Targets})
	}
	sort.Slice(v.Providers, func(i, j int) bool { return v.Providers[i].Name < v.Providers[j].Name })
	sort.Slice(v.Combos, func(i, j int) bool { return v.Combos[i].Name < v.Combos[j].Name })
	return v
}

// Do not silently carry encrypted keys to a replacement provider origin.
func sameOrigin(old, new string) bool {
	a, e := url.Parse(old)
	b, f := url.Parse(new)
	return e == nil && f == nil && a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host)
}
