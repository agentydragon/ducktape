module

import Operations.Graph
import Operations.JointPlacement
import Operations.PropertyReadAudit
import Operations.StartupTransfer
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def movePair (readFirst numeric lexical : Bool) (read : String) (prefixed := false) : IO GraphState := do
  let markerDecl := if numeric then "const marker = 1; " else "const marker = true; "
  let captureDecl := (if lexical then "const" else "var") ++ " saved = " ++ read ++ "; "
  let decls := if readFirst then captureDecl ++ markerDecl else markerDecl ++ captureDecl
  let source := if prefixed then "const seed = 42; " ++ decls ++ "export {seed,marker,saved};"
    else decls ++ "export {marker,saved};"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry.name input)
  let units := if prefixed then [0, 2] else [1]
  let request : MoveOperation :=
    { source := entry.name, target := "saved.mjs", units, importOrder := .exact [] }
  IO.ofExcept ((graph.apply (.move request) []).mapError (·.reason))

private def installed (moved : GraphState) :
    IO (CheckedSchedule moved.promises moved.installed moved.layout.installed) := do
  let original ← IO.ofExcept moved.originalLink
  let saved ← IO.ofExcept moved.layout.link
  return ⟨⟨original.link, saved⟩, moved.layout.proof⟩

/-- Exercise the installed rows and export boundary with the precise host
reads kept after a write. A surviving observation group is not sufficient. -/
private def check (readFirst numeric lexical : Bool) (read : String) (casesToCheck : List (List HostRef × Bool)) : IO Unit := do
  let moved ← movePair readFirst numeric lexical read
  let layout ← installed moved
  let rows := OrderedMachine.scheduleRows layout.pair
  let work := MachineFamily.prepare layout.pair rows
  let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary layout.pair rows).mapError (·.reason))
  let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exported empty))
  let us := rows.before.units
  let vs := rows.after.units
  let plan := ExactProjectedSwap.scriptFor us vs
  unless plan == some [0] do throw (IO.userError "missing installed property exchange")
  let markerFirst := if readFirst then work.left.reverse else work.left
  let [marker, (id, .decl kind x e, env)] := markerFirst | throw (IO.userError "expected a declaration read")
  let some first := MachineIntrinsicBudget.capture? moved.promises layout.pair.before.ready id env x e kind
    | throw (IO.userError "missing initial descriptor")
  let .ok () reached := Machine.runUnits 10 [marker] layout.pair.before.ready
    | throw (IO.userError "marker failed")
  unless (first.after? reached).isSome do throw (IO.userError "lost descriptor after marker")
  let cells := reached.cells.modify first.dest.region (·.modify first.dest.index fun b => {b with mutable := false})
  unless (first.after? {reached with cells}).isSome == lexical do
    throw (IO.userError "confused lexical initialization with writable assignment")
  let conditional := numeric && !lexical
  for (writes, expected) in casesToCheck do
    let ⟨ps, _⟩ := HostPromise.withoutReads writes moved.promises
    let current := PropertyRead.check? ps work boundary
    let originalCheck := StableRead.check ps layout.pair.before.ready us vs plan
    let machine := MachineCapture.compare? ps layout.pair.before.ready work.left work.right
    let joint := JointDecision.capture? ps work boundary
    unless machine.isSome == (conditional && expected) && joint.isSome == (conditional && expected) &&
        current.isSome == (!conditional && expected) && originalCheck.isOk == expected do
      throw (IO.userError s!"wrong effective property read for {read} after {repr writes}")
    if let some (placement, ⟨facts⟩) := current then
      have _audit := placement.extendRuns facts.runs
      pure ()
    -- Refusing the exact exchange may still allow a weaker pivot proof.
    let published ← IO.ofExcept (checkLinkedMove ps layout.pair true)
    if expected then
      match published.proof with
      | .behavioral .allOutcomes _ (.conditional _ _ script) =>
        unless conditional && script == some [0] do throw (IO.userError "unexpected conditional route")
      | .behavioral .allOutcomes _ (.script ..) =>
        if conditional then throw (IO.userError "numeric capture fell back to script")
      | _ => throw (IO.userError "lost exact capture route")
    unless (published.proof.strength == .allOutcomes) == expected do
      throw (IO.userError s!"wrong installed proof strength for {read} after {repr writes}")

public def main : IO Unit := do
  let owner := StableIntrinsic.objectDefineProperty.binding.identity.handle
  let math := StableIntrinsic.standardMathPI.binding.identity.handle
  for readFirst in [false, true] do
    -- A bounded script cannot supply this certificate. Check the actual
    -- installed layout for a division crossing a Boolean declaration.
    for lexical in [false, true] do
      for prefixed in [false, true] do
        let moved ← movePair readFirst false lexical "Math.PI / 2" prefixed
        let layout ← installed moved
        unless layout.checkedFor?.isSome do throw (IO.userError "missing all-fuel division transfer")
    for numeric in [false, true] do
      for lexical in [false, true] do
        check readFirst numeric lexical "Object.defineProperty" [([], true), ([.property owner "freeze"], true),
          ([.property math "defineProperty"], true), ([.binding "Object"], false),
          ([.property owner "defineProperty"], false)]
        -- The property of an ECMAScript constant is not an observed host read.
        check readFirst numeric lexical "Math.PI" [([], true), ([.property math "PI"], true), ([.binding "Math"], false)]
