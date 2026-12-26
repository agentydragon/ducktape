# Central proxy canary · 2026-09-06 UTC

Historical coverage for [#5213](README.md). [Parked chart and revival checks](../../k8s/README.md)
· [runtime contract](../../central/README.md) · [later wyrm2 cutover](wyrm2_central_cutover.md)

## Server and relay

- [Identity](https://github.com/agentydragon/ducktape/pull/5684) and
  [per-host Secrets](https://github.com/agentydragon/ducktape/pull/5688)
  reconciled. The interception CA pin came from the authenticated Kubernetes
  API. No private CA key crossed to the host.
- [Relay tests](https://app.buildbuddy.io/invocation/c411cf74-a9c0-4a18-9c06-1a3978f3d90b)
  exercised nested TLS, parent authentication, bad certificates and names,
  no direct fallback and app-private CA migration with Squid 7.6.
- [Runtime tests](https://app.buildbuddy.io/invocation/9949a020-fc03-55a8-86a5-8fbb428ce360)
  covered the image entrypoint. A separate [mounted-secret smoke test](https://app.buildbuddy.io/invocation/8ba8242b-1543-46ab-a721-da3a903c13c3)
  booted twice as UID/GID 1000 and verified private, password-free append
  across restarts with synthetic mounts.
- [Deployment](https://github.com/agentydragon/ducktape/pull/5691) Ready
  at 05:21:52, one writer on a 100 GiB RWX SeaweedFS PVC.
  [Published digest](https://github.com/agentydragon/ducktape/actions/runs/34012234305/job/101430454299)
  `sha256:fe054926fb3e02511ac68c513dddafd544ba9ac224226b5efffe4d0e8a0c6f7f`
  matched the Pod. The CSI driver supplied no volume statistics to the
  low-space alert despite [passing rule tests](https://app.buildbuddy.io/invocation/5231c189-9909-493f-b3bf-6f6385833c3c).

## Route checks

Cilium 1.19.6 reported `ProtocolConflict` on overlapping shared 443 listeners
despite top-level `Programmed=True`. The dedicated 8443 listener and TLSRoute
were accepted with resolved references. All five advertised IPv4 addresses
passed hostname verification and rejected unauthenticated requests (407).
No IPv6 address was advertised.

A separate loopback relay used wyrm2's real Nix Squid, renderer and credential
without changing Desktop. Authenticated readiness, GitHub REST `/zen` and Claude
`/robots.txt` returned 200. The empty batch-status POST returned 429 with
`Retry-After: 3600`. Wrong password → 407. Wrong outer CA → TLS failure.
No GraphQL work requested.

Mimir retained ten scrapes from 05:21:37 through 05:26:07, including client,
route and status counters. Neither password, Basic encoding, authorization
header nor legacy auth metadata appeared in the inspected flows. Raw and
incremental files were `0600`, UID/GID 1000. Their parent directories were
less restrictive.

The canary did not test live append across restart, notification delivery,
rugged activation or real Desktop streams. See the [subsequent client tests](wyrm2_central_cutover.md).
