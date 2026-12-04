# CLIProxyAPI dependency pins

- Keep the CLIProxyAPI backend's Go dependencies and the management UI's npm
  dependencies aligned with the respective upstream source revisions pinned in
  `MODULE.bazel`. Do not independently upgrade those dependencies; update them
  when updating the corresponding upstream source.
- The backend and UI use OIDC forks. Preserve dependencies required by our
  downstream changes and the Bazel-specific graph adjustments described in
  `README.md`; do not restore dependencies that Bazel cannot reach.
- Ducktape's Bazel rules, toolchain pins, BUILD overlays, downstream patches,
  and packaging remain separately maintained. Follow `README.md` when updating
  upstream sources and validating the resulting image.
