package dashboard

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ThemePresets are the preset names the layout engine knows (PRESETS in static/js/core/theme.js).
// theme_test.go fails if the two lists drift apart.
var ThemePresets = []string{"dark", "light", "midnight", "solarized", "high-contrast"}

func validPreset(name string) bool {
	for _, p := range ThemePresets {
		if p == name {
			return true
		}
	}
	return false
}

// ThemePreset returns the preset named in the current layout ("" if it has none).
func (s *Store) ThemePreset() (string, error) {
	data, err := s.Read()
	if err != nil {
		return "", err
	}
	var doc struct {
		Theme struct {
			Preset string `json:"preset"`
		} `json:"theme"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", err
	}
	return doc.Theme.Preset, nil
}

// SetThemePreset applies a preset to the saved layout, replacing any custom colours (the same thing
// the editor's "apply preset" button does). Everything else in the layout is kept as it is. If no
// layout has been saved yet, the embedded default is saved with the new theme.
func (s *Store) SetThemePreset(name string) error {
	if !validPreset(name) {
		return fmt.Errorf("unknown theme %q (choose one of: %s)", name, strings.Join(ThemePresets, ", "))
	}
	data, err := s.Read()
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil || doc == nil {
		return errors.New("the saved layout is not a JSON object; fix or remove it first")
	}
	doc["theme"], _ = json.Marshal(map[string]string{"preset": name})
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return s.Write(append(out, '\n'))
}
