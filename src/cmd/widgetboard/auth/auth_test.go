package auth

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPBKDF2Vectors(t *testing.T) {
	// PBKDF2-HMAC-SHA256 test vectors (password="password", salt="salt").
	for _, c := range []struct {
		iter int
		want string
	}{
		{1, "120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b"},
		{2, "ae4d0c95af6b46d32d0adff928f06dd02a303f8ef3c251dfd6e2d85a95474c43"},
		{4096, "c5e478d59288c841aa530db6845c4c8d962893a001ce4e11a4963873aa98134a"},
	} {
		got := hex.EncodeToString(pbkdf2SHA256([]byte("password"), []byte("salt"), c.iter, 32))
		if got != c.want {
			t.Errorf("iter %d: got %s", c.iter, got)
		}
	}
}

func TestVerifyPassword(t *testing.T) {
	rec, err := hashWithIter("correct horse", 2000)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(rec, "correct horse") || VerifyPassword(rec, "wrong") {
		t.Fatal("verify gave the wrong answer")
	}
	for _, bad := range []string{"", "plain", "pbkdf2-sha256$1$aa$bb", "pbkdf2-sha256$99999999$aa$bb", "md5$2000$aa$bb", rec + "$x"} {
		if VerifyPassword(bad, "correct horse") {
			t.Errorf("malformed record %q verified", bad)
		}
	}
}

func testAuth(t *testing.T) (*Auth, *Static) {
	t.Helper()
	rec, _ := hashWithIter("pw-12345678", 1000)
	src := &Static{User: "admin", Record: rec}
	return New(src), src
}

func do(h http.Handler, method, path, body string, hdr map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "wb.local"
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func login(t *testing.T, a *Auth) (*http.Cookie, string) {
	t.Helper()
	w := do(http.HandlerFunc(a.LoginHandler), "POST", "/api/login", `{"username":"admin","password":"pw-12345678"}`, map[string]string{"Origin": "http://wb.local"})
	if w.Code != 204 {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	c := w.Result().Cookies()[0]
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie flags: %+v", c)
	}
	sw := do(http.HandlerFunc(a.SessionHandler), "GET", "/api/session", "", nil, c)
	var s struct {
		Authenticated bool
		CsrfToken     string
	}
	json.Unmarshal(sw.Body.Bytes(), &s)
	if !s.Authenticated || len(s.CsrfToken) < 32 || s.CsrfToken == c.Value {
		t.Fatalf("session: %s", sw.Body)
	}
	return c, s.CsrfToken
}

func TestLoginAndCSRF(t *testing.T) {
	a, _ := testAuth(t)
	cookie, csrf := login(t, a)
	h := a.Require(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	same := map[string]string{"Origin": "http://wb.local"}
	with := func(m map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range same {
			out[k] = v
		}
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	cases := []struct {
		name   string
		method string
		hdr    map[string]string
		cookie *http.Cookie
		want   int
	}{
		{"GET with session needs no token", "GET", nil, cookie, 204},
		{"GET without session", "GET", nil, nil, 401},
		{"PUT without session", "PUT", with(map[string]string{CSRFHeader: csrf}), nil, 401},
		{"PUT with session but no token", "PUT", same, cookie, 403},
		{"PUT with wrong token", "PUT", with(map[string]string{CSRFHeader: "nope"}), cookie, 403},
		{"PUT with token", "PUT", with(map[string]string{CSRFHeader: csrf}), cookie, 204},
		{"Origin: null (sandboxed frame)", "PUT", map[string]string{"Origin": "null", CSRFHeader: csrf}, cookie, 403},
		{"other site", "PUT", map[string]string{"Origin": "http://evil.example", CSRFHeader: csrf}, cookie, 403},
		{"Sec-Fetch-Site cross-site", "PUT", with(map[string]string{"Sec-Fetch-Site": "cross-site", CSRFHeader: csrf}), cookie, 403},
		{"no Origin header, valid token", "PUT", map[string]string{CSRFHeader: csrf}, cookie, 204},
	}
	for _, c := range cases {
		var ck []*http.Cookie
		if c.cookie != nil {
			ck = append(ck, c.cookie)
		}
		if got := do(h, c.method, "/x", "", c.hdr, ck...).Code; got != c.want {
			t.Errorf("%s: got %d want %d", c.name, got, c.want)
		}
	}
}

func TestLoginRefusals(t *testing.T) {
	a, _ := testAuth(t)
	h := http.HandlerFunc(a.LoginHandler)
	if w := do(h, "POST", "/api/login", `{"username":"admin","password":"pw-12345678"}`, map[string]string{"Origin": "null"}); w.Code != 403 {
		t.Errorf("Origin null login: %d", w.Code)
	}
	if w := do(h, "POST", "/api/login", `{"username":"admin","password":"bad"}`, nil); w.Code != 401 {
		t.Errorf("wrong password: %d", w.Code)
	}
	if w := do(h, "POST", "/api/login", `{"username":"root","password":"pw-12345678"}`, nil); w.Code != 401 {
		t.Errorf("wrong user: %d", w.Code)
	}
	if w := do(h, "GET", "/api/login", ``, nil); w.Code != 405 {
		t.Errorf("GET login: %d", w.Code)
	}
}

func TestPasswordChangeEndsSessions(t *testing.T) {
	a, src := testAuth(t)
	cookie, _ := login(t, a)
	if !a.Valid(requestWith(cookie)) {
		t.Fatal("session should be valid")
	}
	src.Record, _ = hashWithIter("new-password-1", 1000)
	if a.Valid(requestWith(cookie)) {
		t.Fatal("session survived a password change")
	}
}

func requestWith(c *http.Cookie) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(c)
	return r
}

func TestFileSourceReloads(t *testing.T) {
	dir := t.TempDir()
	src := NewFileSource(dir)
	if _, err := src.Current(); err != ErrNoCredentials {
		t.Fatalf("want ErrNoCredentials, got %v", err)
	}
	if err := SaveCredentials(dir, "pi", "first-password"); err != nil {
		t.Fatal(err)
	}
	c1, err := src.Current()
	if err != nil || c1.User != "pi" || !VerifyPassword(c1.Record, "first-password") {
		t.Fatalf("%+v %v", c1, err)
	}
	if strings.Contains(c1.Record, "first-password") {
		t.Fatal("record contains the password")
	}
	if err := SaveCredentials(dir, "pi", "second-password"); err != nil {
		t.Fatal(err)
	}
	c2, _ := src.Current()
	if !VerifyPassword(c2.Record, "second-password") {
		t.Fatal("source did not pick up the new file")
	}
}
