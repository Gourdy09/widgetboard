package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"widgetboard/cmd/widgetboard/auth"
	"widgetboard/cmd/widgetboard/dashboard"
)

var weakPasswords = map[string]bool{"password": true, "12345678": true, "123456789": true, "admin123": true, "qwertyui": true, "letmein1": true}

// checkPassword is a floor, not a policy: it stops the obvious mistakes on a device that sits on a
// home network.
func checkPassword(user, pw string) error {
	switch {
	case len([]rune(pw)) < 8:
		return errors.New("the password must be at least 8 characters")
	case strings.EqualFold(pw, user) || strings.EqualFold(pw, "admin") || weakPasswords[strings.ToLower(pw)]:
		return errors.New("that password is too easy to guess")
	}
	return nil
}

// readPasswordFile reads a password from a file (scripted setup), refusing files other users can read.
func readPasswordFile(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s is readable by other users; run: chmod 600 %s", path, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(data), "\r\n"), nil
}

// newPassword gets a new password: from a file, or by prompting twice.
func newPassword(e *env, user, file string, canPrompt bool) (string, error) {
	if file != "" {
		pw, err := readPasswordFile(file)
		if err != nil {
			return "", err
		}
		return pw, checkPassword(user, pw)
	}
	if !canPrompt {
		return "", errors.New("no password given: use --password-file, or run without --yes to be asked")
	}
	for attempt := 0; attempt < 3; attempt++ {
		pw, err := e.readSecret("New admin password: ")
		if err != nil {
			return "", err
		}
		if err := checkPassword(user, pw); err != nil {
			fmt.Fprintln(e.out, err)
			continue
		}
		again, err := e.readSecret("Repeat the password: ")
		if err != nil {
			return "", err
		}
		if pw != again {
			fmt.Fprintln(e.out, "The passwords do not match.")
			continue
		}
		return pw, nil
	}
	return "", errors.New("too many attempts")
}

func saveLogin(e *env, data, user, pw string) error {
	if err := auth.SaveCredentials(data, user, pw); err != nil {
		return err
	}
	matchOwner(e, data, auth.CredentialsPath(data))
	return nil
}

func chooseTheme(e *env, current string) (string, error) {
	fmt.Fprintln(e.out, "Themes:")
	for i, p := range dashboard.ThemePresets {
		mark := ""
		if p == current {
			mark = "  (current)"
		}
		fmt.Fprintf(e.out, "  %d) %s%s\n", i+1, p, mark)
	}
	def := current
	if def == "" {
		def = "dark"
	}
	for {
		ans, err := e.ask("Theme (name or number)", def)
		if err != nil {
			return "", err
		}
		if n, err := strconv.Atoi(ans); err == nil && n >= 1 && n <= len(dashboard.ThemePresets) {
			return dashboard.ThemePresets[n-1], nil
		}
		for _, p := range dashboard.ThemePresets {
			if p == ans {
				return p, nil
			}
		}
		fmt.Fprintln(e.out, "Please pick one of the listed themes.")
	}
}

func applyTheme(e *env, data, name string) error {
	store := dashboard.NewStore(data)
	if err := store.SetThemePreset(name); err != nil {
		return err
	}
	matchOwner(e, data, filepath.Join(data, "dashboard.json"))
	return nil
}

func cmdInit(args []string, e *env) error {
	fs := e.flags("init")
	data := fs.String("data", e.dataDefault(), "data directory")
	addr := fs.String("addr", ":8080", "address the service listens on")
	userFlag := fs.String("user", "admin", "admin user name")
	passFile := fs.String("password-file", "", "read the admin password from this file (for scripted setup)")
	theme := fs.String("theme", "", "theme preset: "+strings.Join(dashboard.ThemePresets, ", "))
	svc := fs.Bool("service", false, "install the systemd service")
	svcUser := fs.String("service-user", "widgetboard", "system user the service runs as")
	binary := fs.String("binary", "", "widgetboard binary to install (default: the one next to this tool)")
	enableNow := fs.Bool("enable-now", false, "start the service now and at every boot")
	force := fs.Bool("force", false, "replace an existing admin login without asking")
	yes := fs.Bool("yes", false, "never ask questions; use the flags and defaults")
	if err := parse(fs, args); err != nil {
		return err
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	prompts := e.interactive && !*yes

	fmt.Fprintln(e.out, "WidgetBoard setup")
	if prompts && !set["data"] {
		d, err := e.ask("Data directory", *data)
		if err != nil {
			return err
		}
		*data = d
	}
	if err := os.MkdirAll(*data, 0o755); err != nil {
		return fmt.Errorf("cannot create %s: %w (on the Pi, run with sudo, or pick another directory with --data)", *data, err)
	}
	fmt.Fprintf(e.out, "Data directory: %s\n", *data)

	// 1. admin login
	replace := !auth.Exists(*data) || *force
	if !replace && prompts {
		cur, _ := auth.NewFileSource(*data).Current()
		ok, err := e.confirm(fmt.Sprintf("An admin login (%q) already exists. Replace it?", cur.User), false)
		if err != nil {
			return err
		}
		replace = ok
	}
	if replace {
		user := *userFlag
		if prompts && !set["user"] {
			u, err := e.ask("Admin user name", user)
			if err != nil {
				return err
			}
			user = u
		}
		if strings.TrimSpace(user) == "" || strings.ContainsAny(user, "\r\n") {
			return errors.New("invalid user name")
		}
		pw, err := newPassword(e, user, *passFile, prompts)
		if err != nil {
			return err
		}
		if err := saveLogin(e, *data, user, pw); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "Admin login saved for %q (stored as a salted hash, mode 0600).\n", user)
	} else {
		fmt.Fprintln(e.out, "Keeping the existing admin login.")
	}

	// 2. theme
	chosen := *theme
	if chosen == "" && prompts {
		cur, _ := dashboard.NewStore(*data).ThemePreset()
		c, err := chooseTheme(e, cur)
		if err != nil {
			return err
		}
		chosen = c
	}
	if chosen != "" {
		if err := applyTheme(e, *data, chosen); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "Theme set to %q.\n", chosen)
	}

	// 3. service
	install := *svc
	if !install && prompts && e.isRoot() && hasSystemd(e) {
		ok, err := e.confirm("Install the systemd service so WidgetBoard starts at boot?", true)
		if err != nil {
			return err
		}
		install = ok
		if ok && !*enableNow {
			if *enableNow, err = e.confirm("Start it now?", true); err != nil {
				return err
			}
		}
	}
	if install {
		if err := installService(serviceOpts{Data: *data, Addr: *addr, Binary: *binary, User: *svcUser, EnableNow: *enableNow}, e); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(e.out, "\nStart WidgetBoard with:\n  widgetboard -data %s -addr %s\n", *data, *addr)
		fmt.Fprintln(e.out, "or run `setup service` later to install it as a service.")
	}
	fmt.Fprintf(e.out, "\nDone. The admin board is at http://<this device>%s/admin\n", portSuffix(*addr))
	return nil
}

