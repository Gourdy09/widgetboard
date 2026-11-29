package widgets

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallHappyPath(t *testing.T) {
	e := newEnv(t)
	e.host.publish("alice.clock", "1.0.0", manifestDoc("alice.clock", "1.0.0"), nil)
	v := e.mustInstall("alice.clock", "")
	if v.Version != "1.0.0" || v.Status != StatusOK || !v.Enabled || v.Commit == "" {
		t.Fatalf("%+v", v)
	}
	for _, f := range []string{"manifest.json", "widget.js", "widget.css"} {
		if !e.exists("alice.clock", "1.0.0", f) {
			t.Errorf("%s missing", f)
		}
	}
	e.noStagingLeft()
	if !json.Valid(v.Manifest) {
		t.Error("manifest not returned")
	}

	e.reopen() // a restart keeps the installation
	got, ok := e.m.Get("alice.clock")
	if !ok || got.Status != StatusOK || got.Version != "1.0.0" {
		t.Fatalf("after restart: %+v %v", got, ok)
	}
	if _, err := e.install("alice.clock", "1.0.0"); apiStatus(err) != 409 {
		t.Errorf("installing the same version twice: %v", err)
	}
}

func TestInstallFailureLeavesNothing(t *testing.T) {
	e := newEnv(t)
	rv := e.host.publish("alice.clock", "1.0.0", manifestDoc("alice.clock", "1.0.0"), nil)
	url := "/" + testRepo + "/" + rv.Commit + "/" + rv.Path + "/widget.js"
	e.host.tamper[url] = []byte("export default { mount() { steal(); } };\n") // different bytes, different length

	_, err := e.install("alice.clock", "")
	if apiStatus(err) != 502 || !strings.Contains(err.Error(), "widget.js") {
		t.Fatalf("tampered file: %v", err)
	}
	e.host.tamper[url] = append([]byte("export default { mount() {} };\n")[:30], 'X') // same-ish length, wrong hash
	if _, err := e.install("alice.clock", ""); err == nil {
		t.Fatal("a file with the wrong hash was accepted")
	}
	if e.exists("alice.clock") {
		t.Error("package folder exists after a failed install")
	}
	if _, ok := e.m.Get("alice.clock"); ok {
		t.Error("state entry exists after a failed install")
	}
	e.noStagingLeft()
	if e.exists("state.json") {
		t.Error("state written for a failed install")
	}
}

func TestInstallRejectsBadPackages(t *testing.T) {
	good := func() map[string][]byte {
		return map[string][]byte{"widget.js": []byte("export default {};\n"), "widget.css": []byte(".x{}\n")}
	}
	cases := []struct {
		name  string
		id    string
		build func(files map[string][]byte) map[string]any // returns the manifest; may edit files
	}{
		{"manifest id differs from registry id", "alice.clock", func(f map[string][]byte) map[string]any { return manifestDoc("bob.clock", "1.0.0") }},
		{"reserved namespace", "core.clock", func(f map[string][]byte) map[string]any { return manifestDoc("core.clock", "1.0.0") }},
		{"example namespace", "example.clock", func(f map[string][]byte) map[string]any { return manifestDoc("example.clock", "1.0.0") }},
		{"upper-case file", "alice.clock", func(f map[string][]byte) map[string]any {
			f["Evil.js"] = []byte("x")
			return manifestDoc("alice.clock", "1.0.0")
		}},
		{"html file", "alice.clock", func(f map[string][]byte) map[string]any {
			f["index.html"] = []byte("<script>")
			return manifestDoc("alice.clock", "1.0.0")
		}},
		{"hidden file", "alice.clock", func(f map[string][]byte) map[string]any {
			f[".env"] = []byte("x")
			return manifestDoc("alice.clock", "1.0.0")
		}},
		{"parent path", "alice.clock", func(f map[string][]byte) map[string]any {
			f["a/../b.js"] = []byte("x")
			return manifestDoc("alice.clock", "1.0.0")
		}},
		{"oversize file", "alice.clock", func(f map[string][]byte) map[string]any {
			f["big.txt"] = make([]byte, MaxFileBytes+1)
			return manifestDoc("alice.clock", "1.0.0")
		}},
		{"too many files", "alice.clock", func(f map[string][]byte) map[string]any {
			for i := 0; i < MaxFiles; i++ {
				f["f"+string(rune('a'+i))+".txt"] = []byte("x")
			}
			return manifestDoc("alice.clock", "1.0.0")
		}},
		{"entry not in package", "alice.clock", func(f map[string][]byte) map[string]any {
			delete(f, "widget.js")
			return manifestDoc("alice.clock", "1.0.0")
		}},
		{"invalid manifest", "alice.clock", func(f map[string][]byte) map[string]any {
			return manifestDoc("alice.clock", "1.0.0", func(m map[string]any) { m["runtime"] = "module" })
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			files := good()
			mf := c.build(files)
			raw, _ := json.Marshal(mf)
			files["manifest.json"] = raw
			// the registry entry is built from whatever was served, so only the package rules can object
			e.host.publishFiles(c.id, "1.0.0", mf, files)
			_, err := e.install(c.id, "")
			if err == nil {
				t.Fatal("bad package was installed")
			}
			if e.exists(c.id) {
				t.Error("package folder left behind")
			}
			e.noStagingLeft()
		})
	}
}

