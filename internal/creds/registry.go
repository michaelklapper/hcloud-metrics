package creds

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// Registry lists the configured projects (names only, never tokens). The
// keychain cannot enumerate entries, so this file is the list.
type Registry struct{ Path string }

type registryFile struct {
	Projects []string `json:"projects"`
}

// List returns the registered projects, sorted. A missing file is empty.
func (r Registry) List() ([]string, error) {
	b, err := os.ReadFile(r.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", r.Path, err)
	}
	var f registryFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("parse %s: %w", r.Path, err)
	}
	slices.Sort(f.Projects)
	return slices.Compact(f.Projects), nil
}

// Add registers name; adding an existing name changes nothing.
func (r Registry) Add(name string) error {
	list, err := r.List()
	if err != nil {
		return err
	}
	if slices.Contains(list, name) {
		return nil
	}
	return r.write(append(list, name))
}

// Remove unregisters name.
func (r Registry) Remove(name string) error {
	list, err := r.List()
	if err != nil {
		return err
	}
	return r.write(slices.DeleteFunc(list, func(s string) bool { return s == name }))
}

func (r Registry) write(list []string) error {
	slices.Sort(list)
	b, err := json.MarshalIndent(registryFile{Projects: list}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(r.Path), ".projects-*.json")
	if err != nil {
		return fmt.Errorf("write %s: %w", r.Path, err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		return errors.Join(err, tmp.Close())
	}
	if err := tmp.Chmod(0o600); err != nil {
		return errors.Join(err, tmp.Close())
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), r.Path)
}
