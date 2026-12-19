# Lockfile Workflows

Generated dependency files are owned by their generators. Do not edit
`requirements_bazel.txt`, `Cargo.Bazel.lock`, or `pnpm-lock.yaml` by hand.

## Python Requirements

Add Python dependencies to `pyproject.toml`, then regenerate the Bazel
requirements output through RBE:

```bash
bbr build //:requirements --remote_build_event_upload=all \
  --remote_download_regex='.*requirements[.]out$' --noremote_accept_cached
cp bb-out/bazel-out/k8-fastbuild/bin/requirements.out requirements_bazel.txt
bb run //devinfra:gazelle_python_manifest.update
```

The [artifact upload option](../buildbuddy/docs/remote.md#2-runrequest-construction)
makes the generated file available for the download.

In a sandbox that lacks coreutils, skip the ruff lint aspect and its validation for the
Gazelle manifest update:

```bash
bb run //devinfra:gazelle_python_manifest.update --config=nolint --norun_validations
```

This is for the manifest update path, not a general validation shortcut
(<linting.md#bazel-aspect-configs>). Do not pass `--shell_executable`: the Bazel rcs already
set one that works locally and one for RBE ([bazel_configuration.md](bazel_configuration.md)),
and a host path overrides the RBE value.

## Rust Crates

Add Rust dependencies to the root `Cargo.toml`, then repin:

```bash
CARGO_BAZEL_REPIN=1 bazelisk build @crates//:all
```

Use `@crates//crate_name` in `BUILD.bazel` deps.

## JavaScript Packages

Add dependencies to `package.json`, run the relevant Bazel build once so the
managed pnpm lock update is produced, then run it again after `pnpm-lock.yaml`
has changed.

Do not run raw `pnpm install`; Bazel manages pnpm for this repo.
