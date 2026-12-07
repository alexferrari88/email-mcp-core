# Security and deployment boundaries

Email MCP Core serves one trusted operator. Every authenticated session can use each configured account subject to its server-side permissions. Use separate processes, configurations and OAuth resources or bearer tokens for different users or trust boundaries.

| Threat | Control and residual risk |
|---|---|
| Credential theft and interception | TLS with hostname and certificate verification for IMAP and SMTP, including mandatory STARTTLS. Use environment references or owner-only secret files and app passwords when available. Run as a dedicated user. Treat any process with access to the launcher's environment as trusted. |
| Unauthorized writes | Read-only by default. Write tools are present only when an account enables them, and each call rechecks the selected account. Configure provider-side account restrictions where practical. |
| Prompt injection and exfiltration | Subjects, names, bodies and attachments are untrusted fields. Server and tool instructions identify the boundary. The server never follows links, loads remote images or runs content. The MCP client can still send mailbox data to its model provider. Use the client's approval settings before sharing or sending. |
| Cross-account access and stale IDs | Require an account selection when there are multiple accounts. Mailbox handles include their account, folder, UIDVALIDITY and UID. The server checks them before using an existing message. Treat handles as locators. |
| Attachments and injection | Bounded explicit retrieval as data. The server avoids filesystem paths derived from messages. Outbound address and header validation rejects controls. HTML may contain untrusted content, so consumers should avoid rendering it in a privileged context. |
| Replay and duplicate submission | Rotate static bearer tokens after exposure. Use short-lived OAuth access tokens. Bearer credentials can be replayed until invalidated. SMTP sends are rate-limited and are never automatically retried after an ambiguous outcome. Application state is process-local. |
| DNS rebinding and malicious browser origins | HTTP checks the canonical request Host against loopback or the configured allowlist, rejects browser Origin headers, and authenticates each MCP request. Ignore forwarded Host and Origin overrides. Restrict direct access to private proxy listeners. |
| Denial of service | Bound request bytes, concurrent HTTP handlers and mail operations, network deadlines, mail volumes and recipients. Rate-limit connections at the reverse proxy for internet-facing service. |
| Supply chain | Use the official MCP Go SDK and established Go email libraries. Run race, vulnerability and secret checks in CI. Use checksums and release provenance where supported. |

## Approvals and sending

MCP annotations describe behavior for clients that can prompt for approval. The client can show the exact recipients and message for operator review. The server has no independent send approval channel. Enabling `permissions.send` grants the configured client the ability to submit mail. Neither a prompt instruction nor an annotation is a server-side approval check.

When SMTP acknowledges DATA, report acceptance separately from the optional IMAP Sent copy. When the connection fails without the final DATA outcome, check delivery manually. A repeated tool call is a new send. Use provider delivery logs or the Sent copy to investigate. The API has no permanent delete or expunge operation.

## HTTP authentication

- For static bearer auth, configure exactly one of `http.bearer_token_env` or `http.bearer_token_file`. Generate 32 or more random bytes and encode them for use as a bearer token. Configure the client via a secret reference. Restrict cleartext HTTP to loopback or an isolated proxy backend.
- For OAuth, configure `http.oauth` and an HTTPS authorization server. The server advertises OAuth Protected Resource Metadata at `/.well-known/oauth-protected-resource/mcp`. It checks RFC 9068 JWT access-token type, signature with issuer keys, issuer, exact resource audience, expiration, time claims, one authorized subject and the configured scope. Configure refresh tokens and client registration at the authorization server. The [client guide](clients.md) covers ChatGPT setup. See [MCP authorization](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization) and [RFC 9068](https://www.rfc-editor.org/rfc/rfc9068.html).
- Configure `http.allowed_hosts` with the public hostname. Use `tls_cert_file` and `tls_key_file` for direct HTTPS. A non-loopback HTTP listener behind a private TLS-terminating proxy requires `behind_proxy: true` and explicit allowed hosts. Allow only the proxy to reach that listener. Remove auth headers and mail inputs and outputs from access logs.
