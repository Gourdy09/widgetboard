package widgets

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// testdata/conformance.json is copied from the marketplace's tests/conformance/manifests.json.
func TestManifestConformance(t *testing.T) {
	raw, err := os.ReadFile("testdata/conformance.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string          `json:"name"`
		Valid    bool            `json:"valid"`
		Manifest json.RawMessage `json:"manifest"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 60 {
		t.Fatalf("expected the full conformance set, got %d cases", len(cases))
	}
	for _, c := range cases {
		m, problems := ParseManifest(c.Manifest, "")
		if c.Valid && len(problems) > 0 {
			t.Errorf("%s: should be valid, got %v", c.Name, problems)
		}
		if !c.Valid && len(problems) == 0 {
			t.Errorf("%s: should be rejected", c.Name)
		}
		if c.Valid && m == nil {
			t.Errorf("%s: no manifest returned", c.Name)
		}
	}
}

func TestManifestFields(t *testing.T) {
	raw, _ := os.ReadFile("testdata/hello-clock-manifest.json")
	if _, p := ParseManifest(raw, "example.hello-clock"); len(p) == 0 || !strings.Contains(strings.Join(p, ";"), "only for the reference widgets") {
		t.Errorf("the example namespace must be refused for a real install: %v", p)
	}
	m, p := ParseManifest(raw, "")
	if len(p) > 0 {
		t.Fatal(p)
	}
	if m.ID != "example.hello-clock" || m.Entry != "widget.js" || m.Styles != "widget.css" || m.APIRequired != 1 {
		t.Errorf("%+v", m)
	}
	if string(m.Raw) != string(raw) {
		t.Error("Raw must be the document as written")
	}

	weather := `{"schema_version":1,"id":"alice.weather","name":"W","version":"1.0.0","description":"d","author":"a","license":"MIT","category":"weather",
	 "requires":{"api":1,"min_widgetboard":"0.1.0"},"entry":"w.js","size":{"default":[2,2]},
	 "settings":{"apiKey":{"type":"secret","label":"Key"},"city":{"type":"string","label":"City"}},
	 "permissions":{"network":["api.openweathermap.org"]},"aliases":["wx"]}`
	if _, p := ParseManifest([]byte(weather), "alice.weather"); len(p) > 0 {
		t.Fatal(p)
	}
	m, _ = ParseManifest([]byte(weather), "alice.weather")
	if !m.SecretKeys["apiKey"] || m.SecretKeys["city"] || m.Network[0] != "api.openweathermap.org" || m.MinHost != "0.1.0" || m.Aliases[0] != "wx" {
		t.Errorf("%+v", m)
	}
	if _, p := ParseManifest([]byte(weather), "bob.weather"); len(p) == 0 {
		t.Error("id must match the expected id")
	}
	for _, bad := range []string{``, `[]`, `{`, `null`, `"x"`} {
		if m, p := ParseManifest([]byte(bad), ""); m != nil || len(p) == 0 {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, p := ParseManifest(make([]byte, MaxManifestBytes+1), ""); len(p) == 0 {
		t.Error("oversize manifest accepted")
	}
}
