---
name: cnpg_region_switch
description: Migrate a single-instance CNPG PostgreSQL cluster between regions or region-pinned storage classes via streaming replication with sub-second downtime
---

# CNPG Cross-Region Migration

Migrate a single-instance CNPG PostgreSQL cluster between regions using the Standalone Replica Cluster pattern.

Single-instance clusters only (no HA replicas), in either direction.

Follow `RUNBOOK.md` (beside this file) step by step; its Prerequisites and Gotchas sections hold the constraints (same image version, irreversible promotion, services quota). Region and storage-class names: `cluster/docs/cnpg_conventions.md`.
