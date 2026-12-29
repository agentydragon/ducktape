# Typed ActionPolicy lists

The final names are **`actions` and `entities`**. Both `V2` suffixes are temporary. The nested messages
replace lists of arbitrary JSON values with repeated strings.

| Map                          | Legacy JSON and wire number | Temporary JSON and wire number | Final JSON and wire number |
| ---------------------------- | --------------------------- | ------------------------------ | -------------------------- |
| `ActionPolicy`               | `actions` · 2               | `actionsV2` · 14               | `actions` · 14             |
| `ActionPolicy.EntityControl` | `entities` · 1              | `entitiesV2` · 2               | `entities` · 2             |

## During the overlap

The [readers](grants/action.go) accept legacy arrays or typed messages (`ActionNames.names` and
`EntityServices.services`). When both maps are present, the keys and every ordered list must match exactly.
Reject non-string entries and disagreements. Combining grants could authorize an extra action or Home Assistant
service.

The PolicySet CRD accepts both formats. The [cdk8s builders](../../cluster/cdk8s/providers/agentplane/policy_set.py)
emit both forms of each explicit action list. A caller-identity grant has no list. The
[Policy RPC writer](internal/rpc/policy_crud.go) adds missing typed maps to the validated copy it persists,
after deriving the create receipt from the original request. Keep that order so retries retain their meaning.
A typed-only request stays typed-only. Deploy this writer before changing the manifests. Otherwise
the provider will keep seeing drift as the old writer adds the arrays back.

## Before writing only the typed maps

1. Check the deployed reader and writer revisions, including restartable environments and supported rollback
   images. A source change alone says nothing about which binaries can still read or write stored grants.
2. Compare the maps in live PolicySet resources and the binary PolicySet messages in `policy_object.record`.
   Check both action lists and Home Assistant service lists. Count grants with neither field separately.
   Recheck after the last old writer stops.
3. If every explicit list already has a matching typed copy, skip the backfill. If any legacy-only records
   remain, convert them in a versioned migration using the record decoder. Verify the encoded result by reading
   it back and comparing every key and ordered list. Stop on disagreement. Use the background migration
   sequence if the data volume requires it.
4. Once every reader understands the typed fields, switch the writers, manifests and fixtures. Reconcile
   stored Kubernetes objects. Remove legacy data from binary records before retiring the legacy readers.

## Reclaim the original names

Reserve the original **numbers** permanently in their respective messages. Keep the typed protobuf maps on
fields 14 and 2. Renaming those fields preserves the binary data, but JSON clients need their own transition.

Verify that no JSON source, stored resource or supported rollback still uses the original names for arrays.
Only then can the same names denote typed messages. Support both typed spellings at the JSON boundaries
during the switch and reject disagreement. Update the CRD, generated bindings, manifests, clients and
fixtures. Reconcile and verify stored objects before removing `actionsV2` and `entitiesV2` support. Reserve
the retired protobuf names `actions_v2` and `entities_v2`.
