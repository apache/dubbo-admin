# Dubbo on Kubernetes

This distribution is for a dedicated application namespace. It includes an installer, the embedded Admin UI, a Kubernetes controller, a standalone workload agent, and a Java Triple probe. Use the matching Dubbo Java SDK with `dubbo-xds` and the native Netty transport for your Linux architecture. The installer renders the bundled, checksum-pinned Istio 1.31.1 charts in memory. The CLI requires no Helm client or Istio source.

## Build a distribution

Run from the Admin repository with the Dubbo SDK checkout at `../dubbo` (or set `DUBBO_SDK_DIR`). Use Go per `go.mod`, Node 22, Yarn Classic, Helm 3.19 or later, rsync, Maven with JDK 17+, Docker and shasum. Use a dedicated output tag in your registry. The builder never pushes images. The default prefix is `dubbo-local`. Use `IMAGE_PREFIX=apache` when assembling a distribution for the Apache image repositories. Use `OUTPUT_DIR` to change the destination.

```sh
export DUBBO_ISTIO_ARCHIVE="$HOME/Downloads/istio-1.31.1-osx-arm64.tar.gz"
export IMAGE_PREFIX=registry.example.org/team
export TARGETARCH=amd64
release/platform/package.sh
```

By default the CLI targets the build host. To build and smoke-test a Linux CLI from a Mac, set `CLI_PLATFORM=linux-amd64` or `CLI_PLATFORM=linux-arm64`. Docker must support the chosen architecture. The default test container is `debian:bookworm-slim`. Override `CLI_TEST_IMAGE` with a local Bash and coreutils image for offline builds. `TARGETARCH` selects the cluster node architecture independently.

Obtain this archive from the official Istio release even when running the CLI on Linux. Only architecture-independent charts are read. The builder verifies the archive by executing the CLI's dry run. Extract `bin/platform/dubbo-platform-*.tar.gz`, verify `shasum -a 256 -c SHA256SUMS` inside and keep the chart archive next to `dubbo-admin`. To sign the checksum list set `SIGNING_KEY` to a GPG key fingerprint in the release environment. Check the trusted signing key and run `gpg --verify SHA256SUMS.asc SHA256SUMS` before using a signed package.

### Platform images

| Image for 0.8.0 | Role |
| --- | --- |
| `apache/dubbo-admin:0.8.0` | Admin service and web console |
| `apache/dubbo-control-plane:0.8.0` | `dubbo-controller` Deployment and admission webhook |
| `apache/dubbo-agent:0.8.0` | Sidecar injected into managed workloads |
| `apache/dubbo-demo:xds-probe-0.8.0` | Java workloads for verification and the example application |

Mirror all four images under the same prefix. Helm uses `images.repository` for the
platform images and `images.tag` for their version. The CLI also accepts explicit
`images.controller`, `images.agent` and `images.probe` references. The controller
and agent can use different repositories. Keep their versions aligned.

When upgrading from a shared controller image, update the control plane first.
Roll out each managed Deployment again to let the webhook update its Pod template.
The new sidecar runs `/dubbo-agent` and its readiness probe runs `/dubbo-agent ready`.
Existing Pods keep their original image until replaced. If you roll back to an
older controller, restore the matching application Pod templates as well. The
old shared image uses a different command and readiness probe.

The CLI embeds the selected image prefix. Publish the four Dubbo images from `IMAGES` to the corresponding repository or preload them on every node. For an isolated environment, preload the pinned Istio pilot and proxyv2 images and all five optional images (Nacos, ZooKeeper, Prometheus, Grafana and Jaeger) into the build engine, set `OFFLINE=1` and import the resulting `images.tar` into the runtime on each node. The offline package targets one Linux CPU architecture. No registry credentials are embedded. For private pulls, pre-create all three namespaces and the named image pull Secret in each. Set `existingNamespaces=true`, `istio.existingNamespace=true` and `images.pullSecret`. For an internal Istio mirror set `istio.hub`. Use `images.nacos`, `images.zookeeper`, `images.prometheus`, `images.grafana` and `images.jaeger` for mirrors.

A full build also records the SDK jar checksum and source revisions in `VERSIONS`. The suffix `-dirty` identifies an uncommitted working tree. `IMAGE-IDS` records local image content IDs for the four built images and, for an offline bundle, the dependencies. Use registry digests from the actual push when mirroring images. Set `ADMIN_CA_BUNDLE` to a PEM bundle of public roots at build time if the console needs a private identity provider.

## Install from the extracted bundle

Verify the outer archive checksum before extracting. Run the executable scripts from the extracted directory. The CLI and Helm chart share the same Kubernetes resources. Choose one installation owner. For existing Istio and a Helm-managed release, see the README in the packaged chart (`helm show readme ./dubbo-admin-*.tgz`). The following instructions use the CLI.

