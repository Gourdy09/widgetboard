package widgets

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

const testRepo = "Gourdy09/widgetboard-widgets"

// fakeHost plays the marketplace: it serves registry.json and the package files by commit.
type fakeHost struct {
	mu      sync.Mutex
	entries map[string]*RegistryEntry
	files   map[string]map[string][]byte // url path -> content (set per commit/path/file)
	tamper  map[string][]byte            // url path -> content served instead
	hits    int
	srv     *httptest.Server
}

func newFakeHost(t *testing.T) *fakeHost {
	h := &fakeHost{entries: map[string]*RegistryEntry{}, files: map[string]map[string][]byte{}, tamper: map[string][]byte{}}
	h.srv = httptest.NewServer(http.HandlerFunc(h.serve))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *fakeHost) serve(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hits++
	if r.URL.Path == "/registry.json" {
		var reg Registry
		reg.SchemaVersion, reg.Name, reg.Description, reg.Repo = 1, "Test", "test registry", testRepo
		ids := make([]string, 0, len(h.entries))
		for id := range h.entries {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		reg.Widgets = []RegistryEntry{}
		for _, id := range ids {
			reg.Widgets = append(reg.Widgets, *h.entries[id])
		}
		json.NewEncoder(w).Encode(reg)
		return
	}
	if data, ok := h.tamper[r.URL.Path]; ok {
		w.Write(data)
		return
	}
	for _, files := range h.files {
		if data, ok := files[r.URL.Path]; ok {
			w.Write(data)
			return
		}
	}
	http.NotFound(w, r)
}

func manifestDoc(id, version string, mods ...func(map[string]any)) map[string]any {
	m := map[string]any{
		"schema_version": 1, "id": id, "name": "Test " + id, "version": version, "description": "d", "author": "alice",
		"license": "MIT", "category": "other", "requires": map[string]any{"api": 1}, "entry": "widget.js",
		"styles": "widget.css", "size": map[string]any{"default": []any{2, 1}},
	}
	for _, f := range mods {
		f(m)
	}
	return m
}

func network(hosts ...string) func(map[string]any) {
	return func(m map[string]any) {
		l := make([]any, len(hosts))
		for i, h := range hosts {
			l[i] = h
		}
		m["permissions"] = map[string]any{"network": l}
	}
}

func withSecret(key string) func(map[string]any) {
	return func(m map[string]any) {
		m["settings"] = map[string]any{key: map[string]any{"type": "secret", "label": "Key"}}
	}
}

func withAliases(a ...string) func(map[string]any) {
	return func(m map[string]any) {
		l := make([]any, len(a))
		for i, x := range a {
			l[i] = x
		}
		m["aliases"] = l
	}
}

// publish adds a version whose registry entry is derived from the files, so it is self-consistent.
// Tests that want an inconsistent entry change it afterwards through edit.
func (h *fakeHost) publish(id, version string, manifest map[string]any, extra map[string][]byte) *RegistryVersion {
	files := map[string][]byte{"widget.js": []byte("export default { mount() {} };\n"), "widget.css": []byte(".x{}\n")}
	raw, _ := json.Marshal(manifest)
	files["manifest.json"] = raw
	for k, v := range extra {
		files[k] = v
	}
	return h.publishFiles(id, version, manifest, files)
}

func (h *fakeHost) publishFiles(id, version string, manifest map[string]any, files map[string][]byte) *RegistryVersion {
	h.mu.Lock()
	defer h.mu.Unlock()
	sum := sha1.Sum([]byte(id + "@" + version))
	commit := hex.EncodeToString(sum[:])
	parts := strings.SplitN(id, ".", 2)
	dir := "widgets/" + parts[0] + "/" + parts[1]
	rv := RegistryVersion{Version: version, Commit: commit, Path: dir, Published: "2026-01-01"}
	if req, ok := manifest["requires"].(map[string]any); ok {
		rv.Requires.API = req["api"].(int)
		if s, ok := req["min_widgetboard"].(string); ok {
			rv.Requires.MinWidgetBoard = s
		}
	}
	if a, ok := manifest["aliases"].([]any); ok {
		for _, x := range a {
			rv.Aliases = append(rv.Aliases, x.(string))
		}
	}
	if p, ok := manifest["permissions"].(map[string]any); ok {
		for _, x := range p["network"].([]any) {
			rv.Permissions.Network = append(rv.Permissions.Network, x.(string))
		}
	}
	served := map[string][]byte{}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		d := files[n]
		s := sha256.Sum256(d)
		size := len(d)
		if size == 0 {
			size = 1 // the registry schema forbids size 0; the download will then fail, which is also a valid test
		}
		rv.Files = append(rv.Files, RegistryFile{Path: n, SHA256: hex.EncodeToString(s[:]), Size: size})
		served["/"+testRepo+"/"+commit+"/"+dir+"/"+n] = d
	}
	h.files[id+"@"+version] = served
	e := h.entries[id]
	if e == nil {
		e = &RegistryEntry{ID: id, Name: "Test " + id, Description: "d", Author: "alice", Category: "other"}
		h.entries[id] = e
	}
	e.Versions = append(e.Versions, rv)
	e.Latest = latestOf(e)
	return &e.Versions[len(e.Versions)-1]
}

func latestOf(e *RegistryEntry) string {
	best := ""
	for _, v := range e.Versions {
		if !v.Yanked && (best == "" || CompareSemver(v.Version, best) > 0) {
			best = v.Version
		}
	}
	return best
}

func (h *fakeHost) edit(f func()) { h.mu.Lock(); f(); h.mu.Unlock() }

func (h *fakeHost) yank(id, version string) {
	h.edit(func() {
		e := h.entries[id]
		for i := range e.Versions {
			if e.Versions[i].Version == version {
				e.Versions[i].Yanked = true
			}
		}
		e.Latest = latestOf(e)
	})
}

type env struct {
	t    *testing.T
	dir  string
	host *fakeHost
	m    *Manager
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), host: newFakeHost(t)}
	e.reopen()
	return e
}

// reopen builds a fresh Manager over the same data directory (what a restart does).
func (e *env) reopen() {
	e.t.Helper()
	m, err := New(Config{DataDir: e.dir, HostVersion: "1.2.0", RegistryURL: e.host.srv.URL + "/registry.json", RawBase: e.host.srv.URL})
	if err != nil {
		e.t.Fatal(err)
	}
	m.allowHTTP = true
	e.m = m
}

func (e *env) install(id, version string, grant ...string) (Installed, error) {
	return e.m.Install(testCtx(), id, version, grant)
}

func (e *env) mustInstall(id, version string, grant ...string) Installed {
	e.t.Helper()
	v, err := e.install(id, version, grant...)
	if err != nil {
		e.t.Fatalf("install %s@%s: %v", id, version, err)
	}
	return v
}

func (e *env) path(parts ...string) string {
	return filepath.Join(append([]string{e.dir, "widgets"}, parts...)...)
}

func (e *env) exists(parts ...string) bool {
	_, err := os.Stat(e.path(parts...))
	return err == nil
}

func (e *env) noStagingLeft() {
	e.t.Helper()
	entries, _ := os.ReadDir(e.path(".staging"))
	if len(entries) > 0 {
		e.t.Errorf("staging folder not cleaned up: %v", entries)
	}
}

func apiStatus(err error) int {
	if ae, ok := err.(*APIError); ok {
		return ae.Status
	}
	return -1
}

var fixedNow = time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
