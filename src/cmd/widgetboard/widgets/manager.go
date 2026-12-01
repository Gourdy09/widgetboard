package widgets

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Config configures a Manager. Only DataDir is required.
type Config struct {
	DataDir     string
	HostVersion string // WidgetBoard's own version, compared with requires.min_widgetboard
	RegistryURL string // defaults to DefaultRegistryURL
	RawBase     string // where package files come from; defaults to https://raw.githubusercontent.com
	// Static is WidgetBoard's embedded static tree (optional). The host reads two things from it:
	// builtin/<name>/ holds the built-in widgets (ids core.<name>), and js/frame/frameRuntime.js is
	// the host-owned code that runs inside sandboxed widget frames.
	Static fs.FS
}

// Manager owns everything about installed widgets: state, files, secrets and the fetch proxy.
type Manager struct {
	cfg        Config
	httpClient *http.Client // registry
	dlClient   *http.Client // package files: no redirects
	allowHTTP  bool         // tests only: lets RawBase be plain http
	now        func() time.Time

	opMu sync.Mutex // serialises install, update, rollback, remove and enable/disable

	mu     sync.RWMutex
	state  State
	loaded map[string]*loadedWidget

	builtins map[string]*builtinWidget // embedded core.* widgets; read-only after New

	secrets *secretStore
	proxy   *fetchProxy
}

// builtinWidget is a widget shipped inside the binary. It is trusted like the host and runs in-page.
type builtinWidget struct {
	manifest *Manifest
	files    fs.FS // rooted at the package folder
}

type loadedWidget struct {
	manifest *Manifest
	problem  string // why the widget is broken or incompatible
	status   string // ok, incompatible, broken
}

const (
	StatusOK           = "ok"
	StatusDisabled     = "disabled"
	StatusIncompatible = "incompatible"
	StatusBroken       = "broken"
)

// New opens (creating if needed) the widget store under cfg.DataDir.
func New(cfg Config) (*Manager, error) {
	if cfg.DataDir == "" {
		return nil, errors.New("widgets: DataDir is required")
	}
	if cfg.RegistryURL == "" {
		cfg.RegistryURL = DefaultRegistryURL
	}
	if cfg.RawBase == "" {
		cfg.RawBase = "https://raw.githubusercontent.com"
	}
	if cfg.HostVersion == "" {
		cfg.HostVersion = "0.0.0"
	}
	m := &Manager{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 8 * time.Second},
		dlClient:   &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		now:        time.Now,
		loaded:     map[string]*loadedWidget{},
	}
	m.builtins = map[string]*builtinWidget{}
	if cfg.Static != nil {
		if err := m.loadBuiltins(cfg.Static); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(m.widgetsDir(), 0o755); err != nil {
		return nil, err
	}
	// A staging folder left behind by a crash is never valid: nothing in it was ever activated.
	os.RemoveAll(filepath.Join(m.widgetsDir(), ".staging"))

	st, err := loadState(m.statePath())
	if err != nil {
		return nil, err
	}
	m.state = st
	for id, w := range st.Widgets {
		m.loaded[id] = m.loadFromDisk(id, w.Version)
	}
	m.gc()
	if m.secrets, err = newSecretStore(cfg.DataDir); err != nil {
		return nil, err
	}
	m.proxy = newFetchProxy(m)
	return m, nil
}

func (m *Manager) loadBuiltins(static fs.FS) error {
	root, err := fs.Sub(static, "builtin")
	if err != nil {
		return nil
	}
	entries, err := fs.ReadDir(root, ".")
	if err != nil {
		return nil // no built-ins embedded
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pkg, _ := fs.Sub(root, e.Name())
		raw, err := fs.ReadFile(pkg, "manifest.json")
		if err != nil {
			return fmt.Errorf("built-in widget %s: %w", e.Name(), err)
		}
		mf, problems := parseManifest(raw, "", true)
		if mf == nil {
			return fmt.Errorf("built-in widget %s is invalid: %s", e.Name(), problems[0])
		}
		if mf.ID != "core."+e.Name() {
			return fmt.Errorf("built-in widget %s must have the id core.%s, not %s", e.Name(), e.Name(), mf.ID)
		}
		if why := m.compatible(mf); why != "" {
			return fmt.Errorf("built-in widget %s: %s", mf.ID, why)
		}
		m.builtins[mf.ID] = &builtinWidget{manifest: mf, files: pkg}
	}
	return nil
}

