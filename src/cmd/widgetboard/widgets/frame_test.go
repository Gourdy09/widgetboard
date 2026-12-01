package widgets

import (
	"strings"
	"testing"
	"testing/fstest"
)

func staticFS() fstest.MapFS {
	return fstest.MapFS{
		"js/frame/frameRuntime.js": {Data: []byte("// frame runtime\n")},
		"builtin/clock/manifest.json": {Data: []byte(`{"schema_version":1,"id":"core.clock","name":"Clock","version":"1.0.0","description":"d","author":"WidgetBoard","license":"MIT","category":"time",
			"aliases":["time"],"requires":{"api":1},"entry":"widget.js","styles":"widget.css","size":{"default":[2,1]},
			"permissions":{"network":["time.example.com"]},"settings":{"token":{"type":"secret","label":"Token"}}}`)},
		"builtin/clock/widget.js":  {Data: []byte("export default { mount() {} };\n")},
		"builtin/clock/widget.css": {Data: []byte(".clock{}\n")},
	}
}

func newEnvWithStatic(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, dir: t.TempDir(), host: newFakeHost(t)}
	m, err := New(Config{DataDir: e.dir, HostVersion: "1.2.0", RegistryURL: e.host.srv.URL + "/registry.json", RawBase: e.host.srv.URL, Static: staticFS()})
	if err != nil {
		t.Fatal(err)
	}
	e.m = m
	return e
}

