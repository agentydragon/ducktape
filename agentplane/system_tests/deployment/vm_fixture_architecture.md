# VM system-test fixture comparison

The required `test_vm` suite runs on the hosted KVM pool. Each action starts a fresh K3s API and
workload fixture in its Docker runner; BuildBuddy may recycle a compatible runner's ext4 image store.
The suite stops K3s at teardown and retains only that image store because a running KubeVirt baseline
exceeds the worker's paused-runner memory cap. Its private K3s API remains the isolation boundary
for CRDs, admission, credentials, storage and workloads.

The [deployment guide](README.md) documents fixture lifecycle and retained state. The [active
comparison plan](../plans/vm_fixture_comparison.md) owns future experiments and any shared-fixture
revival gates.

## Evidence

- The [November 21 matched disk trial](../../../devinfra/buildbuddy/debug/kvm_pool_rollout/2026_11_21_kvm_worker_placement.md#matched-ssd-and-hdd-work-disks-on-wyrm2)
  measured cold and warm worker caches with a fresh K3s API. SSD remained faster; the cold HDD
  process took 1,457.8 seconds versus 518.4 seconds on SSD.
- The [retained-fixture trial](../../../devinfra/buildbuddy/debug/kvm_pool_rollout/2026_11_21_kvm_worker_placement.md#required-vm-suite-with-the-retained-fixture-on-ssd)
  measured 508.9 seconds cold and 357.2 seconds on reuse on one worker. It does not establish a
  fleet cache hit rate or the required check's tail latency.
- The [December 25 unpacked-image seed probe](../k3s/debug/cold_image_import/unpacked_vm_seed_2026_12_25.md)
  passed all six guest cases. The first seeded action started its first case 37.6 seconds later and
  finished 50 seconds later than its control; one resident reuse finished 73.7 seconds sooner.
  Building the 836 MB archive took 164.9 seconds. This single-worker result does not establish a
  net required-CI saving.
- The [December 26 stopped-API trial](../k3s/debug/retained_baseline/stopped_control_plane_2026_12_26.md#cross-action-comparison-with-both-guests)
  ran both guest cases on a recycled Docker runner. With warm images, the restarted
  API reached the first case 53.8 seconds earlier than a fresh API. The test process
  finished 39.9 seconds sooner. The restart reclaimed to 457 MiB. An earlier
  attempt failed the controller readiness check. Required CI still uses a fresh API.

These trials use different controls and answer different questions. Their raw receipts,
measurements and reproduction details remain in the linked reports.
