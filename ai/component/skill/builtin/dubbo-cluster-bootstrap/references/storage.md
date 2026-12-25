# Storage Checks

## Volume mounting

- A pod that cannot mount its volume never reaches `Running`. The reason is in
  the pod events, not in the pod status.
- A missing `PersistentVolumeClaim`, a `StorageClass` that cannot provision,
  and a mount that exceeds the node's disk pressure all produce the same
  pending pod.

## Permissions

- A volume mounted read-only turns an application write into an I/O error that
  surfaces as a failed request, not as a deployment failure.
- `fsGroup` and the security context decide whether the process can write.
  A permission error in the application log usually originates here.

## Local and ephemeral

- `emptyDir` content disappears with the pod. A stateful service backed by
  `emptyDir` loses its state on every restart, which can look like a
  corrupted dataset rather than a storage misconfiguration.
