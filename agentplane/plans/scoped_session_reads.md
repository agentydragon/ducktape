# Scoped ServiceAccount reads of Session history — proposed contract

**Held by the operator since 2026-10-17.** Wait for the operator to reopen
[broader reads](task_dag.md#thread_read_policy_design--scoped-history-read-policy).
Before choosing targets, review [access grouping](task_dag.md#session_access_grouping_design--access-groups-across-independent-sessions-and-environments).
The original proposal paired ServiceAccount callers with Environment-wide targets. Revisit both ends
against [Identity grants](../policy/SPEC.md#grants) and independent Sessions.

## What is protected

[History](../history_service/README.md) already supports [Identity-scoped reads](../policy/client/sessionaccess/README.md)
by retained execution Identity. Preserve them even when a Session lacks an Environment UID.
Keep configured service readers separate. An unrestricted reader sees every Session.

For broader grants, review access to every representation of the same stable Session ID,
including raw Events, follows, native observations, linked evidence and folds. Prioritize raw
reads and follows. Keep workspace access, control, send, creation, lifecycle and grant administration
independent. Consider [separate archive policy](multiagent_communication.md#option-authorize-the-archive-apart-from-live-objects).

## Scope, identity and enforcement

If the operator selects Environment scope, use [direct, tag and namespace targets](environment_tags.md#grants).
Apply each matching permission to the Environment's Sessions. Keep grants additive and live.
Decide who administers them and how caller replacement affects access.

- Authenticate [workloads](../docs/workload_authentication.md) by SVID. Keep verified incarnation
  evidence. Reject caller-supplied names and forwarded headers as proof of identity.
- Enforce each path in History. Keep operator authentication separate if needed.
  Never lend an ingestion or projection service's all-history access to a hosted agent.
- Resolve recorded associations through creation, adoption, handoff and deletion. Keep retained
  reads possible after losing the Pod, Environment and PVC. Never infer a missing UID from a reused
  name. Decide separately whether `allEnvironments` covers rows with only a recorded namespace.
  Until review, an unknown association confers no Environment-based access.

## Environment trust boundary

Sharing an Environment shares files and credentials. Use separate Environments for incompatible trust.
A Session label cannot isolate co-residents or reassign a history to another scope.

## Read and revocation behavior

- Allow [bounded listings](multiagent_communication.md#environment-session-discovery-and-provisioning)
  separately from content. Filter before paging and totals. Treat unauthorized IDs as missing.
  Avoid existence, cursor, count and payload leaks. Bound fold coverage by its actual cursor.
- Enforce [freshness](multiagent_communication.md#policy-propagation-and-freshness) on requests,
  follows and reconnects. Stop emission once authorization lapses. Revocation cannot retract bytes.
- Audit assignment, widening and revocation at the authority. Require authorized policy or tag
  changes to widen retained access.

## Implementation readiness and acceptance

Decide schemas, administrative permissions, freshness and replacement first. Test two Sessions
in one allowed Environment, an unrelated denied Environment, an ungranted caller and a listing-only
caller. Ensure listing alone permits no reads, evidence, follows or sends. Cover raw and native
paths, pagination, tag edits, deletion, name reuse, missing associations, initial sync, stale
watches, replicas observing changes at different times and revocation mid-follow.
