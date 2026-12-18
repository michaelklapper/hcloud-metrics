package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/michaelklapper/hcloud-metrics/skill"
)

func TestSkillInstallReplacesSymlinkAndUninstalls(t *testing.T) {
	env := testEnv(t, noAPI(t))
	dir := t.TempDir()
	// an old "make install" symlink into a checkout must not be written through
	checkout := t.TempDir()
	os.WriteFile(filepath.Join(checkout, "SKILL.md"), []byte("repo copy"), 0o644)
	os.Symlink(checkout, filepath.Join(dir, "hcloud-metrics"))

	out, _, err := run(t, env, "", "skill", "install", "--dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(checkout, "SKILL.md")); string(b) != "repo copy" {
		t.Fatal("install wrote through the symlink into the checkout")
	}
	got, err := os.ReadFile(filepath.Join(dir, "hcloud-metrics", "SKILL.md"))
	if err != nil || string(got) != string(skill.Markdown) {
		t.Fatalf("installed skill differs: %v", err)
	}
	if fi, _ := os.Lstat(filepath.Join(dir, "hcloud-metrics")); fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("still a symlink")
	}
	if !strings.Contains(out, filepath.Join(dir, "hcloud-metrics", "SKILL.md")) {
		t.Fatalf("output = %q", out)
	}
	if _, _, err := run(t, env, "", "skill", "uninstall", "--dir", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "hcloud-metrics")); !os.IsNotExist(err) {
		t.Fatalf("not removed: %v", err)
	}
}

func TestSkillShow(t *testing.T) {
	env := testEnv(t, noAPI(t))
	out, _, err := run(t, env, "", "skill", "show")
	if err != nil || out != string(skill.Markdown) {
		t.Fatalf("show: %v", err)
	}
}

func TestVersionFlag(t *testing.T) {
	env := testEnv(t, noAPI(t))
	old := Version
	Version = "v1.2.3"
	defer func() { Version = old }()
	out, _, err := run(t, env, "", "--version")
	if err != nil || !strings.Contains(out, "v1.2.3") {
		t.Fatalf("--version = %q, %v", out, err)
	}
}
