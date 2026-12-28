# Network And DNS Checks

Ordered from the cheapest signal to the most invasive one.

## Resolution

- Resolve the provider address from the consumer's namespace, not from the
  operator's shell. A name that resolves outside the cluster proves nothing.
- A `NXDOMAIN` from the cluster resolver with a successful lookup from the
  host points at the cluster DNS configuration rather than the application.

## Connectivity

- A refused connection means the host is up and nothing is listening.
- A timeout means the packet is being dropped: network policy, a security
  group, or a wrong destination port. These need different fixes.
- Check the port the provider published against the port the consumer dials.
  A provider that publishes a container port while the consumer dials the
  service port fails exactly like an unreachable provider.

## Common misconfiguration

- The provider registers a pod IP; the consumer reaches services through a
  cluster IP. The registry address must be routable from the consumer.
- Cross-namespace traffic without an explicit network policy allowance is
  denied by default in several CNI implementations.
