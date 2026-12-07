# First release and discovery

## GitHub

**Repository name** `email-mcp-core`

**Description** A fast, lightweight, self-hosted IMAP/SMTP MCP server written in Go. Read, search and send email from ChatGPT, Codex, Claude and other MCP clients.

**Topics** `email-mcp`, `mcp-server`, `model-context-protocol`, `imap`, `smtp`, `golang`, `go`, `self-hosted`, `chatgpt`, `codex`, `claude`, `zimbra`, `email`, `ai-agents`, `docker`.

1. Keep the Go module, public GitHub repository, GHCR image and MCP Registry namespace aligned with `alexferrari88/email-mcp-core`.
2. Scan the publication tree and full Git history for secrets and private information. Review release notes and CI results before pushing a version tag.
3. Tag the release after checking that [server.json](../server.json) has the matching version and image path. The tag workflow builds binaries, generates checksums and SBOMs, pushes the multi-platform OCI image, and prepares a draft GitHub release. Review its artifacts before publishing the draft.
4. Verify that downloads and the versioned GHCR image work without repository credentials. GHCR package visibility is configurable separately. Smoke-test the downloaded binary or image with the public examples. [GitHub Container Registry documentation](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry)

## Official MCP Registry

Publish the installable OCI package described in [server.json](../server.json). The Registry needs an accessible, versioned image with the `io.modelcontextprotocol.server.name` image label matching the manifest name. Once the owner has approved the final metadata, run `mcp-publisher validate server.json` to check it with the Registry's validation API. Use GitHub authentication for a personal `io.github.<owner>` namespace or GitHub Actions OIDC for an organization repository. After retrieving credentials for the correct namespace, run `mcp-publisher publish` and verify the version via the Registry API. [Registry publishing quickstart](https://github.com/modelcontextprotocol/registry/blob/main/docs/modelcontextprotocol-io/quickstart.mdx), [Validate command](https://github.com/modelcontextprotocol/registry/blob/main/docs/reference/cli/commands.md#mcp-publisher-validate), [OCI requirements](https://github.com/modelcontextprotocol/registry/blob/main/docs/modelcontextprotocol-io/package-types.mdx), [Publishing authentication](https://github.com/modelcontextprotocol/registry/blob/main/docs/modelcontextprotocol-io/authentication.mdx)

## Community listings

| Channel | Publication path |
| --- | --- |
| Glama | Check whether the project already appears. The open-source **Add MCP Server** flow accepts a public GitHub URL, display name and one-line description and runs quality checks. An organization can designate maintainers using `glama.json` after confirming the owner. Associate the code listing with the installable project. [Glama submission and claiming](https://glama.ai/mcp/faq) |
| Smithery | The public directory has moved to curated direct endpoints. Its old proxy, managed identity, API, CLI and accounts shut down on October 31, 2026. A current self-service publishing path for an installable-only project could not be verified. [Smithery announcement](https://www.smithery.ai/future) |
| Awesome MCP Servers | Once the public repository and installable release exist, propose one link in the upstream list's communication category. Follow its single-line and ordering conventions. Describe Email MCP Core as a self-hosted Go server for IMAP and SMTP with read-only defaults, optional sending, and stdio or authenticated Streamable HTTP. [Contribution rules](https://github.com/punkpeye/awesome-mcp-servers/blob/main/CONTRIBUTING.md) |

## ChatGPT, Codex and Claude distribution

The [client guide](clients.md) covers direct installation by an operator. OpenAI also offers local or repository plugin marketplaces. Its public directory accepts reviewed plugin packages for ChatGPT and Codex. Remote submissions need a stable HTTPS endpoint and a verified publishing identity. Desktop-only submissions follow a separate local-execution flow. Verify the current submission route and the client experience using an owned test mailbox before submitting a package. [OpenAI packaging](https://developers.openai.com/plugins/build/plugins), [Public submission](https://developers.openai.com/plugins/deploy/submission), [Desktop-only plugins](https://developers.openai.com/plugins/deploy/desktop-only)

Claude Code supports repository-hosted plugin marketplaces with a `.claude-plugin/marketplace.json` catalog. Claude Desktop also supports local MCPB desktop extensions and directory submissions. Anthropic’s hosted connector directory requires OAuth when the remote service authenticates users. The first release is distributed as a native binary or OCI image with manual MCP configuration. [Claude Code marketplaces](https://code.claude.com/docs/en/plugins/create-marketplace), [Claude Desktop extensions](https://support.claude.com/en/articles/10949351-getting-started-with-local-mcp-servers-on-claude-desktop), [Anthropic Software Directory Policy](https://support.claude.com/en/articles/13145358-anthropic-software-directory-policy)
