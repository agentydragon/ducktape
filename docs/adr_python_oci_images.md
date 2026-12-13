# ADR: Standardize Python OCI images on debian-slim + py_image_layer

## Status

Accepted (2026-02-10)

## Context

We build multiple Python OCI images in this repository. The original approach
used `pkg_tar` to bundle a `py_binary` and its runfiles into a single tar
layer, on top of `gcr.io/distroless/cc-debian12` as the base image.

`aspect_rules_py` provides `py_image_layer`, which splits a Python binary into
three cache-friendly layers:

- **interpreter** (~118 MB) — the hermetic CPython runtime
- **packages** (2-50 MB) — pip dependencies
- **default** (<1 MB) — our application code

This means incremental image rebuilds only push the layers that actually
changed. A code-only change pushes <1 MB instead of the full image.

The `aspect_rules_py` launcher for `py_binary` is a bash script that creates a
venv and `exec`s the Python interpreter. This requires `/bin/bash` in the base
image, which `distroless/cc-debian12` does not provide.

## Decision

All Python OCI images use:

- **Base image:** `@debian_trixie_slim_linux_amd64` (`mirror.gcr.io/library/debian` trixie-slim; bookworm-slim when this was accepted)
- **Layering:** `py_image_layer` from `@aspect_rules_py`
- **Entrypoint/env:** `py_image_entrypoint()` and `py_image_env()` helpers from `//devinfra/oci:py_image.bzl`

## Building an image

Use [`py_oci_image`](../devinfra/oci/py_image.bzl) for a local Python module
on Debian slim. `module = "app"` creates an Aspect `py_binary` that depends
on `:app` and runs `app.py` as `__main__`. Put extra runfiles such as a UI
bundle in `data`. The launcher defaults to `app_bin`. Set `binary_name` to
preserve an existing target and executable path. The entrypoint and venv
path follow that name. `uid` sets the layer owner, group and runtime user.
See [the GitHub rate exporter](../cluster/exporters/github_graphql_rate_limit/BUILD.bazel).

Set `local_repo = "example"` to load `example:latest` locally with `bb run`.
The target is `:load` for `:image`, or `:server_load` for `:server_image`.
[CI publication](../cluster/docs/container-images.md) uses the image target directly.

Keep the lower-level helpers for images that need extra layers, a different
runtime user or custom environment settings.

## Size impact

| Component                     | Compressed size |
| ----------------------------- | --------------- |
| `distroless/cc-debian12` base | ~10.6 MB        |
| `debian:bookworm-slim` base   | ~28.2 MB        |
| **Delta**                     | **~18 MB**      |
| CPython interpreter layer     | ~118 MB         |
| Typical packages layer        | 3-50 MB         |

The ~18 MB base image increase is small relative to the ~120-170 MB total image
size and is offset by the caching benefits of the layered approach.

## Consequences

- The interpreter layer is shared across images on the same host, reducing
  total disk usage when multiple images are deployed together.
- Images include a shell (`/bin/bash`), which is useful for debugging but
  increases the attack surface compared to distroless. For our use case
  (internal infrastructure), this is an acceptable tradeoff.
