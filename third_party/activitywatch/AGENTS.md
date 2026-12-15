# ActivityWatch dependency pins

- Select an upstream [ActivityWatch release](https://github.com/ActivityWatch/activitywatch/releases).
  Follow its pinned `aw-server-rust` submodule, that revision's `aw-webui` submodule, and the Web UI's
  `media` submodule. Keep those archive revisions and checksums aligned in `MODULE.bazel`.
- Use those upstream revisions' Cargo and npm manifests and lockfiles for the server and Web UI
  dependency versions. Regenerate `Cargo.Bazel.lock` from the server archive and import the Web UI
  package lock into `pnpm-lock.yaml`, carrying the upstream npm overrides into the pnpm import.
  Update these dependencies with the upstream release as a unit. Skip independent version bumps
  proposed for this dependency set.
- Maintain Ducktape's Bazel rules and toolchain pins, BUILD overlays, downstream patches, importer
  and OCI packaging through the normal repository workflow. Preserve their build and runtime
  behavior when repinning ActivityWatch.
