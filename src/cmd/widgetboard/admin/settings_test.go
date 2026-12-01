package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"widgetboard/cmd/widgetboard/auth"
)

func setup(t *testing.T) (*httptest.Server, string, *auth.FileSource) {
	dir := t.TempDir()
	fallback, _ := auth.NewStatic("admin", "start-password-1")
	file := auth.NewFileSource(dir)
	a := auth.New(auth.Layered{File: file, Fallback: fallback})
	mux := http.NewServeMux()
	mux.HandleFunc("/api/login", a.LoginHandler)
	mux.HandleFunc("/api/session", a.SessionHandler)
	mux.HandleFunc("/api/admin/password", PasswordHandler(a, dir))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, dir, file
}

func login(t *testing.T, base, user, pass string) (*http.Cookie, string) {
	body, _ := json.Marshal(map[string]string{"username": user, "password": pass})
	r, _ := http.NewRequest("POST", base+"/api/login", bytes.NewReader(body))
	r.Header.Set("Origin", base)
	resp, err := http.DefaultClient.Do(r)
	if err != nil || resp.StatusCode != 204 {
		t.Fatalf("login %s: %v %v", pass, err, resp)
	}
	c := resp.Cookies()[0]
	r2, _ := http.NewRequest("GET", base+"/api/session", nil)
	r2.AddCookie(c)
	resp2, _ := http.DefaultClient.Do(r2)
	var s struct{ CsrfToken string }
	json.NewDecoder(resp2.Body).Decode(&s)
	return c, s.CsrfToken
}

func change(t *testing.T, base string, c *http.Cookie, csrf, cur, next string) int {
	body, _ := json.Marshal(map[string]string{"current": cur, "new": next})
	r, _ := http.NewRequest("POST", base+"/api/admin/password", bytes.NewReader(body))
	r.Header.Set("Origin", base)
	if csrf != "" {
		r.Header.Set(auth.CSRFHeader, csrf)
	}
	if c != nil {
		r.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

func TestPasswordChange(t *testing.T) {
	srv, dir, file := setup(t)
	if change(t, srv.URL, nil, "", "start-password-1", "a-new-password") != 401 {
		t.Error("anonymous change allowed")
	}
	cookie, csrf := login(t, srv.URL, "admin", "start-password-1")
	if change(t, srv.URL, cookie, "", "start-password-1", "a-new-password") != 403 {
		t.Error("change without a CSRF token allowed")
	}
	if got := change(t, srv.URL, cookie, csrf, "wrong-password", "a-new-password"); got != 403 {
		t.Errorf("wrong current password: %d", got)
	}
	if got := change(t, srv.URL, cookie, csrf, "start-password-1", "short"); got != 422 {
		t.Errorf("weak new password: %d", got)
	}
	if auth.Exists(dir) {
		t.Fatal("a refused change wrote admin.json")
	}
	if got := change(t, srv.URL, cookie, csrf, "start-password-1", "a-new-password"); got != 204 {
		t.Fatalf("change: %d", got)
	}
	cur, err := file.Current()
	if err != nil || cur.User != "admin" || !auth.VerifyPassword(cur.Record, "a-new-password") {
		t.Fatalf("admin.json: %+v %v", cur, err)
	}
	// the old session is over, the old password no longer works, the new one does
	r, _ := http.NewRequest("GET", srv.URL+"/api/session", nil)
	r.AddCookie(cookie)
	resp, _ := http.DefaultClient.Do(r)
	var s struct{ Authenticated bool }
	json.NewDecoder(resp.Body).Decode(&s)
	if s.Authenticated {
		t.Error("the session survived a password change")
	}
	body, _ := json.Marshal(map[string]string{"username": "admin", "password": "start-password-1"})
	if resp, _ := http.Post(srv.URL+"/api/login", "application/json", bytes.NewReader(body)); resp.StatusCode != 401 {
		t.Errorf("old password still works: %d", resp.StatusCode)
	}
	login(t, srv.URL, "admin", "a-new-password")
}
