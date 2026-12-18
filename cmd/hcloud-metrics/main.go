// Command hcloud-metrics reads metrics from Hetzner Cloud projects. Run it
// with --help for an overview.
package main

import (
	"os"

	"github.com/michaelklapper/hcloud-metrics/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
