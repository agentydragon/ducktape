# tf-runner image

The image tofu-controller starts a runner pod from for every `Terraform` CR: upstream's
`ghcr.io/flux-iac/tf-runner` plus every Terraform provider the repository pins, so `tofu init`
in the cluster downloads nothing.

- **Providers** come from the same `tf.download(mirror = ...)` set in `MODULE.bazel` that
  `tf_module` validate and lint use, unpacked under `/usr/share/tofu/providers`. From an
  unpacked mirror `tofu init` symlinks each provider into `.terraform/` rather than unzipping
  it, so a run writes no provider bytes at all.
- **`TF_CLI_CONFIG_FILE`** points at a `tofurc` whose only installation method is that
  directory. A module needing a provider or version outside the mirror fails `tofu init`;
  fix it by changing the module or the mirror, never by adding a `direct` fallback.
- **The runner version** in the cluster must match the controller's upstream version because
  their gRPC protocol can change between releases. `devinfra/bazel/oci.MODULE.bazel` pins the
  upstream base for the next runner build.

## Rollout

`devinfra/ci/image_targets.json` publishes it to `ghcr.io/agentydragon/tf-runner` (GHCR).
Flux image automation then sets that build's tag on the runner
([tofu_controller_release.py](../cdk8s/tofu_controller_release.py), `write_runner_tag`), so a
provider added to the mirror reaches the cluster without a manual step.

**A new upstream version rolls out the same way**, as soon as its image is published. The runner
must match the controller, so change the upstream base and the chart version in one PR. Before
merging it, suspend Terraform reconciliations and wait for in-flight work and old runner pods
to finish; otherwise a runner with the current TLS secret can be reused across the controller
restart. Once the controller is ready and the runner tag is the new build, resume reconciliation
and verify a Terraform reconciliation using a new runner. Keep the previous matching images
available for rollback.

The GHCR packages must be public (<../docs/container-images.md>) so a fresh cluster can pull
both images before its Forgejo registry credentials exist.
