# Dubbo workload protocol v2

Use the [Protobuf schema](workload.proto) to generate an SDK client. The distribution also includes the schema, this guide and the request and response examples in its root. The canonical schema lives in `dubbo-admin/api/workload/v2`. The Java binding is generated during Maven builds from an identical copy in `dubbo-xds/src/main/proto`. The platform packaging script checks both copies and the binary examples against the SDK checkout.

## Transport and ownership

Call unary gRPC `/dubbo.platform.v2.Workload/Sync` using Protobuf over the Unix domain socket in `DUBBO_XDS_MANAGED_SOCKET` (normally `/var/run/dubbo/agent.sock`). Use local plaintext transport on that dedicated volume. Only the selected application container and the Pod agent should have access. A socket holds one application's state. Serialize all calls, including shutdown. Multiple worker processes must coordinate through one owner.

The agent obtains the Pod identity and talks to the controller over HTTPS. Do not send a token, a Pod address, credentials, raw metadata or a user-supplied xDS endpoint in this RPC. Use Istio's injected bootstrap to connect to pilot-agent for ADS and use the configured workload certificate files for TLS. Neither workload sync nor pilot-agent carries business RPC traffic.

## State and timing

Each request replaces the previous declaration. Generate a lowercase UUID for each application start, including restarts in one Pod. Supply the application name, fixed workload port and full set of contracts. Contracts match by interface name, group, version and protocol. Use `tri` and empty strings for unspecified group and version. The SDK version and `triple-v1` capability identify the implementation. They grant no permissions.

| State | started | ready | stopping | Behavior |
| --- | --- | --- | --- | --- |
| Declaring | false | false | false | Declare exports before waiting for inbound LDS. |
| Consumer | true | false | false | Send references even when the provider has not started. |
| Serving | true | true | false | At least one provider is accepting traffic. Include references for reciprocal calls. |
| Withdrawing exports | true | false | false | Clear the exported contracts and revision. Keep active references. |
| Shutdown | false | false | true | Withdraw before draining calls. Stop refreshing the lease. |

Send changes promptly and repeat the entire request every 5 seconds. The lease is 30 seconds. The Java SDK uses an 8-second deadline per exchange, including any version fallback. During initial declaration it retries unavailable or timed-out calls with backoff from 100 ms to 2 seconds and a 30-second startup budget. On reconnect send current state again. Ignore replies to superseded declarations.

Limit both messages to 512 KiB. The agent also enforces the limit on the controller's JSON representation. Use at most 1,024 unique providers, 1,024 unique references and 1,024 target reports. Prefer dropping optional diagnostics over losing a lease. Each target appears at most once in reports. Counters are cumulative for one incarnation. Use 64-bit integers, including in JavaScript implementations.

## Applying responses

* Only `complete=true` is authoritative. Replace bindings atomically. A complete response with no bindings withdraws all subscriptions. Absence of a contract withdraws that contract. Never turn `unresolved` into a fallback target. A duplicate binding or malformed target invalidates the snapshot.
* Subscribe to the exact returned Service URI, including its Service port. Use EDS for workload addresses and ports. For imported `.dubbo.mesh` hosts require both gateway address and identity. An SDK without support for the gateway must decline such a binding. A local binding must omit both fields.
* The minimum integration needs no metadata center. Start with no revision fields, mapping candidates or metadata-read counters. Only enable them after receiving `metadata_protocol = "revision-v1"`. A client without this feature may ignore it. Clear negotiation after a failure or when the response no longer advertises the value.
* Use the SDK's existing metadata APIs to publish and read application metadata. A ready provider may include its complete Dubbo revision. Map a referenced interface to 1–64 sorted, unique application names. Names help resolve an eligible local target and cannot authorize an endpoint. Use local revision hints only after confirming the endpoint revision. Verify the payload's application and revision before sharing it within the authorized target and security context. Keep direct per-endpoint MetadataService V1 lookup for missing hints, missing adapters or older providers. Never interpret membership hashes as addresses.

## Compatibility and errors

Add optional fields under new tags. Reserve removed field numbers and names. Ignore unknown fields and disable unknown features. A breaking change requires a new package and RPC path. Do not change the types on the v1 method. New clients can implement v2 alone when the installation requires a v2 agent.

| Observation | SDK behavior |
| --- | --- |
| `UNIMPLEMENTED` from v2 | Only clients that implement the old `google.protobuf.Struct` exchange may call `/dubbo.platform.v1.Workload/Sync`. Java retries v2 after one minute. Legacy revision support requires the agent's `revisionSupport` flag. |
| `UNAUTHENTICATED` or `PERMISSION_DENIED` | Clear accepted bindings and hints immediately. Do not try another protocol to bypass authorization. |
| `UNAVAILABLE` or `DEADLINE_EXCEEDED` | Reconnect with bounded backoff. Keep only unexpired state. |
| `INVALID_ARGUMENT` or `RESOURCE_EXHAUSTED` | Correct the declaration or reduce optional content. Do not renew the previous lease locally. |
| `DATA_LOSS`, malformed data or an incomplete reply | Reject that reply. Never synthesize a successful empty snapshot. |

## Interoperability checks

The sample is an exchange after revision negotiation. The request exports `demo.Inventory`, references `demo.Price` and includes a counter larger than 2^53. The response resolves the `pricing` application to Service `prices`. Each `.hex` file contains a serialized message with no gRPC framing. Decode the samples, compare the message fields, then exercise withdrawal, error handling and negotiation over the actual socket. Map serialization order has no semantic significance.

From the checkout, regenerate Go bindings and check the examples with the following commands. The release archive places the example files alongside the schema instead of in `testdata/`.

```sh
cd api/workload/v2
protoc --go_out=. --go_opt=paths=source_relative \
  --go-grpc_out=. --go-grpc_opt=paths=source_relative workload.proto
protoc --encode=dubbo.platform.v2.SyncRequest workload.proto < testdata/request.textproto | xxd -p -c 4096
protoc --encode=dubbo.platform.v2.SyncResponse workload.proto < testdata/response.textproto | xxd -p -c 4096
go test ../../../pkg/controlplane/workload
```
