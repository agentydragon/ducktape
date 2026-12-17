module

import Operations.Graph
import Operations.JointPlacement
import Operations.PropertyReadAudit
import Operations.StartupTransfer
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

/-- Exercise the installed rows and export boundary with the precise host
reads kept after a write. A surviving observation group is not sufficient. -/
public def main : IO Unit := do
  let source := "const marker = true; var saved = Object.defineProperty; export {marker,saved};"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry.name input)
  let request : MoveOperation :=
    { source := entry.name, target := "saved.mjs", units := [1], importOrder := .exact [] }
  let moved ← IO.ofExcept ((graph.apply (.move request) []).mapError (·.reason))
  let original ← IO.ofExcept moved.originalLink
  let saved ← IO.ofExcept moved.layout.link
  let layout : CheckedSchedule moved.promises moved.installed moved.layout.installed :=
    ⟨⟨original.link, saved⟩, moved.layout.proof⟩
  let rows := OrderedMachine.scheduleRows layout.pair
  let work := MachineFamily.prepare layout.pair rows
  let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary layout.pair rows).mapError (·.reason))
  let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exported empty))
  let us := rows.before.units
  let vs := rows.after.units
  let plan := ExactProjectedSwap.scriptFor us vs
  unless plan == some [0] do throw (IO.userError "missing installed property exchange")
  let owner := StableIntrinsic.objectDefineProperty.binding.identity.handle
  for (writes, expected) in [([], true), ([HostRef.property owner "freeze"], true),
      ([HostRef.binding "Object"], false), ([HostRef.property owner "defineProperty"], false)] do
    let ⟨ps, _⟩ := HostPromise.withoutReads writes moved.promises
    let current := PropertyRead.check? ps work boundary
    let originalCheck := StableRead.check ps original.link.ready us vs plan
    unless current.isSome == expected && originalCheck.isOk == expected do
      throw (IO.userError s!"wrong effective property read for {repr writes}")
    if let some (placement, ⟨facts⟩) := current then
      have _audit := placement.extendRuns facts.runs
      pure ()
    unless (checkLinkedMove ps layout.pair true).isOk == expected do
      throw (IO.userError s!"installed placement ignored {repr writes}")
