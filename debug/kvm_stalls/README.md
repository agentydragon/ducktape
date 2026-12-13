# KVM guest stalls

Both incidents involved RCU warnings on the same physical host, Atlas. The
warnings came from different guest layers. A shared cause remains unconfirmed.

- [March 2026 — direct guests of Atlas](2026_03_atlas_guests.md) covers the Talos control plane incident, reproductions, host mitigations and criteria for retiring them.
- [December 2026 — BuildBuddy worker 0](2026_12_12_worker_0_rcu_stall.md) records a stall inside a KubeVirt guest on wyrm2, itself a Proxmox guest on Atlas. It includes the console excerpt, settings at both layers and what to capture on recurrence.
