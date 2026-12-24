# Make ran recipes with /bin/sh whatever PATH held; keep that.
set shell := ["/bin/sh", "-cu"]

# CI (.github/workflows/ci.yml) runs these recipes, so a change here changes
# local runs and CI together, and a green `just check` predicts a green CI. CI
# pins golangci-lint (GOLANGCI_LINT_VERSION in ci.yml); a different local
# version may report different findings.

[private]
default:
    @just --list

# Matches the goreleaser build (.goreleaser.yaml): -trimpath drops local paths,
# -s -w strip the symbol table and DWARF, and main.version is what `sshp -v`
# prints. CGO_ENABLED=0 makes the binary static. ./sshp is git-ignored.
[doc("Build ./sshp the way goreleaser does")]
build:
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$(git describe --tags --always --dirty)" -o sshp ./cmd/sshp

# -count=1: Go's test cache cannot see everything these tests depend on (ssh,
# signals, the built binary), so a cached pass can be stale.
[doc("Run the tests with -race and -count=1")]
test:
    go test -race -count=1 ./...

vet:
    go vet ./...

[doc("Fail if gofmt would change any file")]
fmt:
    @out=$(gofmt -l .); [ -z "$out" ] || { echo "gofmt needed:" >&2; echo "$out" >&2; exit 1; }

[doc("Fail if go.mod or go.sum need go mod tidy")]
tidy:
    go mod tidy -diff

lint:
    @command -v golangci-lint >/dev/null || { echo "golangci-lint not found: brew install golangci-lint (CI uses the version pinned in ci.yml)" >&2; exit 1; }
    golangci-lint run ./...

[doc("shellcheck the scripts in scripts/")]
shellcheck:
    @command -v shellcheck >/dev/null || { echo "shellcheck not found: brew install shellcheck (ubuntu CI runners have it)" >&2; exit 1; }
    shellcheck scripts/*.sh

# Lets a Linux machine check that the darwin-only files (SIGINFO) still build.
# CI compiles and tests them natively on macos-latest.
[doc("Cross-compile for darwin, arm64 and amd64")]
cross:
    GOOS=darwin GOARCH=arm64 go build ./...
    GOOS=darwin GOARCH=amd64 go build ./...

[doc("Everything CI's Lint and Test jobs run")]
check: tidy vet fmt lint shellcheck test cross

# CI's flake job. The count is a parameter: just flake 50
[doc("Repeat the concurrency and signal tests (default 20 times)")]
flake count="20":
    go test -race -count={{ count }} -run 'TestConcurrency|TestSignal' ./...

# CI's release-check job. --snapshot with --skip=publish builds the archives and
# the cask into dist/ (git-ignored) and publishes nothing. Never run
# goreleaser release without --snapshot.
[doc("goreleaser check and a snapshot build; publishes nothing")]
release-check:
    @command -v goreleaser >/dev/null || { echo "goreleaser not found: brew install goreleaser" >&2; exit 1; }
    goreleaser check
    goreleaser release --snapshot --clean --skip=publish