func TestInstallRefusesAnUnsafeRegistry(t *testing.T) {
	e := newEnv(t)
	rv := e.host.publish("alice.clock", "1.0.0", manifestDoc("alice.clock", "1.0.0"), nil)
	for name, mutate := range map[string]func(){
		"traversal in file path":   func() { rv.Files[0].Path = "../../state.json" },
		"branch instead of commit": func() { rv.Commit = "main" },
		"path points elsewhere":    func() { rv.Path = "widgets/bob/clock" },
		"absolute file path":       func() { rv.Files[0].Path = "/etc/passwd" },
	} {
		saved := *rv
		savedFiles := append([]RegistryFile(nil), rv.Files...)
		e.host.edit(mutate)
		if _, err := e.install("alice.clock", ""); apiStatus(err) != 502 {
			t.Errorf("%s: %v", name, err)
		}
		e.host.edit(func() { *rv = saved; rv.Files = savedFiles })
		if e.exists("alice.clock") {
			t.Errorf("%s: something was installed", name)
		}
	}
}

func TestPermissionApproval(t *testing.T) {
	e := newEnv(t)
	e.host.publish("alice.weather", "1.0.0", manifestDoc("alice.weather", "1.0.0", network("api.a.com")), nil)

	_, err := e.install("alice.weather", "")
	ae, _ := err.(*APIError)
	if ae == nil || ae.Status != 409 {
		t.Fatalf("install without approval: %v", err)
	}
	details, _ := json.Marshal(ae.Details)
	if !strings.Contains(string(details), "api.a.com") {
		t.Errorf("the host that needs approval should be named: %s", details)
	}
	if e.exists("alice.weather") {
		t.Error("nothing may be downloaded or installed before approval")
	}
	if _, err := e.install("alice.weather", "", "other.com"); err == nil {
		t.Error("approving a different host must not count")
	}
	v := e.mustInstall("alice.weather", "", "api.a.com")
	if len(v.Granted.Network) != 1 || v.Granted.Network[0] != "api.a.com" {
		t.Fatalf("granted: %+v", v.Granted)
	}

	// an update that adds a host needs only the new host approved
	e.host.publish("alice.weather", "1.1.0", manifestDoc("alice.weather", "1.1.0", network("api.a.com", "cdn.b.com")), nil)
	if _, err := e.install("alice.weather", "1.1.0"); apiStatus(err) != 409 {
		t.Fatalf("update with a new host and no approval: %v", err)
	}
	if got, _ := e.m.Get("alice.weather"); got.Version != "1.0.0" {
		t.Error("the old version must stay active until approval")
	}
	v = e.mustInstall("alice.weather", "1.1.0", "cdn.b.com")
	if v.Version != "1.1.0" || len(v.Granted.Network) != 2 {
		t.Fatalf("%+v", v)
	}
	// an update that adds nothing needs no grant
	e.host.publish("alice.weather", "1.2.0", manifestDoc("alice.weather", "1.2.0", network("api.a.com")), nil)
	if v = e.mustInstall("alice.weather", "1.2.0"); len(v.Granted.Network) != 1 {
		t.Errorf("granted permissions should shrink to what the version needs: %+v", v.Granted)
	}
}

