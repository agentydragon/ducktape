# ActionPolicy JSON rollout

The typed maps keep their wire numbers. `actions` is field 14 of ActionPolicy and `entities` is field 2 of
EntityControl. The old array fields are reserved. A retired field in a binary grant fails validation, even
when a typed map is also present.

Before deploying this reader, check that every explicit list in PolicySet resources and in
`policy_object.record` is typed only. Compare ordered names and services against the previous grants and
count caller-identity grants separately. All writers and rollback images must preserve typed-only requests.

During the JSON switch the CRD and protobuf decoder accept one spelling per map. The protobuf JSON encoder
still emits `actionsV2` and `entitiesV2`. Deploy this reader and the new provider and CRD before changing the
[cdk8s builder](../../cluster/cdk8s/providers/agentplane/policy_set.py) to emit `actions` and `entities`.

After that switch, check all PolicySets are Ready and Synced, have unchanged grants and contain no temporary
keys. Retire the temporary JSON names only when clients and rollback images can read the final names.
To roll back past the dual-name reader, restore the temporary spelling in manifests and verify reconciliation
first. Never restore the array format while a typed-only reader is running.
