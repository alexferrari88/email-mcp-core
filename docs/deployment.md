# Docker and Linux VPS deployment

Email MCP Core exposes Streamable HTTP at `/mcp`. The Compose example publishes the endpoint to host loopback only. Keep it there when a reverse proxy or a tunnel on the same host terminates HTTPS. The MCP server still enforces authentication.

## Docker Compose

From a checkout, use [the Compose file](../deploy/compose/compose.yml) and [sample account](../deploy/compose/config.example.json).

Use Docker Engine 28 or newer for the loopback port binding in this example. Earlier releases could let hosts on the same local network reach a loopback-published port. [Docker port publishing documentation](https://docs.docker.com/engine/network/port-publishing/).

1. Copy the sample configuration to a private directory. Edit the IMAP host, login and address. The sample enables read-only mailbox access.
2. Put the mailbox password in a file named `mail_password` and a long random bearer token in a file named `mcp_token`. Put both files in a private directory dedicated to this service. Set the config and both files to mode `0600` or `0400`. Use mode `0700` for the secrets directory.
3. Configure the mounts and start the service.

   ```bash
   export EMAIL_MCP_CONFIG="$PWD/private/config.json"
   export EMAIL_MCP_SECRETS="$PWD/private/secrets"
   export EMAIL_MCP_UID="$(id -u)" EMAIL_MCP_GID="$(id -g)"
   docker compose -f deploy/compose/compose.yml up -d
   ```

Those UID and GID settings assume rootful Docker on Linux using the host ID mapping and a non-root host user. For rootless Docker or a daemon with user namespace remapping, make the bind-mounted files readable by the mapped nonzero UID and GID. Keep the owner-only file modes. The image defaults to `65532:65532`.

The Compose file points to the versioned GHCR image. For a local checkout, build once and override the image name.

```bash
docker build -t email-mcp-core:local .
export EMAIL_MCP_IMAGE=email-mcp-core:local
docker compose -f deploy/compose/compose.yml up -d
```

Check config, TLS and credentials without sending or modifying mail.

```bash
docker compose -f deploy/compose/compose.yml exec email-mcp-core \
  /email-mcp-core doctor -config /etc/email-mcp-core/config.json -connect
```

The container uses a read-only filesystem with all Linux capabilities dropped. Bind mounts keep your config and secrets outside the image. Keep the app's bridge network dedicated to trusted services.

## Native systemd deployment

Use the [sample unit](../deploy/systemd/email-mcp-core.service) on a Linux VPS. Create a dedicated system user and group named `email-mcp-core`. Install the binary at `/opt/services/email-mcp-core/bin/email-mcp-core` with root ownership and mode `0755`. Give the service user owner-only access to `/opt/services/email-mcp-core/config.json` and each secret file listed in it.

Configure `http.listen` to `127.0.0.1:8080`. Use absolute secret paths, enable bearer-token or OAuth authentication, and choose the client setup in [MCP clients](clients.md). Run `doctor -connect` as the service user before starting the unit.

Install the sample unit in `/etc/systemd/system/` and start it.

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now email-mcp-core.service
sudo systemctl status email-mcp-core.service
```

## HTTPS ingress

For a same-host reverse proxy, keep the application listener private and include the actual public hostname in `http.allowed_hosts`. Forward the complete `/mcp` path and authorization header, along with any OAuth protected-resource metadata path advertised by the server. Turn off response buffering and request-header logging for these routes.

For remote use, provide a valid HTTPS certificate at the ingress and the client-appropriate MCP authentication. Configure OAuth for ChatGPT and consult the [client instructions](clients.md) for OpenAI Secure MCP Tunnel. Use the same host and resource path consistently for discovery, token issuance and resource access.

## Artifact verification

Download the archive for your OS and architecture plus the release's `checksums.txt`. Verify the downloaded archive against its SHA-256 entry. On Linux, with the files in the same directory, run `sha256sum --check --ignore-missing checksums.txt`. Each release archive has a matching CycloneDX SBOM and GitHub build attestation. The image has BuildKit provenance, an image SBOM and dependency notices under `/licenses`. Release archives include the Go and application dependency notices alongside the binary.

Run `bash scripts/release.sh v0.1.0 /tmp/email-mcp-core-dist` on Linux to build six native archives and checksums locally. To generate the per-platform SBOMs too, install `cyclonedx-gomod` and set `EMAIL_MCP_SBOM=1` when running the script. Release tags trigger the GitHub workflow, which pushes the GHCR image and creates a draft GitHub Release. Follow [publication](publication.md) before pushing a release tag.
