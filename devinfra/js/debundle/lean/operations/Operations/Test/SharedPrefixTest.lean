module

import Operations.Machine.Prefix
import Operations.SuspendedPrefix

public section

open CoreJS EsmSplit EsmSplit.Approaches.Operations

private def checkSavedCall : IO Unit := do
  let p := Program.single [
    .funDecl (.mk (.fixed "make") .normal false [] [.ret (.num 7)]),
    .decl .const "saved" (.var "make"),
    .decl .const "replacement" (.num 0),
    .decl .const "answer" (.call (.var "saved") []),
    .decl .const "marker" (.num 2)]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw <| IO.userError "call link"
  let [_, save, replacement, call, marker] := unitsOf linked
    | throw <| IO.userError "call schedule"
  -- Write the replacement to make's cell. Only an earlier copy keeps the closure.
  let overwrite : LinkedUnit := (replacement.id, .decl .const "make" (.num 0), replacement.env)
  let us := [save, overwrite, call, marker]
  let vs := [save, overwrite, marker, call]
  let .error "unsupported source prefix" := SuspendExchange.budgetPrefix ready 7 us vs
    | throw <| IO.userError "accepted the saved call below its exchange budget"
  let some (_, point) := MachinePrefix.captureBudget? 8 ready [save, overwrite] [call, marker]
    | throw (IO.userError "missing certified state at the saved call")
  let .ok (.obj _) _ := readVar call.env "saved" point.val | throw (IO.userError "lost the saved closure")
  let .ok (.num 0) _ := readVar call.env "make" point.val | throw (IO.userError "lost the replacement")
  discard <| IO.ofExcept (SuspendExchange.budgetPrefix ready 8 us vs)
  if (SuspendExchange.budgetPrefix ready 8 us vs (some [0])).isOk then
    throw (IO.userError "used the saved state at the wrong swap")
  let late := [overwrite, save, marker, call]
  let .error "unsupported target prefix" := SuspendExchange.budgetPrefix ready 8 us late
    | throw <| IO.userError "target copied the link-time closure after replacement"
  let .error "unsupported source prefix" := SuspendExchange.budgetPrefix ready 8 late us
    | throw <| IO.userError "source copied the link-time closure after replacement"

def main : IO Unit := do
  checkSavedCall
  let p := Program.single [.decl .const "seed" (.num 7), .decl .const "alias" (.var "seed"),
    .decl .const "marker" (.num 2)]
  let .ok linked ready := link p (initialState World.probe p.regions [])
    | throw <| IO.userError "prefix link"
  let [seed, alias, marker] := unitsOf linked | throw <| IO.userError "prefix schedule"
  let us := [seed, alias, marker]
  let vs := [seed, marker, alias]
  if (MachineExchange.checkStatic? us vs).isSome then
    throw <| IO.userError "expected a crossing that requires a live read"
  -- Each row has its own budget. The live read and the literal both
  -- return on the fourth tick, without summing the three row costs.
  let ⟨all⟩ ← IO.ofExcept (SuspendExchange.budgetPrefix ready 0 us vs (some [1]))
  for k in [:6] do
    have _same := all World.probe [] k (.inr rfl)
    for units in [us, vs] do
      match Machine.runUnits (k+2) units ready with
      | .fuel => if k ≥ 2 then throw <| IO.userError "exhausted a complete declaration"
      | .ok () _ => if k < 2 then throw <| IO.userError "completed a short declaration"
      | _ => throw <| IO.userError "unexpected prefix result"
  -- A let initializer has a machine budget, but this prefix rule requires const.
  let mutableSeed : LinkedUnit := (seed.id, .decl .let_ "seed" (.num 7), seed.env)
  let mixed := [mutableSeed, alias, marker]
  let some _ := MachinePrefix.prefixBudget? ready mixed
    | throw <| IO.userError "missing ordinary machine budget for let"
  let .error "unsupported source prefix" :=
      SuspendExchange.budgetPrefix ready 8 mixed [mutableSeed, marker, alias]
    | throw <| IO.userError "accepted a let in the const-only prefix"
  let check target (plan : Option (List Nat)) := SuspendExchange.checkPrefix ready 8 us target plan
  let .ok _ := check vs (some [1]) | throw <| IO.userError "alias after initialization"
  if (check vs (some [])).isOk then
    throw <| IO.userError "accepted a script that never exchanged the declarations"
  if (check [alias, seed, marker] (some [0])).isOk then
    throw <| IO.userError "moved a read into the temporal dead zone"