```sh
./install.sh --dry-run
./install.sh --timeout 15m
./dubbo-admin status
```

The script checks SHA256SUMS and passes all arguments to `dubbo-admin install`. The following direct CLI commands are alternative first-install options. Select your intended Kubernetes context first. The installer needs cluster-scoped permissions for CRDs, admission, RBAC and namespace provisioning. Allow Pod token reviews, port forwarding to the console for verification, webhook traffic from the API server, and image pulls.

```sh
./dubbo-admin install
./dubbo-admin install --profile kubernetes
./dubbo-admin install --set istio.mode=existing --set nacos.mode=disabled
```

The default adds standalone Nacos for development. Its data is ephemeral and it depends on network policy isolation. Do not expose it to untrusted tenants. The Kubernetes profile omits Nacos. Existing Istio must match the pinned version and support the grpc-agent injection template. Production settings require an authenticated external Nacos (`nacos.mode=existing`, `nacos.address=host:8848`, `nacos.secret` with `NACOS_USERNAME` and `NACOS_PASSWORD` in the system and application namespaces) or `nacos.mode=disabled`. Production settings alone do not provide storage or disaster recovery.

Use `install --dry-run` for a redacted preview. Run `status`, `diagnose` and `verify` against the same context and installation namespace. The installer runs temporary inventory and order applications, tests a real call and checks Admin before reporting success. If verification fails, correct the reported dependency and rerun `verify`. Use `kubectl -n dubbo-system port-forward svc/dubbo-admin 8888:8888`. Open http://127.0.0.1:8888/admin/ and sign in as `admin` using the password in the `password` key of Secret `dubbo-admin-config`. Use a protected terminal and keep this Secret private.

For a more complete check after installation run `./dubbo-admin verify --startup all --timeout 30m`. The default check waits for an order subscription before creating inventory. The other options, `provider-first` and `mutual`, wait for an available provider before starting the caller and start two applications with reciprocal references, respectively. For a topology, supply the same `-f` file. Allow additional time for image pulls and the two gateway directions.

The installer checks Kubernetes APIs, access and namespace quotas. Leave headroom for injected containers, surge replicas, admission defaults and scoped quotas. For pre-created namespaces, set `existingNamespaces=true`. Label the system namespace `istio-injection=disabled`. Label the application namespace `dubbo.apache.org/enroll=dubbo-system` and `istio-injection=enabled`, substituting your system namespace. For a named revision use `istio.io/rev=<revision>` in place of the injection label on the application namespace. An existing Istio installation can be reused on a single site after the discovery deployment, injection template and webhook pass preflight.

### Use a pre-provisioned mesh CA

For managed Istiod with your own workload PKI, pre-create its namespace with injection disabled. Supply an operator-owned `cacerts` Secret there and set `istio.existingNamespace=true,istio.existingCACerts=true` from the first install. Include a single public root in `root-cert.pem`, the intermediate in `ca-cert.pem`, its matching PEM key in `ca-key.pem` and an ordered `cert-chain.pem` beginning with the intermediate. Never provide the root private key. Renew the CA certificates more than 60 days before they expire.

On two sites use these settings on both sides. Use the same root and a different intermediate signing key per site. The installer checks the certificate chain, key pair and public root fingerprint. It reads the Secret at preflight and during status checks and excludes it from installation ownership, rollback and deletion. Keep the root fixed and reapply the same settings after renewing the intermediate to roll Istiod. Use a separate maintenance procedure for a change of root or trust ownership. Management TLS remains independent.

### Optional console Ingress

Keep the default port forward unless you have an access-controlled HTTPS IngressClass. On the console site, provision DNS and a TLS Secret in the system namespace. The installer checks the key pair and the host. Use these settings together with your original installation settings, for example on an existing default site.

```sh
./dubbo-admin upgrade --set console.host=admin.example.org,console.ingressClass=private,console.tlsSecret=admin-tls
```

The Ingress controller is responsible for rejecting cleartext traffic. Restrict access to trusted operators. On production sites use the `production` profile and configure external Nacos credentials or disable Nacos. Plan capacity for redundant replicas, disruption budgets and spreading across nodes.

## Choose a single-cluster profile

Run `./dubbo-admin profile list` for resource requests and component defaults, `./dubbo-admin profile diff dev production` to compare and `./dubbo-admin profile dump demo > custom.yaml` for editable CLI settings. `profiles.yaml` is the reference matrix. Both installers use these defaults. Pass one or more `-f` files in order, then `--set` overrides. The CLI's explicit `--profile` selects the base even when a file names a different one. A dump includes all CLI settings, so use small overlays for sharing with Helm.

