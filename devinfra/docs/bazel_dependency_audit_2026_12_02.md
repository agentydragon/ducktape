# Bazel dependency audit, December 2, 2026

Checked 37 direct declarations in `MODULE.bazel` and four in `devinfra/bazel/oci.MODULE.bazel` at `1236f751c6`. This covers the repository's direct registry dependencies and Bazel binary. Fixed test-harness pins and locally owned modules remain outside the update scope.

The root `.bazelversion` already selects the latest stable Bazel, 9.3.3. Four registry bumps already have Ducktape PRs. [Bazel 9.3.3](https://github.com/bazelbuild/bazel/releases/tag/9.3.3).

- `bzip2` 1.0.8.bcr.4 → 1.0.8.bcr.5. [#21480](https://github.com/agentydragon/ducktape/pull/21480).
- `googleapis` 0.0.0-20260825-d10ac924 → 0.0.0-20261103-57aa4dbc, keeping its Bazel 9 patch aligned. [#21490](https://github.com/agentydragon/ducktape/pull/21490).
- `rules_rust` and `rules_rust_prost` 0.74.0 → 0.75.0 together. [#21281](https://github.com/agentydragon/ducktape/pull/21281).

## Upstream releases to revisit

- **`aspect_rules_esbuild` 0.28.0.** The registry still tops out at our 0.27.1. The 0.28.0 release makes toolchain selection explicit and removes the `esbuild_bundle` `launcher` attribute. Checked-in callers load `esbuild` and do not set `launcher`. Once registered, exercise the shared SPA wrapper, frontend builds, and the existing Excalidraw extraction proof. [Registry PR #11515](https://github.com/bazelbuild/bazel-central-registry/pull/11515) · [Release](https://github.com/aspect-build/rules_esbuild/releases/tag/v0.28.0).
- **`rules_distroless` 0.11.2.** The registry still tops out at our 0.9.4. The 0.11.2 release adjusts virtual package providers across Debian suites. The shared APT extension spans Trixie and Forky, and the GNOME test image has an explicit `mawk` workaround for the prior behavior. Regenerate and compare the APT locks and build affected mixed-suite images before removing any workaround. [Registry PR #11855](https://github.com/bazelbuild/bazel-central-registry/pull/11855) · [Release](https://github.com/bazel-contrib/rules_distroless/releases/tag/v0.11.2).
- **`grpc` 1.86.0.** The registry still tops out at our 1.85.4. The Bazel dependency provides Python stubs, and the `grpcio` and `grpcio-tools` runtime and generator pins are both at 1.85.4 with an upper bound of 1.86. Update and test all three together when the registry release arrives. [Registry PR #12128](https://github.com/bazelbuild/bazel-central-registry/pull/12128) · [Release](https://github.com/grpc/grpc/releases/tag/v1.86.0).
- **Bazel Library 3.8.1.** The old `aspect_bazel_lib` registry name ends at our 2.22.5. The renamed `bazel_lib` module is available at 3.8.0 and declares support for Bazel ≥6.0. Its latest patch 3.8.1 is awaiting registration. Moving to 3.x also requires checking the existing tar, file staging, OCI, proto, and manifest callers against the new API, even if the root preserves its apparent repository alias. [Registry module](https://registry.bazel.build/modules/bazel_lib/3.8.0) · [Registry PR #11919](https://github.com/bazelbuild/bazel-central-registry/pull/11919) · [Release](https://github.com/bazel-contrib/bazel-lib/releases/tag/v3.8.1).

`rules_lean` 0.1.2 is the latest stable upstream release and remains archive-overridden for our proof checks. The Lean **compiler** update is tracked separately. The remaining direct registry dependencies are at their latest stable version under the current module name. [rules_lean release](https://github.com/martianoff/rules_lean/releases/tag/v0.1.2) · [Lean compiler PR #21494](https://github.com/agentydragon/ducktape/pull/21494).
