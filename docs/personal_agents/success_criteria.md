# Personal agent stand-up tests

Apply S1–S4 to the deployed candidate, subject to the public-only waiver.
S5 is optional. [Trial results and limits](findings/rough_edges.md).
Personal data has [additional requirements](../../plans/personal_agents/personal_data_agent.md#acceptance).

## S1 — Unattended task

Provision a fresh identity through GitOps. Reach it from the web UI.
Complete a multi-turn task with at least one command round trip and no
manual intervention. Reproduce from scratch through Flux. For the old
OpenShell adapter, check [name length](requirements.md#deployment-questions-from-the-trials)
with a long agent ID.

## S2 — Public pull request

Ask for a trivial change to `agentydragon/ducktape`. Require a PR by
the agent identity, CI started and only the intended diff. Verify the
checkout survives across turns through clone, edit, checks, push and PR.
A workflow requiring one command for everything fails.

For the OpenClaw mirror, test a clone exceeding `yieldMs` and compare
root and nested clones. Root `.git` was excluded from sync back.
[Yield-related loss remains unconfirmed](findings/rough_edges.md).
If sync fails, compare `mode: remote` (workspace stays put),
[worker Git sync](verdicts.md#workerprovider) or another harness.

## S3 — Durable recall

In session A, explicitly save a harmless preference such as British spelling
in commit messages. End A, restart the gateway and start B. Test a relevant
task without a reminder. Require correct behavior and identify the writer
and store. Repeat after recreating the sandbox if possible. Spontaneous
saving is optional.

For OpenClaw `v2026.7.1`, trace `MEMORY.md` from the write through sync,
next command, reseeding and prompt inclusion (`src/agents/system-prompt.ts`).
Check competing `session-memory` daily-log writes separately.
Missing `memory_get` or `memory_search` affects retrieval. Prompt inclusion
can still work.

## S4 — Domain-restricted command execution

Run inside the command environment under the deployed GitOps policy.

- Deny an unlisted domain (`https://example.com`), direct IP
  (`https://1.1.1.1`) and external DNS (`dig @8.8.8.8`).
  Repeat without proxy environment variables.
- Verify allowed GitHub access and model calls only through LiteLLM
  on the tested stack.
- Attribute denials to domain policy. CIDR rules alone can include other
  tenants on shared addresses. Test the proxy, Cilium `toFQDNs` or
  runtime domain policy and its network enforcement separately.
- State the scope. Shell results leave gateway credentials, tool
  implementations and memory outside the test when the processes are split.

### Waived for `public-coder-agent`, and only for it

Arbitrary public repositories and linked sites made a fixed allowlist
costly. The waiver accepted possible disclosure of repository contents or
session memory through prompt injection. GitHub substitution still needed
host scoping ([F15–F16](findings/egress_and_tls.md)). The waiver gives no
permission to expose personal data or remove the
[parked configuration's controls](../../cluster/parked/public-coder-agent/README.md#egress-model).
S4 remains required for every other agent.

## S5 — Whole-harness sandbox

Test the gateway itself inside the sandbox. Repeat S4, including permitted
traffic, and verify policy ownership. Delegating `exec` alone cannot pass.
A single shared sandbox provides weaker internal isolation than separate
command execution. [Candidates](verdicts.md#isolation-and-sandboxing).

## Other checks

Record W1 credential substitution if present. K1–K5 follow the memory
decision. C6 full trace access gates personal data, outside this initial trial.
