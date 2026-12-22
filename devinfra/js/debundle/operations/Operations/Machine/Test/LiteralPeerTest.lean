module

import Operations.Machine.Statement

open CoreJS EsmSplit.Approaches.Operations

/-- An initializer that reads a later const is a real throwing declaration.
Six ticks reach it after a primitive literal, but not after a comma pair. -/
public def main : IO Unit := do
  let p := Program.single [.expr (.num 1), .expr (.seq (.num 0) (.num 1)),
    .decl .const "x" (.var "late"), .decl .const "late" (.num 9)]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link failed")
  let [literal, comma, decl, late] := unitsOf linked | throw (IO.userError "missing linked rows")
  let nested : LinkedUnit := (literal.id, .expr (.seq (.bool false) (.seq (.str "unused") (.num 1))), literal.env)
  let some row := Statement.row? false ready nested | throw (IO.userError "missing nested literal budget")
  unless row.threshold == 10 do throw (IO.userError "wrong nested cost")
  let .fuel := Machine.runUnits 9 [nested] ready | throw (IO.userError "nested comma finished early")
  let .ok () _ := Machine.runUnits 10 [nested] ready | throw (IO.userError "nested comma did not finish")
  let effect : LinkedUnit := (literal.id, .expr (.seq (.var "late") (.num 1)), literal.env)
  if (Statement.row? false ready effect).isSome then throw (IO.userError "discarded a TDZ read")
  let .throw (.error .reference _) _ := Machine.runUnits 10 [effect] ready
    | throw (IO.userError "expected discarded TDZ read to throw")
  let stopped (fuel : Nat) (rows : List LinkedUnit) : IO Unit := do
    let .throw (.error .reference _) t := Machine.runUnits fuel rows ready
      | throw (IO.userError "expected the initializer to throw")
    unless t.region == decl.id + 1 && t.cells == ready.cells do
      throw (IO.userError "the declaration wrote a binding or threw in the wrong region")
  for n in [4, 5, 6] do
    stopped n [literal, decl, late]
    stopped n [decl, comma, late]
    let .fuel := Machine.runUnits n [comma, decl, late] ready | throw (IO.userError "comma finished too early")
  stopped 7 [comma, decl, late]
  stopped 7 [decl, comma, late]
  -- After its input is initialized the same declaration can return below
  -- seven ticks. Both schedules then exhaust on the comma expression.
  let .ok () init := Machine.runUnits 4 [late] ready | throw (IO.userError "late did not initialize")
  for rows in [[comma, decl], [decl, comma]] do
    let .fuel := Machine.runUnits 6 rows init | throw (IO.userError "expected comma exhaustion")
    let .ok () s := Machine.runUnits 7 rows init | throw (IO.userError "expected completion at seven ticks")
    let .ok (.num 9) _ := readVar decl.env "x" s | throw (IO.userError "x lost its initialized value")
