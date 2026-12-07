# Configuration and tools

Pass `-config PATH` after a command or set `EMAIL_MCP_CONFIG`. Configuration is JSON. On Unix, `config.json` and mounted secret files require owner-only access, typically mode 0600 or 0400. Use a user-only ACL on Windows. The executable runs in the working directory of its launcher. Use absolute secret paths with client launchers and services.

Each account requires an `id`, `address` and `imap` endpoint. An endpoint has a `host`, `username`, optional `tls` and `port`, and exactly one of `password_env` and `password_file`. The latter reads one line and permits an ending newline. The default TLS mode is implicit TLS (`"tls"`, IMAP 993, SMTP 465). For required STARTTLS, use `"starttls"` (IMAP 143, SMTP 587). Use `smtp` with the same endpoint shape when enabling sends. No credentials appear in the tool catalog.

## Writing mail

All permissions default to false. To enable drafting, submitting and editing in an account, add the following fields to that account, alongside its `imap`:

```json
{
  "permissions": {"draft": true, "send": true, "update": true},
  "smtp": {
    "host": "smtp.example.com",
    "tls": "starttls",
    "port": 587,
    "username": "me@example.com",
    "password_env": "MAIL_PASSWORD"
  },
  "drafts_folder": "Drafts"
}
```

Use special-use discovery where available or specify `drafts_folder` and `sent_folder`. Set `save_sent` only for an SMTP service that requires the client to append a Sent copy. For a service that files its own copy, keep the default `false`. A successful SMTP submission with a failed Sent copy still reports delivery acceptance. An uncertain submission requires checking the mailbox or provider before initiating any new send.

## Tool catalog

| Tool | Purpose |
|---|---|
| `list_accounts` | Account IDs and enabled permissions |
| `list_folders` | Folder names with special-use metadata |
| `search_emails` | Server-side folder search, metadata only, 10 messages by default and at most 25 per page |
| `read_email` | Bounded plain text by default or explicit HTML, plus attachment metadata |
| `read_thread` | Best-effort related message metadata in the same folder, at most 10 |
| `read_attachment` | Bounded base64 for a single explicitly requested MIME part |
| `create_draft` | Append a draft when `draft` is enabled |
| `send_email` | Submit a new message when `send` is enabled |
| `reply_email` | Submit a threaded reply or reply-all when `send` is enabled |
| `forward_email` | Submit a text forward when `send` is enabled |
| `update_email` | Set read or flagged state or perform a native IMAP MOVE when `update` is enabled |

Supply `account` if you have multiple accounts. Keep the opaque IDs and pagination cursors as returned. A mailbox reset invalidates its old IDs. Drafts and new messages accept text, HTML, or both. Replies and quoted forwards use plain text. Review the Reply-To shown by `read_email` before replying, particularly when it differs from From. Inspect the original message in a mail client before acting on truncated addressing. Handle draft submission from an email client. Attachment downloads require a separate call. The service treats all output mail content as untrusted. A new search is appropriate after moving mail.

The MCP response holds one compact text block with JSON. Search results omit bodies and attachments. Mail takes the remote provider's server-side search semantics, so text matching and special-use folder discovery can vary by server.

## Limits

| Key under `limits` | Default | Maximum |
|---|---:|---:|
| `operation_seconds` | 20 | 120 |
| `max_concurrent` | 4 | 16 |
| `max_message_bytes` | 2 MiB | 8 MiB |
| `max_body_bytes` | 12 KiB | 128 KiB |
| `max_attachment_bytes` | 64 KiB | 512 KiB |
| `max_recipients` | 10 | 50 |
| `send_interval_seconds` | 15 | 3,600 |

Set size limits in bytes. Mail body and attachment caps fit within the message cap. A server may return a truncation flag or a limit error depending on whether it can retrieve a useful partial result. Attachment retrieval needs the complete MIME message within the configured fetch limit. Use a mail client for larger messages and attachments. For outgoing mail use ASCII envelope addresses. Display names, subjects and bodies support Unicode. The request boundary is 8 MiB on either transport. Each process permits one send at a time for a given account, with the configured interval between attempts.

## Troubleshooting

- Wrong TLS or auth in `doctor -connect`: check the endpoint host, encryption mode, app-password requirements, and the secret supplied to the exact launcher.
- Stdio server exits immediately: confirm the binary path, secret environment, and Unix file mode. Stderr contains diagnostics. Stdout carries the MCP protocol.
- HTTP 401 or 403: check your authorization mode, the client authentication method, and `allowed_hosts`. In OAuth mode confirm the audience and scope in the issuer configuration. See the [OAuth setup](clients.md).
- A folder or MOVE tool fails: discover folder names with `list_folders` and check provider support. The application supports MOVE where the server advertises it.