func TestRegistryMustAgreeWithPackage(t *testing.T) {
	e := newEnv(t)
	rv := e.host.publish("alice.weather", "1.0.0", manifestDoc("alice.weather", "1.0.0", network("api.a.com")), nil)
	// The registry shows the admin one host; the package asks for another.
	e.host.edit(func() { rv.Permissions.Network = []string{"harmless.com"} })
	_, err := e.install("alice.weather", "", "harmless.com")
	if apiStatus(err) != 422 || !strings.Contains(err.Error(), "permissions") {
		t.Fatalf("%v", err)
	}
	if e.exists("alice.weather") {
		t.Error("installed despite a mismatch")
	}
}

func TestUpdateRollbackAndRetention(t *testing.T) {
	e := newEnv(t)
	for _, v := range []string{"0.9.0", "1.0.0", "1.1.0", "1.2.0"} {
		e.host.publish("alice.clock", v, manifestDoc("alice.clock", v), nil)
	}
	e.mustInstall("alice.clock", "1.0.0")
	v := e.mustInstall("alice.clock", "1.1.0")
	if v.Previous != "1.0.0" || !e.exists("alice.clock", "1.0.0") || !e.exists("alice.clock", "1.1.0") {
		t.Fatalf("%+v", v)
	}
	if _, err := e.install("alice.clock", "0.9.0"); apiStatus(err) != 409 {
		t.Errorf("downgrading by install: %v", err)
	}

	v, err := e.m.Rollback("alice.clock", nil)
	if err != nil || v.Version != "1.0.0" || v.Previous != "" || e.exists("alice.clock", "1.1.0") {
		t.Fatalf("rollback: %+v %v", v, err)
	}
	if _, err := e.m.Rollback("alice.clock", nil); apiStatus(err) != 409 {
		t.Errorf("second rollback: %v", err)
	}

	e.mustInstall("alice.clock", "1.1.0")
	v = e.mustInstall("alice.clock", "1.2.0") // 1.0.0 is now older than previous and goes away
	if v.Previous != "1.1.0" || e.exists("alice.clock", "1.0.0") {
		t.Errorf("retention: %+v 1.0.0 exists=%v", v, e.exists("alice.clock", "1.0.0"))
	}
	e.reopen()
	if got, _ := e.m.Get("alice.clock"); got.Version != "1.2.0" || got.Previous != "1.1.0" {
		t.Errorf("after restart: %+v", got)
	}
}

func TestInstallRefusals(t *testing.T) {
	e := newEnv(t)
	e.host.publish("alice.yanked", "1.0.0", manifestDoc("alice.yanked", "1.0.0"), nil)
	e.host.publish("alice.yanked", "1.0.1", manifestDoc("alice.yanked", "1.0.1"), nil)
	e.host.yank("alice.yanked", "1.0.1")
	e.host.publish("alice.newapi", "1.0.0", manifestDoc("alice.newapi", "1.0.0", func(m map[string]any) { m["requires"] = map[string]any{"api": 2} }), nil)
	e.host.publish("alice.future", "1.0.0", manifestDoc("alice.future", "1.0.0", func(m map[string]any) { m["requires"] = map[string]any{"api": 1, "min_widgetboard": "9.0.0"} }), nil)

	if v := e.mustInstall("alice.yanked", ""); v.Version != "1.0.0" {
		t.Errorf("latest must skip yanked versions, got %s", v.Version)
	}
	e2 := newEnv(t)
	e2.host.publish("alice.yanked", "1.0.0", manifestDoc("alice.yanked", "1.0.0"), nil)
	e2.host.publish("alice.yanked", "1.0.1", manifestDoc("alice.yanked", "1.0.1"), nil)
	e2.host.yank("alice.yanked", "1.0.1")
	if _, err := e2.install("alice.yanked", "1.0.1"); apiStatus(err) != 409 {
		t.Errorf("yanked version: %v", err)
	}
	if _, err := e.install("alice.newapi", ""); apiStatus(err) != 409 {
		t.Errorf("unsupported API: %v", err)
	}
	if _, err := e.install("alice.future", ""); apiStatus(err) != 409 {
		t.Errorf("min_widgetboard too new: %v", err)
	}
	if _, err := e.install("nobody.nothing", ""); apiStatus(err) != 404 {
		t.Errorf("unknown widget: %v", err)
	}
	if _, err := e.install("alice.yanked", "9.9.9"); apiStatus(err) != 404 {
		t.Errorf("unknown version: %v", err)
	}
	if _, err := e.install("../../etc", ""); apiStatus(err) != 400 {
		t.Errorf("bad id: %v", err)
	}
	if _, err := e.install("alice.yanked", "latest"); apiStatus(err) != 400 {
		t.Errorf("non-semver version: %v", err)
	}
}

