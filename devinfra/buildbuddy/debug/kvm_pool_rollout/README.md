# BuildBuddy KVM worker pool rollout

- [Initial worker and VM suite validation](2026_11_03_wyrm2_kvm_worker.md) records provisioning, nested runtimes and the comparison with hosted VM suite executions.
- [Automatic scale-down drain](2026_11_10_kvm_autoscaling_drain.md) follows one busy worker through its last action and deletion.
- [Pool capacity](2026_11_16_kvm_pool_capacity.md) records CPU, memory and placement evidence for the November increase in the worker ceiling.
- [SSD placement on wyrm2 and HDD comparison](2026_11_21_kvm_worker_placement.md) records the placement decision, pinned VM suite timings and next experiment.
- [Worker 0 RCU stall on wyrm2](../../../../debug/kvm_stalls/2026_12_12_worker_0_rcu_stall.md) compares the nested guest with earlier Atlas incidents.
- [Firecracker runner availability](2026_12_26_firecracker_runner_availability.md) joins uncached BuildBuddy executions to worker logs and distinguishes cold assignments, pool churn, and recycling failures.

- [KVM pool workload and fixed-RAM placement replay](../kvm_pool_week/README.md) measures weekly Docker and fixture reuse, capacity, and queue effects under equal-capacity splits.

See the [pool's shutdown and scaling configuration](../../../../cluster/k8s/buildbuddy-kvm-worker/README.md) and the [experimental Nix image cold-pull investigation](../2026_11_17_nix_image_cold_pulls.md).
