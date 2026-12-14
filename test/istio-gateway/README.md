# Triple gateway interoperability probe

Run this fixture only in a disposable test environment with the stock Istio control plane, v1 networking and security CRDs, the default injection label, grpc-agent and gateway templates, and the cluster.local trust domain. This uses two namespaces on **one** Kubernetes cluster. It creates Pods, a private standalone Nacos server, Services, policies and Istio routing resources. The Nacos test server has no external Service or authentication. Keep it isolated from untrusted clients. The script changes and deletes its own test resources, including gateway Pods.

The Go renderer reads a GatewayImport JSON document on stdin. Run `go test ./pkg/controlplane/istio ./test/istio-gateway` from dubbo-admin to check it locally. The integration probe reads Pod identities and a Kubernetes EndpointSlice, registers v2 via the Nacos HTTP API, reads the healthy Nacos instances and calls the renderer. Each stage reconciles one snapshot. No watch loop or running Admin server is needed.

## Build the test overlay

Use sibling checkouts named dubbo and dubbo-admin. The fixture needs the Dubbo native xDS test app's 3.3.8-SNAPSHOT runtime dependencies in dubbo-test/xds/target/lib, a JDK, Go, Python 3, kubectl, and access to the digest-pinned app image in probe.py. From the Dubbo checkout run

```sh
javac --release 8 -proc:none -cp 'dubbo-test/xds/target/lib/*' -d dubbo-test/xds/target/gateway-sdk dubbo-xds/src/main/java/org/apache/dubbo/xds/registry/GatewayRoute.java dubbo-xds/src/main/java/org/apache/dubbo/xds/registry/PointToPointMetadataFetcher.java dubbo-xds/src/main/java/org/apache/dubbo/xds/security/NativeTlsAdapter.java
jar cf dubbo-test/xds/target/adapter.jar -C dubbo-test/xds/target/gateway-sdk .
```

Only the client loads the overlay. The test provider and the control clients use the base image. For a clean build use a fresh gateway-sdk output directory.

## Run from dubbo-admin

Set KUBECONFIG to the target file, EXPECTED_SERVER to its Kubernetes API URL and OUT to a fresh evidence directory outside the checkout. The script verifies the server before sending requests. It needs permissions to inspect Istiod, create and delete test namespaces, and manage and exec into the test workloads. Allow up to an hour for the fixture Pods.

```bash
set -eu
probe_gateway() {
    python3 -Bu test/istio-gateway/probe.py --kubeconfig "$KUBECONFIG" \
        --expected-server "$EXPECTED_SERVER" --out "$OUT" "$1"
}
probe_gateway init
trap 'probe_gateway cleanup' EXIT
for action in nacos wait providers prepare install direct; do
    probe_gateway "$action"
done
sleep 35
probe_gateway checkdirect
probe_gateway stock
sleep 35
probe_gateway checkstock
probe_gateway launch
sleep 35
for action in mixed record withdraw restore badsan inject empty separate cold outage vip replace roll; do
    probe_gateway "$action"
done
probe_gateway cleanup
trap - EXIT
python3 -B test/istio-gateway/verify.py "$OUT"
```

Keep state.json for cleanup if interrupted. Run the same cleanup action with the original arguments. It checks ownership and uses UID preconditions. The offline verifier checks process identity across changes, endpoint and TLS state, exact per-call replies, stream order, negative controls and deletion. A network-enforced direct drop may differ from the explicit PERMISSION_DENIED control on networks where TCP is routable. Allow time for xDS convergence before interpreting a failed stage.
