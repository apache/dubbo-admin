# Dubbo Admin Helm chart

Install the console, controller, admission webhook and optional registries and observability services on **existing Istio 1.31.1** with the `grpc-agent` injector and Istio networking and security CRDs. For a new cluster use `./install.sh` in the Dubbo platform bundle to install Istio and verify the whole platform. Choose just one owner for each installation.

## Install from a platform bundle

Use a dedicated system namespace and a dedicated application namespace. For a named Istio revision replace `istio-injection=enabled` with the appropriate `istio.io/rev` label. Leave the system namespace outside the mesh.

```sh
kubectl create namespace dubbo-system
kubectl label namespace dubbo-system istio-injection=disabled
kubectl create namespace dubbo-apps
kubectl label namespace dubbo-apps istio-injection=enabled dubbo.apache.org/enroll=dubbo-system
helm upgrade --install dubbo-admin ./dubbo-admin-*.tgz -n dubbo-system --wait --timeout 15m
kubectl -n dubbo-system port-forward svc/dubbo-admin 8888:8888
```

Sign in to http://127.0.0.1:8888/admin/ as `admin` using the `password` key of Secret `dubbo-admin-config`. Run the following in another terminal if the application namespace has no inventory or order applications or service accounts.

```sh
kubectl -n dubbo-apps create -f platform-demo.yaml
./verify-demo.sh
kubectl -n dubbo-apps delete -f platform-demo.yaml
```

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

After labeling both namespaces, choose one of these alternative first installs.

```sh
helm upgrade --install dubbo-admin ./dubbo-admin-*.tgz -n dubbo-system --wait --timeout 15m --set profile=demo
helm upgrade --install dubbo-admin ./dubbo-admin-*.tgz -n dubbo-system --wait --timeout 15m -f platform-dev-zookeeper.yaml -f platform-observability.yaml --set jaeger.mode=disabled
helm upgrade --install dubbo-admin ./dubbo-admin-*.tgz -n dubbo-system --wait --timeout 15m -f platform-production.yaml
```

Use `managed`, `existing` or `disabled` for each component's `mode`. Managed registries and observability backends are single-instance, ephemeral evaluation services. Use an isolated cluster. Do not publish their ports. Production requires at least two replicas and rejects these ephemeral services. `platform-production.yaml` disables Nacos. Size `replicas`, `requests.cpu` and `requests.memory` for your workload and plan external storage and backups separately.

### Shared Admin storage and upgrades

A single Admin replica defaults to `store.type=memory` and loses sessions on restart. Every profile with more than one Admin replica requires `store.type=mysql` or `store.type=postgres` and `store.secret`. Configure the store before scaling up. In a federated installation only the console site needs it.

Provision a database for this installation with permissions to migrate tables and indexes and read and write rows. All Admin Pods must use the same writable database and the same `dubbo-admin-config` session secret. The store also holds Admin resources. Back up and migrate existing data before changing databases.

Label both namespaces as described above. Create the Secret in the Admin namespace before installing or upgrading. The production example selects PostgreSQL and uses this Secret name. Put the complete driver DSN in a protected file without a trailing newline. Use `parseTime=true` for MySQL. Keep credentials out of values files and command arguments.

```sh
kubectl -n dubbo-system create secret generic dubbo-admin-store \
  --from-file=DUBBO_ADMIN_STORE_ADDRESS=/secure/admin.dsn
```

For an existing release, keep your original settings in `current.yaml` and add the store on upgrade. Substitute `mysql` if applicable.

```sh
helm upgrade dubbo-admin ./dubbo-admin-*.tgz -n dubbo-system -f current.yaml \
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

For example, on an installation with both managed backends, set `--set profile=demo,metadataCenter.mode=zookeeper` to use ZooKeeper for all application metadata while retaining Kubernetes as the default discovery source. Set `--set metadataCenter.mode=disabled` to turn off automatic reporting. Refresh the workload CRD from this chart before upgrading the controller to enable per-replica revision tracking.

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

## Select values before installation

- Run `helm show values ./dubbo-admin-*.tgz`. Set `apps` for the enrolled namespace and `cluster` and `network` for identity. Configure shared Admin storage before setting `replicas=2` for two Admin and controller replicas with disruption budgets. The trial Nacos instance stays single-replica and ephemeral. Enforce NetworkPolicy.
- Set `nacos.mode=disabled` to omit Nacos. Set `nacos.mode=existing`, `nacos.address=host:8848` and `nacos.secret` for an external registry. Supply `NACOS_USERNAME` and `NACOS_PASSWORD` in the named Secret in both namespaces. Set `nacos.traditional=true` to enable a traditional catalog with its own group. By default only managed standalone Nacos enables this catalog.
- Set `source=nacos` or `source=zookeeper` to select an enabled managed registry. The default is `kubernetes`. Use the Pod template label `dubbo.apache.org/source` to override it per application.
- `images.repository` is a registry prefix. `images.tag` defaults to the chart app version. Provide `images.pullSecret` in both namespaces if needed. Mirror or preload the matching sample image separately.

## Maintain a release

Use a connected Helm client. Offline template rendering generates fresh keys. Protect template output, release history and Secrets. Keep both namespaces, discovery identity and dependency ownership stable. Preserve complete values. Compare CRDs separately before upgrades because Helm retains existing CRDs.

Monitor the one-year controller certificate. Increase `controllerTLSRevision` in your values and rerun `helm upgrade` to renew the leaf under the same CA. Keep the increased value for subsequent upgrades. A Helm rollback restores historical credentials too, so check expiry before rolling back. Back up the issuer and plan CA rotation separately.

Before `helm uninstall dubbo-admin -n dubbo-system --wait`, back up data and move managed applications away. Release Secrets are deleted. CRDs, application records, pre-created namespaces and Istio remain.
