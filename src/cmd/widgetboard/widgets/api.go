package widgets

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"widgetboard/cmd/widgetboard/auth"
)

// Register adds the widget routes (spec section 12). Everything that changes state, and everything
// that exposes installation details, goes through a.Require, which enforces the session, the origin
// and the CSRF token. Only the dashboard's own needs are public: the manifest list, widget files and
// the fetch proxy.
func (m *Manager) Register(mux *http.ServeMux, a *auth.Auth) {
	mux.HandleFunc("GET /widgets/{id}/{version}/_frame", m.frameHandler)
	mux.HandleFunc("GET /widgets/{id}/{version}/_runtime.js", m.frameRuntimeHandler)
	mux.HandleFunc("GET /widgets/{id}/{version}/{file...}", m.serveFile)
	mux.HandleFunc("GET /api/widgets", m.listPublic)
	mux.HandleFunc("POST /api/widgets/{id}/fetch", m.fetchHandler)

	mux.HandleFunc("GET /api/modules/registry", a.Require(m.registryHandler))
	mux.HandleFunc("GET /api/widgets/installed", a.Require(m.listAdmin))
	mux.HandleFunc("POST /api/widgets/install", a.Require(m.installHandler))
	mux.HandleFunc("POST /api/widgets/{id}/update", a.Require(m.updateHandler))
	mux.HandleFunc("POST /api/widgets/{id}/rollback", a.Require(m.rollbackHandler))
	mux.HandleFunc("DELETE /api/widgets/{id}", a.Require(m.removeHandler))
	mux.HandleFunc("PUT /api/widgets/{id}/enabled", a.Require(m.enabledHandler))
	mux.HandleFunc("GET /api/widgets/{id}/secrets", a.Require(m.secretsStatusHandler))
	mux.HandleFunc("PUT /api/widgets/{id}/secrets/{key}", a.Require(m.secretSetHandler))
	mux.HandleFunc("DELETE /api/widgets/{id}/secrets/{key}", a.Require(m.secretDeleteHandler))
}

func writeErr(w http.ResponseWriter, err error) {
	var ae *APIError
	if errors.As(err, &ae) {
		body := map[string]any{"error": ae.Message}
		switch d := ae.Details.(type) {
		case map[string]any:
			for k, v := range d {
				body[k] = v
			}
		case nil:
		default:
			body["details"] = d
		}
		writeJSON(w, ae.Status, body)
		return
	}
	log.Printf("widgets: %v", err)
	jsonError(w, http.StatusInternalServerError, "internal error")
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		jsonError(w, http.StatusBadRequest, "bad request")
		return false
	}
	return true
}

func (m *Manager) registryHandler(w http.ResponseWriter, r *http.Request) {
	body, err := m.fetchRegistryBytes()
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	if reg, problems := ParseRegistry(body); reg == nil {
		jsonError(w, http.StatusBadGateway, "registry failed validation: "+strings.Join(problems, "; "))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Write(body)
}

// listPublic is what the dashboard needs to draw cards: the manifests of widgets it may run, and the
// status of the rest so it can draw an explanatory placeholder. It contains nothing secret.
func (m *Manager) listPublic(w http.ResponseWriter, r *http.Request) {
	type entry struct {
		ID       string          `json:"id"`
		Version  string          `json:"version"`
		Status   string          `json:"status"`
		Problem  string          `json:"problem,omitempty"`
		Builtin  bool            `json:"builtin,omitempty"`
		Aliases  []string        `json:"aliases,omitempty"`
		Manifest json.RawMessage `json:"manifest,omitempty"`
	}
	out := []entry{}
	for _, v := range m.List() {
		e := entry{ID: v.ID, Version: v.Version, Status: v.Status, Problem: v.Problem, Builtin: v.Builtin, Aliases: v.Aliases}
		if v.Status == StatusOK {
			e.Manifest = v.Manifest
		}
		out = append(out, e)
	}
	writeJSON(w, http.StatusOK, map[string]any{"api_versions": APIVersions, "host_version": m.cfg.HostVersion, "widgets": out})
}

func (m *Manager) listAdmin(w http.ResponseWriter, r *http.Request) {
	list := m.List()
	type item struct {
		Installed
		Secrets map[string]map[string]bool `json:"secrets,omitempty"`
	}
	out := make([]item, 0, len(list))
	for _, v := range list {
		it := item{Installed: v}
		if keys, aerr := m.secretKeys(v.ID); aerr == nil && len(keys) > 0 {
			it.Secrets = m.secrets.Status(v.ID, keys)
		}
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"widgets": out})
}

