package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"widgetboard/cmd/widgetboard/fsutil"
)

const (
	serviceName     = "widgetboard"
	defaultUnitPath = "/etc/systemd/system/widgetboard.service"
	defaultBinPath  = "/usr/local/bin/widgetboard"
)

type serviceOpts struct {
	Data        string // data directory
	Addr        string // listen address passed to the server
	Binary      string // binary to install ("" = the one next to this tool)
	InstallPath string // where the binary is installed ("" = /usr/local/bin/widgetboard)
	UnitPath    string // where the unit file goes ("" = /etc/systemd/system/widgetboard.service)
	User        string // system user the service runs as
	EnableNow   bool
}

// Values end up inside a systemd unit, which splits on white space and expands % and $, so only plain
// characters are accepted rather than trying to escape.
var plain = regexp.MustCompile(`^[A-Za-z0-9/_.:@+=,-]+$`)

func (o *serviceOpts) defaults() {
	if o.Data != "" && !filepath.IsAbs(o.Data) {
		if abs, err := filepath.Abs(o.Data); err == nil {
			o.Data = abs
		}
	}
	if o.InstallPath == "" {
		o.InstallPath = defaultBinPath
	}
	if o.UnitPath == "" {
		o.UnitPath = defaultUnitPath
	}
	if o.User == "" {
		o.User = "widgetboard"
	}
	if o.Addr == "" {
		o.Addr = ":8080"
	}
}

// renderUnit returns the systemd unit. The service runs as an unprivileged user with the data
// directory as the only writable place, and a memory cap sized for a Pi Zero 2 W (512 MB).
func renderUnit(o serviceOpts) (string, error) {
	o.defaults()
	for name, v := range map[string]string{"data directory": o.Data, "address": o.Addr, "install path": o.InstallPath, "service user": o.User} {
		if !plain.MatchString(v) {
			return "", fmt.Errorf("the %s %q contains characters that are not allowed in a service file (letters, digits and / _ . : @ + = , - only)", name, v)
		}
	}
	if !filepath.IsAbs(o.Data) || !filepath.IsAbs(o.InstallPath) {
		return "", errors.New("the data directory and install path must be absolute paths")
	}
	_, portStr, err := net.SplitHostPort(o.Addr)
	port, perr := strconv.Atoi(portStr)
	if err != nil || perr != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("invalid listen address %q (expected something like :8080)", o.Addr)
	}
	caps := "CapabilityBoundingSet="
	if port < 1024 {
		caps = "CapabilityBoundingSet=CAP_NET_BIND_SERVICE\nAmbientCapabilities=CAP_NET_BIND_SERVICE"
	}
	return fmt.Sprintf(`[Unit]
Description=WidgetBoard dashboard
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=%[1]s
Group=%[1]s
ExecStart=%[2]s -data %[3]s -addr %[4]s
Restart=on-failure
RestartSec=3
MemoryMax=250M

# The service can write to its data directory and nothing else.
NoNewPrivileges=true
ProtectSystem=strict
ReadWritePaths=%[3]s
ProtectHome=true
PrivateTmp=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
%[5]s

[Install]
WantedBy=multi-user.target
`, o.User, o.InstallPath, o.Data, o.Addr, caps), nil
}

func hasSystemd(e *env) bool {
	_, err := e.output("systemctl", "--version")
	return err == nil
}

// installService creates the service user, installs the binary, fixes ownership of the data directory,
// writes the unit and (optionally) starts it. It stops at the first problem; every step is safe to
// repeat.
func installService(o serviceOpts, e *env) error {
	o.defaults()
	unit, err := renderUnit(o)
	if err != nil {
		return err
	}
	if !e.isRoot() {
		return errors.New("installing the service needs root: run this with sudo")
	}
	if !hasSystemd(e) {
		return errors.New("systemd was not found on this machine; start WidgetBoard yourself instead")
	}

	src := o.Binary
	if src == "" {
		exe, err := e.executable()
		if err != nil {
			return err
		}
		src = filepath.Join(filepath.Dir(exe), "widgetboard")
	}
	if fi, err := os.Stat(src); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("the widgetboard binary was not found at %s; build it (go build ./cmd/widgetboard) and pass --binary", src)
	}

	uid, gid, err := e.lookupUser(o.User)
	if err != nil {
		fmt.Fprintf(e.out, "Creating system user %q.\n", o.User)
		if err := e.run("useradd", "--system", "--no-create-home", "--home-dir", o.Data, "--shell", "/usr/sbin/nologin", o.User); err != nil {
			return fmt.Errorf("could not create user %q: %w", o.User, err)
		}
		if uid, gid, err = e.lookupUser(o.User); err != nil {
			return err
		}
	}

	if src != o.InstallPath {
		if err := copyExecutable(src, o.InstallPath); err != nil {
			return fmt.Errorf("installing the binary: %w", err)
		}
	}
	fmt.Fprintf(e.out, "Installed %s\n", o.InstallPath)

	if err := os.MkdirAll(o.Data, 0o750); err != nil {
		return err
	}
	if err := os.Chmod(o.Data, 0o750); err != nil {
		return err
	}
	if err := e.chownTree(o.Data, uid, gid); err != nil {
		return fmt.Errorf("setting ownership of %s: %w", o.Data, err)
	}

	if err := fsutil.WriteFileAtomic(o.UnitPath, []byte(unit), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", o.UnitPath, err)
	}
	fmt.Fprintf(e.out, "Wrote %s\n", o.UnitPath)
	if err := e.run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if o.EnableNow {
		if err := e.run("systemctl", "enable", serviceName); err != nil {
			return err
		}
		if err := e.run("systemctl", "restart", serviceName); err != nil {
			return err
		}
		fmt.Fprintln(e.out, "WidgetBoard is running and will start at boot. Logs: journalctl -u widgetboard")
	} else {
		fmt.Fprintln(e.out, "Start it with: sudo systemctl enable --now widgetboard")
	}
	return nil
}

func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".widgetboard-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

func cmdService(args []string, e *env) error {
	fs := e.flags("service")
	o := serviceOpts{}
	data := fs.String("data", e.dataDefault(), "data directory")
	fs.StringVar(&o.Addr, "addr", ":8080", "address the service listens on")
	fs.StringVar(&o.User, "service-user", "widgetboard", "system user the service runs as")
	fs.StringVar(&o.Binary, "binary", "", "widgetboard binary to install (default: the one next to this tool)")
	fs.StringVar(&o.InstallPath, "install-path", defaultBinPath, "where to install the binary")
	fs.StringVar(&o.UnitPath, "unit-path", defaultUnitPath, "where to write the unit file")
	fs.BoolVar(&o.EnableNow, "enable-now", false, "start the service now and at every boot")
	printOnly := fs.Bool("print", false, "print the unit file and change nothing")
	if err := parse(fs, args); err != nil {
		return err
	}
	o.Data = strings.TrimRight(*data, "/")
	if o.Data == "" {
		o.Data = "/"
	}
	if *printOnly {
		unit, err := renderUnit(o)
		if err != nil {
			return err
		}
		fmt.Fprint(e.out, unit)
		return nil
	}
	return installService(o, e)
}
