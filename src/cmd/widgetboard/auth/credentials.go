package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"widgetboard/cmd/widgetboard/fsutil"
)

// ErrNoCredentials means no admin.json exists in the data directory.
var ErrNoCredentials = errors.New("no admin credentials configured")

// Credentials is the admin login: a user name and a password record from HashPassword.
type Credentials struct {
	User   string
	Record string
}

// Source supplies the current credentials. The file source re-reads admin.json when it changes, so
// `setup passwd` takes effect without restarting the server (and signs out existing sessions).
type Source interface {
	Current() (Credentials, error)
}

// Static is a fixed login, used when the credentials come from flags or environment variables.
type Static Credentials

func (s Static) Current() (Credentials, error) { return Credentials(s), nil }

// NewStatic hashes password once and returns a fixed source.
func NewStatic(user, password string) (Static, error) {
	rec, err := HashPassword(password)
	return Static{User: user, Record: rec}, err
}

// CredentialsPath is where the admin login lives inside the data directory.
func CredentialsPath(dataDir string) string { return filepath.Join(dataDir, "admin.json") }

type credFile struct {
	SchemaVersion int    `json:"schema_version"`
	User          string `json:"user"`
	Password      string `json:"password"` // a pbkdf2-sha256 record, never the password itself
}

// SaveCredentials writes admin.json atomically with mode 0600.
func SaveCredentials(dataDir, user, password string) error {
	if user == "" {
		return errors.New("user name is empty")
	}
	rec, err := HashPassword(password)
	if err != nil {
		return err
	}
	data, _ := json.MarshalIndent(credFile{1, user, rec}, "", "  ")
	return fsutil.WriteFileAtomic(CredentialsPath(dataDir), append(data, '\n'), 0o600)
}

// FileSource reads admin.json, caching it until the file changes.
type FileSource struct {
	Path string

	mu    sync.Mutex
	stamp [2]int64 // mtime ns, size
	cred  Credentials
}

func NewFileSource(dataDir string) *FileSource { return &FileSource{Path: CredentialsPath(dataDir)} }

func (f *FileSource) Current() (Credentials, error) {
	st, err := os.Stat(f.Path)
	if os.IsNotExist(err) {
		return Credentials{}, ErrNoCredentials
	}
	if err != nil {
		return Credentials{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	stamp := [2]int64{st.ModTime().UnixNano(), st.Size()}
	if f.cred.Record != "" && stamp == f.stamp {
		return f.cred, nil
	}
	data, err := os.ReadFile(f.Path)
	if err != nil {
		return Credentials{}, err
	}
	var cf credFile
	if err := json.Unmarshal(data, &cf); err != nil || cf.User == "" || cf.Password == "" {
		return Credentials{}, errors.New("admin.json is malformed")
	}
	f.cred, f.stamp = Credentials{User: cf.User, Record: cf.Password}, stamp
	return f.cred, nil
}

// Exists reports whether an admin.json is present.
func Exists(dataDir string) bool {
	_, err := os.Stat(CredentialsPath(dataDir))
	return err == nil
}

// Layered prefers <data>/admin.json when it exists and otherwise uses Fallback (the flags/environment
// login). Writing admin.json, from `setup` or from the Settings page, therefore takes over without a
// restart.
type Layered struct {
	File     *FileSource
	Fallback Source
}

func (l Layered) Current() (Credentials, error) {
	cur, err := l.File.Current()
	if errors.Is(err, ErrNoCredentials) && l.Fallback != nil {
		return l.Fallback.Current()
	}
	return cur, err
}

var weakPasswords = map[string]bool{"password": true, "12345678": true, "123456789": true, "admin123": true, "qwertyui": true, "letmein1": true}

// CheckPassword is a floor, not a policy: it stops the obvious mistakes on a device that sits on a home
// network. Both `setup` and the Settings page use it.
func CheckPassword(user, pw string) error {
	switch {
	case len([]rune(pw)) < 8:
		return errors.New("the password must be at least 8 characters")
	case strings.EqualFold(pw, user) || strings.EqualFold(pw, "admin") || weakPasswords[strings.ToLower(pw)]:
		return errors.New("that password is too easy to guess")
	}
	return nil
}

func userEqual(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}
