---
name: pre-pr-checks
description: Runs every check a hcloud-metrics pull request must pass (gofmt, go vet, staticcheck, gosec, govulncheck, golangci-lint, go test -race, gitleaks, no-reply commit authors) and fixes what fails. Use before creating or updating a pull request, before pushing a branch for review, and when asked whether the branch is ready.
---

# Pre-PR checks

Run this before every `gh pr create`, before pushing a branch others will
review, and before saying a branch is ready. A pull request is opened only
after `make check` passed on the exact commit being pushed.

## 1. Run

```bash
make check > /tmp/make-check.log 2>&1; echo "exit $?"; tail -40 /tmp/make-check.log
```

`make check` runs, in order, and stops at the first failure:

| Target | Tool | Catches |
|---|---|---|
| `tools` | — | a missing tool: ask the owner to run `brew bundle` (see `Brewfile`); do not install tools yourself |
| `vet` | gofmt, go vet | unformatted files, suspicious constructs |
| `staticcheck` | staticcheck | bugs, dead code, deprecated APIs |
| `gosec` | gosec | file permissions, injection, weak crypto, unchecked input |
| `govulncheck` | govulncheck | known vulnerabilities reachable from our code (needs network) |
| `golangci-lint` | golangci-lint (`.golangci.yml`) | errcheck, errorlint, bodyclose, noctx, misspell, … |
| `test` | go test -race | failing tests and data races |
| `gitleaks` | gitleaks | secrets in every commit of every branch and in uncommitted changes |
| `authors` | scripts/check-authors.sh | commits whose author or committer email is not a GitHub no-reply address |

Run a single target (`make gosec`) to iterate on one failure.

## 2. Fix

- Fix the cause, never the symptom: no `//nolint`, `#nosec` or gitleaks
  allowlist entry unless the finding is a proven false positive. Then
  suppress that one line only, with a comment saying why, and mention it in
  the PR description.
- Code changes follow `.claude/rules/effective-go.md` and test-first.
- **gitleaks finds a secret:** stop. Do not commit a fix on top: the secret
  is in history. Tell the owner which file and commit (the output is
  redacted), and that the secret must be revoked at its source first.
- **authors fails:** a commit carries a personal email. Stop and tell the
  owner; rewriting history is their call. The repo should be configured with
  `git config user.email <id>+<login>@users.noreply.github.com`.
- **govulncheck finds a vulnerability:** upgrade the module (`go get
  module@fixed-version && go mod tidy`) or the Go toolchain (`brew upgrade
  go`, then the `go` line in go.mod), and re-run.

Re-run `make check` from the start after fixing. Repeat until it passes.

## 3. Report

Before opening the PR, tell the owner in one short list: each target and
whether it passed, and anything suppressed with the reason. Put the same list
in the PR description under "Checks".
