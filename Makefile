# Build, test and lint JaguarConnect. CI runs the same targets.
# The go command stamps the module version and VCS revision, time and
# modified flag into the binary (shown by --version); keep -buildvcs on.
GOFLAGS_BUILD := -trimpath -ldflags "-s -w"
FUZZTIME ?= 30s

.PHONY: all build build-arm64 test race fuzz lint vuln check clean

all: check build-arm64

build:
	go build $(GOFLAGS_BUILD) -o dist/jaguarconnect ./cmd/jaguarconnect

# Raspberry Pi Zero 2 W, Raspberry Pi OS Lite 64-bit.
build-arm64:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(GOFLAGS_BUILD) -o dist/jaguarconnect-linux-arm64 ./cmd/jaguarconnect
	cd dist && sha256sum jaguarconnect-linux-arm64 > jaguarconnect-linux-arm64.sha256

test:
	go test ./...

race:
	go test -race -cover ./...

fuzz:
	go test -run='^$$' -fuzz=FuzzSplitPackets -fuzztime=$(FUZZTIME) ./internal/iap
	go test -run='^$$' -fuzz=FuzzHandleFrame -fuzztime=$(FUZZTIME) ./internal/iap

lint:
	test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...
	golangci-lint run ./...
	staticcheck ./...

vuln:
	govulncheck ./...

check: lint race vuln

clean:
	rm -f dist/jaguarconnect dist/jaguarconnect-linux-arm64 dist/jaguarconnect-linux-arm64.sha256
