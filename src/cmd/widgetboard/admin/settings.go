package admin

import (
	"encoding/json"
	"net/http"

	"widgetboard/cmd/widgetboard/auth"
)

// PasswordHandler is POST /api/admin/password { "current", "new" }. It needs a signed-in admin with a
// CSRF token and the current password. It writes <data>/admin.json, which every later login (and every
// existing session) is checked against, so the change ends all sessions, including this one.
func PasswordHandler(a *auth.Auth, dataDir string) http.HandlerFunc {
	fail := func(w http.ResponseWriter, status int, msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}
	return a.Require(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			fail(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var body struct {
			Current string `json:"current"`
			New     string `json:"new"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			fail(w, http.StatusBadRequest, "bad request")
			return
		}
		ok, busy := a.CheckCurrent(body.Current)
		if busy {
			fail(w, http.StatusTooManyRequests, "too many attempts, try again shortly")
			return
		}
		if !ok {
			fail(w, http.StatusForbidden, "the current password is wrong")
			return
		}
		user := a.User()
		if err := auth.CheckPassword(user, body.New); err != nil {
			fail(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
		if err := auth.SaveCredentials(dataDir, user, body.New); err != nil {
			fail(w, http.StatusInternalServerError, "could not save the new password")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
