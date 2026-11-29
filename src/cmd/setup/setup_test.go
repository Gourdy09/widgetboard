package main

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"widgetboard/cmd/widgetboard/auth"
	"widgetboard/cmd/widgetboard/dashboard"
)

type fakeSys struct {
	*env
	out, err bytes.Buffer
	ran      []string
	secrets  []string // answers for hidden prompts, in order
	users    map[string]bool
	chowned  []string
	root     bool
}

func newFake(t *testing.T, input string, interactive bool) *fakeSys {
	f := &fakeSys{users: map[string]bool{}, root: true}
	f.env = &env{
		in: bufio.NewReader(strings.NewReader(input)), interactive: interactive,
		getenv: func(string) string { return "" },
		isRoot: func() bool { return f.root },
		run: func(name string, args ...string) error {
			f.ran = append(f.ran, name+" "+strings.Join(args, " "))
			if name == "useradd" {
				f.users[args[len(args)-1]] = true
			}
			return nil
		},
		output: func(name string, args ...string) (string, error) { return "active", nil },
		lookupUser: func(n string) (int, int, error) {
			if f.users[n] {
				return 990, 990, nil
			}
			return 0, 0, errors.New("unknown user")
		},
		chownTree:  func(p string, uid, gid int) error { f.chowned = append(f.chowned, p); return nil },
		executable: func() (string, error) { return filepath.Join(t.TempDir(), "setup"), nil },
		readSecret: func(string) (string, error) {
			if len(f.secrets) == 0 {
				return "", errors.New("no more secrets scripted")
			}
			s := f.secrets[0]
			f.secrets = f.secrets[1:]
			return s, nil
		},
	}
	f.env.out, f.env.err = &f.out, &f.err
	return f
}

func (f *fakeSys) do(args ...string) int { return run(args, f.env) }

func writeSecretFile(t *testing.T, content string, mode os.FileMode) string {
	p := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	os.Chmod(p, mode)
	return p
}

func TestInitScripted(t *testing.T) {
	data := t.TempDir() + "/wb"
	f := newFake(t, "", false)
	pw := writeSecretFile(t, "a-good-password\n", 0o600)
	if code := f.do("init", "--yes", "--data", data, "--user", "pi", "--password-file", pw, "--theme", "midnight"); code != 0 {
		t.Fatalf("exit %d: %s%s", code, f.out.String(), f.err.String())
	}
	cur, err := auth.NewFileSource(data).Current()
	if err != nil || cur.User != "pi" || !auth.VerifyPassword(cur.Record, "a-good-password") {
		t.Fatalf("login not saved: %+v %v", cur, err)
	}
	if fi, _ := os.Stat(auth.CredentialsPath(data)); fi.Mode().Perm() != 0o600 {
		t.Errorf("admin.json mode %v", fi.Mode().Perm())
	}
	raw, _ := os.ReadFile(auth.CredentialsPath(data))
	if strings.Contains(string(raw), "a-good-password") {
		t.Error("the password is stored in clear text")
	}
	if p, _ := dashboard.NewStore(data).ThemePreset(); p != "midnight" {
		t.Errorf("theme %q", p)
	}
	if len(f.ran) != 0 {
		t.Errorf("no service was asked for, but ran %v", f.ran)
	}
	if !strings.Contains(f.out.String(), "widgetboard -data "+data) {
		t.Errorf("should say how to start it: %s", f.out.String())
	}
}

func TestInitRefusals(t *testing.T) {
	data := t.TempDir() + "/wb"
	for name, c := range map[string]struct {
		args []string
		file string
		mode os.FileMode
	}{
		"password file readable by others": {[]string{"--password-file"}, "a-good-password", 0o644},
		"weak password":                    {[]string{"--password-file"}, "password", 0o600},
		"too short":                        {[]string{"--password-file"}, "abc", 0o600},
		"same as user name":                {[]string{"--password-file"}, "administrator", 0o600},
	} {
		f := newFake(t, "", false)
		args := []string{"init", "--yes", "--data", data, "--user", "administrator"}
		if name == "same as user name" {
			args[len(args)-1] = "administrator"
		}
		pw := writeSecretFile(t, c.file, c.mode)
		if code := f.do(append(args, "--password-file", pw)...); code == 0 {
			t.Errorf("%s: accepted", name)
		}
		if auth.Exists(data) {
			t.Errorf("%s: an admin login was written", name)
		}
	}
	f := newFake(t, "", false)
	if code := f.do("init", "--yes", "--data", data); code == 0 || !strings.Contains(f.err.String(), "--password-file") {
		t.Errorf("missing password should explain itself: %d %s", code, f.err.String())
	}
	if code := f.do("init", "--yes", "--data", data, "--theme", "neon", "--password-file", writeSecretFile(t, "a-good-password", 0o600)); code == 0 {
		t.Error("unknown theme accepted")
	}
}

