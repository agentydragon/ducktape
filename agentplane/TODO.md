# Agentplane TODOs

- [ ] Follow up on shared storage contention when interpreting Agentplane latency and
      archive headroom. Track the [DRBD read-ahead change](https://github.com/agentydragon/ducktape/pull/25929)
      and [DNS loss](https://github.com/agentydragon/ducktape/issues/25665) (capture both
      ends of a failed exchange and evaluate a reversible RX ring trial on one worker).
      Check [heartbeat loss](https://github.com/agentydragon/ducktape/issues/24930) and
      [volume server OOMs](https://github.com/agentydragon/ducktape/issues/25209) before
      resuming [sparse volume consolidation](https://github.com/agentydragon/ducktape/issues/25207).
      Keep operational findings in the linked infrastructure issues.

- [ ] Decide how long GitHub watches on merged or closed PRs stay live. On 2026-12-19, 80 of
      staging's 85 live watches were on merged or closed PRs; the subscriber sets their expiry, so
      they keep consuming PR API budget for days. Consider ending or shortening a watch once its PR
      is merged or closed, and deleting expired `subscription` rows (760 then), which nothing removes.

- [ ] Release Sandbox volumes Agentplane no longer needs, once Volumes are decoupled from
      Environments. Sandbox state/workspace PVCs use `piraeus-hdd-local` (`Retain`), so deleting a
      Sandbox leaves a Released PV whose LINSTOR resource keeps disk and a per-node DRBD port. On
      2026-12-16, 87 such volumes filled `wyrm2`'s port range and blocked every new Sandbox there;
      107 were deleted by hand. Decide which owner deletes the PV when a Volume is deleted (and
      whether Environment deletion offers it; see `LINKED_DELETE_RULES` in
      [task DAG](plans/task_dag.md)), and alert on Released PVs piling up until then.

- [ ] Decide the request/response convention for resource-returning standard methods: the AIPs
      (Get/Create/Update return the resource, Delete returns `google.protobuf.Empty`) or buf's per-RPC
      `<Rpc>Response`. It decides whether buf lint's `RPC_RESPONSE_STANDARD_NAME` and
      `RPC_REQUEST_RESPONSE_UNIQUE` can be enabled. A wrapper changes the wire, so adopting buf's form
      needs new methods per RPC. Affected RPCs:

      - `AppService.{GetThreadMetadata,RenameThread}` → `ThreadMetadata`
      - `EnvironmentService.{GetEnvironment,GetEnvironmentByName}` → `EnvironmentDescriptor`;
        `{CreateVolume,GetVolume}` → `Volume`; `{DeleteEnvironment,DeleteVolume}` → `Empty`
      - `SessionDispatcher.{Create,Get,Renew,Cancel}Subscription` → `MailboxSubscription`;
        `ReportProviderStatus` takes Notification's `Subscription`
      - `EnvironmentRuntime.GetStatus` → `EnvironmentRuntimeStatus`; `EnvironmentRuntime.Quiesce` and
        `GatewayLifecycle.Quiesce` share `agentplane.proto.QuiesceResponse` (the gateway forwards it)
      - `GatewayLifecycle.{PrepareSuspend,ResumeAdmission}` and `LifecycleAuthority.Check` share the
        `LifecycleFence` request (3 `RPC_REQUEST_RESPONSE_UNIQUE`, 3 `RPC_REQUEST_STANDARD_NAME`). Wrapping
        the fence changes the wire; per-RPC field-identical copies would duplicate the 10-field
        authorization-path fence three times, with converters back for `forwardLifecycle` and `Check`
      - `JournalStatsService.Measure` → `JournalStats` (embedded in `GetJournalStatsResponse`)
      - `SessionJournalIngress.Push` → `Acknowledgement` (embedded in `GetHTTPBodyHandoffResponse`);
        `SamplerJournalRetention.GetProtection` (`SamplerJournalBinding` → `SamplerJournalProtection`,
        both embedded in the `ProtectPrefix` messages)
      - `HistoryService.GetSessionSummary` → `SessionSummary`; `SamplerAdmin.RecoverSession` →
        `SessionDescription`

- [ ] Check settings protos (`agentplane/*/config.proto`) for breaking changes in CI: `buf breaking`
      with the `WIRE_JSON` rules against `devel`, since settings files are keyed by field name. Needs
      `buf` in the repository first.

- [ ] Remove remaining ProtoJSON persistence. Track each writer together with its readers. Use
      [background migrations](postgres/background/README.md) for growing tables and keep old
      readers working until the backfill and rollout are complete.
  - Actions: decide retention for legacy typed results in `action_execution.result` before
    retiring those rows and their reader. New typed results use `result_proto`. Keep caller and MCP JSON opaque.
  - Environments: decide whether the control plane database should own create receipts before
    replacing the Sandbox annotation. Preserve atomic creation, identity fencing and retry semantics.
  - Runtime: retire the controller's `launch.json` write and the Runtime's JSON fallback only
    after all Pod and VM images understand `launch.pb` and all launch volumes supply it.
    Update the guest contracts, launch arguments and `launch.json.harness-store-uid` lookup together.
  - Dispatcher: decide the inbox representation before changing cancellation events with embedded Sources.
  - Sampler: decide how to encode Action receipts in BoundaryRecord evidence while retaining
    correlation and fragment ordering. See `recordActionReceipt` in
    `sampler/internal/residentruntime/session/codemode_actions.go` and `sampler/internal/sessionstore/evidence.go`.

- [ ] Finish renaming Sandbox to Environment. Reference an Environment by bare `environment_uid`;
      carry a name only for an explicit search by name. Agentplane has one namespace, so drop
      namespace fields. Keep tag numbers (binary is tag-based), but find name-keyed JSON first:
      stored Action arguments, frontend↔`app` ProtoJSON, CLI output, MCP input schemas. Stage
      each as expand → readers → contract, as in #24908/#24918/#24919 and #25110/#25111/#25112.
      Remaining:
  - Start with the [UID consumer inventory](plans/environment_uid_consumers.md) and the Runtime watch pair.
  - Runtime and app protos: `sandbox_uid` in `env/runtime/control/environment_runtime.proto`
    and `env/runtime/execution/executor.proto` (`SandboxIncarnationChanged`); `sandbox_uid` in
    `app/app_service.proto`; `sandbox_identity{,_uid}_metadata_key` in `app/public_config.proto`.
  - RPCs and messages named for Sandbox: `RevokeSandboxPolicyBinding` and
    `PutSandboxLauncherGrant` (`policy/v1/policy_service.proto`); `ListSandboxPresets`,
    `GetSandboxForm`, `SandboxPreset` and `NewSandboxDefaults` (`app/`); `SandboxDestination`
    (`proto/identity.proto`).
  - Dispatcher columns: `mailbox_entry.sender_sandbox{,_uid}` and the `sandbox_name`/`sandbox_uid`
    columns ([baseline](session_dispatcher/migrations/dispatcher/00056_baseline.sql)). Rename them in new
    migrations that old and new replicas can both run against.
  - Decide where History gets Environment names, so `ExactEnvironment.name`
    (`proto/session.proto`) can go and the sampler executor shrinks to a UID. Proposal: History
    asks EnvironmentService when it records each event.
  - Decide one noun, Session or Thread, for the same object across the APIs.
  - Settings fields (`sandbox_namespace`, `NewSandboxDefaults`, `env/config.proto`'s `Sandbox`,
    `firecracker/config.proto`'s `sandbox_uid`) wait for protobuf settings adoption: settings
    files are keyed by field name.
  - Rename the `sandboxes/api` package last, once nothing uses the old names.

- [ ] Replace the string-tagged PolicySet rule schema with a typed protobuf `oneof` or enum. A
      `oneof` could represent each rule's fields directly; decide how to evolve stored policies,
      Kubernetes declarations and PolicyService clients together, including unknown future variants.
      Today the CRD validates the string while generated clients expose only `string`.

- [ ] Recheck staging query plans after applying the candidate indexes. Before the first GitHub
      fanout index, `EXPLAIN ANALYZE` used `github_delivery_position_repository`, filtered 271,937
      rows, read 44,975 shared blocks, and took 2.26s. After that index landed, a representative
      plan used it but still filtered 281,822 rows, read 66,901 shared blocks, and took 1.08s with
      no matches. On 2026-12-12 staging had both indexes ready and valid. A read-only
      `EXPLAIN (ANALYZE, BUFFERS, TIMING OFF)` of the single-repository
      `issue_comment:created` fanout shape used the 00035 event index: one index search
      constrained by app, repository, installation, event and start position; 944 rows removed
      by the residual filter, zero returned (limit 128), 189 shared hits and 811 reads for
      execution, 12.871 ms execution and 8.888 ms planning. The probe used the oldest retained
      Ducktape PR subscription's start cursor and subject, and the production subject and
      already-delivered predicates. This is one parameter set on a later dataset, not a paired
      benchmark. Measure a default multi-event subscription before pursuing a subject-driven query. The recent one-hour log sample still had over a thousand fanout statements above 1s.
      `pg_stat_statements` since 2026-11-28 records 9.4M `githubIngressLock` acquisitions, with
      90ms mean and 40s maximum; a 10s live sample saw up to seven waiters. This measures time to
      acquire the lock, not exact hold duration. Decide whether commit-ordered `position` and global
      serialization are required to preserve the subscription start boundary and fanout behavior;
      accepting weaker or unordered delivery ordering remains open. Sampler plans now use the
      active-process, live-cell and intent indexes; collect post-index stats before adding more.

- [ ] Add Session model and reasoning-effort changes to the CLI and MCP using the existing
      Dispatcher RPCs. Resolve which execution profiles these Actions may use and how each is
      authorized, and how callers observe applied, no-op, and failed changes in History
      ([Session tool surface convergence](plans/task_dag.md#session_tool_surface_convergence_design--review-a-common-agentplane-tool-surface)).
      Preserve the existing orchestration operations until the review explicitly replaces or retires
      their distinct authority path ([Session tool consolidation](plans/task_dag.md#session_tool_surface_consolidation--consolidate-orchestration-and-session-delegation)).
- [ ] Consider an entry cap and retention for Session mailboxes; they start unbounded
      ([`DISPATCHER_MAILBOX_LIMITS`](plans/task_dag.md)).
- [ ] Decide the CI credential boundary before granting agents write access to `gaffer-private`.
      Same-repo PR CI executes branch-controlled code with CI credentials; agents already have
      BuildBuddy access, which the operator accepts; the tested repo-fetch PAT has limited authority
      in the checks recorded below. Assess any extra authority from raw credentials, workflow
      dispatch and the automation App private key; decide and test the accepted boundary while
      keeping CI and publishing working
      ([workflow audit](plans/gaffer_private_push.md#private-repository-workflow-audit)).
- [ ] Consider an auto-approval rule allowing public-coder agents to add `parsimony` to their
      own PRs in `agentydragon/ducktape`. Verify PR authorship against the caller’s GitHub
      identity; allow only adding that label, preserving existing labels and forbidding other
      issue edits. The bot currently needs operator approval for this step (PR #18714).

- [ ] Extend the Agentplane platform agent instructions once the interfaces are ready: explain
      subagent operation and safe lookup of past conversations without putting task-specific procedures
      in the shared prompt.
- [ ] Let an agent read its own retained Session log, including exact conversation items and Action/tool
      calls and results from past turns, for both native harness and central sampler Sessions. Check
      whether existing [`history/read_turns`](action_service/session_delegation/README.md) and
      [raw History reads](history_service/README.md#read-and-follow-one-session) provide the needed
      fidelity and caller access; expose a suitable agent-facing facility where they do not. Support
      paging and make missing, unavailable or incomplete evidence explicit rather than presenting a
      projection or summary as an exact record.
      Tell the agent in the compaction output that it can use this facility when it needs exact details
      from earlier turns. For opaque provider compaction, use a supported post-compaction instruction
      without altering the provider's opaque payload. Verify that the instruction reaches the continued
      model and that it can retrieve earlier items and calls/results after compaction, including for a
      central sampler Session.
- [ ] Decide what to do with the two disposable `sampler-storage-smoke-20261112` Sessions in staging
      History, if they still exist (`f247d7fd-1ffd-483f-af22-e9d6108d83ef` and
      `91397b91-a732-41e3-bfa8-ae79a8977efa`). Their saved attachment projection still carries the
      retired `executionPrincipal`, so the fold treats them as permanent failures, and
      `GetSessionSummary` fails for them and `BatchGetSessionSummaries` for any batch naming either.
      Options: keep them failed, rebuild their projection from validated binary History (verify first
      that every input decodes and the projection is reconstructible), or retire them. A rebuild or
      retirement needs separate operator authorization.
- [ ] Run the Claude harness in the exec server's container. The Codex app-server keeps its own
      container and executes commands through the exec server it is pointed at
      (`CODEX_EXEC_SERVER_URL`), in the executor container. A Claude harness in a Pod runs in its own
      runner container with its direct Bash children, sharing that container's memory budget
      ([execution isolation](env/runtime/execution/ISOLATION.md)). Claude assumes in many places that
      it shares a filesystem with the commands it launches, so its commands cannot simply be routed
      through the exec server. Investigate moving the harness into the executor container instead, so
      every harness's commands run in one environment, with a resource boundary inside the container
      (for example per-harness and per-command cgroups) keeping the harness and the executor outside
      their commands' memory budget. On 2026-11-25 an eight-Session staging sandbox's executor (2 GiB
      limit) was OOM-killed, which fenced the backend and dropped every Session's in-flight commands
      (PR #19996 raised the limit).
- [ ] Design consistent provider retry behavior and diagnostics across the sampler and operator frontend.
      Consider exponential backoff with jitter; show in-flight request state such as the attempt, next retry,
      and last upstream error; and make upstream body/error text consistent across error construction paths
      (showing the upstream text is acceptable). Design TBD.

- [ ] Expand [Sandbox resource readings](environments/SPEC.md#sandbox-resource-readings) to
      Firecracker checkpoint headroom, custom guest mounts, and writable scratch pressure. Keep guest,
      launcher, backing filesystem, and storage pool readings separate.
- [ ] Verify that [staging's enabled Mimir queries](environments/SPEC.md#sandbox-resource-readings)
      return fresh cAdvisor memory and kubelet filesystem PVC readings for a running Sandbox.
- [ ] Show recent OOM and eviction evidence with its source and retain it across workload replacement.
- [ ] Defer historical Sandbox charts until needed. A Grafana dashboard may suffice.
      Check which series Mimir already retains before adding guest or launcher exports through Alloy.
      The Runtime proxy keeps only the latest guest sample. Correlate by Sandbox, workload and
      volume UIDs to distinguish replacements. Preserve gaps during suspension or missing observations
      and show the lowest headroom per bucket.

- [ ] Consider packaging `agentplane/skills/approval_friction` (`skill_package` in a `BUILD.bazel` plus a
      `skills/skills_registry.json` entry, per [skills README](../skills/README.md)) so Nix installs it into
      agent homes. Until then it is read from the repository.

- [ ] [Open one Sampler attempt in Langfuse](plans/task_dag.md#langfuse_attempt_links--open-one-sampler-attempt-in-langfuse)
      from the Session view or CLI.

- [ ] Revisit a [short-lived HTTP recorder](plans/task_freezer.md#llm_http_recorder--short-lived-raw-http-debugging)
      if debugging needs the original bytes or SSE framing. Deferred.

- [ ] Close the remaining paths by which a caller can pick its own Langfuse Session or trace (LiteLLM 1.114.2,
      `proxy/litellm_pre_call_utils.py` `get_chain_id_from_headers`). The ingress sets `x-litellm-session-id` only for
      delegated sampler calls and removes every caller's copy; `attribution.strip_headers` removes the headers a
      deployment lists. Still open: (1) any header not listed. LiteLLM accepts any `x-<vendor>-session-id` whose value
      looks like an ID, so a list cannot be complete; consider an allowlist of headers forwarded to LiteLLM instead
      of a deny list. (2) The request body: `metadata.session_id` and the Anthropic `metadata.user_id` session marker
      reach LiteLLM unchanged, because the ingress never rewrites bodies. (3) Workload callers have no verified
      Session, so Codex's and Claude Code's own session headers stay unscrubbed in staging on purpose; decide
      whether Langfuse Sessions should mean Agentplane Sessions only. Verified `agentplane.*` metadata is not
      affected by any of these. Contract: [LLM ingress README](llm_ingress/README.md).

- [ ] Keep thread transcripts current for chatty central-sampler Sessions. On 2026-12-17 one 8-hour
      staging Session held about 5M History events: about 1.8M each of `BOUNDARY_RECORD` and
      `EXECUTION_PROGRESS` and 1.4M `TEXT_DELTA`, about three per generated token (1.65M completion tokens,
      mostly reasoning). The History fold advanced one 1,000-event page per 5–9 s cycle, so the transcript
      ran about 30 minutes behind and a failed turn looked mid-turn. (1) Read why each provider stream chunk
      becomes a `BoundaryRecord` and an `ExecutionProgress` twin, and who reads them; consider coalescing
      chunks while keeping raw evidence. (2) Profile one fold cycle before changing page size or
      pages per cycle. (3) Show fold lag on the thread page (fold checkpoint vs stored `last_cursor`)
      so a lagging transcript is labelled rather than looking live.
