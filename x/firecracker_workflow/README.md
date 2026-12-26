# BuildBuddy Firecracker probes, 2026-04-12

[Original measurements](https://github.com/agentydragon/ducktape/pull/1251)
from a Claude Code web session (Linux 4.4.0, HTTPS-only proxy).
For current setup see [runner defaults](../../.bbrc),
[credential boundaries](../../devinfra/buildbuddy/docs/remote.md#credential-and-locality-boundary)
and [invocation IDs](../../devinfra/buildbuddy/docs/remote.md#invocation-ids).

## Repeated Bazel builds

Three consecutive `bbr build //devinfra/buildbuddy_cli:bbapi` calls with
`remote-snapshot-save-policy=always`. The [target](../../devinfra/buildbuddy/bbapi/)
has since moved. Ducktape's shared configuration enables runner recycling,
reads the newest snapshot and deliberately leaves the save policy unset
to limit snapshot load.

| Build | Snapshot reported | Bazel elapsed | Packages loaded |
| ----- | ----------------- | ------------: | --------------: |
| 1     | None              |       8.055 s |               1 |
| 2     | Found             |       1.284 s |               1 |
| 3     | Reused            |       0.652 s |               0 |

Build 3 configured zero targets, consistent with a warm analysis cache.
Track analysis time, packages loaded and targets configured. A changed
`boot_id` alone cannot distinguish a cold start from a restored VM.

A snapshot can retain the Bazel server and output base while the workspace
drive changes per action. [Runner configuration](../../devinfra/buildbuddy/docs/remote.md#configuration-sources-and-precedence)
and [guest disk layout](../../devinfra/buildbuddy/docs/remote.md#firecracker-vm-boot-sequence)
explain which settings and files belong to each layer.

## Interactive boxes

`bb box create ducktape-dev` returned a `bb-ssh://` URL. The client in
`cli/ssh/ssh.go` used WireGuard over UDP. The session's proxy only allowed
HTTPS, and gateway DNS failed before an SSH connection could open.

```text
Warning: wg: Unable to update bind: operation not supported
resolving wg endpoint: lookup gateway-wg.buildbuddy.io on [::1]:53: connection refused
```

The tested `cli/box/box.go` submitted a 24-hour action running `bb ssh-server`.
After the last disconnect its grace period defaulted to one minute, capped
at five (`bb box create -grace_period=5m NAME`). The **never-connected** box
disappeared after about ten idle minutes. Recreating the name returned a
different IP. This observation doesn't establish which timeout fired.

## One-off actions

Repeated `bb execute` calls used Firecracker, `recycle-runner=true`,
`runner-recycling-key=ducktape-dev`, four compute units and 50 GB requested
disk. Each showed ~4–5 s uptime, empty prior state in `/tmp` and only
`lost+found` in the workspace. Adding `preserve-workspace=true` with an
empty input root made no visible difference. The probes did not establish
whether the executor or a base snapshot was reused.

The default image then ran Ubuntu 16.04 (glibc 2.23, incompatible with Bazel 9)
on a Linux 5.15.0 guest with 49 GB disk (~2.5 GB used) and public egress.
It had Git 2.7.4, Bazelisk, Java and curl, lacked rsync and `bb`, and
ran as root with `HOME=/`. Bazelisk needed `-action_env=HOME=/root`.
The custom image reported Ubuntu 22.04.
