.PHONY: build test lint install

build:
	go build -o hcloud-metrics ./cmd/hcloud-metrics

test:
	go test -race ./...

lint:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...

install:
	go install ./cmd/hcloud-metrics