| Profile | Replicas | CPU / memory per Admin or controller Pod | Bundled services |
|---|---:|---|---|
| `minimal` | 1 | 50m / 96Mi | None |
| `kubernetes` | 1 | 100m / 128Mi | None, Nacos disabled |
| `dev` | 1 | 50m / 96Mi | Nacos |
| `default` | 1 | 100m / 128Mi | Nacos |
| `demo` | 1 | 100m / 128Mi | Nacos, ZooKeeper, Prometheus, Grafana and Jaeger |
| `production` | 2 | 250m / 256Mi | Shared Admin database and external authenticated Nacos or explicitly disabled Nacos |

Choose one command for a new installation. Append `--dry-run` for a preview.

```sh
./install.sh --profile demo
./install.sh -f platform-dev-zookeeper.yaml -f platform-observability.yaml --set jaeger.mode=disabled
./install.sh -f platform-production.yaml --set existingNamespaces=true
```

Use `managed`, `existing` or `disabled` for each component's `mode`. Managed registries and observability backends are single-instance, ephemeral evaluation services. Use an isolated cluster. Do not publish their ports. Production requires at least two replicas and rejects these ephemeral services. `platform-production.yaml` disables Nacos. Size `replicas`, `requests.cpu` and `requests.memory` for your workload and plan external storage and backups separately.

### Shared Admin storage and upgrades

A single Admin replica defaults to `store.type=memory` and loses sessions on restart. Every profile with more than one Admin replica requires `store.type=mysql` or `store.type=postgres` and `store.secret`. Configure the store before scaling up. In a federated installation only the console site needs it.

Provision a database for this installation with permissions to migrate tables and indexes and read and write rows. All Admin Pods must use the same writable database and the same `dubbo-admin-config` session secret. The store also holds Admin resources. Back up and migrate existing data before changing databases.

For a new CLI installation, pre-create and label both namespaces as described above and set `existingNamespaces=true`. Preserve the existing namespace ownership on upgrades. Create the Secret in the Admin namespace before installing or upgrading. The production example selects PostgreSQL and uses this Secret name. Put the complete driver DSN in a protected file without a trailing newline. Use `parseTime=true` for MySQL. Keep credentials out of values files and command arguments.

```sh
kubectl -n dubbo-system create secret generic dubbo-admin-store \
  --from-file=DUBBO_ADMIN_STORE_ADDRESS=/secure/admin.dsn
```

For an existing release, keep your original settings in `current.yaml` and add the store on upgrade. Substitute `mysql` if applicable.

```sh
./dubbo-admin upgrade -f current.yaml \
  --set store.type=postgres,store.secret=dubbo-admin-store
```

The installer and live Helm operations check the Secret key. Offline rendering checks the reference only. Restart all Admin Pods after rotating the Secret in place. When upgrading from cookie-only sessions, drain old replicas before resuming traffic so all requests enforce revocation. Users must sign in again. Keep shared storage configured on rollback.

### Managed xDS with ZooKeeper

Use `-f platform-dev-zookeeper.yaml` from the release with either installer. It selects `source=zookeeper`, enables bundled ZooKeeper for both roles and disables Nacos. Use `--set profile=demo,source=zookeeper` with Helm to keep both registries. The default source otherwise remains `kubernetes`.

For an existing ZooKeeper endpoint, add this overlay to `platform-production.yaml` for managed registration alone.

```yaml
source: zookeeper
zookeeper:
  mode: existing
  address: zk.registry.svc:2181
  xds: true
  xdsSecret: dubbo-zk-xds
  traditional: false
```

Create the same `dubbo-zk-xds` Secret in the system and application namespaces with matching `ZOOKEEPER_USERNAME` and `ZOOKEEPER_PASSWORD`. Use a dedicated digest identity. Restrict access to trusted workloads and protect registry traffic on the network. The controller reads the registry and the injected agent writes session-owned ephemeral nodes under `/dubbo-xds/<cluster>/<namespace>/<application>/<pod-uid>`. Provision the parent paths and ACLs for each identity on shared servers. Rotating the identity also requires updating existing ACLs and restarting the controller and enrolled Pods.

Keep the managed SDK registry unset. To opt in per provider, set `dubbo.apache.org/source: zookeeper` on every version's Pod template. The controller matches the UID, IP and Triple port to ready Pods and live SDK declarations before writing the ServiceEntry. In **Traffic Management → xDS services**, check instance membership and successful calls. With `dual-zookeeper`, start on Kubernetes, compare both lists and preview a switch to ZooKeeper or their union. Verify traffic after publishing. Roll back through the same page. `dual` continues to pair Kubernetes with Nacos.

