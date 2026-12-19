module

import Operations.AdmittedCaptureCut

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open MachineIntrinsicBudget AdmittedCaptureCut ScheduleFrontier

private def capture := StableIntrinsic.objectDefineProperty.readExpr
private def key := Expr.num 11

-- A legal world without the promise: the Object binding answers undefined.
private def replaced : World := { World.probe with
  hostRef := fun ref st => if ref = .binding "Object" then some (.undef, st) else none }

public def main : IO Unit := do
  let p := Program.single [.decl .const "table" capture, .decl .const "key" key]
  let l ← IO.ofExcept (checkLink p)
  let [u,v] := unitsOf l.linked | throw (IO.userError "expected two source occurrences")
  let some a := capture? [.ecmascript] l.ready u.env "table" capture .const |
    throw (IO.userError "missing capture")
  let some b := capture? [.ecmascript] l.ready v.env "key" key .const |
    throw (IO.userError "missing key")
  if (capture? [] l.ready u.env "table" capture .const).isSome then throw (IO.userError "unpremised read")
  let idx := ScheduleIndex.ofKeys [u.id,v.id] [v.id,u.id]
  let f := fun i : Nat => if i = 0 then footprint a else footprint b
  let .isTrue ok := decEq (idx.validate f) true | throw (IO.userError "disjoint crossing refused")
  let .isTrue sub := (inferInstance : Decidable ([0,1].Sublist idx.source)) | throw (IO.userError "bad source")
  let .isTrue inv := (inferInstance : Decidable (idx.rank 1 < idx.rank 0)) | throw (IO.userError "not inverted")
  have sep := ReachedCallEffects.crossing ok sub inv
  have _both := pair a b u.id v.id (by simpa [f] using sep)
  let alias := fun _ : Nat => footprint a
  if idx.validate alias then throw (IO.userError "same destination crossed")
  let w := HostPremises.ecmascript.specialize World.probe
  for run in [runUnits (W := w), Machine.runUnits (W := w)] do
    for order in [[u,v],[v,u]] do
      let .fuel := run 1 order (linkState w [] l.ready) | throw (IO.userError "lost low-fuel bound")
      let .ok () t := run 128 order (linkState w [] l.ready) | throw (IO.userError "expected normal result")
      unless (t.cellAt a.dest).bind Binding.value == some (.host Object.definePropertyHandle) &&
          (t.cellAt b.dest).bind Binding.value == some (.num 11) do throw (IO.userError "wrong live cells")
  for run in [runUnits (W := replaced), Machine.runUnits (W := replaced)] do
    let s := linkState replaced [] l.ready
    let .throw (.error .type _) left := run 128 [u,v] s | throw (IO.userError "expected original throw")
    let .throw (.error .type _) right := run 128 [v,u] s | throw (IO.userError "expected reordered throw")
    unless ((left.cellAt b.dest).bind Binding.value).isNone &&
        (right.cellAt b.dest).bind Binding.value == some (.num 11) do throw (IO.userError "missing store difference")
  IO.println "Both engines: admitted capture commutes; replaced Object throws with key uninitialized / 11."
