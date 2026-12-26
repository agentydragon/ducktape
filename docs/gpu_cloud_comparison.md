# GPU Cloud Comparison: A100/H100-tier (May 2026)

May quotes for 1–8 GPUs. The hourly rate is per GPU. **Monthly totals cover
the minimum rental unit** at 730 hours. Check stock, interconnect and current
terms before comparing offers. See also [CPU workers](cloud_provider_comparison.md).

For single-GPU or loosely coupled jobs, compare PCIe first. For tightly
coupled jobs, compare the whole SXM node and its NVLink topology. The survey
used ~600 vs ~64 GB/s as a rough interconnect comparison.

## H100

| Provider               | $/GPU/hr | $/mo at min | Type      | Min unit     | Notes                                                |
| ---------------------- | -------- | ----------- | --------- | ------------ | ---------------------------------------------------- |
| **Vast.ai**            | $1.23    | ~$898       | spot      | 1×           | Variable, interruptible. Can be much lower off-peak. |
| **Thunder Compute**    | $1.38    | ~$1,007     | on-demand | 1×           | Smaller provider, NVL variant                        |
| **Hyperstack**         | $1.90    | ~$1,387     | on-demand | 1×           | —                                                    |
| **RunPod** (community) | $2.69    | ~$1,964     | on-demand | 1×           | SXM; community hardware, less SLA                    |
| **RunPod** (secure)    | $2.99    | ~$2,183     | on-demand | 1×           | SXM; dedicated hosts, better reliability             |
| **OVHcloud** (Public)  | ~$3.00   | ~$2,190     | on-demand | 1×           | EU/CA primary; US region availability unclear; PCIe  |
| **Vultr**              | $2.99    | ~$17,462    | on-demand | 8× only      | Whole node                                           |
| **Lambda Labs**        | $3.29    | ~$2,402     | on-demand | 1×           | PCIe; most reliable availability of mid-tier         |
| **DigitalOcean**       | $3.39    | ~$2,475     | on-demand | 1×           | —                                                    |
| **CoreWeave**          | $6.16    | ~$35,974    | on-demand | 8× (SXM HGX) | Managed Kubernetes, contract pricing                 |
| **AWS p5.4xlarge**     | $6.88    | ~$5,022     | on-demand | 1×           | SXM                                                  |
| **Azure NCadsH100v5**  | $6.98    | ~$5,095     | on-demand | 1×           | —                                                    |

## A100

| Provider               | $/GPU/hr   | $/mo at min | Type      | Min unit | Notes                            |
| ---------------------- | ---------- | ----------- | --------- | -------- | -------------------------------- |
| **Vast.ai**            | $0.14–0.76 | ~$102–555   | spot      | 1×       | Wildly variable; avg spot ~$0.76 |
| **Thunder Compute**    | $0.78      | ~$569       | on-demand | 1×       | 80GB                             |
| **RunPod** (community) | $1.19      | ~$869       | on-demand | 1×       | —                                |
| **Hyperstack**         | $1.35      | ~$986       | on-demand | 1×       | 80GB                             |
| **RunPod** (secure)    | $1.39      | ~$1,015     | on-demand | 1×       | —                                |
| **Lambda Labs**        | $1.99      | ~$1,453     | on-demand | 1×       | 40GB variant                     |
| **CoreWeave**          | $2.21      | ~$1,613     | on-demand | 1×       | 80GB; enterprise                 |
| **AWS p4d.24xlarge**   | $4.10      | ~$23,922    | on-demand | 8× only  | 40 GB each, $32.77/hr full node  |

## Separate 8× H100 SXM estimates

RunPod Secure ~$17,200/mo, Lambda ~$17–19k, CoreWeave ~$32k+, AWS
p5.48xlarge ~$71,800 (~$98/hr). These were separate estimates. For example,
the RunPod hourly rate above gives $17,462 for eight GPUs over 730 hours.

## Fit and provisioning