Enable `zookeeper.traditional=true` and provide a separate `zookeeper.secret` to add the traditional catalog. Existing registries default to traditional access alone unless `source=zookeeper`, `zookeeper.xds=true` or `zookeeper.xdsSecret` enables managed registration. For an upgrade, update the Dubbo CRDs before using the new source values with Helm.

### Traditional ZooKeeper

Enable `zookeeper.mode=managed` for a new registry or use `zookeeper.mode=existing` and `zookeeper.address=zk.registry.svc:2181`. For digest authentication set `zookeeper.secret` to a system namespace Secret containing `ZOOKEEPER_USERNAME` and `ZOOKEEPER_PASSWORD`. Production requires it. Pre-create and label namespaces before provisioning external credentials. Grant access to the Dubbo discovery, metadata and configuration paths. For separate application identities, include `ZOOKEEPER_READER_DIGESTS` in the Secret. Set its value to comma-separated ZooKeeper digest ACL IDs (`user:base64Digest`) for clients that must read newly created rules. Without this key new authenticated rules are private to the creating identity. Manage parent and existing node ACLs separately. The same endpoint serves all three roles. For the bundled registry use `zookeeper://dubbo-zookeeper.dubbo-system.svc:2181` in the traditional SDK, label the application Pod template `dubbo.apache.org/managed: "false"` and select the ZooKeeper catalog in Admin. Both traditional catalogs can coexist.

### Metrics and tracing

The managed Prometheus discovers ready controllers and application ports named `dubbo-qos` serving HTTP `/metrics` in the application namespace. Enable the SDK metrics exporter and restrict access to this port. Instrument applications separately, for example send OTLP/HTTP traces to `http://dubbo-jaeger.dubbo-system.svc:4318/v1/traces`. Run each port forward in its own terminal.

```sh
kubectl -n dubbo-system port-forward svc/dubbo-prometheus 9090:9090
kubectl -n dubbo-system port-forward svc/dubbo-jaeger 16686:16686
kubectl -n dubbo-system port-forward svc/dubbo-grafana 3000:3000
```

Query `dubbo_controller_leader` on port 9090. Sign in at http://127.0.0.1:3000 as `admin` with the `password` key in `dubbo-grafana-auth` and open **Dubbo control plane**. Use port 16686 to check a sampled request. For external services set the respective mode to `existing` and set `prometheus.url`, `grafana.url` and `jaeger.url` to HTTP(S) origins without paths or credentials. Use a Grafana origin reachable from the browser, a Prometheus origin reachable from Admin and Grafana and a Jaeger query origin reachable from Grafana. Supply matching data sources and dashboards for external Grafana. Managed Grafana provisions dashboards for the selected sources.

From the source checkout, run `release/platform/test-zookeeper.sh` to build and test a Linux binary and `python3 release/platform/test-observability.py` to check the chart integrations with disposable Docker containers. Use Helm, Go, Docker and Python 3 with PyYAML.

## Deploy services

Deploy ordinary single-application Deployments in `dubbo-apps`. Use ordinary Dubbo exports and references. The managed Java SDK keeps your application name if set. Otherwise it uses the Pod template annotation `dubbo.apache.org/application` or the logical Service name. The webhook selects that name from `dubbo.apache.org/service`, `app.kubernetes.io/name`, `app`, then the Deployment name. An explicit application annotation must match the name reported by the SDK. Leave the registry unset and use Triple on port 50051 with MetadataService V1 on the same port. Give all versions the same Service label. Use the same service account and name across versions, and distinguish versions with Pod label `version`. The injected containers supply workload identity, the local xDS bootstrap and registration. A reference resolves by interface, group, version and protocol. In Admin open Traffic Management → xDS services to disambiguate providers and to preview, publish and roll back traffic changes.

The default source is Kubernetes. Set the Pod template label `dubbo.apache.org/source: nacos` on the provider for Nacos-backed discovery, or `dubbo.apache.org/source: zookeeper` for ZooKeeper. To change the default at install use `--set source=nacos` or `--set source=zookeeper` with the corresponding registry enabled. Keep traditional clients in an unmanaged namespace or set `dubbo.apache.org/managed: "false"` on the Pod template before creation. They retain their own registry and governance configuration. They do not consume these xDS policies.

### Map a Dubbo application to a different Service name

In the provider Deployment, place the logical Service name in the Pod template label and the Dubbo application name in the annotation. For example, the following template uses the Nacos application `trade-orders` and the logical Service `inventory`.

```yaml
spec:
  template:
    metadata:
      labels:
        dubbo.apache.org/source: nacos
        dubbo.apache.org/service: inventory
      annotations:
        dubbo.apache.org/application: trade-orders
```

