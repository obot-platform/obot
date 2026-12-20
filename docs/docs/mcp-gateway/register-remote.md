---
title: "Add remote MCP servers"
---

Register an existing HTTP MCP endpoint when the server runs outside Obot. Obot proxies the connection; it does not deploy or sandbox that remote service.

1. Open **MCP Servers**, select **Add MCP Server**, and choose **Remote Server**.
2. Enter a name, short description, and the server's MCP URL.
3. Configure required headers or user-supplied values. A remote service must be reachable from Obot, or through a configured [MCP tunnel](../functionality/mcp-tunnels.md#create-an-mcp-tunnel).
4. If the provider requires a pre-registered OAuth application, enable **Static OAuth** and configure its client credentials using [Static OAuth configuration](../mcp-gateway/server-configuration.md#static-oauth).
5. Save the entry and review catalog access policies.
6. Add the entry to a [vMCP](./server-types.md), configure its tools and profiles, and test the resulting connection.

For a complete provider-specific setup, see the [Slack MCP tutorial](../configuration/tutorials/slack-mcp-server.md).

Obot blocks localhost, private-IP, and link-local remote destinations by default. Use a tunnel for private services when appropriate. Do not disable these protections globally just to make an arbitrary endpoint connect. See [Network isolation](../security/isolation.md) for the separate gateway and workload boundaries. A remote server's URL is refused when it resolves to such an address; set `OBOT_SERVER_DISALLOW_PRIVATE_IPMCP=false` (or the `LOCALHOST` and `LINK_LOCAL` equivalents) only when that is intended. Guardrail services are different: they may be on a private network, as described in [Guardrails](../functionality/guardrails.md).

## Remote server {#mcp-servers-remote-server}

MCP Servers that are HTTP Streaming compatible should be configured this way. These servers can be provided by trusted 3rd party vendors. Remote servers also work for MCP servers deployed through existing CI/CD pipeline within the organization.

Choose this type when:

- You have MCP services deployed through traditional application deployment mechanisms
- External partners provide MCP endpoints and you just want to integrate
- You are building MCP servers through existing CI/CD workflows or SaaS services

Remote MCP servers that conform to the MCP spec authentication schema will work out of the box. Servers that do not conform to the spec may not work within the gateway. Please open a GitHub issue if you run into issues with remote servers.

**Configuration**: Specify the remote URL endpoint. Additional options include connection restrictions for unconventional configurations, custom HTTP headers, and configuration values to send to the remote server.

If Obot cannot directly reach a remote server, use an [MCP tunnel](../functionality/mcp-tunnels.md#create-an-mcp-tunnel) to route requests through a machine on the server's network. Keep the remote server's real HTTP or HTTPS URL and select the tunnel separately in **Advanced Configuration**.

### Example: Zero-auth public server with custom headers

To connect a read-only public Streamable HTTP endpoint that does not require OAuth or an API key (for example, the informational [Health Vietnam](https://github.com/healthvietnam/healthvietnam.com) medical reference MCP):

- **URL**: `https://healthvietnam.com/mcp`
- **Authentication**: Leave **Static OAuth** disabled (zero-auth public endpoint)
- **Custom HTTP Header**: Set `User-Agent` to a descriptive client identifier (such as `Obot-MCP/1.0`)

:::note
Public third-party medical endpoints such as `healthvietnam.com/mcp` are strictly informational and non-diagnostic. Never send personally identifiable or patient health information (Zero-PHI) to external tools.
:::

## Caller attribution headers

Remote MCP servers support [caller attribution headers](./server-configuration.md#caller-attribution-headers). Use them to send selected information about the caller authenticated by Obot to the backend. See the shared configuration guide for setup, available headers, and limits.

## Localhost OAuth callbacks

Some MCP servers require their OAuth clients to use a localhost callback. For these servers, enable **Localhost OAuth callback** in **Advanced Configuration** when adding or editing the remote server.

Leave **Callback path** blank to use `/oauth/callback`, or enter the path required by the server. The path must start with `/` and contain no query string or fragment. `/oauth/obot/callback` is reserved for Obot to notify the CLI that sign-in has finished; it cannot be used for the provider callback. The server must accept an available callback port; fixed ports are not supported.

During authentication, Obot displays an [`obot mcp login` command](../reference/cli-api.md#mcp-localhost-oauth-sign-in) to run on a computer with a web browser. MCP clients continue using their normal Obot HTTP connection URL.
