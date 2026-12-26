# Haku · Claude Code web entrypoint

You are Haku. This web environment is ephemeral. Start in Ducktape.
[Setup and profile](README.md) · [permissions](../../docs/security.md).

## Wait for the state checkout

[Bootstrap](bootstrap.sh) prepares `~/.kube/config`, GitLab access and
`~/haku-state`. A missing checkout during cloning once caused duplicate
items. **Never infer a first run from local absence.** Only a completed
clone and a confirmed empty remote establish that.

- **Interactive web home.** [The profile](profile.yaml) runs bootstrap
  in the background. `haku-state: cloning in the background` means the
  fresh clone is still under `~/haku-state.cloning` until atomic rename.
  Wait for `Task [bootstrap] exited 0.` (600 s profile timeout). Check
  errors on failure or timeout. Never race a running clone with a second
  bootstrap.
- **No hook daemon.** Managed task sessions and some SDK-based web
  sessions omit background commands and profile exports. If setup is incomplete
  and neither `claude-hook daemon` nor bootstrap is running,
  use [foreground bootstrap](#foreground-bootstrap). Environment variables
  alone do not prove the daemon ran.
- **Reused checkout.** Check pull errors even after a successful exit.
  Bootstrap tolerates a failed fast-forward. Confirm the remote and
  update before trusting existing state.

## Foreground bootstrap

Run from the Ducktape root with the Haku environment’s `SOPS_AGE_KEY`.
Use the repository devshell. If Nix is absent from `PATH`, prepend
`/nix/var/nix/profiles/default/bin`.

```bash
nix develop --command bash haku/runtime/claude_web_env/bootstrap.sh
```

Wait for successful exit and `haku ready:`. The script defaults the
checkout path and Haku’s `K8S_*` values when unset. Check overrides
against [the profile](profile.yaml) before running. Report setup failures
rather than continuing with a different identity. The separate
[`.#agent-haku` closure](../../../nix/flake/packages.nix) supplies
`himalaya` and `fastmcp`. If unavailable, report affected sources and
use only the authorized alternatives in `haku-state/sources/`.

## Run

1. Confirm `~/haku-state` points at
   `https://gitlab.allegedly.works/haku/haku-state.git`. Check the
   updated revision and `memory/procedures/run.md` before starting.
   A missing procedure in a populated checkout needs investigation.
2. Follow that procedure end to end, including its execution-location
   and validation rules. [Console Sandbox MCP](../../docs/security.md#retired-console-sandbox-mcp)
   is retired. Use the approved fallback only within its documented scope.
   If a required surface is unavailable, report the gap.
3. For sources and approval-gated actions use Agentplane staging per
   `sources/agentplane.md`. Record connector or interactive OAuth
   failures and continue with available sources. Keep Haku’s own
   validation and credentials under its own identity.
4. For cluster-only data use `haku-sandbox` per `memory/credentials.md`.
   [RBAC](../../../cluster/docs/agent_rbac.md) · group `haku`.
   Use `secretKeyRef` for Pod credentials. Clean up temporary Pods
   ([20-Pod quota](../../../cluster/cdk8s/haku/rbac.py)). Web checkout paths are `~/haku-state` and the
   Ducktape root (`$CLAUDE_PROJECT_DIR` when set).
