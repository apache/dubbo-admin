# Registry-backed MCP invocation

`Client.Call` uses a cached dubbo-go generic reference scoped to the mesh,
registry, registration mode, service identity, and the binding's fixed `dubbo`
or `tri` protocol. The SDK directory and router choose the Provider. Each
call has a context deadline that includes reference initialization and the
first directory notification. A deadline reached before dispatch returns
`not-executed`. Once the request is dispatched, a late reply is
`unknown-outcome`. Classic Dubbo passes the remaining deadline to the transport
and preserves a shorter method-level timeout. Triple non-IDL generic calls
use Hessian2, so the Provider must support that serialization.

| Outcome | `dubbo` | `tri` |
| --- | --- | --- |
| `not-executed` | Invalid input, no Provider, or unsafe effective governance before dispatch | Same |
| `remote-error` | Decoded generic Provider exception | Server-sent status other than cancellation, deadline, or unavailability |
| `unknown-outcome` | Timeout, disconnect, or an error without a decoded Provider exception after dispatch | Timeout, disconnect, cancellation, unavailability, or an unconfirmed local transport error after dispatch |

`unknown-outcome` means the Provider may already have completed the operation.
The caller must not retry automatically. Triple errors do not carry the Java
cause chain or stack trace available in some Dubbo exception payloads.

The safety cluster checks the effective reference and every routed Provider
candidate, then uses dubbo-go's configured load balancer and invokes only its
selected candidate. It rejects unsafe cluster or retry overrides without
dispatching and bypasses cluster interceptors that could add another attempt.
Both registration modes use the SDK directory and router. The application-level
registry bridge uses the SDK's instance discovery and reads mappings and
revision metadata from the registry configured for that reference. In ZooKeeper
it accepts the Java metadata node under `/<group>/metadata/<app>/<revision>`
and the Go metadata node under `/<group>/<app>/<revision>`.

For interface-level Nacos discovery, one subscription supplies the initial
providers and subsequent changes. To test removal of the first provider and
its replacement on a new port, set `DUBBO_ADMIN_E2E_NACOS_ADDR` to the
`host:port` of a disposable Nacos server and run
`go test -count=1 -run TestNacosFirstProviderRemoval ./pkg/mcp/invocation`.
