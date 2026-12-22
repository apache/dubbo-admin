# Business MCP servers

Set `mcp.enabled: true` to enable the Console APIs under `/api/v1/mcp/servers`
and the business endpoint `POST /mcp/{mesh}/{serverId}`. Both are disabled by
default. Console operations require a Console login and registry permissions.
Server names must match `^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`.

The business endpoint is stateless. Initialization omits `Mcp-Session-Id`.
Send each JSON-RPC message by POST with its own credentials. GET and DELETE
return HTTP 405 with `Allow: POST`.

For API key access, create a credential for the published server and send it
as `Authorization: Bearer <key>`. No OAuth settings are needed. Save the key
when you create it. The next request after revocation will fail authentication.
If the server changes while a key is being created, the Console may return
HTTP 409. Reload the server and verify its identity before requesting a new key.

Credential requests use `displayName` and optional `expiresAt`. Supply a
future RFC 3339 timestamp, including fractional seconds if needed. Omit
`expiresAt` for a key without an expiration.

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
the server requires no scopes. For this example, clients can discover the issuer
at `https://admin.example.com/.well-known/oauth-protected-resource/mcp/orders/catalog`.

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

Set required scopes on the draft, for example
`{"draft":{"description":"Orders","required_oauth_scopes":["orders.read"]}}`.
Use snake_case for snapshot and tool fields (such as `timeout_millis`).
Creating a server or credential, replacing a draft, and creating or updating
a tool reject unknown fields such as `requiredOauthScopes` with
`InvalidArgument`. Replacing a draft replaces the complete scope list.

## Publishing a draft

When creating a tool or changing its method, supply one parameter binding per
argument. `position` is zero-based. Each alias must be unique. For example,
`{"position":0,"alias":"orderId","description":"Order to retrieve"}` exposes
`orderId` in the published input schema. Omit `parameters` to generate `arg0`,
`arg1` and so on.

Send `POST /api/v1/mcp/servers/{serverId}/publish?mesh={mesh}` with a JSON body
of `{"expectedResourceVersion":"<current metadata.resourceVersion>"}`. Copy
the version from the latest server response unchanged. Publication rechecks
the draft against current provider and discovery metadata, even after a
successful validation. Draft edits, tool edits and publication check for a
stale version before resolving tools or reading provider metadata. If you get
HTTP 409, reload the server and reconcile your changes before retrying. A
version conflict or an invalid draft leaves the previous publication intact.

On MySQL the server record includes both the draft and the published
snapshot. Validate and Publish check the 65,535-byte TEXT limit on the
encoded record. If the limit is exceeded, reduce the draft size or split
tools across servers. The previous publication stays active.

A successful response includes the server and a `data.warnings` array. This
example shows the relevant fields when the last provider went offline after
validation.

```json
{
  "data": {
    "metadata": { "resourceVersion": "<new resource version>" },
    "spec": { "published": { "revision": 8 } },
    "warnings": [
      {
        "code": "NoAvailableProvider",
        "message": "service com.example.OrderService has no available provider; protocol compatibility cannot be confirmed",
        "toolId": "00000000-0000-0000-0000-000000000001"
      }
    ]
  }
}
```

Warnings apply only to this response. The array is empty (`[]`) when there
are none. `DiscoveryIncomplete` means discovery is still synchronizing or
unhealthy. `ProtocolEvidenceIncomplete` means some protocol information is
missing. With MCP enabled, Nacos retries missing or malformed revision
metadata on subsequent polls while retaining the Naming instances. If
available providers are confirmed to support only other protocols, publication
fails.

## Runtime availability

Handlers in one Admin process share the time at which discovery first
confirmed a service and protocol were inactive. Admin checks for discovery
changes every second and on requests. After continuous inactivity exceeds
`mcp.inactiveGraceSeconds` (default 60), `tools/list` hides the affected tools.
A call using a cached name returns `not-executed` without dispatching an RPC.
An unrecognized name still returns `unknown tool`.

Uncertain discovery resets the inactivity timer. While Admin rebuilds a
registry snapshot, it uses the last known registration mode for the same
mesh, service, group, version and protocol until a live export is visible.
The SDK selects a current address. Admin does not retry business RPCs.

Handlers sharing the same Console context keep a tool with a confirmed
input contract conflict hidden until a consistent discovery snapshot
confirms compatibility or the server is republished. Older discovery results cannot clear a newer conflict.
A return-type change alone logs a warning and keeps the tool available.
