package widgets

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"widgetboard/cmd/widgetboard/auth"
)

func newServer(t *testing.T, e *env) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	src, _ := auth.NewStatic("admin", "pw")
	e.m.Register(mux, auth.New(src))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	// no redirects: a redirect would hide what the server actually answered
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestFileServer(t *testing.T) {
	e := newEnv(t)
	e.host.publish("alice.clock", "1.0.0", manifestDoc("alice.clock", "1.0.0"), map[string][]byte{
		"assets/logo.svg": []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
	})
	e.mustInstall("alice.clock", "")
	srv := newServer(t, e)
	base := srv.URL + "/widgets/alice.clock/1.0.0/"

	resp, body := get(t, base+"widget.js")
	if resp.StatusCode != 200 || !strings.Contains(body, "mount") {
		t.Fatalf("widget.js: %d", resp.StatusCode)
	}
	h := resp.Header
	for k, want := range map[string]string{
		"Content-Type":                "text/javascript; charset=utf-8",
		"X-Content-Type-Options":      "nosniff",
		"Cache-Control":               "public, max-age=31536000, immutable",
		"Access-Control-Allow-Origin": "*",
		"Content-Security-Policy":     "sandbox",
	} {
		if h.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, h.Get(k), want)
		}
	}
	if resp, _ := get(t, base+"widget.css"); resp.Header.Get("Content-Type") != "text/css; charset=utf-8" {
		t.Error("css content type")
	}
	if resp, _ := get(t, base+"assets/logo.svg"); resp.StatusCode != 200 || resp.Header.Get("Content-Security-Policy") != "sandbox" {
		t.Error("svg must be served with a sandbox CSP")
	}
	head, _ := http.NewRequest("HEAD", base+"widget.js", nil)
	if r, err := http.DefaultClient.Do(head); err != nil || r.StatusCode != 200 {
		t.Error("HEAD should work")
	}
	if r, err := http.Post(base+"widget.js", "text/plain", nil); err == nil && r.StatusCode == 200 {
		t.Error("POST must not be served the file")
	}

	notFound := map[string]string{
		"other version":          "/widgets/alice.clock/9.9.9/widget.js",
		"unknown widget":         "/widgets/bob.clock/1.0.0/widget.js",
		"unknown file":           "/widgets/alice.clock/1.0.0/nope.js",
		"directory":              "/widgets/alice.clock/1.0.0/assets",
		"dot-dot":                "/widgets/alice.clock/1.0.0/..%2f..%2fstate.json",
		"encoded dot-dot":        "/widgets/alice.clock/1.0.0/%2e%2e/%2e%2e/state.json",
		"double encoded dot-dot": "/widgets/alice.clock/1.0.0/%252e%252e/state.json",
		"backslash":              "/widgets/alice.clock/1.0.0/..%5c..%5cstate.json",
		"hidden":                 "/widgets/alice.clock/1.0.0/.hidden",
		"state file via id":      "/widgets/state.json/1.0.0/x.js",
		"frame name":             "/widgets/alice.clock/1.0.0/_frame",
	}
	for name, p := range notFound {
		if resp, body := get(t, srv.URL+p); resp.StatusCode == 200 || strings.Contains(body, "alice.clock\"") {
			t.Errorf("%s: served (%d)", name, resp.StatusCode)
		}
	}

	// a file type that is not on the allow-list is never served, even if it somehow exists on disk
	os.WriteFile(e.path("alice.clock", "1.0.0", "page.html"), []byte("<script>1</script>"), 0o644)
	if resp, _ := get(t, base+"page.html"); resp.StatusCode != 404 {
		t.Errorf("html served: %d", resp.StatusCode)
	}
	// a symbolic link (placed by something other than the installer) is refused
	os.Symlink(e.path("state.json"), e.path("alice.clock", "1.0.0", "link.json"))
	if resp, body := get(t, base+"link.json"); resp.StatusCode != 404 || strings.Contains(body, "schema_version") {
		t.Errorf("symlink followed: %d", resp.StatusCode)
	}
	os.Symlink("/etc", e.path("alice.clock", "1.0.0", "etc"))
	if resp, _ := get(t, base+"etc/passwd"); resp.StatusCode != 404 {
		t.Errorf("symlinked directory followed: %d", resp.StatusCode)
	}

	e.m.SetEnabled("alice.clock", false)
	if resp, _ := get(t, base+"widget.js"); resp.StatusCode != 404 {
		t.Errorf("disabled widget still served: %d", resp.StatusCode)
	}
}