func TestInitKeepsAnExistingLoginUnlessForced(t *testing.T) {
	data := t.TempDir()
	auth.SaveCredentials(data, "pi", "first-password")
	f := newFake(t, "", false)
	pw := writeSecretFile(t, "second-password", 0o600)
	if code := f.do("init", "--yes", "--data", data, "--password-file", pw); code != 0 {
		t.Fatal(f.err.String())
	}
	cur, _ := auth.NewFileSource(data).Current()
	if cur.User != "pi" || !auth.VerifyPassword(cur.Record, "first-password") {
		t.Error("an existing login was replaced without --force")
	}
	if code := f.do("init", "--yes", "--force", "--data", data, "--user", "kiosk", "--password-file", pw); code != 0 {
		t.Fatal(f.err.String())
	}
	cur, _ = auth.NewFileSource(data).Current()
	if cur.User != "kiosk" || !auth.VerifyPassword(cur.Record, "second-password") {
		t.Error("--force did not replace the login")
	}
}

func TestInitInteractive(t *testing.T) {
	data := t.TempDir() + "/wb"
	// user name, theme by number, then the service questions are skipped because not root
	f := newFake(t, "pi\n3\n", true)
	f.root = false
	f.secrets = []string{"short", "a-good-password", "different-one!", "a-good-password", "a-good-password"}
	if code := f.do("init", "--data", data); code != 0 {
		t.Fatalf("%d: %s%s", code, f.out.String(), f.err.String())
	}
	cur, _ := auth.NewFileSource(data).Current()
	if cur.User != "pi" || !auth.VerifyPassword(cur.Record, "a-good-password") {
		t.Errorf("%+v", cur)
	}
	if p, _ := dashboard.NewStore(data).ThemePreset(); p != "midnight" { // 3rd in the list
		t.Errorf("theme %q", p)
	}
	out := f.out.String()
	for _, want := range []string{"at least 8 characters", "do not match", "(current)"} {
		if !strings.Contains(out, want) {
			t.Errorf("output should mention %q:\n%s", want, out)
		}
	}
}

func TestPasswd(t *testing.T) {
	data := t.TempDir()
	f := newFake(t, "", true)
	if code := f.do("passwd", "--data", data); code == 0 || !strings.Contains(f.err.String(), "setup init") {
		t.Errorf("no login yet: %d %s", code, f.err.String())
	}
	auth.SaveCredentials(data, "pi", "first-password")
	f.secrets = []string{"second-password", "second-password"}
	if code := f.do("passwd", "--data", data); code != 0 {
		t.Fatal(f.err.String())
	}
	cur, _ := auth.NewFileSource(data).Current()
	if cur.User != "pi" || !auth.VerifyPassword(cur.Record, "second-password") || auth.VerifyPassword(cur.Record, "first-password") {
		t.Error("password not changed")
	}
}

func TestThemeCommand(t *testing.T) {
	data := t.TempDir()
	f := newFake(t, "", false)
	if code := f.do("theme", "--data", data); code != 0 || !strings.Contains(f.out.String(), "* dark") {
		t.Errorf("list: %d %s", code, f.out.String())
	}
	if code := f.do("theme", "--data", data, "solarized"); code != 0 {
		t.Fatal(f.err.String())
	}
	if p, _ := dashboard.NewStore(data).ThemePreset(); p != "solarized" {
		t.Errorf("%q", p)
	}
	if code := f.do("theme", "--data", data, "neon"); code == 0 {
		t.Error("unknown theme accepted")
	}
}

