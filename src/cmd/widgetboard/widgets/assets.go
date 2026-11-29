package widgets

import (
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
	base := m.versionDir(id, version)
	full := filepath.Join(base, filepath.FromSlash(file))
	if !within(base, full) {
		http.NotFound(w, r)
		return
	}
	// Refuse symbolic links anywhere on the way: the resolved path must still be inside the package.
	resolvedBase, err1 := filepath.EvalSymlinks(base)
	resolved, err2 := filepath.EvalSymlinks(full)
	if err1 != nil || err2 != nil || !within(resolvedBase, resolved) || resolved != filepath.Join(resolvedBase, filepath.FromSlash(file)) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(resolved)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("Access-Control-Allow-Origin", "*") // public static assets; required by module scripts in a sandboxed frame
	// If one of these files is ever opened as a top-level page (an SVG, say), it must not run with
	// this server's origin or be able to run scripts.
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	if r.Method == http.MethodHead {
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = copyN(w, f)
}

func copyN(w http.ResponseWriter, f *os.File) (int64, error) {
	buf := make([]byte, 32<<10)
	var total int64
	for {
		n, err := f.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return total, werr
			}
			total += int64(n)
		}
		if err != nil {
			return total, nil
		}
	}
}
