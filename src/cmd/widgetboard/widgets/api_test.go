package widgets

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"widgetboard/cmd/widgetboard/auth"
)

type apiClient struct {
	t      *testing.T
	base   string
	cookie *http.Cookie
	csrf   string
}

func (c *apiClient) do(method, path string, body any, hdr ...string) (int, string) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r, _ := http.NewRequest(method, c.base+path, rd)
	r.Header.Set("Origin", c.base)
	if c.cookie != nil {
		r.AddCookie(c.cookie)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i+1] == "-" {
			r.Header.Del(hdr[i])
		} else {
			r.Header.Set(hdr[i], hdr[i+1])
		}
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// admin performs a state-changing call with the session cookie and the CSRF token.
func (c *apiClient) admin(method, path string, body any) (int, string) {
	c.t.Helper()
	return c.do(method, path, body, auth.CSRFHeader, c.csrf)
}

func newAPI(t *testing.T) (*apiClient, *env) {
	e := newEnv(t)
	rec, _ := auth.NewStatic("admin", "pw-12345678")
	a := auth.New(rec)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/login", a.LoginHandler)
	mux.HandleFunc("/api/session", a.SessionHandler)
	e.m.Register(mux, a)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &apiClient{t: t, base: srv.URL}, e
}

func (c *apiClient) login() {
	c.t.Helper()
	b, _ := json.Marshal(map[string]string{"username": "admin", "password": "pw-12345678"})
	r, _ := http.NewRequest("POST", c.base+"/api/login", bytes.NewReader(b))
	r.Header.Set("Origin", c.base)
	resp, err := http.DefaultClient.Do(r)
	if err != nil || resp.StatusCode != 204 {
		c.t.Fatalf("login failed: %v %v", err, resp)
	}
	c.cookie = resp.Cookies()[0]
	_, body := c.do("GET", "/api/session", nil)
	var s struct{ CsrfToken string }
	json.Unmarshal([]byte(body), &s)
	c.csrf = s.CsrfToken
}

func TestAdminRoutesAreProtected(t *testing.T) {
	c, e := newAPI(t)
	e.host.publish("alice.weather", "1.0.0", manifestDoc("alice.weather", "1.0.0", withSecret("apiKey")), nil)
	e.mustInstall("alice.weather", "")

	routes := []struct{ method, path string }{
		{"GET", "/api/modules/registry"}, {"GET", "/api/widgets/installed"}, {"POST", "/api/widgets/install"},
		{"POST", "/api/widgets/alice.weather/update"}, {"POST", "/api/widgets/alice.weather/rollback"},
		{"DELETE", "/api/widgets/alice.weather"}, {"PUT", "/api/widgets/alice.weather/enabled"},
		{"GET", "/api/widgets/alice.weather/secrets"}, {"PUT", "/api/widgets/alice.weather/secrets/apiKey"},
		{"DELETE", "/api/widgets/alice.weather/secrets/apiKey"},
	}
	for _, r := range routes {
		if status, _ := c.do(r.method, r.path, map[string]any{"id": "alice.weather", "enabled": false, "value": "x"}); status != 401 {
			t.Errorf("%s %s without a session: %d", r.method, r.path, status)
		}
	}
	c.login()
	for _, r := range routes {
		if r.method == "GET" {
			continue
		}
		body := map[string]any{"id": "alice.weather", "enabled": false, "value": "x"}
		if status, _ := c.do(r.method, r.path, body); status != 403 {
			t.Errorf("%s %s with a session but no CSRF token: %d", r.method, r.path, status)
		}
		if status, _ := c.do(r.method, r.path, body, auth.CSRFHeader, c.csrf, "Origin", "null"); status != 403 {
			t.Errorf("%s %s with Origin: null: %d", r.method, r.path, status)
		}
		if status, _ := c.do(r.method, r.path, body, auth.CSRFHeader, c.csrf, "Origin", "http://evil.example"); status != 403 {
			t.Errorf("%s %s from another site: %d", r.method, r.path, status)
		}
	}
	if v, _ := e.m.Get("alice.weather"); !v.Enabled {
		t.Fatal("a refused request changed state")
	}
	if status, _ := c.do("GET", "/api/widgets/installed", nil); status != 200 {
		t.Errorf("admin GET with a session: %d", status)
	}
}