type installBody struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Grant   struct {
		Network []string `json:"network"`
	} `json:"grant"`
}

func (m *Manager) installHandler(w http.ResponseWriter, r *http.Request) {
	var b installBody
	if !decodeBody(w, r, &b) {
		return
	}
	if _, exists := m.Get(b.ID); exists {
		jsonError(w, http.StatusConflict, "already installed; use update")
		return
	}
	v, err := m.Install(r.Context(), b.ID, b.Version, b.Grant.Network)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (m *Manager) updateHandler(w http.ResponseWriter, r *http.Request) {
	var b installBody
	if !decodeBody(w, r, &b) {
		return
	}
	id := r.PathValue("id")
	if _, exists := m.Get(id); !exists {
		jsonError(w, http.StatusNotFound, "widget is not installed")
		return
	}
	v, err := m.Install(r.Context(), id, b.Version, b.Grant.Network)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (m *Manager) rollbackHandler(w http.ResponseWriter, r *http.Request) {
	var b installBody
	if !decodeBody(w, r, &b) {
		return
	}
	v, err := m.Rollback(r.PathValue("id"), b.Grant.Network)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (m *Manager) removeHandler(w http.ResponseWriter, r *http.Request) {
	if err := m.Remove(r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Manager) enabledHandler(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeBody(w, r, &b) || b.Enabled == nil {
		if b.Enabled == nil {
			jsonError(w, http.StatusBadRequest, `"enabled" is required`)
		}
		return
	}
	if err := m.SetEnabled(r.PathValue("id"), *b.Enabled); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// secretKeys returns the secret setting keys of an installed widget.
func (m *Manager) secretKeys(id string) (map[string]bool, *APIError) {
	if b := m.builtins[id]; b != nil {
		return b.manifest.SecretKeys, nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	lw := m.loaded[id]
	if lw == nil {
		return nil, &APIError{Status: http.StatusNotFound, Message: "widget is not installed"}
	}
	if lw.manifest == nil {
		return nil, &APIError{Status: http.StatusConflict, Message: "widget is damaged: " + lw.problem}
	}
	return lw.manifest.SecretKeys, nil
}

func (m *Manager) secretsStatusHandler(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	keys, aerr := m.secretKeys(id)
	if aerr != nil {
		writeErr(w, aerr)
		return
	}
	writeJSON(w, http.StatusOK, m.secrets.Status(id, keys)) // { key: { set: bool } } only
}

func (m *Manager) secretSetHandler(w http.ResponseWriter, r *http.Request) {
	id, key := r.PathValue("id"), r.PathValue("key")
	keys, aerr := m.secretKeys(id)
	if aerr != nil {
		writeErr(w, aerr)
		return
	}
	if !keys[key] {
		jsonError(w, http.StatusNotFound, "this widget has no secret setting with that name")
		return
	}
	var b struct {
		Value string `json:"value"`
	}
	if !decodeBody(w, r, &b) {
		return
	}
	if err := m.secrets.Set(id, key, b.Value); err != nil {
		if !validSecretValue(b.Value) {
			jsonError(w, http.StatusBadRequest, err.Error())
		} else {
			writeErr(w, err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Manager) secretDeleteHandler(w http.ResponseWriter, r *http.Request) {
	id, key := r.PathValue("id"), r.PathValue("key")
	keys, aerr := m.secretKeys(id)
	if aerr != nil {
		writeErr(w, aerr)
		return
	}
	if !keys[key] {
		jsonError(w, http.StatusNotFound, "this widget has no secret setting with that name")
		return
	}
	if err := m.secrets.Delete(id, key); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
