.PHONY: build test lint install check vet staticcheck gosec govulncheck golangci-lint gitleaks authors tools

VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
BINDIR  := $(or $(shell go env GOBIN),$(shell go env GOPATH)/bin)

build:
	go build -ldflags "$(LDFLAGS)" -o hcloud-metrics ./cmd/hcloud-metrics

test:
	go test -race ./...

lint:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...

install:
	go install -ldflags "$(LDFLAGS)" ./cmd/hcloud-metrics
	$(BINDIR)/hcloud-metrics skill install
	@case ":$$PATH:" in *":$(BINDIR):"*) ;; *) echo "note: $(BINDIR) is not on your PATH; add it in ~/.zshrc: export PATH=\"$(BINDIR):\$$PATH\"" ;; esac

# --- checks: "make check" runs everything a pull request must pass ---------

TOOLS := golangci-lint staticcheck gosec govulncheck gitleaks

tools:
	@missing=""; for t in $(TOOLS); do command -v $$t >/dev/null || missing="$$missing $$t"; done; \
	if [ -n "$$missing" ]; then echo "missing:$$missing — install with: brew bundle" >&2; exit 1; fi

vet:
	@test -z "$$(gofmt -l .)" || (echo "not gofmt-formatted:"; gofmt -l .; exit 1)
	go vet ./...

staticcheck:
	staticcheck ./...

gosec:
	gosec -quiet -exclude-dir=.superpowers ./...

govulncheck:
	govulncheck ./...

golangci-lint:
	golangci-lint run ./...

gitleaks:
	gitleaks git --redact --no-banner --log-opts="--all" .   # every commit on every branch
	gitleaks git --redact --no-banner --pre-commit .          # uncommitted changes to tracked files

authors:
	@scripts/check-authors.sh

check: tools vet staticcheck gosec govulncheck golangci-lint test gitleaks authors
	@echo "make check: all passed"
