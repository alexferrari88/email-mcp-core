# Connect Email MCP Core to Codex, ChatGPT or Claude

Start with a read-only configuration. [Configure a mailbox](providers.md) and run `doctor` before connecting a client. After connecting, ask the client to list configured accounts. Test search against a mailbox you control before enabling write permissions.

| Client | Local verification |
| --- | --- |
| MCP Inspector 2.18.0 | Strict tool discovery and `list_accounts` over stdio and static-bearer loopback HTTP. |
| Codex CLI 0.167.0 | App server discovered all six default read tools and called `list_accounts` over stdio and static-bearer loopback HTTP. |
| Claude Code CLI 2.1.329 | `claude mcp list` reported a working connection over stdio and static-bearer loopback HTTP. |
| ChatGPT, Claude Desktop and Claude web | Setup instructions follow official documentation. Live connections and OAuth sign-ins remain unverified. |

## Codex

For Codex CLI, the IDE extension and the Codex app, add this to a trusted project's `.codex/config.toml` or to `~/.codex/config.toml` for all local projects. Replace both absolute paths. If you use mounted password files, omit `env_vars`. [Codex MCP configuration](https://developers.openai.com/codex/mcp)

```toml
[mcp_servers.email]
command = "/absolute/path/to/email-mcp-core"
args = ["stdio", "-config", "/absolute/path/to/email-mcp.json"]
env_vars = ["ZIMBRA_MAIL_PASSWORD"]
```

For Streamable HTTP, configure `http.bearer_token_env` or `http.bearer_token_file` on the server and provide the same token to Codex through its process environment. Set the HTTPS URL for a remote deployment. See [deployment](deployment.md).

```toml
[mcp_servers.email]
url = "https://mail-mcp.example.com/mcp"
bearer_token_env_var = "EMAIL_MCP_TOKEN"
```

