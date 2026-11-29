package widgets

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"

	"widgetboard/cmd/widgetboard/fsutil"
)

// State is <data>/widgets/state.json (spec section 11.3): which widgets are installed and how.
type State struct {
	SchemaVersion int                         `json:"schema_version"`
	Widgets       map[string]*InstalledWidget `json:"widgets"`
}

type InstalledWidget struct {
	Version        string      `json:"version"`
	Previous       string      `json:"previous,omitempty"`
	PreviousCommit string      `json:"previous_commit,omitempty"`
	Enabled        bool        `json:"enabled"`
	InstalledAt    string      `json:"installed_at"`
	Source         Source      `json:"source"`
	Granted        Permissions `json:"granted"`
}

type Source struct {
	Commit string `json:"commit"`
}

func (s *State) clone() State {
	out := State{SchemaVersion: s.SchemaVersion, Widgets: make(map[string]*InstalledWidget, len(s.Widgets))}
	for id, w := range s.Widgets {
		c := *w
		c.Granted.Network = append([]string(nil), w.Granted.Network...)
		out.Widgets[id] = &c
	}
	return out
}

func (m *Manager) widgetsDir() string { return filepath.Join(m.cfg.DataDir, "widgets") }
func (m *Manager) statePath() string  { return filepath.Join(m.widgetsDir(), "state.json") }
func (m *Manager) versionDir(id, version string) string {
	return filepath.Join(m.widgetsDir(), id, version)
}

func loadState(path string) (State, error) {
	st := State{SchemaVersion: 1, Widgets: map[string]*InstalledWidget{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, errors.New("widgets/state.json is corrupt: " + err.Error())
	}
	if st.Widgets == nil {
		st.Widgets = map[string]*InstalledWidget{}
	}
	for id, w := range st.Widgets {
		if !reID.MatchString(id) || !reSemver.MatchString(w.Version) || (w.Previous != "" && !reSemver.MatchString(w.Previous)) {
			return st, errors.New("widgets/state.json has an invalid entry for " + id)
		}
	}
	return st, nil
}

func saveState(path string, st State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, append(data, '\n'), 0o644)
}

func sortedIDs(st State) []string {
	ids := make([]string, 0, len(st.Widgets))
	for id := range st.Widgets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