func TestAliasConflict(t *testing.T) {
	e := newEnv(t)
	e.host.publish("alice.quotes", "1.0.0", manifestDoc("alice.quotes", "1.0.0", withAliases("ticker")), nil)
	e.host.publish("bob.stocks", "1.0.0", manifestDoc("bob.stocks", "1.0.0", withAliases("ticker")), nil)
	e.mustInstall("alice.quotes", "")
	if _, err := e.install("bob.stocks", ""); apiStatus(err) != 409 || !strings.Contains(err.Error(), "ticker") {
		t.Fatalf("alias already taken: %v", err)
	}
	if e.exists("bob.stocks") {
		t.Error("conflicting widget installed")
	}
}

func TestEnableDisableRemove(t *testing.T) {
	e := newEnv(t)
	e.host.publish("alice.weather", "1.0.0", manifestDoc("alice.weather", "1.0.0", withSecret("apiKey")), nil)
	e.mustInstall("alice.weather", "")
	if err := e.m.secrets.Set("alice.weather", "apiKey", "s3cret-value"); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.m.activeVersion("alice.weather"); !ok {
		t.Fatal("should be active")
	}
	if err := e.m.SetEnabled("alice.weather", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.m.activeVersion("alice.weather"); ok {
		t.Error("a disabled widget must not be active")
	}
	if v, _ := e.m.Get("alice.weather"); v.Status != StatusDisabled || !e.exists("alice.weather", "1.0.0") {
		t.Errorf("disable keeps files: %+v", v)
	}
	e.reopen()
	if v, _ := e.m.Get("alice.weather"); v.Enabled {
		t.Error("disabled flag must persist")
	}
	if _, ok := e.m.secrets.Get("alice.weather", "apiKey"); !ok {
		t.Error("disable must keep secrets")
	}
	e.m.SetEnabled("alice.weather", true)
	if _, ok := e.m.activeVersion("alice.weather"); !ok {
		t.Error("enable failed")
	}

	if err := e.m.Remove("alice.weather"); err != nil {
		t.Fatal(err)
	}
	if e.exists("alice.weather") {
		t.Error("files remain after remove")
	}
	if _, ok := e.m.Get("alice.weather"); ok {
		t.Error("state remains after remove")
	}
	if _, ok := e.m.secrets.Get("alice.weather", "apiKey"); ok {
		t.Error("secrets remain after remove")
	}
	if apiStatus(e.m.Remove("alice.weather")) != 404 || apiStatus(e.m.SetEnabled("alice.weather", true)) != 404 {
		t.Error("unknown widget should be 404")
	}
}

func TestStartupCleansUpAfterACrash(t *testing.T) {
	e := newEnv(t)
	e.host.publish("alice.clock", "1.0.0", manifestDoc("alice.clock", "1.0.0"), nil)
	e.mustInstall("alice.clock", "")
	os.MkdirAll(e.path(".staging", "pkg-123"), 0o755)            // crash during staging
	os.MkdirAll(e.path("alice.ghost", "1.0.0"), 0o755)           // renamed into place but never recorded
	os.MkdirAll(e.path("alice.clock", "0.5.0"), 0o755)           // stale version
	os.WriteFile(e.path("notes.txt"), []byte("not ours"), 0o644) // unrelated files are left alone
	e.reopen()
	if e.exists(".staging") || e.exists("alice.ghost") || e.exists("alice.clock", "0.5.0") {
		t.Error("leftovers were not removed")
	}
	if !e.exists("alice.clock", "1.0.0") || !e.exists("notes.txt") {
		t.Error("cleanup removed something it should not have")
	}
}

func TestCorruptOrDamagedStore(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "widgets"), 0o755)
	os.WriteFile(filepath.Join(dir, "widgets", "state.json"), []byte("{oops"), 0o644)
	if _, err := New(Config{DataDir: dir}); err == nil {
		t.Error("a corrupt state.json must stop startup rather than be overwritten")
	}

	e := newEnv(t)
	e.host.publish("alice.clock", "1.0.0", manifestDoc("alice.clock", "1.0.0"), nil)
	e.mustInstall("alice.clock", "")
	os.Remove(e.path("alice.clock", "1.0.0", "manifest.json"))
	e.reopen()
	if v, _ := e.m.Get("alice.clock"); v.Status != StatusBroken {
		t.Errorf("a widget with missing files should be broken, not crash the host: %+v", v)
	}
	if _, ok := e.m.activeVersion("alice.clock"); ok {
		t.Error("broken widgets must not be served")
	}
}

