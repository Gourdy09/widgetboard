package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// errUsage is returned after a flag error has already been reported.
var errUsage = errors.New("usage")

// env is everything the commands touch outside their own arguments, so tests can substitute it.
type env struct {
	in  *bufio.Reader
	out io.Writer
	err io.Writer

	getenv      func(string) string
	interactive bool // stdin is a terminal

	isRoot     func() bool
	run        func(name string, args ...string) error           // runs a command, output to the terminal
	output     func(name string, args ...string) (string, error) // runs a command and returns its output
	lookupUser func(name string) (uid, gid int, err error)
	chownTree  func(path string, uid, gid int) error
	executable func() (string, error)
	readSecret func(prompt string) (string, error) // reads a line without echo
}

func defaultEnv() *env {
	e := &env{
		in: bufio.NewReader(os.Stdin), out: os.Stdout, err: os.Stderr, getenv: os.Getenv,
		isRoot:     func() bool { return os.Geteuid() == 0 },
		executable: os.Executable,
	}
	if fi, err := os.Stdin.Stat(); err == nil {
		e.interactive = fi.Mode()&os.ModeCharDevice != 0
	}
	e.run = func(name string, args ...string) error {
		c := exec.Command(name, args...)
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		return c.Run()
	}
	e.output = func(name string, args ...string) (string, error) {
		out, err := exec.Command(name, args...).Output()
		return strings.TrimSpace(string(out)), err
	}
	e.lookupUser = func(name string) (int, int, error) {
		u, err := user.Lookup(name)
		if err != nil {
			return 0, 0, err
		}
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		return uid, gid, nil
	}
	e.chownTree = func(root string, uid, gid int) error {
		return filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Lchown(p, uid, gid)
		})
	}
	e.readSecret = func(prompt string) (string, error) { return readHidden(e, prompt) }
	return e
}

// readHidden reads a line with terminal echo turned off (via stty, so the tool needs no dependencies).
// When stdin is not a terminal it simply reads a line.
func readHidden(e *env, prompt string) (string, error) {
	fmt.Fprint(e.out, prompt)
	if e.interactive {
		off := exec.Command("stty", "-echo")
		off.Stdin = os.Stdin
		if err := off.Run(); err == nil {
			defer func() {
				on := exec.Command("stty", "echo")
				on.Stdin = os.Stdin
				on.Run()
				fmt.Fprintln(e.out)
			}()
		}
	}
	return readLine(e.in)
}

func readLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// ask prompts for a line, returning def if the answer is empty.
func (e *env) ask(prompt, def string) (string, error) {
	if def != "" {
		fmt.Fprintf(e.out, "%s [%s]: ", prompt, def)
	} else {
		fmt.Fprintf(e.out, "%s: ", prompt)
	}
	s, err := readLine(e.in)
	if err != nil {
		return "", err
	}
	if s = strings.TrimSpace(s); s == "" {
		return def, nil
	}
	return s, nil
}

func (e *env) confirm(prompt string, def bool) (bool, error) {
	hint := "y/N"
	if def {
		hint = "Y/n"
	}
	fmt.Fprintf(e.out, "%s [%s]: ", prompt, hint)
	s, err := readLine(e.in)
	if err != nil {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return def, nil
	case "y", "yes":
		return true, nil
	}
	return false, nil
}

// flags makes a FlagSet that reports its own errors and honours -h.
func (e *env) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("setup "+name, flag.ContinueOnError)
	fs.SetOutput(e.err)
	return fs
}

func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return errUsage
		}
		return errUsage
	}
	return nil
}

func (e *env) dataDefault() string {
	if d := e.getenv("WIDGETBOARD_DATA"); d != "" {
		return d
	}
	return "/var/lib/widgetboard"
}

// matchOwner gives path the same owner as the data directory. Setup usually runs as root but the
// service runs as its own user, which must be able to read and replace the files setup creates.
func matchOwner(e *env, dataDir, path string) {
	if !e.isRoot() {
		return
	}
	fi, err := os.Stat(dataDir)
	if err != nil {
		return
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		os.Lchown(path, int(st.Uid), int(st.Gid))
	}
}
