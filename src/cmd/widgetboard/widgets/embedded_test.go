package widgets

import (
	"io/fs"
	"testing"

	"widgetboard/static"
)

// The built-in widgets embedded in the real binary must all load: a bad one stops the server starting.
func TestEmbeddedBuiltinsLoad(t *testing.T) {
	m, err := New(Config{DataDir: t.TempDir(), HostVersion: "0.1.0", Static: static.Files})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Installed{}
	for _, w := range m.List() {
		got[w.ID] = w
	}
	for id, alias := range map[string]string{"core.ticker": "ticker", "core.basic": "default"} {
		w, ok := got[id]
		if !ok || !w.Builtin || w.Status != StatusOK || len(w.Aliases) != 1 || w.Aliases[0] != alias {
			t.Errorf("%s: %+v", id, w)
		}
	}
	// every file a manifest names exists, and the ticker may reach Yahoo Finance only
	for id := range got {
		mf, _, _ := m.active(id)
		for _, f := range []string{mf.Entry, mf.Styles} {
			if f == "" {
				continue
			}
			if _, err := fs.Stat(static.Files, "builtin/"+id[len("core."):]+"/"+f); err != nil {
				t.Errorf("%s: %v", id, err)
			}
		}
	}
	if _, granted, _ := m.active("core.ticker"); len(granted) != 1 || granted[0] != "query1.finance.yahoo.com" {
		t.Errorf("ticker permissions: %v", granted)
	}
	if _, err := fs.Stat(static.Files, "js/frame/frameRuntime.js"); err != nil {
		t.Error("frame runtime is not embedded")
	}
}
