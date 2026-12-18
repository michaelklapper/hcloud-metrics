// Package creds keeps Hetzner API tokens in the system keychain (one entry per
// project) and finds the tool's home directory. Tokens never leave this package
// except as the return value of Token.
package creds

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zalando/go-keyring"
)

// Service is the keychain service name; the account is the project name.
const Service = "hcloud-metrics"

// ErrNoToken means the keychain has no token for the project.
var ErrNoToken = errors.New("no token")

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidProjectName accepts lower-case names like "myapp-staging".
func ValidProjectName(name string) error {
	if !projectName.MatchString(name) {
		return fmt.Errorf("invalid project name %s: use lower-case letters, digits and dashes, e.g. myapp-staging", Display(name))
	}
	return nil
}

// Display quotes a user-given project name for messages, unless it could be
// an API token pasted into the wrong place (long, or not a plausible name):
// then it is not shown at all.
func Display(name string) string {
	if len(name) > 40 || !projectName.MatchString(name) && strings.ContainsFunc(name, func(r rune) bool { return r >= 'A' && r <= 'Z' }) {
		return "(not shown: looks like a token — never pass a token as an argument)"
	}
	return fmt.Sprintf("%q", name)
}

// Token returns the stored token for project.
func Token(project string) (string, error) {
	tok, err := keyring.Get(Service, project)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", fmt.Errorf("project %q has no token in the Keychain; run: hcloud-metrics auth set %s: %w", project, project, ErrNoToken)
	}
	if err != nil {
		return "", keychainErr("read the token for", project, err)
	}
	return tok, nil
}

// SetToken stores (or replaces) the token for project.
func SetToken(project, token string) error {
	if err := keyring.Set(Service, project, token); err != nil {
		return keychainErr("store the token for", project, err)
	}
	return nil
}

// DeleteToken removes the token for project. A missing entry is not an error.
func DeleteToken(project string) error {
	err := keyring.Delete(Service, project)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return keychainErr("delete the token for", project, err)
	}
	return nil
}

// keychainErr explains a Keychain failure other than "no such entry".
func keychainErr(action, project string, err error) error {
	return fmt.Errorf(`could not %s %q in the macOS Keychain: %w
  - Keychain locked (after sleep, or in an SSH session)? Unlock it:
      security unlock-keychain ~/Library/Keychains/login.keychain-db
  - Clicked "Deny" on the Keychain prompt? Run the command again and choose
    "Always Allow".
  - Keychain Access → login → search "hcloud-metrics" shows the stored entries`, action, project, err)
}

// Home resolves the data directory: flag, then $HCLOUD_METRICS_HOME, then
// <UserConfigDir>/hcloud-metrics. A missing directory is created with mode
// 0700; an existing one is left as it is.
func Home(flag string) (string, error) {
	dir := flag
	if dir == "" {
		dir = os.Getenv("HCLOUD_METRICS_HOME")
	}
	if dir == "" {
		ucd, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("find config dir: %w", err)
		}
		dir = filepath.Join(ucd, "hcloud-metrics")
	}
	dir = filepath.Clean(dir)
	// #nosec G703 -- the directory is the user's own choice (--home, $HCLOUD_METRICS_HOME)
	if fi, err := os.Stat(dir); err == nil {
		if !fi.IsDir() {
			return "", fmt.Errorf("home %s is not a directory", dir)
		}
		return dir, nil // an existing directory keeps its permissions
	}
	// the umask can only remove permission bits, so this is 0700 at most
	// #nosec G703 -- see above: the user picks where their own data lives
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create home %s: %w", dir, err)
	}
	return dir, nil
}
