# Crossplane providers

Our own Crossplane providers, one directory each. Every directory has its own README. They share
[`crossplane_provider.bzl`](crossplane_provider.bzl).

## Compatibility

Covers these providers and our Crossplane resources in [`cluster/cdk8s`](../cdk8s/).

- **Runs:** one instance of each, namespace `crossplane-system` in the ducktape cluster.
- **Cut:** `on rollout`.
- **Outside:** custom resources in the cluster and their stored API versions. Before removing a field or version,
  check that no live object uses it and that the CRD's `status.storedVersions` no longer lists it.
