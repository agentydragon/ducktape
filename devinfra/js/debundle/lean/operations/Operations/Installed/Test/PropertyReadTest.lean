module

import Operations.Machine.Capture
import Operations.Graph.Realization
import Operations.PropertyRead
import Operations.Startup.Transfer
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations EsmSplit.ModuleFiles

private def movePair (readFirst lexical : Bool) (read markerDecl : String)
    (prefixed := false) (seed := "const seed = 42; ") : IO GraphState := do
  let captureDecl := (if lexical then "const" else "var") ++ " saved = " ++ read ++ "; "
  let decls := if readFirst then captureDecl ++ markerDecl else markerDecl ++ captureDecl
  let source := if prefixed then seed ++ decls ++ "export {seed,marker,saved};"
    else decls ++ "export {marker,saved};"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry.name input)
  let units := if prefixed then [0, 2] else [1]
  let request : MoveOperation :=
    { source := entry.name, target := "saved.mjs", units, importOrder := .declared [] }
  IO.ofExcept ((graph.apply (.batch [request] [(entry.name, ["saved.mjs"])]) []).mapError (·.reason))

private def installed (moved : GraphState) :
    IO (CheckedSchedule moved.promises moved.installed moved.layout.installed) := do
  let original ← IO.ofExcept moved.originalLink
  let saved ← IO.ofExcept moved.layout.link
  return ⟨⟨original.link, saved⟩, moved.layout.proof⟩

/-- Exercise the installed rows and export boundary with the precise host
reads kept after a write. A surviving observation group is not sufficient. -/
private def check (readFirst numeric lexical : Bool) (read : String) (casesToCheck : List (List HostRef × Bool)) : IO Unit := do
  let moved ← movePair readFirst lexical read (if numeric then "const marker = 1; " else "const marker = true; ")
  let layout ← installed moved
  let rows := OrderedMachine.scheduleRows layout.pair
  let work := MachineFamily.prepare layout.pair rows
  let ⟨empty, _, exported⟩ ← IO.ofExcept ((checkLinkBoundary layout.pair rows).mapError (·.reason))
  let boundary := Thunk.mk fun _ => some (PLift.up (MachineFamily.Boundary.mk exported empty))
  let us := rows.before.units
  let vs := rows.after.units
  let plan := ExchangeScript.scriptFor us vs
  unless plan == some [0] do throw (IO.userError "missing installed property exchange")
  let markerFirst := if readFirst then work.left.reverse else work.left
  let [marker, (_, .decl kind x e, env)] := markerFirst | throw (IO.userError "expected a declaration read")
  let capture := fun s => MachineIntrinsicBudget.capture? moved.promises s env x e kind
  let some first := capture layout.pair.before.ready
    | throw (IO.userError "missing initial descriptor")
  let .ok () reached := Machine.runUnits 10 [marker] layout.pair.before.ready
    | throw (IO.userError "marker failed")
  unless (capture reached).isSome do throw (IO.userError "lost descriptor after marker")
  let cells := reached.cells.modify first.dest.region (·.modify first.dest.index fun b => {b with mutable := false})
  let frozen := {reached with cells}
  unless (capture frozen).isSome == lexical &&
      (MachineCapture.compare? moved.promises frozen work.left work.right).isSome == lexical do
    throw (IO.userError "confused lexical initialization with writable assignment")
  for (writes, expected) in casesToCheck do
    let ⟨ps, _⟩ := HostPromise.withoutReads writes moved.promises
    let current := PropertyRead.check? ps work boundary
    let script := plan.bind (MachineCapture.script? ps layout.pair.before.ready us vs)
    let machine := MachineCapture.compare? ps layout.pair.before.ready work.left work.right
    let joint := JointDecision.capture? ps work (Thunk.mk fun _ => plan.map ExchangeScript.Plan.ofList) boundary
    unless machine.isSome == expected && joint.isSome == expected &&
        current.isSome == expected && script.isSome == expected do
      throw (IO.userError s!"wrong effective property read for {read} after {repr writes}")
    if let some (placement, _) := current then
      have _drained := fun w hw d n => MachineCheckpoint.transfer (placement.checked.before w hw d n)
      pure ()
    -- Refusing the exact exchange may still allow a weaker pivot proof.
    let published ← IO.ofExcept (checkLinkedMove ps layout.pair true)
    let effective : CheckedSchedule ps _ _ := ⟨layout.pair, published.proof⟩
    unless effective.checkedFor?.isSome == expected do
      throw (IO.userError s!"wrong startup authority for {read} after {repr writes}")
    unless (published.proof.strength == .allOutcomes) == expected do
      throw (IO.userError s!"wrong installed proof strength for {read} after {repr writes}")

