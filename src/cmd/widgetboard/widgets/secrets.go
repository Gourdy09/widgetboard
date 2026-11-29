package widgets

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"widgetboard/cmd/widgetboard/fsutil"
)

const maxSecretLen = 4096

// secretStore is <data>/secrets.json: server-side values for `secret` settings, keyed by widget id.
// The file is mode 0600 and written atomically. It is NOT encrypted, and nothing may say it is.
// Secrets are never returned by any API and never reach the browser.
type secretStore struct {
	path string
	mu   sync.Mutex
	data map[string]map[string]string
}

type secretsFile struct {
	SchemaVersion int                          `json:"schema_version"`
	Widgets       map[string]map[string]string `json:"widgets"`
}

func newSecretStore(dataDir string) (*secretStore, error) {
	s := &secretStore{path: filepath.Join(dataDir, "secrets.json"), data: map[string]map[string]string{}}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var f secretsFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, errors.New("secrets.json is corrupt: " + err.Error())
	}
	if f.Widgets != nil {
		s.data = f.Widgets
	}
	return s, nil
}

func (s *secretStore) saveLocked() error {
	raw, _ := json.MarshalIndent(secretsFile{1, s.data}, "", "  ")
	return fsutil.WriteFileAtomic(s.path, append(raw, '\n'), 0o600)
}

func validSecretValue(v string) bool {
	if v == "" || len(v) > maxSecretLen {
		return false
	}
	return !strings.ContainsAny(v, "\r\n\x00")
}

func (s *secretStore) Set(id, key, value string) error {
	if !validSecretValue(value) {
		return errors.New("secret must be 1 to 4096 characters with no line breaks")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data[id] == nil {
		s.data[id] = map[string]string{}
	}
	old, had := s.data[id][key]
	s.data[id][key] = value
	if err := s.saveLocked(); err != nil {
		if had {
			s.data[id][key] = old
		} else {
			delete(s.data[id], key)
		}
		return err
	}
	return nil
}

func (s *secretStore) Delete(id, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, had := s.data[id][key]
	if !had {
		return nil
	}
	delete(s.data[id], key)
	if len(s.data[id]) == 0 {
		delete(s.data, id)
	}
	if err := s.saveLocked(); err != nil {
		if s.data[id] == nil {
			s.data[id] = map[string]string{}
		}
		s.data[id][key] = old
		return err
	}
	return nil
}

func (s *secretStore) DeleteWidget(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, had := s.data[id]
	if !had {
		return nil
	}
	delete(s.data, id)
	if err := s.saveLocked(); err != nil {
		s.data[id] = old
		return err
	}
	return nil
}

func (s *secretStore) Get(id, key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[id][key]
	return v, ok
}

// All returns every secret value of one widget (used to scrub responses).
func (s *secretStore) All(id string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.data[id]))
	for _, v := range s.data[id] {
		out = append(out, v)
	}
	return out
}

// Status reports only whether each key is set.
func (s *secretStore) Status(id string, keys map[string]bool) map[string]map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]map[string]bool{}
	for k := range keys {
		_, set := s.data[id][k]
		out[k] = map[string]bool{"set": set}
	}
	return out
}
