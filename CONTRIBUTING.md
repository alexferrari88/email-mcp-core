# Contributing

Use Go 1.27.4 or newer. Run `gofmt`, `go test ./...`, `go test -race ./...`, `go vet ./...`, and `govulncheck ./...` before proposing a change. The mail and OAuth tests use local fixtures.

Keep the tool catalog small and backwards compatible. Document permission changes, behavior on older mail servers, size limits and partial failures. Benchmark changes that affect startup, dependency size or normal mail operations using the [performance guide](docs/performance.md).

Use synthetic addresses and messages in issues, logs and tests. Follow the [security reporting process](SECURITY.md) for vulnerabilities.
