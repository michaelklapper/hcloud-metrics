// Command hcloud-metrics reads metrics from Hetzner Cloud projects. Run it
// with --help for an overview.
package main

import (
	"os"
	"runtime/debug"

	"github.com/michaelklapper/hcloud-metrics/internal/cli"
)

// version is set at build time: -ldflags "-X main.version=v0.1.0".
var version = ""

func main() {
	cli.Version = version
	if cli.Version == "" {
		cli.Version = "dev"
		if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			cli.Version = bi.Main.Version // go install …@v0.1.0
		}
	}
	os.Exit(cli.Execute())
}
