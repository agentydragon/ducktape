# History tags and History's Environment records

**Conditional proposal.** The operator favored separate tags in October 2026 and reopened
Environment scope on November 4. Review [access grouping](task_dag.md#session_access_grouping_design--access-groups-across-independent-sessions-and-environments)
and the [held read policy](scoped_session_reads.md) before extending
[live inbox tags](../controlplane/environments/README.md#environment-records).
[Alternatives](architecture_overview.md#keeping-finished-environments-as-records) ·
[Implementation gates](task_dag.md#3-multiagent-decisions-before-implementations)

## Tags

Keep send and read tags independent. Dispatcher checks live inbox tags for cross-Identity sends.
If selected, History would check retained history tags for broader reads. Consider “transcript
tags” with [service naming](task_dag.md#8-ownership-and-naming-cleanup).

- Add set-valued `spec.historyTags` beside `spec.inboxTags` only with the first reader.
  Review who can set or edit tags through the app and GitOps under EnvironmentService.
- Apply preset defaults at launch only. A removed tag stays removed. Replacements get their own
  tags. No computed membership or collection object is required.

Operator choices from October 2026, made when Environments were Kubernetes objects. Confirm them for
EnvironmentService records:

- Sending must not depend on History. Inbox tags are not archived. History may read history tags.
- Only Flux and the app set tags. Ordinary write authorization suffices, with no admission webhook.
- Collections keep covering Environments that no longer exist.
- History keeps its records in its own database and reconciles them with live Environments. No separate
  Kubernetes record object.

## Grants

Match direct targets, history tags and namespace-wide `allEnvironments` on History's record.
Evaluate at read time. Retagging changes access without rewriting Session rows. Decide the rule
shape with [scoped reads](scoped_session_reads.md#scope-identity-and-enforcement).

## History's record of an Environment

Store one row in History per Environment UID with namespace, name and last observed tags.
Use the [recorded association](../history_service/README.md#session-writer-and-execution-environment).
Check how a Session moving between Environments would select the applicable record.

Grant History read access to the relevant EnvironmentService records before starting the watch.
Update [service boundaries](../docs/service_boundaries.md) and History's contract with it.
Test edits, restart and catch-up, deletion and same-name replacement. A watch can miss a final
edit during downtime if deletion follows before recovery.

## Deleting an Environment

Keep the last observed record after deletion. History retains evidence and cannot restore a
workspace. Stop an Environment meant to run again. Review [deletion and cleanup](../frontend/SPEC.md#environment-deletion-and-identity-cleanup)
separately from archive access.

## Deferred

- Support app edits of retained tags through History after the Environment is gone.
- Decide separately how to purge history or discard a workspace without deleting the Environment.
