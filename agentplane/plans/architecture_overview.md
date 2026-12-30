# Architecture overview: what outlives an Environment

**Open: how long retained history, access to it and Environment records live after the
Environment is gone.** Agentplane's own records already live in service databases
([catalog](../../cluster/cdk8s/agentplane/service_database.py),
[Identities](../docs/adr_identities.md#the-record-and-its-declaration),
[Environments](../controlplane/environments/README.md#environment-records)).
[Kubernetes decoupling](kubernetes_decoupling.md) covers what still needs an API server.
[Boundary review](service_and_storage_boundaries.md#how-to-choose-a-boundary) covers
service and database placement.

## Lifetime directions

Whatever names a deleted Environment dangles unless some store keeps a record of it.
Moving records into databases did not settle this.

- **History ends with its Environment.** Finish an Environment by retiring it: stop it,
  disable wake and drop its workspace. Deleting it also deletes its history. Every retired
  Environment keeps its harness storage. The operator called this "one other consistent
  option" (2026-10-19), not a choice.
- **History outlives its Environment.** This is [today's behavior](../controlplane/environments/SPEC.md#deletion).
  Collection membership and read grants for a deleted Environment then need a retained
  record keyed by its UID ([history tags](environment_tags.md)). Neither exists.

The [deletion rule per kind of link](service_and_storage_boundaries.md#how-should-deleting-a-record-treat-the-records-linked-to-it)
and [Session purge](service_and_storage_boundaries.md#delete-one-session-by-id) apply under both.

**Hold until one is chosen:** deleting history with its Environment, archive grants apart
from live grants, a retired state that watchers treat specially, and re-keying History by
Environment UID.

Operator positions that still bind the choice:

- The workspace "should be disposable without history disappearing". Harness state and
  metadata need no independent disposal, "I think" (2026-10-19).
- No history purge operation yet (2026-10-19).
- Archived records' history tags must stay editable from the app. That can wait
  (2026-10-19). Store them once per Environment, never per Session, and match at read time.
- Database-backed records without an API server are a tentative hunch, "not confident it is
  the good path", and not a stated target (2026-11-26). Moving the record kinds did not
  change that. The [principles](../docs/principles.md) do require a useful installation
  without Kubernetes.

The operator suggested making the choice "configurable within sane options" (2026-10-19).
A cascade could be a setting per Environment or installation. Membership and grants keyed
by Environment UID work under both settings. Each setting is another mode to test, so
limit configurability to this one.

## Keeping finished Environments as records

**Proposal.** Separate three operations. The [history tags design](environment_tags.md) covers
the retained record.

|                                                               | Retire                             | Archive                                                                                                                               | Delete |
| ------------------------------------------------------------- | ---------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------- | ------ |
| Environment record and workload children                      | Kept, stopped                      | Gone                                                                                                                                  | Gone   |
| State and workspace storage                                   | Kept; the workspace can be dropped | Gone, except [independent Volumes](../controlplane/environments/internal/service/SPEC.md#independent-volumes) with their own lifetime | Same   |
| History transcript                                            | Kept                               | Kept, read-only                                                                                                                       | Gone   |
| History's record of the Environment (name, UID, history tags) | Kept                               | Kept                                                                                                                                  | Purged |
| Can run again                                                 | Yes                                | No                                                                                                                                    | No     |

Deleting an Environment today is an archive without History's record of its tags. Open native
Sessions can also [continue on a retained HarnessStore](../controlplane/session_dispatcher/README.md#reattaching-a-native-session).
Commands, receipts and mailboxes follow the [Session lifetime decision](session_lifecycle.md).
An archive need not support restoring an Environment from history alone (operator, 2026-10-19).

The operator expects perhaps 100 Environments a day for a year. Weigh the storage each
retired one keeps and the inventory every watcher loads. Record size alone was never the
constraint (about 365 MB a year by the October estimate).

## Drop a workspace without deleting the Environment

**Deferred by the operator, 2026-10-19: "not needed for this plan".** An operator can already
delete the Environment, keep its independent HarnessStore and reattach its Sessions to a new
Environment with a fresh workspace. Dropping the workspace of an Environment that keeps its
UID is not built. A missing claim blocks the next start with
[`VolumeLayoutMismatch`](../controlplane/environments/internal/controller/attached_volumes.go).
Sketch: a request on a suspended Environment deletes the claim and clears
`status.volumes.workspace`, so the next start creates a fresh one.

The operator expects that dropping it "should still in principle let a harness start and
continue". A Session's working directory can be under the workspace, and its one-time setup
script does not rerun under the same Session ID. Decide what recreates the directory.
