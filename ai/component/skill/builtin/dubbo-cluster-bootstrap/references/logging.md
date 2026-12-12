# Log Collection Checks

An empty dashboard is an outcome, not a healthy system.

## Collection side

- Confirm the collector is running and that its endpoint is reachable from
  the application namespace.
- A collector that cannot reach the application produces the same empty
  dashboard as a service that never logged.
- Check the collection filter: a filter that drops the application label
  removes the logs without any error.

## Application side

- Confirm the application writes to the path the collector reads.
- Check the log level. A service at `warn` produces no `INFO` lines, which
  looks identical to a collection failure.

## Order

Check the collection side before using an empty result as evidence about the
application. The two failures are indistinguishable from the dashboard alone.
