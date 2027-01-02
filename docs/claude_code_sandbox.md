# Claude Code Sandbox Internals

## WebFetch domain rules and Bazel incompatibility

Follow the [repository sandbox rule](../AGENTS.md#environment) for Bazel commands.
The [local CLI proxy shim](../devinfra/docs/bazel_worktree_cache_sharing.md)
describes a developer setup, not the agent workflow.

### Why domain approval cannot fix Bazel

On Linux, bubblewrap's `--unshare-net` isolates the command from the host's TCP
loopback. Bazel can't reach its gRPC server at the port recorded in
`<output_base>/server/command_port`. Remote execution can also fail (e.g.,
`remote.buildbuddy.io`). Allowing the remote host cannot restore local loopback.

In the inspected Claude Code version, `sandbox-adapter.ts` always populated
`network.allowedDomains`, even with `[]`. The runtime treated that as network
configuration, applied `--unshare-net` and mounted sockets for the host HTTP
CONNECT and SOCKS proxies. Removing domain rules alone therefore didn't restore
Bazel connectivity. Even an auto-approved `Bash(bazelisk build *)` command can
still be sandboxed.

### Domain prompts

[Home Manager](../nix/home/claude_code/default.nix) generates `WebFetch(domain:...)`
permissions from `allowedWebFetchDomains`. The proxy allows exact matches and
subdomain patterns like `*.example.com`, but no bare `*`. For other hosts:

- **Yes** approves pending connections to that host together. The next command
  can prompt again; there's no session cache.
- **Yes, don't ask again** adds a project permission in `.claude/settings.local.json`.
  It merges with the global list. Avoid persistent approvals in Bazel projects
  and remove accumulated entries from that file.
- **No** denies the connection.

### Key source files

In Claude Code, see `src/utils/sandbox/sandbox-adapter.ts` for settings conversion,
`src/components/permissions/SandboxPermissionRequest.tsx` for the dialog and
`src/screens/REPL.tsx` for `persistPermissionUpdate()`.

Under `@anthropic-ai/sandbox-runtime/dist/sandbox/`, `sandbox-manager.js` decides
network isolation (`wrapCommand`, `hasNetworkConfig`) and domain prompts
(`filterNetworkRequest`, `matchesDomainPattern`, `sandboxAskCallback`).
`linux-sandbox-utils.js` applies namespace and socket mounts; `http-proxy.js`
calls `options.filter` for CONNECT.
