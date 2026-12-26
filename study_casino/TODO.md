# Study Casino follow-ups

- [Milestones and break settlement](plans/credit_system_v2.md) before
  [optional engagement ideas](plans/engagement_ideas.md).
- [Rehearse database recovery](../cluster/k8s/TODO.md#study-casino-database-backups).

## Deferred decisions

- Reconsider tenancy only if usage stays single-user. Account for
  username-scoped state, admin access and existing data before removing `user_id`.
- Decide whether two [CNPG instances and one app replica](../cluster/cdk8s/study_casino/app.py)
  meet availability needs. Before adding an app replica, handle cross-replica
  [WebSocket fan-out](web_support.py) and verify signed sessions across replicas.
- Consider `timestamptz` only if indexed `*_at_ms` queries prove inadequate.
  Preserve Unix milliseconds on the wire via an adapter or plan a schema change.
