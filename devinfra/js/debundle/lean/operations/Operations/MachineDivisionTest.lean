module

import Operations.MachineExchange

open CoreJS EsmSplit.Approaches.Operations

public def main : IO Unit := do
  let w := HostPremises.ecmascript.specialize World.probe
  have admitted : HostPromise.Worlds [.ecmascript] w := by
    intro p hp
    obtain rfl := List.mem_singleton.mp hp
    exact HostPremises.ecmascript.satisfied_specialize World.probe
  let contract := MachineProjection.Contract.admitted admitted
  let pi := StableIntrinsic.standardMathPI.readExpr
  let half := Expr.binary .div pi (.num 2)
  let p := Program.single [.decl .const "marker" (.bool true), .decl .var "saved" half]
  let .ok linked ready := link p (initialState w p.regions []) | throw (IO.userError "link")
  let [marker, save] := unitsOf linked | throw (IO.userError "schedule")
  let project := MachineProjection.project contract ready save.env
  let some result := project half | throw (IO.userError "missing numeric division")
  let .num value := result.value | throw (IO.userError "expected a Number")
  unless result.cost == 11 && value == 1.5707963267948966 do throw (IO.userError "wrong cost or value")
  if (project (.binary .div pi (.var "denominator"))).isSome ||
      (project (.binary .div StableIntrinsic.mathMin.readExpr (.num 2))).isSome then
    throw (IO.userError "accepted a dynamic denominator or coerced method")
  let filtered := HostPromise.withoutReads [.binding "Math"] [.ecmascript]
  let missing := MachineProjection.Contract.admitted (filtered.2 w admitted)
  for us in [[marker, save], [save, marker]] do
    let check := fun n c => MachineExchange.checkSchedule? us us.reverse n ready (some [0]) c
    unless (check 6 contract).isSome && (check 5 contract).isNone && (check 6 missing).isNone do
      throw (IO.userError "exchange ignored the effective Math binding")
    for fuel in [0, 1, 13] do
      let .fuel := Machine.runUnits fuel us ready | throw (IO.userError "early completion")
    let .ok () done := Machine.runUnits 14 us ready | throw (IO.userError "exhausted at boundary")
    let .ok (.num saved) _ := readVar save.env "saved" done | throw (IO.userError "missing result")
    unless saved == value do throw (IO.userError "projection disagrees with machine")
