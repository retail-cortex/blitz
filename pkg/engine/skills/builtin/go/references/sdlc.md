# Go SDLC, Formatting, Linting, Security & Release

Use the project's build wrapper when one is configured (e.g., `bazel test --config=race //...`, `tools/check_format.sh`, `Makefile`), or the standard Go toolchain commands below.

## 1. Formatting & Imports

- **Format:** `gofmt -s -w .` (or `gofmt -l .` in CI to fail on unformatted files).
- **Imports:** group standard library, third-party modules, and local module imports cleanly (`goimports -w .` or `gci`).
- **Modernize:** `go fix ./...` when upgrading the `go` directive in `go.mod`.

## 2. Static Analysis & Linting

- **Compiler vet:** `go vet ./...` — run on every change.
- **Meta-linter (`golangci-lint run`):** configure `.golangci.yml` with high-signal linters:
  - Core correctness: `errcheck`, `govet`, `ineffassign`, `staticcheck`, `unused`, `errorlint`, `bodyclose`, `nilerr`.
  - Hygiene: `misspell`, `revive` (exported doc comments), `gocritic`, `exhaustive`.

## 3. Dependency & Vulnerability Hygiene

- **Tidy & verify:**
  - `go mod tidy` — prune unused deps and sync `go.sum`; in CI verify `git diff --exit-code go.mod go.sum`.
  - `go mod verify` — verify downloaded module checksums against `go.sum`.
- **Vulnerability scanning (`govulncheck`):**
  - Run `govulncheck ./...` before opening PRs, before releases, and **every time `go.mod` or `go.sum` changes** (catches reachable CVEs in stdlib and dependencies).
- **Multi-module local dev:** use `go work init` / `go.work` locally when editing across modules, and keep `go.work` out of git unless the repo is intentionally a workspace.

## 4. Testing, Race Detection, Coverage & Benchmarks

- **Unit & race tests:** `go test -race ./...` (always enable `-race` in CI and local pre-commit checks).
- **Coverage:**
  ```sh
  go test -race -coverprofile=coverage.out ./...
  go tool cover -func=coverage.out
  ```
- **Benchmarks & fuzzing:**
  - `go test -bench=. -benchmem -run=^$ ./...` to measure allocations (`B/op`, `allocs/op`) before optimizing.
  - `go test -fuzz=FuzzParse -fuzztime=30s ./...` for parsers, decoders, and untrusted input handlers.

## 5. Build, Cross-Compilation & Release

- **Reproducible static binaries:**
  ```sh
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/myapp ./cmd/myapp
  ```
- **Inspect embedded build metadata:** `go version -m bin/myapp` verifies the Go toolchain version and exact module versions compiled into the release binary.
- **Pre-merge checklist:** `gofmt -l .` empty → `go mod tidy` clean → `go vet ./...` & linter pass → `go test -race ./...` & coverage pass → `govulncheck ./...` clean.
