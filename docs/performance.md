# Performance and tool wire sizes

Measured on 7 December 2026 on a Debian 13 Linux/amd64 VM with eight visible AMD EPYC 9645 vCPUs and kernel 6.12.113. The build used Go 1.27.4, MCP Go SDK 1.9.0, Docker Engine 29.9.1, Buildx 0.39.1, Python 3.13.5 and tiktoken 0.14.0.

## Process and image

| Metric | Measurement |
|---|---:|
| Cold process startup through stdio initialization, p50 / p95 | 8.52 / 9.66 ms |
| Idle RSS, p50 / p95 | 13,547,520 / 16,588,800 bytes |
| Stripped Linux/amd64 executable | 12,136,608 bytes |
| Linux/amd64 OCI layers, compressed / uncompressed | 5,056,654 / 12,401,664 bytes |
| Linux/arm64 OCI layers, compressed / uncompressed | 4,622,035 / 11,602,944 bytes |

Startup includes process creation and the MCP `2025-11-25` initialize exchange. The harness launches 30 fresh processes with warm OS caches and samples each process's `VmRSS` 50 ms after initialization. OCI measurements sum layer sizes and omit manifest and attestation overhead. The arm64 image was cross-built.

## Request latency

| Stdio workload | Operations | In flight | p50 | p95 | Requests/s |
|---|---:|---:|---:|---:|---:|
| List configured accounts | 500 | 1 | 0.173 ms | 0.329 ms | 5,327 |
| List configured accounts | 500 | 8 | 0.259 ms | 0.469 ms | 17,714 |
| Search a local TLS IMAP inbox, five results | 100 | 1 | 2.79 ms | 3.86 ms | |
| Search a local TLS IMAP inbox, five results | 100 | 4 | 4.19 ms | 6.19 ms | 825 |
| Fetch a local TLS IMAP email as plain text | 100 | 1 | 2.18 ms | 2.66 ms | |

`list_accounts` measures stdio request handling without opening a mail connection. Search and read go through the running MCP server to a separate authenticated TLS IMAP fixture on loopback with 25 synthetic messages. Those timings include TCP connection, TLS, IMAP authentication, selection, search or fetch, and JSON-RPC response delivery. Real provider latency depends on network distance and the provider's mailbox and search implementation.

Direct Go mail-service benchmarks, measured separately from stdio, gave median per-operation timings across five benchmark runs of 2.61 ms for one-result search on a fresh connection, 0.42 ms for a prototype reusing a connection for 32 searches, and 1.82 ms for a multipart message read. The prototype repeats read-only selection and metadata fetch against a fixture with one matching message. Reuse saved roughly 2.19 ms per search here. V1 uses on-demand connections to keep cancellation, account isolation and session lifecycle simple. Wide-area measurements would help assess pooling for high-volume deployments.

## Tool catalog and examples

| Payload | UTF-8 bytes | Estimated `o200k_base` tokens |
|---|---:|---:|
| Default read-only catalog, compact array with six tools | 3,039 | 674 |
| Default read-only catalog, complete `tools/list` response | 3,115 | 700 |
| All permissions enabled, compact array with 11 tools | 5,945 | 1,344 |
| All permissions enabled, complete `tools/list` response | 6,021 | 1,370 |
| List one account, writes enabled | 153 | 48 |
| Search result with five messages plus pagination cursor | 1,429 | 596 |
| Read one message with a short plain-text body | 686 | 227 |

The tool response measurements include the entire serialized JSON-RPC line excluding its newline. Search and read use the synthetic fixture and a read-only account. The token figures count the measured serialized strings with tiktoken's `o200k_base`. Actual model costs depend on how the client passes tools and results to its model. [tiktoken](https://github.com/openai/tiktoken).

See the [competition notes](competition.md) for same-machine native stdio discovery measurements against three upstream releases.

## Reproduce the run

Use a Linux checkout and run the following from the repository root.

```bash
scratch=$(mktemp -d)
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=v0.1.0" \
  -o "$scratch/email-mcp-core" ./cmd/email-mcp-core
go build -o "$scratch/fixture" ./scripts/bench/fixture
docker buildx build --platform linux/amd64,linux/arm64 --build-arg VERSION=v0.1.0 \
  --provenance=mode=max --sbom=true --output "type=oci,dest=$scratch/image.tar" .
uv run --no-project --with tiktoken==0.14.0 python scripts/bench/measure.py \
  "$scratch/email-mcp-core" --fixture "$scratch/fixture" \
  --oci-archive "$scratch/image.tar" --tokens
go test ./internal/mail -run '^$' -bench '^BenchmarkIMAP' -benchmem -count=5
```

Use `--arch arm64` to report the arm64 image size. Omitting `--tokens` lets the Python harness run with the standard library only. Omitting `--fixture` or `--oci-archive` skips the mail or image measurements, respectively. All email measurements use loopback and ephemeral synthetic credentials.
