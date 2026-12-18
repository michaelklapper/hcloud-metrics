.PHONY: build test lint install

build:
	go build -o hcloud-metrics ./cmd/hcloud-metrics

test:
	go test -race ./...

lint:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...

SKILL_DIR := $(HOME)/.claude/skills
BINDIR := $(or $(shell go env GOBIN),$(shell go env GOPATH)/bin)

install:
	go install ./cmd/hcloud-metrics
	mkdir -p $(SKILL_DIR)
	ln -sfn $(CURDIR)/skill/hcloud-metrics $(SKILL_DIR)/hcloud-metrics
	@echo "installed $(BINDIR)/hcloud-metrics and the Claude Code skill"
	@case ":$$PATH:" in *":$(BINDIR):"*) ;; *) echo "note: $(BINDIR) is not on your PATH; add it in ~/.zshrc: export PATH=\"$(BINDIR):\$$PATH\"" ;; esac