func TestFrameDocument(t *testing.T) {
	e := newEnvWithStatic(t)
	e.host.publish("alice.clock", "1.0.0", manifestDoc("alice.clock", "1.0.0"), nil)
	e.mustInstall("alice.clock", "")
	srv := newServer(t, e)
	base := srv.URL + "/widgets/alice.clock/1.0.0/"

	resp, body := get(t, base+"_frame")
	if resp.StatusCode != 200 {
		t.Fatalf("frame: %d", resp.StatusCode)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "connect-src 'none'", "script-src 'self'", "sandbox allow-scripts", "frame-ancestors 'self'", "form-action 'none'", "base-uri 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("frame CSP lacks %q: %s", want, csp)
		}
	}
	if strings.Contains(csp, "allow-same-origin") {
		t.Error("the frame must never be allowed to keep its origin")
	}
	for _, want := range []string{`href="/widgets/alice.clock/1.0.0/widget.css"`, `src="/widgets/alice.clock/1.0.0/_runtime.js"`, `type="module"`} {
		if !strings.Contains(body, want) {
			t.Errorf("frame document lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "widget.js") {
		t.Error("the widget's own script is imported by the host runtime, not named in the document")
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Error("missing hardening headers")
	}

	rt, js := get(t, base+"_runtime.js")
	if rt.StatusCode != 200 || !strings.Contains(js, "frame runtime") || rt.Header.Get("Access-Control-Allow-Origin") != "*" || !strings.HasPrefix(rt.Header.Get("Content-Type"), "text/javascript") {
		t.Errorf("runtime: %d %v", rt.StatusCode, rt.Header)
	}

	for name, p := range map[string]string{
		"other version":              "/widgets/alice.clock/9.9.9/_frame",
		"unknown widget":             "/widgets/bob.clock/1.0.0/_frame",
		"runtime for unknown widget": "/widgets/bob.clock/1.0.0/_runtime.js",
		"built-in has no frame":      "/widgets/core.clock/1.0.0/_frame",
		"built-in runtime":           "/widgets/core.clock/1.0.0/_runtime.js",
	} {
		if resp, _ := get(t, srv.URL+p); resp.StatusCode != 404 {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
	}
	e.m.SetEnabled("alice.clock", false)
	if resp, _ := get(t, base+"_frame"); resp.StatusCode != 404 {
		t.Errorf("disabled widget got a frame: %d", resp.StatusCode)
	}
}

func TestBuiltinWidgets(t *testing.T) {
	e := newEnvWithStatic(t)
	srv := newServer(t, e)

	list := e.m.List()
	if len(list) != 1 || !list[0].Builtin || list[0].ID != "core.clock" || list[0].Status != StatusOK || !list[0].Enabled {
		t.Fatalf("%+v", list)
	}
	if got := list[0].Aliases; len(got) != 1 || got[0] != "time" {
		t.Errorf("aliases: %v", got)
	}

	if resp, body := get(t, srv.URL+"/widgets/core.clock/1.0.0/widget.js"); resp.StatusCode != 200 || !strings.Contains(body, "mount") || resp.Header.Get("Content-Security-Policy") != "sandbox" {
		t.Errorf("built-in file: %d", resp.StatusCode)
	}
	for _, p := range []string{"/widgets/core.clock/1.0.0/missing.js", "/widgets/core.clock/2.0.0/widget.js", "/widgets/core.clock/1.0.0/..%2fmanifest.json", "/widgets/core.clock/1.0.0/manifest.json/x"} {
		if resp, _ := get(t, srv.URL+p); resp.StatusCode == 200 {
			t.Errorf("%s served", p)
		}
	}

	// the public list marks it and carries the manifest
	_, pub := get(t, srv.URL+"/api/widgets")
	if !strings.Contains(pub, `"builtin":true`) || !strings.Contains(pub, `"manifest"`) || !strings.Contains(pub, `"aliases":["time"]`) {
		t.Errorf("public list: %s", pub)
	}

	// built-ins cannot be removed, disabled, updated, or have their id installed over
	if apiStatus(e.m.Remove("core.clock")) != 409 || apiStatus(e.m.SetEnabled("core.clock", false)) != 409 {
		t.Error("a built-in widget was changed")
	}
	if _, err := e.install("core.clock", ""); apiStatus(err) != 409 {
		t.Errorf("install over a built-in: %v", err)
	}
	// they hold their manifest's network permission without any approval
	if _, granted, ok := e.m.active("core.clock"); !ok || len(granted) != 1 || granted[0] != "time.example.com" {
		t.Errorf("granted: %v %v", granted, ok)
	}
	// an installed widget cannot take a built-in's alias
	e.host.publish("alice.clockish", "1.0.0", manifestDoc("alice.clockish", "1.0.0", withAliases("time")), nil)
	if _, err := e.install("alice.clockish", ""); apiStatus(err) != 409 || !strings.Contains(err.Error(), "built-in") {
		t.Errorf("alias clash with a built-in: %v", err)
	}
	// built-in secrets work like any other widget's
	if keys, aerr := e.m.secretKeys("core.clock"); aerr != nil || !keys["token"] {
		t.Errorf("secret keys: %v %v", keys, aerr)
	}
}

func TestBuiltinMustBeValid(t *testing.T) {
	bad := staticFS()
	bad["builtin/clock/manifest.json"] = &fstest.MapFile{Data: []byte(`{"schema_version":1,"id":"core.other","name":"x","version":"1.0.0","description":"d","author":"a","license":"MIT","category":"time","requires":{"api":1},"entry":"widget.js","size":{"default":[1,1]}}`)}
	if _, err := New(Config{DataDir: t.TempDir(), Static: bad}); err == nil {
		t.Error("a built-in whose id does not match its folder was accepted")
	}
	// the "core" namespace is for built-ins only; the public parser still refuses it
	if _, p := ParseManifest([]byte(`{"schema_version":1,"id":"core.clock","name":"x","version":"1.0.0","description":"d","author":"a","license":"MIT","category":"time","requires":{"api":1},"entry":"widget.js","size":{"default":[1,1]}}`), ""); len(p) == 0 {
		t.Error("core namespace accepted for a downloaded widget")
	}
}

func TestLoopbackPackageSource(t *testing.T) {
	// a plain-http mirror is accepted on loopback only (development and local mirrors)
	e := newEnv(t)
	e.m.allowHTTP = false
	e.host.publish("alice.clock", "1.0.0", manifestDoc("alice.clock", "1.0.0"), nil)
	if _, err := e.install("alice.clock", ""); err != nil {
		t.Fatalf("loopback http source: %v", err)
	}
	e.m.cfg.RawBase = "http://example.com"
	e.host.publish("alice.other", "1.0.0", manifestDoc("alice.other", "1.0.0"), nil)
	if _, err := e.install("alice.other", ""); err == nil {
		t.Error("plain http from a non-loopback host was accepted")
	}
}
