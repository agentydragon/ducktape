# Typed ActionPolicy lists

`ActionPolicy.actions` and `ActionPolicy.EntityControl.entities` currently store lists as
`map<string, google.protobuf.ListValue>`. Their readers must reject non-string values at runtime.
`PolicySet` records persist the containing protobuf as binary data in `policy_object.record`.
The Crossplane PolicySet CRD and cdk8s producers also expose the old JSON arrays.

This change is the reader stage of a multi-release migration. The protobuf keeps the legacy fields at their original
wire numbers (`actions = 2`, `EntityControl.entities = 1`) and adds typed alternatives at new numbers
(`actions_v2 = 14`, `EntityControl.entities_v2 = 2`). `ActionNames.names` and `EntityServices.services` are repeated
strings. The new fields use the distinct ProtoJSON names `actionsV2` and `entitiesV2`, so the legacy JSON names
remain readable without treating an old array as a typed message. Never change the type at either legacy wire number.

All current readers accept legacy-only or typed-only data. During a later dual-write stage, they accept both only when
the map keys and each ordered list match exactly; a mismatch fails validation. Readers never union the maps or lists.
This keeps mixed-version storage from adding an action or Home Assistant service to an approval. Existing writers
continue to write only the legacy fields, so old readers remain safe throughout this stage. No storage migration is
needed yet: old binary records still decode through the unchanged legacy fields.

The remaining rollout is:

1. After this reader release is deployed everywhere, update every writer to emit identical legacy and typed fields.
   Expand the PolicySet CRD and its generated Python types first; then update cdk8s policy builders, RPC and API
   producers, JSON fixtures, and test helpers. Keep the old JSON arrays and fields during this overlap so old readers
   still see the complete approval. Add round-trip coverage across the CRD/JSON and protobuf boundaries.
2. Once no old reader is live, switch the source manifests and writers to the typed representation. Inventory all
   persisted PolicySet records and CRD resources before removing the legacy form. Convert binary `policy_object.record`
   messages with a versioned migration that decodes the old fields, writes the typed fields, and verifies the exact
   values; use the background-migration sequence if the data volume requires it. Reconcile stored CRD resources and
   JSON fixtures to the typed shape as part of the same writer cutover.
3. After every reader and persisted object has moved, remove the legacy fields and reserve their field numbers and
   names. Keep wire numbers 2 and 1 reserved permanently; never reuse them for typed messages or unrelated data.

Do not start a typed-only writer before all readers have this compatibility code. Do not remove the legacy fields while
any persisted record, CRD object, JSON fixture, or live reader still uses them.
