// Package skill carries the Claude Code skill for hcloud-metrics, so the
// binary can install the copy that matches its own version.
package skill

import _ "embed"

// Markdown is skill/hcloud-metrics/SKILL.md.
//
//go:embed hcloud-metrics/SKILL.md
var Markdown []byte
