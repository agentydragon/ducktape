# Unpacked KubeVirt image seed, 2026-12-25

The [earlier OCI archive](../../../../../devinfra/ci/debug/system_test_feedback/kvm_pilots_2026_11_22.md)
batched pinned layers but still made containerd unpack them. This probe copied
the unpacked store for the five KubeVirt 1.8.2 and two Kyverno 1.20.0 images.
Keep the ordinary cold import for required CI. The seed delayed the first test
case by 37.6 s on the first use and advanced it by 63.8 s on one resident
repeat. The separate seed build took 164.9 s.

## What the probe copied

A Bazel build action on the KVM pool used the suite's K3s binary, empty ext4
disk and seven OCI layouts. K3s started without the default workloads, imported
the images, checked the expected image digests, overlay snapshots and CRI pins,
then stopped. The archive contains containerd's content, Bolt database,
overlay snapshots with extended attributes, and the clean-stop marker.
Ordinary K3s startup still created the API server and controllers from the
test inputs. On a cold runner the probe extracted the archive into the private
ext4 store and moved Bolt metadata to the usual 64 MiB tmpfs. The normal
importer checked every image against the test's own OCI layout. The attached
layouts also supplied the ordinary import path for any missing image.

The [seed build](https://app.buildbuddy.io/invocation/6da351e8-4253-4d8c-a0b2-fc860a1633da)
took 164.9 s on the worker, including 89.6 s packing with gzip and 18.3 s
uploading to CAS. The 2.4 GiB store yielded an 836,525,616 byte archive.
This adds 2.1% of one worker's 40 GB file cache. The existing OCI layouts
stay in the action inputs, so the archive adds to worker cache use. Hosted
Bazel succeeded. The local `bbr build` client then failed to download the
separately advertised test launcher. The seeded TestRunners retrieved the
archive from CAS through the build cache.

## Same-worker comparison

Every test ran both Claude and Codex scenarios with a private recycling key
and requested disposal. A new Docker runner isolates the inner image store.
The shared worker file cache can retain Bazel inputs across Docker runners.
All three tests used executor registration `4ddd72c4-ffee-47bc-b3f1-a0202d24c604`.
The execution clocks exclude queue waits and the separate seed build.
All six guest cases passed. The receipts show three distinct Docker runners,
each with an empty predecessor and a disposal request.

| Measure                                       | [Control](https://app.buildbuddy.io/invocation/ec88ba22-37b9-431e-9b62-be00dd45850c) | [First seed use](https://app.buildbuddy.io/invocation/1a92c603-0dfd-4566-ae4c-c6ff44a7f530) | [Repeat seed use](https://app.buildbuddy.io/invocation/7632485c-46a5-4350-ba40-e4e286cfe90b) |
| --------------------------------------------- | -----------------------------------------------------------------------------------: | ------------------------------------------------------------------------------------------: | -------------------------------------------------------------------------------------------: |
| Worker input fetch                            |                                                                               0.33 s |                                                                                     14.33 s |                                                                                       0.32 s |
| Worker input bytes fetched                    |                                                                               65,025 |                                                                                 836,661,923 |                                                                                            0 |
| Private data disk setup, including extraction |                                                                               0.40 s |                                                                                     28.76 s |                                                                                      18.14 s |
| Imported images                               |                                                                                24/24 |                                                                                       17/24 |                                                                                        17/24 |
| All image import spans                        |                                                                              105.5 s |                                                                                      88.8 s |                                                                                       41.5 s |
| Stack setup                                   |                                                                              176.6 s |                                                                                     166.5 s |                                                                                       95.0 s |
| Worker start to first test case               |                                                                              182.1 s |                                                                                     219.7 s |                                                                                      118.3 s |
| TestRunner process                            |                                                                              376.8 s |                                                                                     412.8 s |                                                                                      303.2 s |
| Worker start through output upload            |                                                                              377.7 s |                                                                                     427.7 s |                                                                                      304.0 s |

The control's seven eligible images took 52.3 s to import. That is the
local import work available to avoid, before controller startup overlap,
seed input fetch, extraction, or the other 17 images. The control fetched
65 KB from CAS, so its first Docker runner already used the worker's resident
OCI inputs. The first seeded run fetched the exact archive digest and skipped
all seven seeded images. Its first test case began 37.6 s later than in the
control, and the worker finished 50.0 s later. The first-case clock includes
input staging and extraction, and stops before the guest cases diverge.
The repeat fetched zero bytes, extracted the same archive on a new Docker
runner, and finished 73.7 s sooner than the control. The other 17 imports
took 53.2 s in the control, 88.8 s on first seed use, and 41.5 s on repeat.
The seed only changes the seven pinned images. Controller and other image
startup varied across the runs. The second seed action also waited 361 s
for the pinned executor, which the table excludes.

## Next comparison

Try a fast-compression seed for `virt-launcher` alone. Its 22.6 s control
import was the longest of the seven. Keep the original OCI inputs and use
the same image, snapshot and CRI validation. Compare with ordinary cold
imports on two workers, with both archive miss and hit measurements. Charge
the build and publish cost and use worker start to first case as the primary
comparison. One resident hit establishes short-term reuse on that worker.
Fleet residency and the net effect on required CI remain unmeasured.

## Reproduction

Apply [the probe](unpacked-seed-probe.patch) to `b4259a9323d`. The patch
keeps the fixture and seed behavior. The measured scratch version also
recorded monotonic elapsed time around archive packing and private data
disk preparation and logged seed-build failures. Use the BuildBuddy worker
timestamps and the first `system_test.case` start for the end-to-end comparison.
Build the archive and test binaries before issuing a pin.

```sh
bbr build //agentplane/system_tests/k3s:vm_image_seed \
  //agentplane/system_tests/suites:test_vm_cold_seed
bbr test --nocache_test_results --flaky_test_attempts=1 \
  --test_arg=--discard-recycled-runner \
  //agentplane/system_tests/suites:test_vm_cold_control
bbr test --nocache_test_results --flaky_test_attempts=1 \
  --remote_exec_header=x-buildbuddy-platform.debug-executor-id="$executor" \
  --test_arg=--discard-recycled-runner \
  //agentplane/system_tests/suites:test_vm_cold_seed
```

Use the first action's executor registration ID. Check that the seeded
invocation only runs the TestRunner and gets the archive from the build
cache. Repeat the last command on the same executor to measure a cold Docker
runner with a resident seed. Verify a new runner receipt, both test cases,
the seven image skip spans, and disposal each time.