func (m *Manager) builtinIDs() []string {
	ids := make([]string, 0, len(m.builtins))
	for id := range m.builtins {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func builtinError(what string) *APIError {
	return &APIError{Status: http.StatusConflict, Message: "built-in widgets cannot be " + what}
}

// compatible reports why a manifest cannot run on this host, or "" if it can.
func (m *Manager) compatible(mf *Manifest) string {
	ok := false
	for _, v := range APIVersions {
		ok = ok || v == mf.APIRequired
	}
	if !ok {
		return fmt.Sprintf("needs widget API %d (this WidgetBoard supports %v)", mf.APIRequired, APIVersions)
	}
	if mf.MinHost != "" && reSemver.MatchString(m.cfg.HostVersion) && CompareSemver(m.cfg.HostVersion, mf.MinHost) < 0 {
		return fmt.Sprintf("needs WidgetBoard %s or newer (this is %s)", mf.MinHost, m.cfg.HostVersion)
	}
	return ""
}

func (m *Manager) loadFromDisk(id, version string) *loadedWidget {
	f, err := os.Open(filepath.Join(m.versionDir(id, version), "manifest.json"))
	if err != nil {
		return &loadedWidget{status: StatusBroken, problem: "installed files are missing"}
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxManifestBytes+1))
	if err != nil {
		return &loadedWidget{status: StatusBroken, problem: "cannot read manifest.json"}
	}
	mf, problems := ParseManifest(raw, id)
	if mf == nil {
		return &loadedWidget{status: StatusBroken, problem: problems[0]}
	}
	if mf.Version != version {
		return &loadedWidget{status: StatusBroken, problem: "manifest version does not match the installed version"}
	}
	if why := m.compatible(mf); why != "" {
		return &loadedWidget{manifest: mf, status: StatusIncompatible, problem: why}
	}
	return &loadedWidget{manifest: mf, status: StatusOK}
}

// gc removes version folders nothing refers to (left by a crash between rename and state write).
func (m *Manager) gc() {
	entries, _ := os.ReadDir(m.widgetsDir())
	for _, e := range entries {
		if !e.IsDir() || !reID.MatchString(e.Name()) {
			continue
		}
		w, ok := m.state.Widgets[e.Name()]
		if !ok {
			os.RemoveAll(filepath.Join(m.widgetsDir(), e.Name()))
			continue
		}
		m.gcVersions(e.Name(), w)
	}
}

func (m *Manager) gcVersions(id string, w *InstalledWidget) {
	dir := filepath.Join(m.widgetsDir(), id)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if reSemver.MatchString(e.Name()) && e.Name() != w.Version && e.Name() != w.Previous {
			os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// Installed is the admin's view of one installed widget.
type Installed struct {
	ID          string          `json:"id"`
	Version     string          `json:"version"`
	Status      string          `json:"status"`
	Problem     string          `json:"problem,omitempty"`
	Enabled     bool            `json:"enabled"`
	Builtin     bool            `json:"builtin,omitempty"`
	Aliases     []string        `json:"aliases,omitempty"`
	Previous    string          `json:"previous,omitempty"`
	InstalledAt string          `json:"installed_at"`
	Commit      string          `json:"commit"`
	Granted     Permissions     `json:"granted"`
	Manifest    json.RawMessage `json:"manifest,omitempty"`
}

func (m *Manager) viewLocked(id string) Installed {
	w, lw := m.state.Widgets[id], m.loaded[id]
	v := Installed{ID: id, Version: w.Version, Status: lw.status, Problem: lw.problem, Enabled: w.Enabled,
		Previous: w.Previous, InstalledAt: w.InstalledAt, Commit: w.Source.Commit, Granted: w.Granted}
	if v.Granted.Network == nil {
		v.Granted.Network = []string{}
	}
	if lw.manifest != nil {
		v.Manifest = lw.manifest.Raw
		v.Aliases = lw.manifest.Aliases
	}
	if lw.status == StatusOK && !w.Enabled {
		v.Status = StatusDisabled
	}
	return v
}

func (b *builtinWidget) view() Installed {
	return Installed{ID: b.manifest.ID, Version: b.manifest.Version, Status: StatusOK, Enabled: true, Builtin: true,
		Granted: Permissions{Network: append([]string{}, b.manifest.Network...)}, Manifest: b.manifest.Raw, Aliases: b.manifest.Aliases}
}

// List returns the built-in widgets followed by every installed widget, each group sorted by id.
func (m *Manager) List() []Installed {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Installed{}
	for _, id := range m.builtinIDs() {
		out = append(out, m.builtins[id].view())
	}
	for _, id := range sortedIDs(m.state) {
		out = append(out, m.viewLocked(id))
	}
	return out
}

// Get returns one installed widget.
func (m *Manager) Get(id string) (Installed, bool) {
	if b := m.builtins[id]; b != nil {
		return b.view(), true
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, ok := m.state.Widgets[id]; !ok {
		return Installed{}, false
	}
	return m.viewLocked(id), true
}

// active returns the manifest and granted hosts of an enabled, compatible widget.
func (m *Manager) active(id string) (*Manifest, []string, bool) {
	if b := m.builtins[id]; b != nil {
		return b.manifest, append([]string(nil), b.manifest.Network...), true
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	w, lw := m.state.Widgets[id], m.loaded[id]
	if w == nil || lw == nil || lw.status != StatusOK || !w.Enabled {
		return nil, nil, false
	}
	return lw.manifest, append([]string(nil), w.Granted.Network...), true
}

// activeVersion returns the version of an enabled, compatible widget (for the file server).
func (m *Manager) activeVersion(id string) (string, bool) {
	if b := m.builtins[id]; b != nil {
		return b.manifest.Version, true
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	w, lw := m.state.Widgets[id], m.loaded[id]
	if w == nil || lw == nil || lw.status != StatusOK || !w.Enabled {
		return "", false
	}
	return w.Version, true
}

// SetEnabled turns a widget on or off. Its files, settings and secrets are kept.
func (m *Manager) SetEnabled(id string, enabled bool) error {
	if m.builtins[id] != nil {
		return builtinError("disabled")
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.state.Widgets[id]
	if !ok {
		return &APIError{Status: http.StatusNotFound, Message: "widget is not installed"}
	}
	next := m.state.clone()
	next.Widgets[id].Enabled = enabled
	if err := saveState(m.statePath(), next); err != nil {
		return err
	}
	w.Enabled = enabled
	return nil
}

// Remove deletes a widget's files, its state entry and its secrets. Cards in the layout stay as
// placeholders; the layout is not touched.
func (m *Manager) Remove(id string) error {
	if m.builtins[id] != nil {
		return builtinError("removed")
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.state.Widgets[id]; !ok {
		return &APIError{Status: http.StatusNotFound, Message: "widget is not installed"}
	}
	next := m.state.clone()
	delete(next.Widgets, id)
	if err := saveState(m.statePath(), next); err != nil {
		return err
	}
	m.state = next
	delete(m.loaded, id)
	os.RemoveAll(filepath.Join(m.widgetsDir(), id))
	return m.secrets.DeleteWidget(id)
}

// APIError is an error with an HTTP status and optional structured details for the admin UI.
type APIError struct {
	Status  int
	Message string
	Details any
}

func (e *APIError) Error() string { return e.Message }

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func sameSet(a, b []string) bool {
	x, y := sortedCopy(a), sortedCopy(b)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

func missingFrom(have, need []string) []string {
	var out []string
	for _, n := range need {
		if !contains(have, n) {
			out = append(out, n)
		}
	}
	return out
}
