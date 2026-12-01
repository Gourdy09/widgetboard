package widgets

import (
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
)

var contentTypes = map[string]string{
	".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".json": "application/json",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".webp": "image/webp",
	".woff2": "font/woff2", ".md": "text/plain; charset=utf-8", ".txt": "text/plain; charset=utf-8",
}

// serveFile serves GET /widgets/{id}/{version}/{file...} (spec section 3): only files of an enabled,
// compatible widget's active version, from inside its package folder, with immutable caching.
func (m *Manager) serveFile(w http.ResponseWriter, r *http.Request) {
	id, version, file := r.PathValue("id"), r.PathValue("version"), r.PathValue("file")
	if !reID.MatchString(id) || !reSemver.MatchString(version) || !reFilePath.MatchString(file) {
		http.NotFound(w, r)
		return
	}
	ctype, ok := contentTypes[path.Ext(file)]
	if active, isActive := m.activeVersion(id); !ok || !isActive || active != version {
		http.NotFound(w, r)
		return
	}
	rc, size, ok := m.openPackageFile(id, version, file)
	if !ok {
		http.NotFound(w, r)
		return
	}
	defer rc.Close()
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("Access-Control-Allow-Origin", "*") // public static assets; required by module scripts in a sandboxed frame
	// If one of these files is ever opened as a top-level page (an SVG, say), it must not run with
	// this server's origin or be able to run scripts.
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Content-Length", strconv.FormatInt(size, 10))
	if r.Method == http.MethodHead {
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

// openPackageFile opens one file of a widget package: from the embedded tree for a built-in widget, from
// <data>/widgets/<id>/<version>/ for an installed one. Symbolic links anywhere on the way are refused.
func (m *Manager) openPackageFile(id, version, file string) (io.ReadCloser, int64, bool) {
	if b := m.builtins[id]; b != nil {
		f, err := b.files.Open(file)
		if err != nil {
			return nil, 0, false
		}
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			f.Close()
			return nil, 0, false
		}
		return f, st.Size(), true
	}
	base := m.versionDir(id, version)
	full := filepath.Join(base, filepath.FromSlash(file))
	if !within(base, full) {
		return nil, 0, false
	}
	resolvedBase, err1 := filepath.EvalSymlinks(base)
	resolved, err2 := filepath.EvalSymlinks(full)
	if err1 != nil || err2 != nil || !within(resolvedBase, resolved) || resolved != filepath.Join(resolvedBase, filepath.FromSlash(file)) {
		return nil, 0, false
	}
	f, err := os.Open(resolved)
	if err != nil {
		return nil, 0, false
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, 0, false
	}
	return f, st.Size(), true
}

// frameCSP is the policy of every widget frame document (spec section 8, requirement 4). `sandbox
// allow-scripts` is in the header as well as on the iframe because a frame URL opened directly as a
// page would otherwise run with this server's origin (test 7 in the spec). connect-src 'none' means the
// widget cannot make any network request itself; everything goes through the host's bridge.
const frameCSP = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; " +
	"font-src 'self'; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'; sandbox allow-scripts"

// frameHandler serves GET /widgets/{id}/{version}/_frame: the document an installed widget runs in. The
// name cannot clash with a package file (file names may not start with an underscore). Built-in widgets
// run in the page and have no frame.
func (m *Manager) frameHandler(w http.ResponseWriter, r *http.Request) {
	id, version := r.PathValue("id"), r.PathValue("version")
	if !reID.MatchString(id) || !reSemver.MatchString(version) || m.builtins[id] != nil {
		http.NotFound(w, r)
		return
	}
	active, ok := m.activeVersion(id)
	mf, _, ok2 := m.active(id)
	if !ok || !ok2 || active != version {
		http.NotFound(w, r)
		return
	}
	base := "/widgets/" + id + "/" + version + "/"
	css := ""
	if mf.Styles != "" {
		css = `<link rel="stylesheet" href="` + base + mf.Styles + `">` + "\n"
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", frameCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-cache")
	// id, version and the style path were validated against strict patterns, so they need no escaping.
	io.WriteString(w, "<!doctype html>\n<html><head><meta charset=\"utf-8\">\n"+
		"<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n"+css+
		"<script type=\"module\" src=\""+base+"_runtime.js\"></script>\n</head><body></body></html>\n")
}

// frameRuntimeHandler serves the host-owned code that runs inside every frame. It is part of
// WidgetBoard, not of any package; it is served under the widget URL space (with CORS, like widget
// files) because a sandboxed frame has an opaque origin and cannot load scripts any other way.
func (m *Manager) frameRuntimeHandler(w http.ResponseWriter, r *http.Request) {
	if m.cfg.Static == nil || !reID.MatchString(r.PathValue("id")) || m.builtins[r.PathValue("id")] != nil {
		http.NotFound(w, r)
		return
	}
	if _, ok := m.activeVersion(r.PathValue("id")); !ok {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(m.cfg.Static, "js/frame/frameRuntime.js")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/javascript; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-cache")
	h.Set("Access-Control-Allow-Origin", "*")
	w.Write(data)
}