The application must declare `trade-orders`. The controller checks the alias against the ReplicaSet template. Use the same convention for ZooKeeper and dual registration. By default the external registry name matches the logical Service. For an existing native Kubernetes Service, keep the `dubbo.apache.org/bind-application` annotation on the Service and align its selector and target port with the workload.

Open **Traffic Management → xDS services** to inspect the resolved application and Service target. A caller needs no `provided-by` for a unique contract. When multiple local providers export the same contract, a matching application from the optional metadata center can resolve the ambiguity in Auto mode. Pin selects a specific eligible Service. Disabled withdraws the binding. Neither a mapping nor a revision supplies addresses.

The instance table shows the first 12 characters of each reported metadata revision. Hover to see the full value. Expand a caller to see successful revision confirmations and validated payload reads from the metadata center or directly from providers. These counters reset when the membership or revision set changes. A dash means no revision was reported. Governance policy versions and Istio installation revisions are independent.

### Choose the application metadata center

Add `org.apache.dubbo:dubbo-xds` to the existing Dubbo runtime on both sides with JDK 17+. For modular runtimes also include `dubbo-config-api` and `dubbo-rpc-dubbo`. Select the optional runtime dependency by **metadata center**, independently of the managed instance source. Keep the same Dubbo version and the transitive client libraries.

| Application metadata | Add on both sides |
| --- | --- |
| Direct MetadataService V1 | No additional dependency |
| Nacos | `org.apache.dubbo:dubbo-metadata-report-nacos` |
| ZooKeeper | `org.apache.dubbo:dubbo-metadata-report-zookeeper` |

The installed agent manages registry membership. The Java SDK uses Dubbo's own metadata and mapping APIs. With no matching adapter, automatic configuration keeps direct reads. Explicitly requiring the center via `dubbo.xds.managed.metadata-center=true` requires a working adapter.

Leave both `dubbo.registry.address` and `dubbo.metadata-report.address` unset. Triple defaults to port 50051. The webhook configures the selected SDK container when a managed Deployment is created or updated. Roll out existing Deployments after changing settings or rotating credentials.

| Installation setting | Effect on the managed namespace |
| --- | --- |
| `metadataCenter.mode=auto` (default) | Use ZooKeeper for `source=zookeeper`, otherwise prefer enabled Nacos, then xDS-enabled ZooKeeper. With neither available, use direct V1. |
| `metadataCenter.mode=nacos` | Require an enabled Nacos backend and use `nacos.namespace`. |
| `metadataCenter.mode=zookeeper` | Require `zookeeper.xds=true`. The SDK uses standard Dubbo metadata paths independently of agent registration. |
| `metadataCenter.mode=disabled` | Keep workload declarations and point-to-point V1 revision reads. |

The center is shared across discovery sources in one installation. A Kubernetes consumer can use a mapping published by a Nacos provider. The SDK watches changes and deletions and checks for missed events every 15 seconds. An inconsistent mapping cannot grant access or override an operator pin. A missing or slow center read falls back to the confirmed endpoint. A mismatched payload is rejected.

For authenticated registries, create a dedicated Secret **in the application namespace** and set `metadataCenter.secret` to its name. Use `NACOS_USERNAME` and `NACOS_PASSWORD` or `ZOOKEEPER_USERNAME` and `ZOOKEEPER_PASSWORD`. Give the account access to the intended mapping and metadata records. All enrolled applications receive this credential, so keep them in a single trust domain. The controller passes only Secret references and does not reuse its registry account. In auto mode, an authenticated registry without an application Secret falls back to direct V1. Explicit selection requires the application Secret.

```sh
# Start from a file with the two application credentials, readable only by the operator.
kubectl -n dubbo-apps create secret generic sdk-metadata --from-env-file=metadata.env
# Include the existing external registry and namespace settings in production.yaml.
./install.sh -f production.yaml --set metadataCenter.mode=nacos,metadataCenter.secret=sdk-metadata
```

Existing Java applications can opt out with `dubbo.xds.managed.metadata-center=false`. If an application already has a metadata report, automatic configuration leaves it alone. To use its settings for managed discovery, set `dubbo.xds.managed.metadata-center=true` and configure exactly one Nacos or ZooKeeper report. Older SDKs ignore the new environment variables.

Use `./dubbo-admin diagnose` to inspect `metadataRevisions`, `confirmed`, `centerReads` and `directReads`. The installation probe checks a confirmed business receipt, a provider revision and a validated read via the selected backend. For a direct-only installation it checks the provider read instead. A fallback call can therefore succeed while a configured center still fails verification.

### Governance compatibility

The installer pins Istio 1.31.1. Use the SDK artifact recorded in `VERSIONS` for both roles. This release supports new policy publications for bound local consumers reporting their SDK version and the `triple-v1` contract. A new caller or a changed SDK invalidates the preview. Unknown consumers remain visible and cannot count as verified. Rollback is still available.

