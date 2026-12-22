module

import EsmSplit.CoreJS.Modules.LinkWorld
import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.CoreJS.Transformation.Pivot.LinkedPivotStructure

open CoreJS CoreJS.LinkedBehavior

private def exercise (expose abrupt : Bool) : IO Unit := do
  let name := if expose then "hidden" else "input"
  let p := Program.single ([
    .decl .const "hidden" (.bool false),
    .decl .const "input" (.num 7),
    .decl .const "output" (.var name)] ++
    if abrupt then [.throw (.var "output")] else [])
  let linked ← IO.ofExcept (checkLink p)
  let [(_, env)] := linked.linked | throw (IO.userError "expected the entry module")
  let some hidden := env.vars.lookup "hidden" | throw (IO.userError "missing private binding")
  let some output := env.vars.lookup "output" | throw (IO.userError "missing public binding")
  let units := unitsOf linked.linked
  let .ok () before := Machine.runUnits 16 (units.take 2) linked.ready | throw (IO.userError "prefix stopped")
  let rest := units.drop 2
  if (PreparedUnit.ofUnits rest).all (unitEnvOk hidden.region) == expose then throw (IO.userError "incorrect suffix decision")
  for flag in [false, true] do
    let expected := if expose then Val.bool flag else .num 7
    let run := Machine.runUnits 16 rest (before.assign hidden (.bool flag))
    let final ← match abrupt, run with
      | false, .ok () s => pure s
      | true, .throw value s =>
        unless value == expected do throw (IO.userError "unexpected thrown value")
        pure s
      | _, _ => throw (IO.userError "unexpected suffix outcome")
    unless (final.cellAt output).bind Binding.value == some expected &&
        (final.cellAt hidden).bind Binding.value == some (.bool flag) do
      throw (IO.userError "wrong public or private binding")

public def main : IO Unit := do
  for expose in [false, true] do
    for abrupt in [false, true] do exercise expose abrupt
