# Business MCP authentication

Set `mcp.enabled: true` to enable the Console APIs under `/api/v1/mcp/servers`
and the business endpoint `POST /mcp/{mesh}/{serverId}`. Both are disabled by
default. Console operations require a Console login and registry permissions.
Server names must match `^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`.

For API key access, create a credential for the published server and send it
as `Authorization: Bearer <key>`. No OAuth settings are needed.

## OAuth access

Add the issuer and the external origin clients use to reach Admin.

```yaml
mcp:
  enabled: true
  publicBaseURL: https://admin.example.com
  oauthIssuer: https://id.example.com/realms/orders
```

Use HTTPS for both URLs. HTTP is allowed on loopback for local development.
The public base URL consists of the scheme, host and optional port. Admin
uses this configured origin for the resource and discovery URLs, including
when a proxy terminates TLS.

For mesh `orders` and server `catalog`, request an access token for
`https://admin.example.com/mcp/orders/catalog`. The signed JWT must include
that exact URL in `aud`, a nonempty `sub`, and all scopes required by the
published snapshot in `scope` or `scp`. The resource check applies even when
the server requires no scopes.

If upgrading from a configuration with a shared `mcp.oauthAudience`, add
`mcp.publicBaseURL` and configure the issuer to issue resource-specific tokens.
Keep `mcp.oauthAudience` only if the issuer also includes this additional
audience in the token. A shared audience alone cannot authorize a request.

Admin discovers the issuer on the first OAuth request. If discovery fails,
the next OAuth request after five seconds retries it. API keys remain usable.

| HTTP status | Meaning |
| --- | --- |
| 401 | Missing or invalid credentials, wrong resource, or no published server. With OAuth enabled, the challenge points to public resource metadata. |
| 403 | A token for this server lacks required scopes. See `scope` in `WWW-Authenticate`. |
| 503 | A dependency is unavailable. Check the Admin logs. |

Public discovery metadata describes the requested URL and issuer regardless
of publication state. It omits server-specific scopes.
