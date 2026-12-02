package widgets

import (
	"io/fs"
	"strings"
	"testing"

	"widgetboard/static"
)

// The embedded static files must load: a bad built-in stops the server starting. WidgetBoard currently ships
// no built-in widgets (Basic Card and the Ticker are marketplace widgets: gourdy09.basic, gourdy09.ticker),
// so this also pins that: a widget sneaking back into static/builtin/ must be a deliberate decision.
func TestEmbeddedBuiltinsLoad(t *testing.T) {
	m, err := New(Config{DataDir: t.TempDir(), HostVersion: "0.1.0", Static: static.Files})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range m.List() {
		if !w.Builtin {
			continue
		}
		t.Errorf("unexpected built-in widget %s: widgets belong in the marketplace (gourdy09/widgetboard-widgets)", w.ID)
		mf, _, _ := m.active(w.ID)
		for _, f := range []string{mf.Entry, mf.Styles} {
			if f == "" {
				continue
			}
			if _, err := fs.Stat(static.Files, "builtin/"+strings.TrimPrefix(w.ID, "core.")+"/"+f); err != nil {
				t.Errorf("%s: %v", w.ID, err)
			}
		}
	}
	if got := m.List(); len(got) != 0 {
		t.Errorf("a fresh install should list no widgets until some are installed, got %d", len(got))
	}
	if _, err := fs.Stat(static.Files, "js/frame/frameRuntime.js"); err != nil {
		t.Error("frame runtime is not embedded")
	}
}

// The sample dashboard and the card template must point at marketplace widgets by their full ids, never at
// bare legacy types, so a fresh install shows "install gourdy09.ticker" placeholders rather than "unknown".
func TestSampleLayoutUsesMarketplaceIDs(t *testing.T) {
	for _, name := range []string{"json/dashboard.json", "json/layout.json"} {
		raw, err := fs.ReadFile(static.Files, name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `"type": "ticker"`) || strings.Contains(string(raw), `"type": "default"`) {
			t.Errorf("%s still uses a bare legacy card type", name)
		}
		if !strings.Contains(string(raw), `"type": "gourdy09.`) {
			t.Errorf("%s should reference a gourdy09.* widget", name)
		}
	}
}
