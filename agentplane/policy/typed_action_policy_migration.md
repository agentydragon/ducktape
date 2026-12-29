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
3. Retire the legacy maps when every reader and persisted object has moved. Permanently reserve the original
   **numbers** (`ActionPolicy` field 2 and `EntityControl` field 1). Keep typed data on fields 14 and 2 respectively.
   The final protobuf and JSON names for the typed maps are **`actions` and `entities`**. Both version suffixes are
   temporary.
4. Treat the rename as a separate JSON cutover. Verify no legacy arrays remain, including in fixtures, rollback
   sources and stored Kubernetes objects. Support both spellings of each typed map at JSON boundaries before
   switching producers. Reject disagreement, including any change to list order. Update the CRD, generated
   bindings, manifests, clients and fixtures together. Reconcile and verify the stored objects, then remove
   `actionsV2` and `entitiesV2` support after the last client and supported rollback image have moved. Reserve
   the retired suffixed protobuf names. Renaming a field on the same wire number preserves binary data but does
   not make older JSON readers accept the new spelling.

Do not start a typed-only writer before all readers have this compatibility code. Do not remove the legacy fields while
any persisted record, CRD object, JSON fixture, or live reader still uses them.
