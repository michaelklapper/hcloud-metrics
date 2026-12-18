package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/michaelklapper/hcloud-metrics/internal/schedule"
)

func stubLaunchd(t *testing.T, exe string) (agents string, calls *[]string) {
	t.Helper()
	agents = t.TempDir()
	var c []string
	oldRun, oldExe, oldDir := runCommand, executable, launchAgentsDir
	runCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		c = append(c, name+" "+strings.Join(args, " "))
		if len(args) > 0 && args[0] == "print" {
			return []byte("\tstate = not running\n\tlast exit code = 0\n"), nil
		}
		return nil, nil
	}
	executable = func() (string, error) { return exe, nil }
	launchAgentsDir = func() (string, error) { return agents, nil }
	t.Cleanup(func() { runCommand, executable, launchAgentsDir = oldRun, oldExe, oldDir })
	return agents, &c
}

func TestScheduleInstallUninstall(t *testing.T) {
	env := testEnv(t, noAPI(t))
	agents, calls := stubLaunchd(t, "/opt/bin/hcloud-metrics")
	if _, _, err := run(t, env, "", "schedule", "install"); err != nil {
		t.Fatal(err)
	}
	plist := filepath.Join(agents, schedule.Label+".plist")
	b, err := os.ReadFile(plist)
	if err != nil || !strings.Contains(string(b), "/opt/bin/hcloud-metrics") || !strings.Contains(string(b), env.Home) {
		t.Fatalf("plist %v:\n%s", err, b)
	}
	joined := strings.Join(*calls, "\n")
	if !strings.Contains(joined, "launchctl bootout") || !strings.Contains(joined, "launchctl bootstrap") || !strings.Contains(joined, plist) {
		t.Fatalf("launchctl calls:\n%s", joined)
	}

	out, _, err := run(t, env, "", "schedule", "status")
	if err != nil || !strings.Contains(out, "loaded: yes") || !strings.Contains(out, "last exit code = 0") {
		t.Fatalf("status = %q, %v", out, err)
	}

	if _, _, err := run(t, env, "", "schedule", "uninstall"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(plist); !os.IsNotExist(err) {
		t.Fatalf("plist still there: %v", err)
	}
}

func TestScheduleInstallRefusesGoRunBinary(t *testing.T) {
	env := testEnv(t, noAPI(t))
	_, calls := stubLaunchd(t, "/var/folders/x/T/go-build99/b001/exe/hcloud-metrics")
	_, _, err := run(t, env, "", "schedule", "install")
	if err == nil || !strings.Contains(err.Error(), "make install") {
		t.Fatalf("err = %v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("launchctl called: %v", *calls)
	}
}
