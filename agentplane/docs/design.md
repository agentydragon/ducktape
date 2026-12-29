# Agentplane design decisions

Choices a competent author would reopen, with the constraint that decided each.

## Central upstream Codex app-server: rejected

Idea: run upstream `codex app-server` in the control plane, with only `codex exec-server` in each
Environment (`environment/add` + `thread/start.environments`). The Codex harness runs only inside
Environments; the [central sampler](../sampler/README.md) is an Agentplane-owned loop that hosts only
Codex's pinned code-mode JavaScript host, not the app-server.

Operator accepted the central sampler instead (2026-10-27); on 2026-11-16 Codex in containers was
"not super important", since the sampler can call Codex's backend API. Constraints that decided it:

- **No registration path.** The exec-server registers itself through a Noise relay to OpenAI's
  environment registry or, in direct mode, AWS SigV4. Neither fits runners' private mTLS gRPC
  servers. It needs a new per-Environment byte tunnel and bearer; the connection does not supply one.
- **No place for the harness.** One shared app-server: one exit fails every hosted Session's turn, and
  owners share `CODEX_HOME`, configuration and memories (Phase 2 consolidates every eligible
  thread). One harness Pod per Environment: today's failure scope, nothing shared.
- **Executor loss is not a failure signal.** An exec-server restart loses running processes and Codex
  does not replay them. A yielded `exec_command` can return buffered output, a non-null
  `session_id` and a `completed` `commandExecution` item with no observed exit, so "exit code not
  zero" is not loss evidence. The 2026-10-27 spike needed a host policy: on
  `environment/status=disconnected`, write an `effects=unknown` receipt outside the executor and
  `turn/interrupt`. Exactly-once shell effects cannot be inferred from a missing receipt.
- **Cost.** Every nested call and filesystem probe is a cluster round trip. Ingress attributes spend
  to the calling Pod, which would be the harness; a per-thread provider token was unverified.

Never measured: separate Pod/VM failure domains, a real executor fence, authenticated Gateway routing,
executor LLM egress denial, spend attribution, nested-call latency. The spike fixture (subprocess
exec-server plus recording WebSocket relay, passing on RBE) was deleted in #13426; recover it from
`582a2e3eb3`. Evidence for the split API is in
[Codex execution placement](../debug/codex_execution_placement.md#codex-supports-the-split-upstream).