func portSuffix(addr string) string {
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		return addr[i:]
	}
	return ""
}

func cmdPasswd(args []string, e *env) error {
	fs := e.flags("passwd")
	data := fs.String("data", e.dataDefault(), "data directory")
	passFile := fs.String("password-file", "", "read the new password from this file")
	if err := parse(fs, args); err != nil {
		return err
	}
	cur, err := auth.NewFileSource(*data).Current()
	if errors.Is(err, auth.ErrNoCredentials) {
		return fmt.Errorf("no admin login in %s yet; run `setup init` first", *data)
	}
	if err != nil {
		return err
	}
	pw, err := newPassword(e, cur.User, *passFile, true)
	if err != nil {
		return err
	}
	if err := saveLogin(e, *data, cur.User, pw); err != nil {
		return err
	}
	fmt.Fprintf(e.out, "Password changed for %q. It takes effect immediately and signs out every open admin session.\n", cur.User)
	return nil
}

func cmdTheme(args []string, e *env) error {
	fs := e.flags("theme")
	data := fs.String("data", e.dataDefault(), "data directory")
	if err := parse(fs, args); err != nil {
		return err
	}
	store := dashboard.NewStore(*data)
	if fs.NArg() == 0 {
		cur, _ := store.ThemePreset()
		for _, p := range dashboard.ThemePresets {
			mark := "  "
			if p == cur {
				mark = "* "
			}
			fmt.Fprintf(e.out, "%s%s\n", mark, p)
		}
		return nil
	}
	if fs.NArg() > 1 {
		return errors.New("give one theme name")
	}
	if err := applyTheme(e, *data, fs.Arg(0)); err != nil {
		return err
	}
	fmt.Fprintf(e.out, "Theme set to %q. A running dashboard picks it up within a few seconds.\n", fs.Arg(0))
	return nil
}

func cmdStatus(args []string, e *env) error {
	fs := e.flags("status")
	data := fs.String("data", e.dataDefault(), "data directory")
	if err := parse(fs, args); err != nil {
		return err
	}
	fmt.Fprintf(e.out, "Data directory : %s", *data)
	if _, err := os.Stat(*data); err != nil {
		fmt.Fprintln(e.out, "  (does not exist; run `setup init`)")
		return nil
	}
	fmt.Fprintln(e.out)
	if cur, err := auth.NewFileSource(*data).Current(); err == nil {
		fmt.Fprintf(e.out, "Admin login    : %s\n", cur.User)
	} else {
		fmt.Fprintln(e.out, "Admin login    : not set (WidgetBoard falls back to admin/admin; run `setup init`)")
	}
	theme, err := dashboard.NewStore(*data).ThemePreset()
	if err != nil || theme == "" {
		theme = "(default)"
	}
	fmt.Fprintf(e.out, "Theme          : %s\n", theme)

	var st struct {
		Widgets map[string]struct {
			Version string `json:"version"`
			Enabled bool   `json:"enabled"`
		} `json:"widgets"`
	}
	if raw, err := os.ReadFile(filepath.Join(*data, "widgets", "state.json")); err == nil && json.Unmarshal(raw, &st) == nil && len(st.Widgets) > 0 {
		ids := make([]string, 0, len(st.Widgets))
		for id := range st.Widgets {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		fmt.Fprintf(e.out, "Widgets        : %d installed\n", len(ids))
		for _, id := range ids {
			state := "enabled"
			if !st.Widgets[id].Enabled {
				state = "disabled"
			}
			fmt.Fprintf(e.out, "                 %s %s (%s)\n", id, st.Widgets[id].Version, state)
		}
	} else {
		fmt.Fprintln(e.out, "Widgets        : none installed")
	}
	if hasSystemd(e) {
		state, _ := e.output("systemctl", "is-active", serviceName)
		if state == "" {
			state = "not installed"
		}
		fmt.Fprintf(e.out, "Service        : %s\n", state)
	}
	return nil
}