With an OAuth-configured server, omit `bearer_token_env_var`, set `scopes = ["email.mcp"]` or your configured scope, and run `codex mcp login email`. The authorization server needs a compatible registration method. For a preregistered client, use the redirect URI Codex reports. Use `/mcp` in a fresh Codex session to check the connection and tool list. [Codex OAuth setup](https://developers.openai.com/codex/mcp)

## ChatGPT

Use the authenticated HTTP endpoint with the OAuth configuration below. The UI flow is documented from OpenAI's current guide. A live ChatGPT sign-in and tool invocation remain unverified. [OpenAI custom MCP server guide](https://developers.openai.com/api/docs/guides/custom-mcp-server)

1. Deploy `serve` behind a public HTTPS endpoint or use [OpenAI Secure MCP Tunnel](#openai-secure-mcp-tunnel). Allow the MCP endpoint and protected-resource metadata path through the proxy.
2. Set up an external OAuth authorization server as described below. Keep the mailbox read-only while checking discovery.
3. Open [ChatGPT Plugins](https://chatgpt.com/plugins), choose **Add custom MCP server**, and enter the HTTPS `/mcp` URL or select your tunnel. Workspace permission and security restrictions apply.
4. Choose **OAuth**. Supply the OAuth client ID and any required client secret for a preregistered client, or choose the registration method supported by your authorization server.
5. Create and install the plugin, then select it in a chat. Sign in as the configured operator. Ask it to run `list_accounts`.

ChatGPT supports approval prompts based on the tool's annotations. Review the exact tool inputs and recipients before approving a write. Approval comes from the client. The server independently checks the configured per-account permission.

### OAuth authorization server

Set the issuer, HTTPS resource URL, operator's stable token subject and scope in the service JSON.

```json
{
  "http": {
    "listen": "127.0.0.1:8080",
    "allowed_hosts": ["mail-mcp.example.com"],
    "oauth": {
      "issuer": "https://auth.example.com/",
      "resource": "https://mail-mcp.example.com/mcp",
      "subject": "operator-account-subject",
      "scope": "email.mcp"
    }
  }
}
```

Merge the `http` object into your existing mailbox configuration. The issuer must expose OIDC discovery and signing keys, use an authorization-code flow with S256 PKCE, and issue RFC 9068 JWT **access** tokens with the `at+jwt` media type, the exact resource URL in `aud`, and the configured scope. Enable RFC 8707 resource indicators so the authorization server binds the authorization request and access token to the MCP endpoint. Use a short token lifetime and restrict the application to the operator. ChatGPT supports predefined OAuth clients, Client ID Metadata Documents (CIMD) and Dynamic Client Registration (DCR). For a predefined client, copy the exact callback URI from the ChatGPT management page. [OpenAI OAuth requirements](https://developers.openai.com/plugins/build/auth), [MCP authorization specification](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization)

For example, Auth0 documents settings for the RFC 9068 access-token profile and the Resource Parameter Compatibility Profile. Set the Auth0 API identifier to the MCP resource URL, configure the permission matching your scope, and set `subject` to the operator's token `sub`. Verify authorization and token issuance with your own Auth0 tenant before depending on it. [Auth0 access-token profile](https://support.auth0.com/center/s/article/receive-the-client-id-claim-instead-of-the-azp-claim-in-an-auth0-access-token), [Auth0 resource parameter setting](https://support.auth0.com/center/s/article/mcp-audience-error-with-auth0)

An unauthenticated request to `/mcp` must produce a `401` Bearer challenge with a `resource_metadata` URL. Open the public metadata URL to check its issuer, canonical resource and scopes. Use the MCP Inspector or your OAuth client to test sign-in and an authenticated `list_accounts` call before connecting a mailbox that contains sensitive data.

### OpenAI Secure MCP Tunnel

The tunnel is an outbound transport for private integrations. OpenAI requires a Platform organization tunnel, a runtime API key and a healthy `tunnel-client` process. Creating a tunnel requires Tunnels Read and Manage. Running the client or selecting the tunnel requires Tunnels Read and Use. Associate the tunnel with the intended ChatGPT workspace. [OpenAI Secure MCP Tunnel setup](https://developers.openai.com/api/docs/guides/secure-mcp-tunnels)

1. Create a tunnel in [Platform tunnel settings](https://platform.openai.com/settings/organization/tunnels).
2. Install the [official tunnel client](https://github.com/openai/tunnel-client/releases/latest) on a machine that reaches your private HTTP MCP endpoint. Run `tunnel-client help quickstart` and initialize an HTTP profile with your tunnel ID and `--mcp-server-url` pointing to the private `/mcp` endpoint. Supply the runtime API key via the tunnel client's configured secret source.
3. Verify with `tunnel-client doctor --profile email --explain`, using the actual profile name, then keep `tunnel-client run --profile email` running.
4. Select **Tunnel** and **OAuth** when adding the custom MCP server in ChatGPT. Verify that OAuth discovery works through the tunnel and that the token audience matches `http.oauth.resource`.

Keep application OAuth enabled. Browser-facing authorization and token endpoints must be reachable for the OAuth flow. OpenAI's tunnel covers the MCP server path. Public plugin submission requires a stable, public HTTPS endpoint. Tunnel operation with this server remains unverified. [OpenAI tunnel OAuth and distribution](https://developers.openai.com/api/docs/guides/secure-mcp-tunnels#oauth)

## Claude Code

Register the binary for the current project and verify its server status. A password file is convenient when the CLI is launched outside the shell that holds the mailbox environment variables. [Claude Code MCP setup](https://code.claude.com/docs/en/mcp)

```sh
claude mcp add --transport stdio --scope local email -- \
  /absolute/path/to/email-mcp-core stdio -config /absolute/path/to/email-mcp.json
claude mcp list
```

For remote OAuth, use `claude mcp add --transport http --scope local email https://mail-mcp.example.com/mcp`. Open `/mcp` in Claude Code and follow its sign-in flow. The issuer must support the client registration mode you configure.

For static bearer authentication, provide the token as `EMAIL_MCP_TOKEN` in the Claude Code process environment and register it by variable name. Keep the single quotes so Claude expands the variable at launch.

```sh
claude mcp add-json --scope local email \
  '{"type":"http","url":"https://mail-mcp.example.com/mcp","headers":{"Authorization":"Bearer ${EMAIL_MCP_TOKEN}"}}'
```

## Claude Desktop and Claude web

For local use in Claude Desktop, add the server entry to `claude_desktop_config.json` and restart the app. On macOS, the file is in `~/Library/Application Support/Claude/`. On Windows, check `%APPDATA%\Claude\`. Use absolute paths and mounted password files or environment variables available to the Desktop process. Local availability depends on the client and workspace settings. [MCP SDK guide to Claude Desktop configuration](https://py.sdk.modelcontextprotocol.io/get-started/real-host/), [Claude Desktop local MCP help](https://support.claude.com/en/articles/10949351-getting-started-with-local-mcp-servers-on-claude-desktop)

```json
{
  "mcpServers": {
    "email": {
      "command": "/absolute/path/to/email-mcp-core",
      "args": ["stdio", "-config", "/absolute/path/to/email-mcp.json"]
    }
  }
}
```

For Claude web, open **Customize → Connectors**, add a custom connector with the public HTTPS `/mcp` URL, and choose the OAuth login method. Organization policies may require an administrator to enable it. Desktop and web sign-in and tool invocation remain unverified. [Claude custom connectors guide](https://support.claude.com/en/articles/11175166-get-started-with-custom-connectors-using-remote-mcp)