func TestAdminLifecycleOverHTTP(t *testing.T) {
	c, e := newAPI(t)
	e.host.publish("alice.weather", "1.0.0", manifestDoc("alice.weather", "1.0.0", network("api.a.com"), withSecret("apiKey")), nil)
	e.host.publish("alice.weather", "1.1.0", manifestDoc("alice.weather", "1.1.0", network("api.a.com"), withSecret("apiKey")), nil)
	c.login()

	if status, body := c.admin("GET", "/api/modules/registry", nil); status != 200 || !strings.Contains(body, "alice.weather") {
		t.Fatalf("registry: %d %s", status, body)
	}
	status, body := c.admin("POST", "/api/widgets/install", map[string]any{"id": "alice.weather", "version": "1.0.0"})
	if status != 409 || !strings.Contains(body, "needs_approval") || !strings.Contains(body, "api.a.com") {
		t.Fatalf("install without grant: %d %s", status, body)
	}
	if status, body = c.admin("POST", "/api/widgets/install", map[string]any{"id": "alice.weather", "version": "1.0.0", "grant": map[string]any{"network": []string{"api.a.com"}}}); status != 200 {
		t.Fatalf("install: %d %s", status, body)
	}
	if status, _ = c.admin("POST", "/api/widgets/install", map[string]any{"id": "alice.weather"}); status != 409 {
		t.Errorf("installing twice: %d", status)
	}
	if status, _ = c.admin("POST", "/api/widgets/install", map[string]any{"id": "alice.weather", "bogus": 1}); status != 400 {
		t.Errorf("unknown field: %d", status)
	}

	// public list: manifest for runnable widgets, no secrets, no admin detail
	_, pub := c.do("GET", "/api/widgets", nil, "Cookie", "-")
	if !strings.Contains(pub, `"manifest"`) || strings.Contains(pub, "granted") || strings.Contains(pub, "commit") {
		t.Errorf("public list: %s", pub)
	}

	// secrets: set, report, never return the value
	const value = "TOP-SECRET-VALUE-42"
	if status, _ = c.admin("PUT", "/api/widgets/alice.weather/secrets/apiKey", map[string]string{"value": value}); status != 204 {
		t.Fatalf("set secret: %d", status)
	}
	if status, _ = c.admin("PUT", "/api/widgets/alice.weather/secrets/nope", map[string]string{"value": value}); status != 404 {
		t.Errorf("undeclared secret key: %d", status)
	}
	if status, _ = c.admin("PUT", "/api/widgets/alice.weather/secrets/apiKey", map[string]string{"value": "a\nb"}); status != 400 {
		t.Errorf("secret with a line break: %d", status)
	}
	_, st := c.admin("GET", "/api/widgets/alice.weather/secrets", nil)
	if st != "{\"apiKey\":{\"set\":true}}\n" {
		t.Errorf("secret status: %q", st)
	}
	for _, path := range []string{"/api/widgets", "/api/widgets/installed", "/api/widgets/alice.weather/secrets", "/api/modules/registry", "/api/session"} {
		if _, body := c.admin("GET", path, nil); strings.Contains(body, value) {
			t.Errorf("%s returned the secret", path)
		}
	}
	if fi, err := os.Stat(e.dir + "/secrets.json"); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("secrets.json: %v %v", err, fi)
	}
	if data, _ := os.ReadFile(e.dir + "/secrets.json"); !strings.Contains(string(data), value) {
		t.Log("note: secrets.json is plain text by design; it is not encrypted")
	}
	if _, body := c.admin("GET", "/api/widgets/installed", nil); !strings.Contains(body, `"secrets":{"apiKey":{"set":true}}`) {
		t.Errorf("installed list should say the key is set: %s", body)
	}
	if status, _ = c.admin("DELETE", "/api/widgets/alice.weather/secrets/apiKey", nil); status != 204 {
		t.Errorf("delete secret: %d", status)
	}
	if _, st = c.admin("GET", "/api/widgets/alice.weather/secrets", nil); st != "{\"apiKey\":{\"set\":false}}\n" {
		t.Errorf("after delete: %q", st)
	}

	if status, _ = c.admin("PUT", "/api/widgets/alice.weather/enabled", map[string]any{}); status != 400 {
		t.Errorf("enabled is required: %d", status)
	}
	if status, _ = c.admin("PUT", "/api/widgets/alice.weather/enabled", map[string]any{"enabled": false}); status != 204 {
		t.Errorf("disable: %d", status)
	}
	_, pub = c.do("GET", "/api/widgets", nil)
	if strings.Contains(pub, `"manifest"`) || !strings.Contains(pub, `"disabled"`) {
		t.Errorf("a disabled widget has no manifest in the public list: %s", pub)
	}
	c.admin("PUT", "/api/widgets/alice.weather/enabled", map[string]any{"enabled": true})

	if status, body = c.admin("POST", "/api/widgets/alice.weather/update", map[string]any{}); status != 200 || !strings.Contains(body, `"1.1.0"`) {
		t.Fatalf("update: %d %s", status, body)
	}
	if status, body = c.admin("POST", "/api/widgets/alice.weather/rollback", map[string]any{}); status != 200 || !strings.Contains(body, `"version":"1.0.0"`) {
		t.Fatalf("rollback: %d %s", status, body)
	}
	if status, _ = c.admin("POST", "/api/widgets/ghost.nothing/update", map[string]any{}); status != 404 {
		t.Errorf("update of unknown widget: %d", status)
	}
	if status, _ = c.admin("DELETE", "/api/widgets/alice.weather", nil); status != 204 {
		t.Errorf("remove: %d", status)
	}
	if status, _ = c.admin("DELETE", "/api/widgets/alice.weather", nil); status != 404 {
		t.Errorf("remove twice: %d", status)
	}
}
