// Package schedule renders the launchd agent that runs "sync" periodically.
package schedule

import (
	"bytes"
	"encoding/xml"
	"fmt"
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
		<string>--home</string>
		<string>{{x .Home}}</string>
	</array>
	<key>StartInterval</key>
	<integer>{{.Seconds}}</integer>
	<key>RunAtLoad</key>
	<true/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>{{x .Log}}</string>
	<key>StandardErrorPath</key>
	<string>{{x .Log}}</string>
</dict>
</plist>
`))

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// LogPath is where the scheduled sync writes its output.
func LogPath(home string) string { return filepath.Join(home, "sync.log") }

// Plist renders the launchd agent. It carries no token and no environment:
// sync reads tokens from the Keychain itself.
func Plist(binary, home string, interval time.Duration) ([]byte, error) {
	var b bytes.Buffer
	err := plistTmpl.Execute(&b, map[string]any{
		"Label": Label, "Binary": binary, "Home": home,
		"Seconds": int(interval / time.Second), "Log": LogPath(home),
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
