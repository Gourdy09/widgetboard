package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	sessionCookie = "wb_session"
	sessionTTL    = 12 * time.Hour
	// CSRFHeader carries the per-session token on every state-changing admin request.
	CSRFHeader = "X-CSRF-Token"
)

// Auth is one admin login with in-memory sessions.
//
// Browsers send the session cookie on any same-site request, including ones made by widget code
// running on the dashboard page, so a cookie alone never authorises a state-changing request: those
// also need the session's CSRF token (only readable through GET /api/session, which requires the
// cookie) and an Origin that is this server. Requests with `Origin: null` (sandboxed frames) or from
// another site are refused.
type Auth struct {
	src CredentialSource

	mu       sync.Mutex
	sessions map[string]*session

	logins chan struct{} // limits concurrent (deliberately slow) password checks
}

// CredentialSource is an alias so callers can write auth.CredentialSource.
type CredentialSource = Source

type session struct {
	exp  time.Time
	csrf string
	cred string // the credentials the session was created with; a password change ends the session
}

func New(src Source) *Auth {
	return &Auth{src: src, sessions: map[string]*session{}, logins: make(chan struct{}, 2)}
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func credKey(c Credentials) string { return c.User + "\x00" + c.Record }

// newSession returns the cookie value (the session's key) and the session itself.
func (a *Auth) newSession(c Credentials) (string, *session) {
	s := &session{exp: time.Now().Add(sessionTTL), csrf: randomToken(), cred: credKey(c)}
	key := randomToken()
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for t, old := range a.sessions { // drop expired sessions as we go
		if now.After(old.exp) {
			delete(a.sessions, t)
		}
	}
	a.sessions[key] = s
	return key, s
}

func (a *Auth) lookup(r *http.Request) *session {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	cur, err := a.src.Current()
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[c.Value]
	if !ok || time.Now().After(s.exp) || err != nil || s.cred != credKey(cur) {
		delete(a.sessions, c.Value)
		return nil
	}
	return s
}

// Valid reports whether the request carries a live admin session. It says nothing about CSRF; use
// Authorize or Require for anything that changes state.
func (a *Auth) Valid(r *http.Request) bool { return a.lookup(r) != nil }

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// SameOrigin reports whether a request came from a page of this server. A missing Origin is allowed
// (non-browser clients); the literal "null" (sandboxed frames, some redirects) and any other host
// are not. Sec-Fetch-Site, when a browser sends it, must not say cross-site.
func SameOrigin(r *http.Request) bool {
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
		return false
	}
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && u.Host != "" && u.Host == r.Host
}

// Authorize checks the session and, for state-changing methods, the origin and CSRF token. On failure
// it writes the error response and returns false.
func (a *Auth) Authorize(w http.ResponseWriter, r *http.Request) bool {
	s := a.lookup(r)
	if s == nil {
		http.Error(w, "sign in required", http.StatusUnauthorized)
		return false
	}
	if !safeMethod(r.Method) {
		if !SameOrigin(r) {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return false
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get(CSRFHeader)), []byte(s.csrf)) != 1 {
			http.Error(w, "missing or invalid CSRF token", http.StatusForbidden)
			return false
		}
	}
	return true
}

// Require wraps a handler so it only runs for a signed-in admin (with CSRF checks on writes).
func (a *Auth) Require(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.Authorize(w, r) {
			next(w, r)
		}
	}
}

func (a *Auth) LoginHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !SameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	select {
	case a.logins <- struct{}{}:
		defer func() { <-a.logins }()
	default:
		http.Error(w, "too many sign-in attempts, try again shortly", http.StatusTooManyRequests)
		return
	}
	cur, err := a.src.Current()
	if err != nil {
		http.Error(w, "admin login is not configured; run `setup init`", http.StatusServiceUnavailable)
		return
	}
	// Always verify the password so a wrong user name costs the same as a wrong password.
	passOK := VerifyPassword(cur.Record, body.Password)
	if !(passOK && userEqual(body.Username, cur.User)) {
		time.Sleep(600 * time.Millisecond) // slow down guessing
		http.Error(w, "wrong username or password", http.StatusUnauthorized)
		return
	}
	token, _ := a.newSession(cur)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil,
		MaxAge:   int(sessionTTL.Seconds()),
	})
	w.WriteHeader(http.StatusNoContent)
}

func (a *Auth) LogoutHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || !SameOrigin(r) {
		http.Error(w, "not allowed", http.StatusForbidden)
		return
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.mu.Lock()
		delete(a.sessions, c.Value)
		a.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1, HttpOnly: true})
	w.WriteHeader(http.StatusNoContent)
}

// SessionHandler tells the admin page whether it is signed in and hands it the CSRF token.
func (a *Auth) SessionHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if s := a.lookup(r); s != nil {
		cur, _ := a.src.Current()
		json.NewEncoder(w).Encode(map[string]any{"authenticated": true, "user": cur.User, "csrfToken": s.csrf})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"authenticated": false})
}

// CheckCurrent reports whether password is the current admin password. It shares the login's
// concurrency limit and slows down failures, because it is just as good for guessing.
func (a *Auth) CheckCurrent(password string) (ok bool, tooBusy bool) {
	select {
	case a.logins <- struct{}{}:
		defer func() { <-a.logins }()
	default:
		return false, true
	}
	cur, err := a.src.Current()
	if err != nil {
		return false, false
	}
	if VerifyPassword(cur.Record, password) {
		return true, false
	}
	time.Sleep(600 * time.Millisecond)
	return false, false
}

// User returns the current admin user name.
func (a *Auth) User() string {
	cur, _ := a.src.Current()
	return cur.User
}