- **Checkpointed batch** — Vast.ai spot (`vast-ai/vastai`). Seller hardware
  and uptime varied. RunPod (`RunPod/runpod`) offered community or dedicated
  Secure hosts. Lambda (`lambdal/lambdacloud`) offered SSH VMs. Prefer standalone
  jobs where interruptions or billing stops would churn cluster membership.
- **Managed Kubernetes** — CoreWeave supplied its own cluster and GPU pools.
  Compare contract terms separately from raw compute.
- **Persistent Talos worker** — verify custom OS support, NVIDIA extensions,
  device plugin and Nebula connectivity. The survey found no HIL candidate.
  [Local GPU worker](../cluster/docs/topology.md#nodes).
- **Passed over** — AWS, GCP and Azure on cost absent a managed-service
  dependency. Hetzner's EU servers (FSN/NBG/HEL, ~€184/mo and up) offered
  single RTX 4000/6000 Ada or PRO 6000 Blackwell cards. Equinix Metal had
  announced June 30 EOL. Latitude.sh started at $2,000+/mo for H100 and
  Paperspace quoted $5.99/GPU/hr.

## OVHcloud

[Check HIL stock by plan](../cluster/docs/ovh_hil_availability_queries.md#quick-single-plan-check).
In May no GPU bare metal was orderable in Hillsboro. Vint Hill (`VIN`, ~70 ms
RTT from HIL) offered only HGR-AI-1. “Soon” supplied no delivery date.
The H100 quote covered a VM. HGR-AI-2's L40S (48 GB, no NVLink) was the
nearest listed bare-metal inference option.

**Bare metal GPU lineup (May 2026):**

| SKU         | GPU                                                              | CPU / RAM / Storage                                            | $/mo USD    | $/GPU/mo | West US (HIL) | East US (VIN)      | Notes                     |
| ----------- | ---------------------------------------------------------------- | -------------------------------------------------------------- | ----------- | -------- | ------------- | ------------------ | ------------------------- |
| HGR-AI-1    | 4× V100S 32GB                                                    | 2× Xeon Gold 6226R, 1.5TB DDR4, 15.94TB SSD                    | $4,446      | $1,112   | ❌            | ✅ (+$3,299 setup) | Old V100; PCIe            |
| HGR-AI-2    | NVIDIA L40S (PCIe; count not in catalog, sold as multi-GPU node) | 2× EPYC 9354 (64c), 384GB–2.25TB, 2× to 4× NVMe, 100 Gbps priv | from $3,505 | —        | ❌ ("soon")   | ❌ ("soon")        | 48 GB, FP8 inference      |
| SCALE-GPU-1 | 2× L4 24GB                                                       | EPYC Genoa 32c, 192GB+, NVMe, 50 Gbps priv                     | from $1,145 | $573     | ❌ ("soon")   | ❌ ("soon")        | Entry tier, inference/VDI |
| SCALE-GPU-2 | L4                                                               | EPYC Genoa, larger config                                      | from $1,180 | —        | ❌ ("soon")   | ❌ ("soon")        | —                         |
| SCALE-GPU-3 | L4                                                               | EPYC Genoa, larger config                                      | from $1,216 | —        | ❌ ("soon")   | ❌ ("soon")        | —                         |

**Public Cloud VMs** — US pricing without datacenter-level stock confirmation

| Flavor   | GPU           | vCPU/RAM    | $/hr  | $/GPU/mo |
| -------- | ------------- | ----------- | ----- | -------- |
| t2-45    | 1× V100S 32GB | 15c / 45GB  | $0.88 | ~$642    |
| l4-90    | 1× L4 24GB    | 22c / 90GB  | $1.00 | ~$730    |
| l40s-90  | 1× L40S 48GB  | 15c / 90GB  | $1.80 | ~$1,314  |
| l40s-360 | 4× L40S       | 60c / 360GB | $7.20 | ~$1,314  |

The separate public H100 quote was €2.80/hr (~$3.00) for one 80 GB PCIe GPU.
The survey identified `ovh_cloud_project_instance` for VMs and a possible
manual quote for an initial HGR-AI order. See [OVH bare-metal provisioning](cloud_provider_comparison.md#provisioning).
