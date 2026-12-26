@README.md

## Version bumps

Read upstream release notes for **state migrations and retired config keys**; expect a
maintenance window for any instance whose state predates the release. 2026.8.1 took
public-coder down ~5h; diagnosis and recovery runbook: <debug/2026_8_1_recovery/README.md>.

- **Pre-2026.8.1 state:** use the [migration runbook](debug/2026_8_1_recovery/README.md#runbook-for-another-instance).
  Stop all writers first. Nix mode blocks `doctor --fix`.
- **Retired config keys are ignored silently** and the behaviour they suppressed returns (how
  the Control UI started demanding device pairing). Run `openclaw doctor` after a bump and act
  on "Legacy config keys detected".
- **`postInstall` never runs**: nix-openclaw's custom `installPhase` skips
  `runHook postInstall`, so hooks (and fail-closed checks) there pass vacuously. Append to
  `installPhase`.
- **Dist patches fail closed by design.** <patches/openclaw-2026.9.5-dist.patch> matches exact
  upstream context; when a release moves a line, re-find the construct and update the
  release-specific patch. Never loosen a match — the behaviour silently reverts to upstream.
  Each hunk is a downstream Nix/runtime contract; retire one only when upstream exposes
  equivalent behaviour and the image passes the affected Nix-mode, plugin and startup checks.
- **Verify the built derivation's output**, not the expression or a simulated tarball (the
  `stage_acpx` edge case only showed in the real build). nix-openclaw now makes
  `dist-runtime` a symlink to `dist`; add no copy/link workaround unless upstream regresses
  that.

## Verifying a rollout

Check the target Deployment’s probes. The [parked Public Coder template](../cluster/cdk8s/public_coder/app.py)
expects HTTP 200 on `:18789/healthz` without authentication. A 403 on `/` or
`/readyz` confirms a listener only. Check both gateway and relay readiness.
Keep long state reads in mind before adding restarting probes. On HDD,
startup progressed at ~940 KB/s for minutes.