func TestStatus(t *testing.T) {
	data := t.TempDir()
	auth.SaveCredentials(data, "pi", "first-password")
	os.MkdirAll(filepath.Join(data, "widgets"), 0o755)
	os.WriteFile(filepath.Join(data, "widgets", "state.json"), []byte(`{"schema_version":1,"widgets":{"alice.clock":{"version":"1.0.0","enabled":false}}}`), 0o644)
	f := newFake(t, "", false)
	if code := f.do("status", "--data", data); code != 0 {
		t.Fatal(f.err.String())
	}
	out := f.out.String()
	for _, want := range []string{"pi", "dark", "alice.clock 1.0.0 (disabled)", "active"} {
		if !strings.Contains(out, want) {
			t.Errorf("status should contain %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "first-password") || strings.Contains(out, "pbkdf2") {
		t.Error("status must not print credentials")
	}
}

func TestRenderUnit(t *testing.T) {
	unit, err := renderUnit(serviceOpts{Data: "/var/lib/widgetboard", Addr: ":8080"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ExecStart=/usr/local/bin/widgetboard -data /var/lib/widgetboard -addr :8080",
		"User=widgetboard", "MemoryMax=250M", "NoNewPrivileges=true", "ProtectSystem=strict",
		"ReadWritePaths=/var/lib/widgetboard", "CapabilityBoundingSet=\n", "WantedBy=multi-user.target",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit is missing %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "AmbientCapabilities") {
		t.Error("port 8080 needs no capabilities")
	}
	low, _ := renderUnit(serviceOpts{Data: "/var/lib/widgetboard", Addr: ":80"})
	if !strings.Contains(low, "AmbientCapabilities=CAP_NET_BIND_SERVICE") {
		t.Error("port 80 needs CAP_NET_BIND_SERVICE")
	}
	for name, o := range map[string]serviceOpts{
		"space in path":    {Data: "/var/lib/wid get"},
		"newline":          {Data: "/var/lib/x\nExecStartPre=/bin/sh"},
		"percent":          {Data: "/var/%n"},
		"relative install": {Data: "/var/lib/wb", InstallPath: "bin/widgetboard"},
		"bad address":      {Data: "/var/lib/wb", Addr: "8080"},
		"bad port":         {Data: "/var/lib/wb", Addr: ":99999"},
		"quote in user":    {Data: "/var/lib/wb", User: `x"y`},
	} {
		if _, err := renderUnit(o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	rel, err := renderUnit(serviceOpts{Data: "data"})
	if err != nil || !strings.Contains(rel, "-data /") {
		t.Errorf("a relative data path should become absolute: %v %s", err, rel)
	}
}

func TestInstallService(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "src-widgetboard")
	os.WriteFile(bin, []byte("#!/bin/sh\necho hi\n"), 0o755)
	opts := serviceOpts{Data: filepath.Join(tmp, "data"), Addr: ":8080", Binary: bin, InstallPath: filepath.Join(tmp, "bin", "widgetboard"),
		UnitPath: filepath.Join(tmp, "unit", "widgetboard.service"), User: "widgetboard", EnableNow: true}

	f := newFake(t, "", false)
	if err := installService(opts, f.env); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"useradd --system --no-create-home --home-dir " + opts.Data + " --shell /usr/sbin/nologin widgetboard",
		"systemctl daemon-reload", "systemctl enable widgetboard", "systemctl restart widgetboard",
	}
	if strings.Join(f.ran, "\n") != strings.Join(want, "\n") {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(f.ran, "\n"), strings.Join(want, "\n"))
	}
	if fi, err := os.Stat(opts.InstallPath); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("binary not installed: %v %v", err, fi)
	}
	if got, _ := os.ReadFile(opts.InstallPath); string(got) != "#!/bin/sh\necho hi\n" {
		t.Error("binary content differs")
	}
	if unit, _ := os.ReadFile(opts.UnitPath); !strings.Contains(string(unit), "ExecStart="+opts.InstallPath) {
		t.Errorf("unit: %s", unit)
	}
	if len(f.chowned) != 1 || f.chowned[0] != opts.Data {
		t.Errorf("data directory ownership: %v", f.chowned)
	}
	if fi, _ := os.Stat(opts.Data); fi.Mode().Perm() != 0o750 {
		t.Errorf("data dir mode %v", fi.Mode().Perm())
	}

	// running it again is safe: the user exists, so no useradd
	f2 := newFake(t, "", false)
	f2.users["widgetboard"] = true
	opts.EnableNow = false
	if err := installService(opts, f2.env); err != nil {
		t.Fatal(err)
	}
	for _, c := range f2.ran {
		if strings.HasPrefix(c, "useradd") || strings.Contains(c, "enable") {
			t.Errorf("unexpected %q", c)
		}
	}

	f3 := newFake(t, "", false)
	f3.root = false
	if err := installService(opts, f3.env); err == nil || !strings.Contains(err.Error(), "root") {
		t.Errorf("non-root: %v", err)
	}
	f4 := newFake(t, "", false)
	missing := opts
	missing.Binary = filepath.Join(tmp, "nope")
	if err := installService(missing, f4.env); err == nil || !strings.Contains(err.Error(), "binary was not found") {
		t.Errorf("missing binary: %v", err)
	}
	if len(f4.ran) != 0 {
		t.Errorf("nothing may run before the binary is found: %v", f4.ran)
	}
	f5 := newFake(t, "", false)
	f5.env.output = func(string, ...string) (string, error) { return "", errors.New("no systemd") }
	if err := installService(opts, f5.env); err == nil || !strings.Contains(err.Error(), "systemd") {
		t.Errorf("no systemd: %v", err)
	}
}

func TestDispatch(t *testing.T) {
	f := newFake(t, "", false)
	if code := f.do(); code != 0 || !strings.Contains(f.out.String(), "setup init") {
		t.Errorf("help: %d", code)
	}
	if code := f.do("frobnicate"); code != 2 {
		t.Errorf("unknown command: %d", code)
	}
	if code := f.do("theme", "--bogus"); code != 2 {
		t.Errorf("bad flag: %d", code)
	}
	if code := f.do("service", "--print", "--data", "/var/lib/wb"); code != 0 || !strings.Contains(f.out.String(), "ExecStart=") {
		t.Errorf("service --print: %d", code)
	}
}
