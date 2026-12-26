# Hetzner auction servers as k8s nodes

Consider dedicated Robot servers for memory- or storage-heavy Talos workers.
The [cluster now uses OVH](../cluster/docs/topology.md#nodes). Refresh the
[comparison](../docs/cloud_provider_comparison.md) before pricing a change.

In May 2026 all 312 auction listings were in FSN1, HEL1 or NBG1. Hillsboro
(HIL) was Cloud-only. Estimated US West latency ~130 ms to Europe versus
<5 ms to HIL. Recheck workload locality and etcd latency before considering
a control-plane role.

## Robot API

`https://robot-ws.your-server.de/order/server_market/product` uses Basic auth
with a [Robot webservice sub-user](../secrets/hetzner-robot.sops.yaml)
(`username` and `password`). The survey found no sub-user 2FA even with
main-account 2FA. Cloud tokens and `hcloud` cannot query this market.

## Prices (May 2026)

HIL CPX31 workers: €15.90/mo each (4 vCPU, 8 GB, 160 GB SSD). Cheapest EU auction servers:

| Price  | DC   | CPU            | RAM  | Storage        |
| ------ | ---- | -------------- | ---- | -------------- |
| €37/mo | FSN1 | i7-6700        | 32GB | 2×480GB DC SSD |
| €38/mo | FSN1 | i7-7700        | 64GB | 2×250GB SSD    |
| €43/mo | HEL1 | Ryzen 5 3600   | 64GB | 2×2TB ENT HDD  |
| €43/mo | FSN1 | Xeon E3-1275v5 | 64GB | 2×480GB DC SSD |

€43 buys 64 GB, 8× a CPX31's RAM for 2.7× the price: strong for memory-heavy work, only if EU latency is acceptable.

## Before adopting

- Compare refreshed prices with current local capacity. Acquisition was manual.
  Record the assigned server ID and IP.
- Check Robot provider maintenance and resource support versus scripted API
  calls. Declare any provider in [`tf_providers_versions`](../cluster/terraform/main/BUILD.bazel).
- Plan installation and repeat recovery after disk loss. The old Cloud
  snapshot path assumed a rescue boot and Image Factory Talos image.
  Determine the equivalent Robot rescue, reset and install sequence.
- Cover the initial Talos API exposure window. Compare Robot firewall with
  Talos nftables and Nebula. Supply topology labels explicitly without
  Cloud metadata. Check machine config, PKI, mesh membership and bootstrap
  against current node definitions.
