# Apache Dubbo Admin 0.8.0

## What changed

- Install the Admin console and controller on Kubernetes with the `dubbo-admin` CLI or Helm. Manage Java Triple workloads through upstream Istio and the Dubbo Java 3.3.8 xDS module. ([#1683](https://github.com/apache/dubbo-admin/pull/1683))
- Inspect and manage routing rules in the console, including affinity and script rules. Edits retain tag addresses and condition priorities. ([#1553](https://github.com/apache/dubbo-admin/pull/1553), [#1555](https://github.com/apache/dubbo-admin/pull/1555), [#1651](https://github.com/apache/dubbo-admin/pull/1651), [#1663](https://github.com/apache/dubbo-admin/pull/1663))
- Invoke unary Triple IDL methods using reflection. Generic calls validate arguments and honor the requested timeout. ([#1639](https://github.com/apache/dubbo-admin/pull/1639), [#1605](https://github.com/apache/dubbo-admin/pull/1605), [#1655](https://github.com/apache/dubbo-admin/pull/1655))
- Correlate Jaeger traces with RPC metrics, query logs from Loki or Elasticsearch and use the shared Grafana dashboards for Java and Go. ([#1587](https://github.com/apache/dubbo-admin/pull/1587), [#1591](https://github.com/apache/dubbo-admin/pull/1591), [#1607](https://github.com/apache/dubbo-admin/pull/1607))

## Installation and upgrade

Choose a Linux amd64 or arm64 platform bundle, or use the standalone `dubbo-admin-0.8.0.tgz` chart. The Admin service (`apache/dubbo-admin`), controller (`apache/dubbo-control-plane`) and workload sidecar (`apache/dubbo-agent`) use the `0.8.0` tag. Verification and example workloads use `apache/dubbo-demo:xds-probe-0.8.0`. Roll out existing managed Deployments after upgrading the controller to switch to the standalone agent. The CLI includes the web console.

**Upgrade the Admin backend and Grafana dashboards together.** The Instance Metric dashboard now uses a bare IP for `var-instance`. Change saved links from values such as `10.42.1.10:22222` to `10.42.1.10`. Keep the Prometheus scrape labels unchanged.

[Platform guide](https://github.com/apache/dubbo-admin/blob/v0.8.0/docs/platform.md) · [Dashboard migration](https://github.com/apache/dubbo-admin/blob/v0.8.0/CHANGELOG.md)

[Full changelog](https://github.com/apache/dubbo-admin/compare/0.7.0-pre...v0.8.0)
