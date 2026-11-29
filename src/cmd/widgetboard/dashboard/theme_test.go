package dashboard

import (
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"testing"
)

func TestThemePresetsMatchTheFrontend(t *testing.T) {
	js, err := os.ReadFile("../../../static/js/core/theme.js")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)export const PRESETS = \{(.*?)\n\};`).FindSubmatch(js)
	if block == nil {
		t.Fatal("could not find PRESETS in theme.js")
	}
	var found []string
	for _, m := range regexp.MustCompile(`(?m)^  ("?)([a-z-]+)("?): \{`).FindAllSubmatch(block[1], -1) {
		found = append(found, string(m[2]))
	}
	want := append([]string(nil), ThemePresets...)
	sort.Strings(found)
	sort.Strings(want)
	if len(found) == 0 || len(found) != len(want) {
		t.Fatalf("theme.js has %v, Go has %v", found, want)
	}
	for i := range found {
		if found[i] != want[i] {
			t.Fatalf("theme.js has %v, Go has %v", found, want)
		}
	}
}

func TestSetThemePreset(t *testing.T) {
	s := NewStore(t.TempDir())
	if p, err := s.ThemePreset(); err != nil || p != "dark" {
		t.Fatalf("the embedded default should be dark: %q %v", p, err)
	}
	layout := `{"version":1,"grid":{"columns":12,"rows":6},"theme":{"preset":"dark","colors":{"accent":"#ff0000"}},"cards":[{"id":7,"type":"ticker","col":1,"row":1,"params":{"symbol":"AAPL"}}]}`
	if err := s.Write([]byte(layout)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetThemePreset("midnight"); err != nil {
		t.Fatal(err)
	}
	data, _ := s.Read()
	var doc struct {
		Version int
		Grid    map[string]int
		Theme   map[string]any
		Cards   []map[string]any
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Theme["preset"] != "midnight" || len(doc.Theme) != 1 {
		t.Errorf("theme: %v", doc.Theme)
	}
	if doc.Version != 1 || doc.Grid["columns"] != 12 || len(doc.Cards) != 1 || doc.Cards[0]["type"] != "ticker" || doc.Cards[0]["params"].(map[string]any)["symbol"] != "AAPL" {
		t.Errorf("the rest of the layout must be untouched: %s", data)
	}
	if err := s.SetThemePreset("neon"); err == nil {
		t.Error("an unknown preset was accepted")
	}
	// seeding from the embedded default when nothing has been saved
	fresh := NewStore(t.TempDir())
	if err := fresh.SetThemePreset("light"); err != nil {
		t.Fatal(err)
	}
	if p, _ := fresh.ThemePreset(); p != "light" {
		t.Errorf("%q", p)
	}
	broken := NewStore(t.TempDir())
	broken.Write([]byte(`[1,2]`))
	if err := broken.SetThemePreset("dark"); err == nil {
		t.Error("a layout that is not an object must not be overwritten")
	}
}