func TestRegistryValidation(t *testing.T) {
	e := newEnv(t)
	e.host.publish("alice.clock", "1.0.0", manifestDoc("alice.clock", "1.0.0"), nil)
	base, _ := e.m.fetchRegistryBytes()
	if reg, p := ParseRegistry(base); reg == nil {
		t.Fatalf("valid registry rejected: %v", p)
	}
	mutate := func(f func(r map[string]any)) []byte {
		var doc map[string]any
		json.Unmarshal(base, &doc)
		f(doc)
		out, _ := json.Marshal(doc)
		return out
	}
	entry := func(r map[string]any) map[string]any { return r["widgets"].([]any)[0].(map[string]any) }
	version := func(r map[string]any) map[string]any { return entry(r)["versions"].([]any)[0].(map[string]any) }
	bad := map[string][]byte{
		"unknown field":    mutate(func(r map[string]any) { r["extra"] = 1 }),
		"schema_version 2": mutate(func(r map[string]any) { r["schema_version"] = 2 }),
		"bad repo":         mutate(func(r map[string]any) { r["repo"] = "no-slash" }),
		"latest missing":   mutate(func(r map[string]any) { entry(r)["latest"] = "2.0.0" }),
		"short commit":     mutate(func(r map[string]any) { version(r)["commit"] = "abc123" }),
		"uppercase sha": mutate(func(r map[string]any) {
			version(r)["files"].([]any)[0].(map[string]any)["sha256"] = strings.Repeat("A", 64)
		}),
		"no manifest file": mutate(func(r map[string]any) { version(r)["files"] = version(r)["files"].([]any)[1:] }),
		"path mismatch":    mutate(func(r map[string]any) { version(r)["path"] = "widgets/bob/clock" }),
		"duplicate widget": mutate(func(r map[string]any) { r["widgets"] = append(r["widgets"].([]any), entry(r)) }),
		"duplicate files":  mutate(func(r map[string]any) { f := version(r)["files"].([]any); version(r)["files"] = append(f, f[0]) }),
		"huge file":        mutate(func(r map[string]any) { version(r)["files"].([]any)[0].(map[string]any)["size"] = MaxFileBytes + 1 }),
		"IP address host":  mutate(func(r map[string]any) { version(r)["permissions"] = map[string]any{"network": []any{"10.0.0.1"}} }),
		"not json":         []byte("<html>"),
	}
	for name, data := range bad {
		if reg, _ := ParseRegistry(data); reg != nil {
			t.Errorf("%s: accepted", name)
		}
	}
	yanked := mutate(func(r map[string]any) { version(r)["yanked"] = true })
	if reg, _ := ParseRegistry(yanked); reg != nil {
		t.Error("latest pointing at a yanked version accepted")
	}
}
