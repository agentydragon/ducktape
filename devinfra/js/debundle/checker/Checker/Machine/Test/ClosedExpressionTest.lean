module

import Checker.Machine.ClosedExpression
import Checker.Machine.Exchange

open CoreJS Debundle.Checker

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
  -- The rule that crosses host work uses the same derivation. It needs a
  -- promise for each read and an operator that settles on its operands.
  let .ok _ probe := link p (initialState World.probe p.regions []) | throw (IO.userError "probe link")
  let closed := fun ps e => MachineClosedExpression.check? ps probe save.env e
  let promises := [HostPromise.ecmascript]
  for (expr, ticks) in [
      (half, 11), (Expr.binary .mul (.num 2) pi, 11), (.binary .exp pi (.num 0), 11),
      (.binary .add (.str "angle ") pi, 11),
      (.binary .div (.binary .add pi (.num 1)) (.binary .mul (.num 2) pi), 25)] do
    let some initial := closed promises expr | throw (IO.userError "missing closed expression")
    unless initial.cost == ticks do throw (IO.userError "operands do not account for the whole cost")
    let rebound := (HostPromise.withoutReads [.binding "Math"] promises).1
    if [[], [.intrinsic .mathMin], rebound].any fun ps => (closed ps expr).isSome then
      throw (IO.userError "accepted a read without its promise")
  let method := StableIntrinsic.mathMin.readExpr
  for expr in [
      Expr.binary .mul pi (.var "denominator"), .binary .mul (.var "marker") pi,
      .binary .mul (.num 2) method, .binary .add method (.str ""), .binary .strictEq method method,
      .binary .lt pi (.num 4), .binary .exp pi (.num 2), .binary .mul pi (.prim (.bigint 1) []),
      .binary .add (.obj []) pi] do
    if (closed promises expr).isSome then
      throw (IO.userError "accepted a cell read, coercion, stopped operation or comparison")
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
  -- The numerator and denominator can independently use the admitted
  -- read. Repeating it consumes its full cost twice.
  let .num number := StableIntrinsic.standardMathPI.property.value.val | throw (IO.userError "PI")
  for (expr, expected, cutoff) in [
      (Expr.binary .div (.num 1) pi, 1 / number, 14),
      (Expr.binary .div (.binary .add pi (.num 1)) pi, (number + 1) / number, 24)] do
    let row : LinkedUnit := (save.id, .decl .var "saved" expr, save.env)
    let some x := MachineExchange.framed? contract ready row | throw (IO.userError "missing arithmetic frame")
    let some y := MachineExchange.framed? contract ready marker | throw (IO.userError "missing literal frame")
    if (MachineExchange.framed? missing ready row).isSome then throw (IO.userError "filtered Math")
    unless x.threshold == cutoff do throw (IO.userError "incorrect frame threshold")
    if safe : x.Independent y then
      have _allFuel := x.commute y safe
      for order in [[row, marker], [marker, row]] do
        let .fuel := Machine.runUnits (cutoff - 1) order ready | throw (IO.userError "early result")
        let .ok () final := Machine.runUnits cutoff order ready | throw (IO.userError "late result")
        let .ok (.num saved) _ := readVar save.env "saved" final | throw (IO.userError "missing saved")
        unless saved == expected do throw (IO.userError "wrong arithmetic result")
    else throw (IO.userError "independent frames conflict")