| Target | Available in Admin | Scope |
| --- | --- | --- |
| Managed Triple via Kubernetes, Nacos, ZooKeeper or dual discovery | Version weights, timeout and concurrent request limit | One service and port. Client confirmation and RPC receipts cover unary calls. |
| Imported managed service | Provider-side policy and local gateway coverage | The exporting cluster owns policy. Inspect both directions and actual client coverage. |
| Traditional Nacos and ZooKeeper | Existing condition, tag and dynamic configuration pages | Explicit traditional catalog on the console site. No conversion to xDS rules. |

Method or header rules, retries, scripts and access-control changes are unavailable in this managed form. Keep those existing execution modes separate. A published revision reports only local resource writes until clients report the matching configuration and traffic. Version rollback in this package covers settings under the same platform and Istio releases. Upgrades across unknown releases stop before deployment.

### Try a version split

The full distribution contains `platform-demo.yaml` with the exact probe image used by the installer. Use an empty application namespace and make sure nodes can pull that image. The sample starts two inventory versions with the same service identity and one order caller. It creates no Service or traffic policies.

```sh
kubectl -n dubbo-apps create -f platform-demo.yaml
./verify-demo.sh
kubectl -n dubbo-apps logs deployment/order-v1 -c order --tail=10
```

Open **Traffic Management → xDS services** and select inventory. Wait for both versions to be available. Publish a v1/v2 split of 100/0, then 90/10. Check the effective weights, the order client's increasing counters and the provider receipts before rolling back to the earlier revision. The sample issues up to five unary calls per second and logs every 50 successes. A short interval may contain no canary hits. Remove only the sample with `kubectl -n dubbo-apps delete -f platform-demo.yaml`. Service identities and policy history are retained at zero instances.

When finished, remove the sample with `kubectl -n dubbo-apps delete -f platform-demo.yaml`.

For normal shutdown, allow time for withdrawal and set the Pod termination grace period above Dubbo's shutdown wait. The managed provider filter stops accepting new unary calls and waits for calls already in progress within that budget. A force-killed process relies on readiness and lease expiry. During an upgrade roll application templates separately so the webhook can refresh their agent image.

## Two isolated networks

Copy `platform-multicluster.yaml`, replace the documentation addresses with preassigned reachable L4 addresses, and edit both contexts, networks, namespaces and grants. The addresses are for separate gateway and management listeners. The user running the CLI needs access to both Kubernetes APIs. Use `./dubbo-admin install -f platform-multicluster.yaml`. Retain the file for later commands. Only granted service and provider account pairs are exchanged. Use distinct namespaces and service identities. Each side needs the selected images. Only the first site hosts the console.

Inspect the local and imported revisions, active leases and client coverage in the xDS view. Matching remote weights and successful local client calls are separate observations. The latter alone cannot attest to the remote instance. Route projection uses integer percentages. Keep a gateway route within 100 endpoints and make sure all selected versions have a representable share.

## Maintenance

If an older installation ran multiple Admin replicas without a shared store, you can still use its original values or topology file for `status`, `diagnose`, `verify`, `backup`, `restore` and `uninstall`. These commands use the saved installation settings. Configure shared storage before upgrading. Rollback to a multi-replica configuration without shared storage is blocked.

Run `upgrade` with the complete intended settings. `rollback` restores the previous compatible settings. `uninstall --yes` requires removing managed applications first. It retains namespaces, Secrets, platform records and CRDs. Back up persistent state, external registries and issuer keys with your cluster backup process. Restrict access to backups as strictly as access to the live Secrets.

Monitor certificate expiry with `status`. Reapply the same installation settings before expiry. The installer renews managed leaf certificates within 30 days and intermediates within 60 days. Root rotation requires coordinated trust distribution, backups and an explicit operator procedure. Preserve the same installation and service identities when restoring governance state.

### Migrate between sources

For a staged migration start the provider with Pod template label `dubbo.apache.org/source: dual` for Nacos or `dubbo.apache.org/source: dual-zookeeper` for ZooKeeper. Use a fresh Deployment template. A dual service uses one controller-owned inbound Service and one logical ServiceEntry. Use a distinct name if a native Service already owns the hostname. In the xDS page review the two memberships, select Kubernetes (initial), the paired registry or Union, preview and publish. Switch back by rolling back the revision. A change to an empty source is refused. An unavailable registry snapshot prevents selecting that registry or Union. It never selects the other source implicitly. A confirmed empty result removes endpoints. For pure Kubernetes workloads leave dual registration off.

## Traditional Nacos and governance histories

