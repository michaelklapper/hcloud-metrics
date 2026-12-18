# Tools for working on hcloud-metrics. Install them with:
#
#   brew bundle            # in the repository root
#
# "make check" runs all of them; .claude/skills/pre-pr-checks runs it before
# every pull request. Users of the CLI need none of this: see the README.

brew "go"             # build and test; also runs go vet and go test -race
brew "golangci-lint"  # meta linter, configured in .golangci.yml
brew "staticcheck"    # bugs, simplifications, deprecated APIs
brew "gosec"          # security problems in Go code (file modes, TLS, injection)
brew "govulncheck"    # known vulnerabilities in the Go toolchain and dependencies
brew "gitleaks"       # secrets in the working tree and the whole git history
