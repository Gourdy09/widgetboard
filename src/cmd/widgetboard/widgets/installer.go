package widgets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const downloadTimeout = 15 * time.Second

// Install installs a widget from the community registry, or updates it when it is already installed
// (spec section 11.2 and 11.4). version "" means the registry's latest. grant lists the network hosts
// the admin approved; any host the widget needs beyond what it already holds must be in it.
//
// Nothing becomes visible until the whole package has been downloaded, hash-checked and validated and
// has been renamed into place; a failure at any step leaves the installation exactly as it was.
func (m *Manager) Install(ctx context.Context, id, version string, grant []string) (Installed, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()

	if !reID.MatchString(id) {
		return Installed{}, &APIError{Status: http.StatusBadRequest, Message: "invalid widget id"}
	}
	if m.builtins[id] != nil {
		return Installed{}, builtinError("installed or updated")
	}
	reg, err := m.LoadRegistry()
	if err != nil {
		return Installed{}, &APIError{Status: http.StatusBadGateway, Message: err.Error()}
	}
	entry := reg.Find(id)
	if entry == nil {
		return Installed{}, &APIError{Status: http.StatusNotFound, Message: "widget is not in the registry"}
	}
	if version == "" {
		version = entry.Latest
	}
	if !reSemver.MatchString(version) {
		return Installed{}, &APIError{Status: http.StatusBadRequest, Message: "invalid version"}
	}
	rv := entry.version(version)
	if rv == nil {
		return Installed{}, &APIError{Status: http.StatusNotFound, Message: "that version is not in the registry"}
	}
	if rv.Yanked {
		return Installed{}, &APIError{Status: http.StatusConflict, Message: "that version has been withdrawn"}
	}

	m.mu.RLock()
	cur := m.state.Widgets[id]
	m.mu.RUnlock()
	if cur != nil && cur.Version == version {
		return Installed{}, &APIError{Status: http.StatusConflict, Message: "that version is already installed"}
	}
	if cur != nil && CompareSemver(version, cur.Version) < 0 {
		return Installed{}, &APIError{Status: http.StatusConflict, Message: "use rollback to go back to an older version"}
	}

	// Cheap checks from the registry's copy of the manifest come first, before anything is downloaded.
	probe := &Manifest{APIRequired: rv.Requires.API, MinHost: rv.Requires.MinWidgetBoard}
	if why := m.compatible(probe); why != "" {
		return Installed{}, &APIError{Status: http.StatusConflict, Message: why}
	}
	if err := m.checkAliases(id, rv.Aliases); err != nil {
		return Installed{}, err
	}
	var have []string
	if cur != nil {
		have = cur.Granted.Network
	}
	if err := needApproval(have, rv.Permissions.Network, grant); err != nil {
		return Installed{}, err
	}

	files, err := m.download(ctx, reg.Repo, rv)
	if err != nil {
		return Installed{}, err
	}
	mf, problems := ValidatePackage(files, id)
	if mf == nil {
		return Installed{}, &APIError{Status: http.StatusUnprocessableEntity, Message: "package failed validation", Details: problems}
	}
	if err := agreesWithRegistry(mf, rv, version); err != nil {
		return Installed{}, err
	}

	if err := m.activate(id, version, rv.Commit, files, mf, cur); err != nil {
		return Installed{}, err
	}
	v, _ := m.Get(id)
	return v, nil
}

// needApproval returns an approval error when the widget needs hosts it does not already hold and the
// admin's grant does not cover them.
func needApproval(held, needed, grant []string) error {
	extra := missingFrom(held, needed)
	if len(missingFrom(grant, extra)) == 0 {
		return nil
	}
	return &APIError{Status: http.StatusConflict, Message: "permissions must be approved", Details: map[string]any{"needs_approval": map[string]any{"network": extra}}}
}