The default installation uses `DUBBO_XDS` for managed registration and `DEFAULT_GROUP` for existing SDKs. The traditional discovery and governor run on the console site. To keep the default bundled Nacos standalone while omitting the traditional discovery client use `--set nacos.traditional=false`. For external Nacos explicitly opt in with `--set nacos.traditional=true` and configure distinct `nacos.group` and `nacos.traditionalGroup`. The credential Secret must contain `NACOS_USERNAME` and `NACOS_PASSWORD`. Traditional applications in the dedicated namespace that need access to standalone Nacos should set the Pod template **label** `dubbo.apache.org/managed: "false"` and use the normal Dubbo Nacos registry. Keep existing Nacos settings in those applications. Managed instances require native mTLS and must never be added to a legacy naming group.

```sh
./dubbo-admin backup --snapshot before.json
./dubbo-admin restore --snapshot before.json --yes
```

Upgrade and rollback write a new governance snapshot in the current directory unless `--snapshot` specifies another unused file. Use the same topology file for both commands in a two-site installation. Protect backup files from untrusted modification. The embedded SHA-256 detects corruption, it does not identify an author. Restore only creates missing policy and binding records on the same release and namespace identity. It refuses divergent records and changed Service UIDs. Uninstall retains application Services to preserve these identities. Workload leases, observed status, private keys, tokens and external Nacos storage are excluded. Back up cluster and registry state separately.

## Delegate console access

Without an external identity provider, the generated local administrator manages both modes. To delegate, create a Secret in the console system namespace with one key `access.yaml`. Use a protected file, for example the following structure with your own OIDC client and actual subject IDs. See [provider configuration](oauth-providers.md). Keep the local account as a reader for installation checks.

```yaml
providers:
  corp:
    type: oidc
    issuer: https://auth.example.org
    clientId: console
    clientSecret: REPLACE_IN_SECRET_ONLY
    redirectUrl: https://admin.example.org/api/v1/auth/providers/corp/callback
    postLoginRedirectUrl: https://admin.example.org/admin/
targets:
  local:
    readers: ["local:admin", "corp:observer-id"]
    publishers: ["corp:publisher-id"]
    binders: ["corp:operator-id"]
    rollbackers: ["corp:operator-id"]
    approvers: ["corp:reviewer-id"]
```

```sh
kubectl -n dubbo-system create secret generic console-access --from-file=access.yaml
./dubbo-admin upgrade --set accessSecret=console-access
```

This example assumes an existing default installation. Include all settings on upgrade. For two sites, set `accessSecret` only in the first site's values, with one entry in `targets` per cluster ID. The installer validates the Secret and renders the Admin configuration into a second Secret. Restrict both. After changing the source Secret run upgrade again. Removing the option restores the generated local administrator's permissions.

Subjects are `provider:subject`. Publishing, managing bindings and rolling back are separate permissions. With approvers configured, policy changes and rollbacks require an independent decision within 30 minutes. Changes to the inputs or a competing publication can invalidate the preview. Retry with a fresh preview. The linked traditional Nacos mesh uses the same read, publish and rollback roles. Its existing governor has a separate history and does not participate in the xDS approval workflow. Unlinked discovery configurations retain their original access model. Federation grants require a topology update by the installation operator.

## Diagnose a deployment

- Use `status` for a resource readiness check without console access. Use `diagnose` for the detailed inventory. It opens the same local tunnel as verification and signs in to summarize service membership, policy revisions, client states, RPC receipts, bindings and gateway leases. It does not start probe workloads. For two sites include the topology file. Keep the report private as it includes service names. A successful diagnostic read does not mean all subscriptions are healthy. Inspect Pod events in the affected namespace and confirm the deployment template has the expected injection annotations, service account, application label and port. A conflicting resource name or a competing host rule requires the owner's intervention.
- For unavailable references inspect interface, group, version, protocol, binding, source readiness and the provider account. A failed Nacos or ZooKeeper read preserves only previously verified members whose workload identity and lease remain valid. A successful empty read withdraws members.
- `Written` reports controller writes. Inspect each consumer's xDS connection, resource acceptance, route and effective destinations. A confirmed unary hit correlates the provider process receipt and success count with the reported destination. Missing traffic, an offline client or an earlier provider incarnation cannot prove that a rollout worked. These diagnostics do not certify the long-run traffic ratio. Streaming calls are outside the receipt check.
- For remote discovery check grants at both sites, imports, route projection, lease expiration, management TLS and the gateway addresses. An expired grant removes the route. Do not publish remote Pod addresses as a fallback.
- Scrape each controller Pod separately over HTTPS on port 8443 at `/metrics`. Set the TLS server name to `dubbo-controller.dubbo-system.svc` and trust `ca.crt` from ConfigMap `dubbo-workload-ca`. Adapt the namespace if needed. In the system namespace use the `dubbo-monitor` service account with a projected token for audience `dubbo.apache.org/metrics`. Refresh the bearer token from its mounted file. The Service on 443 balances requests across replicas. Only the elected controller exposes catalog gauges. Alert on loss of leadership, stale `dubbo_controller_last_success_timestamp_seconds`, and sustained nonzero `dubbo_controller_failed_policies`, `dubbo_controller_rejected_bindings` or `dubbo_controller_unavailable_nacos_snapshots`.

