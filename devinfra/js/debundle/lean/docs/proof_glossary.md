# Proof glossary

## From source IDs to a schedule

- **Indexed** means looking up a statement by its original ID. If unit 1 is export metadata, the second executable row may have ID 2. [`indexedNumbered`](../EsmSplit/CoreJS/Split.lean) looks up 2 even though that row occupies position 1.
- **Projected** order keeps only executable IDs from the plan’s evaluation order. **Sparse** IDs can have gaps: [`SparseProjectedOrder.executableIds`](../EsmSplit/CoreJS/SparseProjectedOrder.lean) takes `[0, 1, 2]` to `[0, 2]` in this example. The caller must justify treating omitted IDs as metadata.
- **Terminal** metadata comes last. [`TerminalOnly`](../EsmSplit/CoreJS/ProjectedOrder.lean) requires dense executable IDs and the next ID for metadata, so it excludes the gap above. **Kept** in `ProjectedOrder.Kept` means the executable IDs still run in source order.
- **Linked** means the linker has built the module scopes. A [`LinkedUnit`](../EsmSplit/CoreJS/Eval.lean) pairs a statement and its ID with its module’s environment. `unitsOf` lists these in execution order. The comments above `Program.evalOrder` explain why synchronous import cycles allow this order to be computed in advance.
- A **stand-in** represents an unchanged module as one opaque unit. [`StandIn.ofSummary`](../EsmSplit/CoreJS/StandIn.lean) retains the imports, exports and bindings. The world supplies the behavior of the body and its opaque functions.
- The **probe** is the concrete [`World.probe`](../EsmSplit/CoreJS/World.lean) used to check a link. Linking takes no host steps, so [`CheckedLink.forWorld`](../EsmSplit/CoreJS/LinkWorld.lean) can reuse that link in another world. This argument does not transfer a run of the module bodies.

## Moving a unit

- The **pivot** is the unit moving earlier. In [`runUnits_pivot_normal`](../EsmSplit/CoreJS/LinkedPivot.lean), `pre ++ crossed ++ [pivot] ++ suffix` becomes `pre ++ [pivot] ++ crossed ++ suffix`.
- **Ready** in [`CheckedLink.ready`](../EsmSplit/CoreJS/LinkedBehavior.lean) names the state after linking, before evaluation. [`PivotReady`](../EsmSplit/CoreJS/ThrowPivot.lean) describes the state between units. The running region is back at zero. The pivot’s heap and cell rows still match the linked state. The bindings it reads are initialized, and those used as computed keys must also be keyable.
- A **proof frame** describes what a computation leaves alone. Under [`Frames`](../EsmSplit/CoreJS/OpaqueFrame.lean), a computation running outside a region preserves specified cells. Replacing that region before or after the computation gives the same result. [`ReachFrame`](../EsmSplit/CoreJS/Request/Frame.lean) uses reachability assumptions. In [`KeptPivot`](../EsmSplit/CoreJS/KeptPivot.lean), the prefix and crossed units stay within a closed set that excludes the pivot’s region. Other rows may still point into it.
- A **continuation frame** stores work to resume. For example, [`ECMAScriptStartup.resume`](../EsmSplit/CoreJS/Runtime/ECMAScript/Startup.lean) takes a `Frame` and a reply to continue a pending request.
- An **exact** move check proves equal CoreJS runs for every world, display and fuel bound, including the result state when present. [`checkExactMove`](../operations/Operations/Schedule.lean) also checks exports. The pivot rule can prove a [weaker guarantee](../EsmSplit/CoreJS/ThrowEquivalent.lean).
- A **projected** read in [`PrefixProjection`](../EsmSplit/CoreJS/PrefixProjection.lean) uses facts from the preceding linked units to replace a read in the proof only. The emitted code still performs the read.