func (m *Manager) checkAliases(id string, aliases []string) error {
	for _, b := range m.builtins {
		for _, a := range aliases {
			if contains(b.manifest.Aliases, a) {
				return &APIError{Status: http.StatusConflict, Message: fmt.Sprintf("alias %q is already used by the built-in widget %s", a, b.manifest.ID)}
			}
		}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for other, lw := range m.loaded {
		if other == id || lw.manifest == nil {
			continue
		}
		for _, a := range aliases {
			if contains(lw.manifest.Aliases, a) {
				return &APIError{Status: http.StatusConflict, Message: fmt.Sprintf("alias %q is already used by %s", a, other)}
			}
		}
	}
	return nil
}

// agreesWithRegistry checks that what the admin was shown (the registry's copy) is what was installed.
func agreesWithRegistry(mf *Manifest, rv *RegistryVersion, version string) error {
	bad := func(what string) error {
		return &APIError{Status: http.StatusUnprocessableEntity, Message: "package does not match its registry entry: " + what}
	}
	switch {
	case mf.Version != version:
		return bad("version")
	case mf.APIRequired != rv.Requires.API || mf.MinHost != rv.Requires.MinWidgetBoard:
		return bad("requires")
	case !sameSet(mf.Aliases, rv.Aliases):
		return bad("aliases")
	case !sameSet(mf.Network, rv.Permissions.Network):
		return bad("permissions")
	}
	return nil
}

// download fetches exactly the files the registry lists, from the pinned commit, and checks each one's
// size and sha256 (spec section 11.2 step 3). No redirects, one host, bounded reads.
func (m *Manager) download(ctx context.Context, repo string, rv *RegistryVersion) (map[string][]byte, error) {
	base, err := url.Parse(m.cfg.RawBase)
	// https only. Plain http is accepted for a loopback source (a local mirror or development registry).
	if err != nil || base.Host == "" || (base.Scheme != "https" && !(base.Scheme == "http" && (m.allowHTTP || isLoopbackHost(base.Hostname())))) {
		return nil, &APIError{Status: http.StatusInternalServerError, Message: "package source is misconfigured"}
	}
	files := make(map[string][]byte, len(rv.Files))
	for _, f := range rv.Files {
		u := url.URL{Scheme: base.Scheme, Host: base.Host, Path: "/" + repo + "/" + rv.Commit + "/" + rv.Path + "/" + f.Path}
		rctx, cancel := context.WithTimeout(ctx, downloadTimeout)
		data, err := m.fetchOne(rctx, u.String(), f)
		cancel()
		if err != nil {
			return nil, &APIError{Status: http.StatusBadGateway, Message: fmt.Sprintf("could not download %s: %v", f.Path, err)}
		}
		files[f.Path] = data
	}
	return files, nil
}

func (m *Manager) fetchOne(ctx context.Context, u string, f RegistryFile) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "WidgetBoard/"+m.cfg.HostVersion)
	resp, err := m.dlClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("network error")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(f.Size)+1))
	if err != nil {
		return nil, fmt.Errorf("read error")
	}
	if len(data) != f.Size {
		return nil, fmt.Errorf("size does not match the registry")
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != f.SHA256 {
		return nil, fmt.Errorf("sha256 does not match the registry")
	}
	return data, nil
}

// activate stages the files, renames them into place and records the new version. cur is the existing
// state entry (nil for a first install).
func (m *Manager) activate(id, version, commit string, files map[string][]byte, mf *Manifest, cur *InstalledWidget) error {
	stagingRoot := filepath.Join(m.widgetsDir(), ".staging")
	if err := os.MkdirAll(stagingRoot, 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(stagingRoot, "pkg-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage) // gone after a successful rename; cleans up after any failure

	for rel, data := range files {
		dst := filepath.Join(stage, filepath.FromSlash(rel))
		if !within(stage, dst) { // belt and braces: names were validated already
			return fmt.Errorf("unsafe path %q", rel)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := writeSynced(dst, data); err != nil {
			return err
		}
	}

	target := m.versionDir(id, version)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	// An inactive leftover of this version (for example the old "previous") is replaced. The active
	// version is never the target: installing the active version was refused above.
	os.RemoveAll(target)
	if err := os.Rename(stage, target); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.state.clone()
	entry := &InstalledWidget{Version: version, Enabled: true, InstalledAt: m.now().UTC().Format(time.RFC3339),
		Source: Source{Commit: commit}, Granted: Permissions{Network: append([]string(nil), mf.Network...)}}
	if cur != nil {
		entry.Enabled, entry.InstalledAt = cur.Enabled, cur.InstalledAt
		entry.Previous, entry.PreviousCommit = cur.Version, cur.Source.Commit
	}
	next.Widgets[id] = entry
	if err := saveState(m.statePath(), next); err != nil {
		os.RemoveAll(target)
		return err
	}
	m.state = next
	m.loaded[id] = &loadedWidget{manifest: mf, status: StatusOK}
	m.gcVersions(id, entry)
	return nil
}

// Rollback switches back to the previous version. Hosts the previous version needs beyond the current
// grant must be approved again.
func (m *Manager) Rollback(id string, grant []string) (Installed, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.RLock()
	cur := m.state.Widgets[id]
	m.mu.RUnlock()
	if cur == nil {
		return Installed{}, &APIError{Status: http.StatusNotFound, Message: "widget is not installed"}
	}
	if cur.Previous == "" {
		return Installed{}, &APIError{Status: http.StatusConflict, Message: "there is no previous version to go back to"}
	}
	lw := m.loadFromDisk(id, cur.Previous)
	if lw.manifest == nil {
		return Installed{}, &APIError{Status: http.StatusConflict, Message: "the previous version is damaged: " + lw.problem}
	}
	if err := needApproval(cur.Granted.Network, lw.manifest.Network, grant); err != nil {
		return Installed{}, err
	}
	m.mu.Lock()
	next := m.state.clone()
	e := next.Widgets[id]
	oldVersion := e.Version
	e.Version, e.Source.Commit = cur.Previous, cur.PreviousCommit
	e.Previous, e.PreviousCommit = "", ""
	e.Granted = Permissions{Network: append([]string(nil), lw.manifest.Network...)}
	if err := saveState(m.statePath(), next); err != nil {
		m.mu.Unlock()
		return Installed{}, err
	}
	m.state = next
	m.loaded[id] = lw
	m.mu.Unlock()
	os.RemoveAll(m.versionDir(id, oldVersion))
	v, _ := m.Get(id)
	return v, nil
}

func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// within reports whether p is inside (or equal to) dir after cleaning.
func within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func isLoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(h)
	return err == nil && ip.IsLoopback()
}
