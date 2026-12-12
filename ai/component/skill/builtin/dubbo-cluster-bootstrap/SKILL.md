---
name: dubbo-cluster-bootstrap
description: Use when a Dubbo service is unreachable, slow to start, or missing from the registry, and the failure looks like a deployment or connectivity problem rather than an application defect. Covers service discovery, pod networking, DNS, storage mounts and log collection for a Dubbo cluster.
---

# Dubbo Cluster Bootstrap

A methodical first pass for a Dubbo service that does not answer. The order
matters: each step rules out a layer that the previous one could not.

## 1. Confirm the symptom

- Identify the service name, the expected interface and the time window.
- Check whether the failure is "no instance registered", "instance registered
  but requests fail", or "requests succeed but slowly". Each points at a
  different layer.

## 2. Registration and configuration

- The provider must have an address in the registry that the consumer can
  reach. A provider that registered a pod IP that the consumer cannot route to
  looks exactly like a provider that is not registered.
- Confirm the registry the instance registered into is the one the consumer
  reads. A namespace or group mismatch produces an empty provider list with
  no error.
- Check the protocol and port the consumer expects against the port the
  provider published.

## 3. Pod and network path

- The consumer resolves the provider through DNS or through the registry
  address. Check which one, then check the resolution result.
- Network policy between the two namespaces denies the port silently in some
  CNI implementations: the connection times out rather than being refused.
- Confirm the pod is not still in a start-up probe loop. A pod that never
  becomes ready never registers.

## 4. Storage

- A provider that cannot mount its persistent volume stays in `Pending` and
  never starts. Read the pod events, not just the pod status.
- A read-only mount turns a write on the application side into an I/O error
  that surfaces as a failed request rather than a deployment failure.

## 5. Log and trace collection

- Confirm the collection side is running before concluding that an absence of
  logs means an absence of errors.
- A collector that cannot reach the application endpoint produces exactly the
  same empty dashboard as a healthy service.

## 6. Stop conditions

Stop when the evidence identifies the layer. Do not run every step by default:
each additional check costs a tool round, and the agent budget is small.

## References

- `references/network-dns.md` — name resolution and connectivity checks
- `references/storage.md` — volume and mount checks
- `references/logging.md` — collection-side checks
