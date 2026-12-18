// Package schedule renders the launchd agent that runs "sync" periodically.
package schedule

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/template"
	"time"
)

// Label is the launchd job label.
const Label = "com.github.michaelklapper.hcloud-metrics.sync"

// DefaultInterval is how often sync runs.
const DefaultInterval = 15 * time.Minute

var plistTmpl = template.Must(template.New("plist").Funcs(template.FuncMap{"x": xmlEscape}).Parse(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>{{x .Label}}</string>
	<key>ProgramArguments</key>
	<array>
		<string>{{x .Binary}}</string>
		<string>sync</string>
		<string>-v</string>
		<string>--home</string>
		<string>{{x .Home}}</string>
		<string>--log-file</string>
		<string>{{x .Log}}</string>
	</array>
	<key>StartInterval</key>
	<integer>{{.Seconds}}</integer>
	<key>RunAtLoad</key>
	<true/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>{{x .LaunchdLog}}</string>
	<key>StandardErrorPath</key>
	<string>{{x .LaunchdLog}}</string>
</dict>
</plist>
`))

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// LogPath is where the scheduled sync writes its output (sync --log-file).
func LogPath(home string) string { return filepath.Join(home, "sync.log") }

// LaunchdLogPath catches what launchd itself sees: output from before sync
// opened its log, such as a missing binary or a crash. It stays tiny.
func LaunchdLogPath(home string) string { return filepath.Join(home, "launchd.log") }

// MaxLogBytes is the size at which sync.log is rotated to sync.log.1. With
// -v every 15 minutes and four projects that is roughly a month of runs;
// with the previous file kept, about two months are on disk.
const MaxLogBytes = 1 << 20

// RotateLog renames path to path.1 (replacing an older one) once it has
// reached max bytes. A missing file is fine.
func RotateLog(path string, max int64) error {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Size() < max {
		return nil
	}
	return os.Rename(path, path+".1")
}

// StableBinary maps a Homebrew Cellar path (which brew upgrade removes) to
// the <prefix>/bin link that keeps pointing at the current version.
func StableBinary(path string) string {
	dir := filepath.Dir(path) // <prefix>/Cellar/<formula>/<version>/bin
	if filepath.Base(dir) != "bin" {
		return path
	}
	cellar := filepath.Dir(filepath.Dir(filepath.Dir(dir)))
	if filepath.Base(cellar) != "Cellar" {
		return path
	}
	link := filepath.Join(filepath.Dir(cellar), "bin", filepath.Base(path))
	if target, err := filepath.EvalSymlinks(link); err == nil {
		if real, err := filepath.EvalSymlinks(path); err == nil && real == target {
			return link
		}
	}
	return path
}

// Plist renders the launchd agent. It carries no token and no environment:
// sync reads tokens from the Keychain itself.
func Plist(binary, home string, interval time.Duration) ([]byte, error) {
	var b bytes.Buffer
	err := plistTmpl.Execute(&b, map[string]any{
		"Label": Label, "Binary": binary, "Home": home,
		"Seconds": int(interval / time.Second), "Log": LogPath(home), "LaunchdLog": LaunchdLogPath(home),
	})
	return b.Bytes(), err
}

// CheckBinary refuses a binary that "go run" built in a temp dir: launchd
// would point at a file that disappears.
func CheckBinary(path string) error {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if strings.HasPrefix(part, "go-build") {
			return fmt.Errorf("%s is a temporary go run build; install the binary first: make install", path)
		}
	}
	return nil
}