## Run local checks

The release includes `workload.proto`, `workload-v2.md` and request and response examples for additional SDK languages. The local `dubbo-agent` exposes typed Workload v2 and the legacy v1 method on the same socket. Java tries v2 first and only falls back on `UNIMPLEMENTED`. Istio's pilot-agent continues to serve ADS.

The distribution probe includes both optional adapters so one image can verify any installation. By default the local SDK test exposes only the selected adapter and its client to the two JVMs and checks that each JVM used v2. Set `DUBBO_TEST_LEGACY_AGENT=1` to simulate an agent with only v1. Use `DUBBO_TEST_MISSING_CLIENT=1` with the full probe and no `DUBBO_TEST_REPORT` to inject a Nacos address and exercise direct fallback when only the factory is present. The SDK probe applies the Deployment webhook patch and starts two JVMs without setting an application name, registry or metadata report in Java. The provider uses the `dubbo.apache.org/application` annotation to map `inventory-app` to the Service `inventory`. The consumer defaults to its `app` label. Each run covers consumer-first, provider-first and reciprocal startup. Kubernetes, projected identities and ADS are local fixtures.

By default the test requires a direct metadata read from the provider. Set `DUBBO_TEST_REPORT` to start a disposable server and require an interface mapping, a successful revision lookup from the server and verified business calls. The consumer-first case deletes and recreates the mapping. ZooKeeper uses a separate digest account and checks that anonymous reads fail. With `DUBBO_TEST_KUBERNETES_SOURCE=1` the server supplies only metadata. Otherwise the server also handles instance registration and the test checks the reconciled ServiceEntry.

The platform workflow runs the console, Nacos and ZooKeeper checks on pull requests. For a paired build, dispatch it with `sdk_commit` set to an exact 40-character commit from `apache/dubbo` that contains the managed application. That job builds the full distribution and runs three startup orders in disposable network-isolated containers. It publishes no artifacts.

From the source tree, build the UI and matching Java probe first. Preload the chosen Linux images and set `TARGETARCH` to the corresponding architecture. The Docker tests run with external networking disabled. The SDK check uses a test ADS server. With `DUBBO_DISPOSABLE_ZOOKEEPER=1` it requires live registrations and the corresponding ServiceEntry before serving endpoints. Each registry test starts a disposable server.

```sh
JRE_IMAGE=eclipse-temurin:21-jre-jammy release/platform/test-sdk.sh
DUBBO_NACOS_TEST_IMAGE=nacos/nacos-server:v2.5.2 release/platform/test-nacos.sh
release/platform/test-zookeeper.sh
DUBBO_DISPOSABLE_ZOOKEEPER=1 JRE_IMAGE=eclipse-temurin:21-jre-jammy release/platform/test-sdk.sh
# Optional mapping and metadata checks with real, disposable backends
(cd ../dubbo && mvn -Pxds-native-test,xds-test-metadata-centers -pl dubbo-test/xds -am -DskipTests -Dspotless.skip=true package)
DUBBO_TEST_REPORT=zookeeper JRE_IMAGE=eclipse-temurin:21-jre-jammy release/platform/test-sdk.sh
DUBBO_TEST_KUBERNETES_SOURCE=1 DUBBO_TEST_REPORT=nacos JRE_IMAGE=eclipse-temurin:21-jre-jammy release/platform/test-sdk.sh
DUBBO_TEST_KUBERNETES_SOURCE=1 DUBBO_TEST_REPORT=zookeeper JRE_IMAGE=eclipse-temurin:21-jre-jammy release/platform/test-sdk.sh
DUBBO_TEST_REPORT=nacos JRE_IMAGE=eclipse-temurin:21-jre-jammy release/platform/test-sdk.sh
DUBBO_TEST_NACOS_AUTH=1 DUBBO_TEST_REPORT=nacos JRE_IMAGE=eclipse-temurin:21-jre-jammy release/platform/test-sdk.sh
npm install --prefix bin/platform/browser --no-save --ignore-scripts playwright-core@1.56.1
export NODE_PATH="$PWD/bin/platform/browser/node_modules"
node "$NODE_PATH/playwright-core/cli.js" install chromium
DUBBO_BROWSER_TEST=1 release/platform/package.sh
```
