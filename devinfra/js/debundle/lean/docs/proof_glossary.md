# Proof glossary

## From source IDs to a schedule

- **Indexed** means looking up a statement by its original ID. If unit 1 is export metadata, the second executable row may have ID 2. [`indexedNumbered`](../EsmSplit/CoreJS/Transformation/Split/SplitProgram.lean) looks up 2 even though that row occupies position 1.
- **Linked** means the linker has built the module scopes. A [`LinkedUnit`](../EsmSplit/CoreJS/Modules/ProgramLink.lean) pairs a statement and its ID with its module’s environment. `unitsOf` lists these in execution order. The comments above `Program.evalOrder` explain why synchronous import cycles allow this order to be computed in advance.
- A **stand-in** represents an unchanged module as one opaque unit. [`StandIn.ofSummary`](../EsmSplit/CoreJS/StandIn.lean) retains the imports, exports and bindings. The world supplies the behavior of the body and its opaque functions.
- The **probe** is the concrete [`World.probe`](../EsmSplit/CoreJS/World.lean) used to check a link. Linking takes no host steps, so [`CheckedLink.forWorld`](../EsmSplit/CoreJS/Modules/LinkWorld.lean) can reuse that link in another world. This argument does not transfer a run of the module bodies.

## Moving a unit

- The **pivot** is the unit moving earlier. In [`runUnits_pivot_normal`](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/LinkedPivot.lean), `pre ++ crossed ++ [pivot] ++ suffix` becomes `pre ++ [pivot] ++ crossed ++ suffix`.
- **Ready** in [`CheckedLink.ready`](../EsmSplit/CoreJS/Modules/CheckedLink.lean) names the state after linking, before evaluation. The retired recursive checker used `PivotReady` for the following conditions between units. The running region is back at zero. The pivot’s heap and cell rows still match the linked state. The bindings it reads are initialized, and those used as computed keys must also be keyable.
- A **proof frame** describes what a computation leaves alone. Under [`Frames`](../EsmSplit/CoreJS/Footprint/RegionFrame.lean), a computation running outside a region preserves specified cells. Replacing that region before or after the computation gives the same result. [`ReachFrame`](../EsmSplit/CoreJS/Request/Frame.lean) uses reachability assumptions. In [`KeptPivot`](https://github.com/agentydragon/ducktape/blob/14b4303c9b146773559222c1bb22f430fe2d8511/devinfra/js/debundle/lean/EsmSplit/CoreJS/KeptPivot.lean), the prefix and crossed units stay within a closed set that excludes the pivot’s region. Other rows may still point into it.
- A **continuation frame** stores work to resume. For example, [`ECMAScriptStartup.resume`](../EsmSplit/CoreJS/Runtime/ECMAScript/Startup.lean) takes a `Frame` and a reply to continue a pending request.
- An **exact** move check proves equal CoreJS runs for every world, display and fuel bound, including the result state when present. [`checkLinkedMove`](../operations/Operations/Schedule.lean) also checks exports. The pivot rule can prove a [weaker guarantee](../EsmSplit/CoreJS/Equivalence/SuspendingEquivalence.lean).
- A **projected** read in [`MachineProjection`](../operations/Operations/Machine/Projection.lean) uses facts from the preceding linked units to replace a read in the proof only. The emitted code still performs the read.
