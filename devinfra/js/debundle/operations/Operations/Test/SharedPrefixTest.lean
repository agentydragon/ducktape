module

import Operations.Machine.Prefix
import Operations.Machine.Compose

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
  let some ⟨same⟩ := Compose.compareScript? ready us vs (some [2])
    | throw (IO.userError "saved call failed to commute with the marker")
  for order in [us, vs] do
    let .fuel := Machine.runUnits 12 order ready | throw (IO.userError "call finished below its budget")
    let .ok () _ := Machine.runUnits 13 order ready | throw (IO.userError "call missed its budget")
  have _short := same World.probe [] 12
  let some point := MachinePrefix.prefixBudget? ready [save, overwrite]
    | throw (IO.userError "missing certified state at the saved call")
  let .ok (.obj _) _ := readVar call.env "saved" point.next | throw (IO.userError "lost the saved closure")
  let some saved := call.env.vars.lookup "saved" | throw (IO.userError "missing saved cell")
  let some update := MachineDeclaration.update? point.next call | throw (IO.userError "missing call update")
  unless update.callee == some saved && update.threshold == 13 do
    throw (IO.userError "resolved a different closure or changed its threshold")
  for fuel in [12, 13, 14, 15, 16] do
    let n := fuel - 8
    let readyAt := decide (fuel ≥ update.threshold)
    unless (MachineExchange.effect? n point.next call).isSome == readyAt do
      throw (IO.userError s!"wrong saved call effect at {fuel}")
    unless (MachineExchange.checkSchedule? [call,marker] [marker,call] n point.next).isSome == readyAt do
      throw (IO.userError s!"wrong saved call exchange at {fuel}")
  let some effect := MachineExchange.effect? (update.threshold - 8) point.next call | throw (IO.userError "missing call frame")
  unless effect.reads.contains saved && effect.value == .num 7 do
    throw (IO.userError "lost the saved closure dependency")
  let .ok (.num 0) _ := readVar call.env "make" point.next | throw (IO.userError "lost the replacement")
  if (Compose.compareScript? ready us vs (some [0])).isSome then
    throw (IO.userError "used the saved state at the wrong swap")
  let late := [overwrite, save, marker, call]
  for (left,right) in [(us,late),(late,us)] do
    if (Compose.compare? ready left right).isSome then
      throw (IO.userError "copied the link-time closure after replacement")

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
  let some ⟨all⟩ := Compose.compareScript? ready us vs (some [1])
    | throw (IO.userError "lost alias proof")
  for k in [:6] do
    have _same := all World.probe [] (k+2)
    for units in [us, vs] do
      match Machine.runUnits (k+2) units ready with
      | .fuel => if k ≥ 2 then throw <| IO.userError "exhausted a complete declaration"
      | .ok () _ => if k < 2 then throw <| IO.userError "completed a short declaration"
      | _ => throw <| IO.userError "unexpected prefix result"
  -- Mutability alone does not change this read.
  let mutableSeed : LinkedUnit := (seed.id, .decl .let_ "seed" (.num 7), seed.env)
  let some _ := Compose.compareScript? ready [mutableSeed, alias, marker] [mutableSeed, marker, alias] (some [1])
    | throw (IO.userError "independent exchange after a let refused")
  let check := Compose.compareScript? ready us
  if (check vs (some [])).isSome then
    throw <| IO.userError "accepted a script that never exchanged the declarations"
  if (check [alias, seed, marker] (some [0])).isSome then
    throw <| IO.userError "moved a read into the temporal dead zone"
