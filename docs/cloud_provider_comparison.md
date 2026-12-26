# Cloud provider comparison (May 2026)

The survey compared four Hetzner CPX31 nodes in Hillsboro (`HIL`) after
April's ~$18 → ~$25 increase. The [cluster](../cluster/docs/topology.md#nodes)
moved to OVH dedicated servers. Use [availability and price queries](../cluster/docs/ovh_hil_availability_queries.md)
before ordering. [GPU rentals](gpu_cloud_comparison.md) were a separate decision.

## Per-node comparison (~$25 budget, equivalent specs)

| Provider            | Plan         | Type       | vCPU                 | RAM   | Storage       | $/mo    | US West?     |
| ------------------- | ------------ | ---------- | -------------------- | ----- | ------------- | ------- | ------------ |
| **Hetzner Cloud**   | CPX31        | shared VPS | 4                    | 8 GB  | 160 GB NVMe   | $25     | HIL ✓        |
| **OVHcloud**        | VPS-1        | shared VPS | 4                    | 8 GB  | 75 GB SSD     | $6.46\* | unclear†     |
| **OVHcloud**        | VPS-3        | shared VPS | 8                    | 24 GB | 200 GB NVMe   | $20     | unclear†     |
| **OVH Eco Kimsufi** | KS-1         | dedicated  | 4c/8t Xeon-D 1520    | 32 GB | 2×480 GB SSD  | $20     | HIL ✓        |
| **OVH Eco RISE-S**  | RISE-S       | dedicated  | 8c/16t Ryzen 7 9700X | 64 GB | 2×512 GB NVMe | $77     | HIL ✓        |
| **DigitalOcean**    | Basic 4vCPU  | shared VPS | 4                    | 8 GB  | 160 GB SSD    | $48     | SFO3 ✓       |
| **Vultr**           | Cloud HP     | shared VPS | 4                    | 8 GB  | 180 GB SSD    | $48     | LA/SJC ✓     |
| **Linode/Akamai**   | Shared 4vCPU | shared VPS | 4                    | 8 GB  | 160 GB SSD    | $48     | Fremont CA ✓ |
| **Contabo**         | Cloud VPS 10 | shared VPS | 4                    | 8 GB  | 75 GB NVMe    | ~$7     | Seattle ✓    |

\*OVH VPS "starting from" price is likely an EU DC; the US price may be higher (unverified). †OVH VPS US West availability is unclear from public docs; dedicated (Eco/RISE) US West is confirmed.

What ~$100/mo buys: 4× CPX31 = 16 shared vCPU, 32 GB; 5× KS-1 = 20c/40t, 160 GB; 1× RISE-S = 8c/16t, 64 GB NVMe ($77); 2× DO/Vultr/Linode = 8 shared vCPU, 16 GB ($96); 14× Contabo VPS 10 = 56 nominal vCPU, 112 GB (~$98).

## OVH Eco full range (May 2026, US West available on all)

| Series       | Plan   | CPU                     | RAM        | Storage         | $/mo |
| ------------ | ------ | ----------------------- | ---------- | --------------- | ---- |
| Kimsufi      | KS-1   | Xeon-D 1520 (4c/8t)     | 32 GB      | 2×480 GB–2×2 TB | $20  |
| Kimsufi      | KS-2   | Xeon-D 1540 (8c/16t)    | 32–64 GB   | 2×450 GB–4×2 TB | $23  |
| Kimsufi      | KS-5   | Xeon-E3 1270 v6 (4c/8t) | 32–64 GB   | 2×450 GB–2×2 TB | $20  |
| Kimsufi      | KS-6   | EPYC 7351p (16c/32t)    | 128–256 GB | 2×500 GB–2×8 TB | $44  |
| So You Start | SYS-3  | Xeon-E 2288G (8c/16t)   | 32–128 GB  | 2×960 GB–2×6 TB | $60  |
| RISE         | RISE-S | Ryzen 7 9700X (8c/16t)  | 64 GB      | 2×512 GB NVMe   | $77  |
| RISE         | RISE-M | Ryzen 9 9900X (12c/24t) | 64 GB      | 2×512 GB NVMe   | $118 |
| RISE         | RISE-L | Ryzen 9 9950X (16c/32t) | 128 GB     | 2×960 GB NVMe   | $177 |

## Provisioning

[OVH Kimsufi](../cluster/terraform/main/ovh-nodes.tf) — buy the server first.
Terraform looks it up, sets rescue boot, reboots, writes Talos, then switches
back to disk boot. The iPXE shell boot ID cannot substitute for rescue.
The survey flagged [provider issue #1176](https://github.com/ovh/terraform-provider-ovh/issues/1176)
for Eco. The repository uses `ovh_dedicated_server` and
`ovh_dedicated_server_update` directly.

May alternatives — Hetzner Cloud used Packer snapshots and `hcloud_server`.
RISE also offered rescue boot. OVH VPS exposed a data source only in the
reviewed provider. Contabo needed API scripting. DigitalOcean, Vultr and
Linode had cloud-init via `digitalocean_droplet`, `vultr_instance` and
`linode_instance`.

## Considered and rejected

- **Equinix Metal** (Silicon Valley / LA bare metal): EOL, service ends June 30, 2026, sales closed.
- **Latitude.sh** (Los Angeles bare metal): cheapest plan $296/mo (6c AMD, 64 GB), built for AI/ML; overkill for k8s workers.
- **Hetzner Robot auction**: EU-only. All 312 auction servers are in FSN1, HEL1 or NBG1 (May 2026), no HIL; ~130 ms from US West. [Auction analysis](../idea/hetzner_auction_k8s_node.md).
- **AWS / GCP / Azure**: cost. t3.xlarge (4 vCPU, 16 GB) is ~$120–150/mo on-demand in us-west; reserved needs 1–3 yr commitments. 5–6× Hetzner for no benefit here.
- **Contabo Seattle**: quality. ~$7/mo for 4 vCPU/8 GB, but heavy CPU oversell: the stated vCPU count is nominal, and sustained loads (etcd, kube-apiserver) get ~1.5–2 real cores. No TF provider. Unfit for control-plane-adjacent nodes; maybe bursty or idle workers.
- **Linode/Akamai Fremont, DigitalOcean SFO3, Vultr LA/SJC**: not compelling. $48/mo for 4 vCPU/8 GB is 2× CPX31. Closer to California than HIL, but only worth it if sub-20 ms to CA is a hard requirement. Fallback if HIL availability suffers or Hetzner raises prices again.

## May trade-off

KS-1 offered 4× CPX31's memory for 20% less, at the cost of live migration.
RISE-S concentrated 64 GB and eight Ryzen cores on one host. CPX31 remained
the VPS pick in HIL.
