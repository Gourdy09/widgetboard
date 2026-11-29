// Command setup prepares a WidgetBoard installation on the machine it runs on (normally the
// Raspberry Pi): the data directory, the admin login, the theme and, optionally, the systemd service.
//
//	setup init      first-time setup (interactive, or fully scripted with flags)
//	setup passwd    change the admin password
//	setup theme     show or change the dashboard theme
//	setup service   install or print the systemd service
//	setup status    show what is configured
//
// Most commands need write access to the data directory, so on the Pi run them with sudo.
package main

import (
	"fmt"
	"os"
)

const usage = `WidgetBoard setup

Usage:
  setup init     [flags]         first-time setup: data directory, admin login, theme, service
  setup passwd   [flags]         change the admin password
  setup theme    [flags] [name]  show the theme presets, or apply one
  setup service  [flags]         install (or with --print, just show) the systemd service
  setup status   [flags]         show the current configuration

Every command takes --data DIR (default $WIDGETBOARD_DATA or /var/lib/widgetboard).
Run "setup <command> -h" for the flags of one command.
`

func main() {
	os.Exit(run(os.Args[1:], defaultEnv()))
}

func run(args []string, e *env) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(e.out, usage)
		return 0
	}
	cmds := map[string]func([]string, *env) error{
		"init": cmdInit, "passwd": cmdPasswd, "theme": cmdTheme, "service": cmdService, "status": cmdStatus,
	}
	cmd, ok := cmds[args[0]]
	if !ok {
		fmt.Fprintf(e.err, "setup: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
	if err := cmd(args[1:], e); err != nil {
		if err == errUsage {
			return 2
		}
		fmt.Fprintf(e.err, "setup: %v\n", err)
		return 1
	}
	return 0
}
