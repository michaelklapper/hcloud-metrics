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
		return fmt.Errorf("invalid project name %q: use lower-case letters, digits and dashes, e.g. myapp-staging", name)
	}
	return nil
}

// Token returns the stored token for project.
func Token(project string) (string, error) {
	tok, err := keyring.Get(Service, project)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", fmt.Errorf("project %q has no token in the Keychain; run: hcloud-metrics auth set %s: %w", project, project, ErrNoToken)
	}
	if err != nil {
		return "", fmt.Errorf("keychain read for %q: %w", project, err)
	}
	return tok, nil
}

// SetToken stores (or replaces) the token for project.
func SetToken(project, token string) error {
	if err := keyring.Set(Service, project, token); err != nil {
		return fmt.Errorf("keychain write for %q: %w", project, err)
	}
	return nil
}

// DeleteToken removes the token for project. A missing entry is not an error.
func DeleteToken(project string) error {
	err := keyring.Delete(Service, project)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("keychain delete for %q: %w", project, err)
	}
	return nil
}

// Home resolves the data directory: flag, then $HCLOUD_METRICS_HOME, then
// <UserConfigDir>/hcloud-metrics. It is created with mode 0700.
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
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create home %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("chmod home %s: %w", dir, err)
	}
	return dir, nil
}
