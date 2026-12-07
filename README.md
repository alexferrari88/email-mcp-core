# Email MCP Core — Lightweight IMAP/SMTP MCP Server in Go

Email MCP Core is a lightweight, self-hosted Model Context Protocol server that lets AI agents read, search, draft and send emails through standard IMAP and SMTP accounts.

**Less overhead. More email.** Start with one Go executable, a JSON file and an IMAP password. Search returns paginated metadata. Bodies and attachments are separate calls. The default configuration exposes six read-only tools. Enable writes per account.

## Quick start

Clone the repository and install with Go 1.27.4 or newer.

```sh
git clone https://github.com/alexferrari88/email-mcp-core.git
cd email-mcp-core
go install ./cmd/email-mcp-core
install -m 600 examples/generic.json config.json
```

Set the address, IMAP host and username in `config.json`. Set `MAIL_PASSWORD` in the environment that launches the client, or replace `password_env` with `password_file` pointing to an owner-only file. Use the full path to the executable if the Go bin directory is outside your PATH.

```sh
email-mcp-core doctor -config config.json -connect
```

Doctor checks TLS and authentication on each configured mail endpoint. Test locally with Codex using `.codex/config.toml` in your project:

```toml
[mcp_servers.email]
command = "/absolute/path/to/email-mcp-core"
args = ["stdio", "-config", "/absolute/path/to/config.json"]
env_vars = ["MAIL_PASSWORD"]
```

Restart Codex and ask it to call `list_accounts`. A terminal running `email-mcp-core stdio` by itself waits for MCP protocol input.

- [ChatGPT, Codex and Claude setup and verification](docs/clients.md)
- [OVHcloud Zimbra Starter, Gmail, Fastmail, iCloud and custom-domain mail settings](docs/providers.md)
- [Docker, Compose and VPS deployments](docs/deployment.md)
- [Configuration and tool reference](docs/configuration.md) · [Architecture](docs/architecture.md)
- [Threat model, OAuth and safe sending](docs/security.md)
- [Benchmarks and competitive comparison](docs/performance.md) · [Competition research](docs/competition.md)

## Local and remote use

Use stdio for a same-machine client. For remote use, run `email-mcp-core serve -config config.json` and connect to `/mcp` over Streamable HTTP. HTTP starts on loopback and requires authentication. Compatible clients such as Codex can use a static bearer token. For ChatGPT, pair the OAuth resource-server mode with a supported authorization server and a reachable HTTPS endpoint or supported Secure MCP Tunnel. See the [client guide](docs/clients.md) for what has been verified.

An instance is for one trusted operator. An authenticated client can access every configured account under that account's permissions. Keep only the mailboxes you intend to expose to that client. Use separate instances for different trust boundaries.

## Installation and development

The first release is prepared for Linux, macOS and Windows binaries on amd64 and arm64, plus a non-root Linux container. See [publication status](docs/publication.md) for release and registry steps. To install straight from the public source, run `go install github.com/alexferrari88/email-mcp-core/cmd/email-mcp-core@main`.

```sh
go test ./...
go test -race ./...
go vet ./...
govulncheck ./...
```

The tests use local fixtures. MIT licensed. See [contributing](CONTRIBUTING.md) and [security reporting](SECURITY.md).