/-- Reinstall the bytes for a three-row rotation before looking up the export. -/
private def stageRotation (readFirst : Bool) (root : System.FilePath) : IO Unit := do
  let read := "var saved=Object.defineProperty; "
  let peers := "const seed=7; const marker=true; "
  let text := (if readFirst then read ++ peers else peers ++ read) ++ "export {seed,marker,saved};"
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  match initialized : GraphState.init [.ecmascript] entry.name input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    let (target, units) := if readFirst then ("peers.mjs", [1, 2]) else ("saved.mjs", [2])
    let ops := [Operation.batch [⟨entry.name, target, units, .declared []⟩] [(entry.name, [target])]]
    match accepted : applyAll (·.apply · []) graph ops with
    | .error why => throw (IO.userError (toString why))
    | .ok next =>
      let layout ← installed next
      unless layout.checkedFor?.isSome && layout.proof.strength == .allOutcomes do
        throw (IO.userError "missing property rotation family")
      let parts ← next.checked.parts.mapM fun part => do
        let programs ← IO.ofExcept (EsmSplit.ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
          next.nodes part.file.source (some part.file.name) part.renames.display)
        pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
                renames := part.renames } : OutputPart)
      let verdict ← certifyOutput (α := Unit) parts (root / "out") (root / "work") fun tree => do
        let ⟨physical⟩ ← IO.ofExcept (GraphRealization.check input graph next tree)
        let ⟨output, _, _⟩ ← IO.ofExcept (physical.strict initialized accepted).output
        let w := HostPremises.ecmascript.specialize World.probe
        let linked := (← IO.ofExcept (checkLink output)).forWorld w []
        let api ← IO.ofExcept (EntryExports.resolve entry.name linked.linked)
        let some addr := api.lookup "saved" | throw (IO.userError "no reread saved export")
        let .ok () t := Machine.runProgram w [] referenceFuel output | throw (IO.userError "startup failed")
        unless (t.cellAt addr).bind Binding.value == some (.host Object.definePropertyHandle) do
          throw (IO.userError "wrong reread captured method")
        return .ok ()
      let _ ← IO.ofExcept verdict
      pure ()

public def main : IO Unit := do
  for readFirst in [false, true] do IO.FS.withTempDir (stageRotation readFirst)
  -- A D3-style derived constant reads the reached cell, not the initial
  -- hoisted undefined. Crossing the producer instead must fail.
  for (seed, read) in [("var seed = Math.PI; ", "2 * seed"),
      ("const seed = 6; ", "(seed + Math.PI) * 5")] do
    let layout ← installed (← movePair false false read "var marker = 9; " true seed)
    unless layout.checkedFor?.isSome && layout.proof.strength == .allOutcomes do
      throw (IO.userError s!"missing reached-cell transfer for {read}")
    let work := MachineFamily.prepare layout.pair (OrderedMachine.scheduleRows layout.pair)
    let [_, peer, (i, stmt, env)] := work.left
      | throw (IO.userError "expected prefixed declarations")
    let (_, .decl _ marker _, scope) := peer | throw (IO.userError "missing peer")
    let some dest := scope.vars.lookup marker | throw (IO.userError "missing marker")
    let redirected : LinkedUnit := (i, stmt, {env with vars := ("seed", dest) :: env.vars})
    if (MachineCapture.first? [.ecmascript] layout.pair.before.ready true peer redirected).isSome then
      throw (IO.userError "accepted crossed binding via alias")
  let owner := StableIntrinsic.objectDefineProperty.binding.identity.handle
  let math := StableIntrinsic.standardMathPI.binding.identity.handle
  for readFirst in [false, true] do
    -- Both cells are live var bindings. Either initializer can be the
    -- longer one, and freezing either cell must block the exchange.
    for peer in ["var marker = 9; ", "var marker = Math.PI * 2; "] do
      let layout ← installed (← movePair readFirst false "Math.PI - 1" peer)
      unless layout.checkedFor?.isSome && layout.proof.strength == .allOutcomes do
        throw (IO.userError "missing independent var transfer")
      let work := MachineFamily.prepare layout.pair (OrderedMachine.scheduleRows layout.pair)
      let checkPair := fun s => MachineCapture.compare? [.ecmascript] s work.left work.right
      let ready := layout.pair.before.ready
      unless (checkPair ready).isSome do throw (IO.userError "missing var exchange")
      for u in work.left do
        let (_, .decl _ x _, env) := u | throw (IO.userError "expected declaration")
        let some dest := env.vars.lookup x | throw (IO.userError "missing var")
        let cells := ready.cells.modify dest.region (·.modify dest.index fun b => {b with mutable := false})
        if (checkPair {ready with cells}).isSome then throw (IO.userError "accepted frozen var")
    -- A bounded script cannot supply this certificate. Check the actual
    -- installed layout for a division crossing a Boolean declaration.
    for lexical in [false, true] do
      for prefixed in [false, true] do
        let moved ← movePair readFirst lexical "Math.PI / 2" "const marker = true; " prefixed
        let layout ← installed moved
        unless layout.checkedFor?.isSome do throw (IO.userError "missing all-fuel division transfer")
    for numeric in [false, true] do
      for lexical in [false, true] do
        check readFirst numeric lexical "Object.defineProperty" [([], true), ([.property owner "freeze"], true),
          ([.property math "defineProperty"], true), ([.binding "Object"], false),
          ([.property owner "defineProperty"], false)]
        -- The property of an ECMAScript constant is not an observed host read.
        check readFirst numeric lexical "Math.PI" [([], true), ([.property math "PI"], true), ([.binding "Math"], false)]
