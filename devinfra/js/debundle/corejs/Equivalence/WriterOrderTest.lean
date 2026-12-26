module

import CoreJS.Machine.Basic
import CoreJS.Equivalence.StateMatch

open CoreJS

private def check (fail : Bool) : IO Unit := do
  -- The failing RHS records that it ran, then reads an uninitialized lexical.
  let rhs : Expr := if fail then .seq (.assign (.var "entered") (.num 1)) (.var "late") else .num 1
  let p := Program.single [
    .decl .let_ "entered" (.num 0), .decl .let_ "calls" (.num 0),
    .funDecl (.mk (.fixed "write") .normal false [] [
      .expr (.assignOp (.var "calls") .add rhs), .ret (.num 42)]),
    .decl .const "snapshot" (.var "calls"), .decl .const "marker" (.num 1),
    .decl .const "answer" (.call (.var "write") []), .decl .const "late" (.num 7)]
  let .ok linked ready := link p (initialState World.probe p.regions []) | throw (IO.userError "link")
  let [entered, calls, fn, snap, tag, invoke, _] := unitsOf linked | throw (IO.userError "rows")
  let [(_, env)] := linked | throw (IO.userError "expected one module")
  let cell (t : State World.probe) (name : Name) : Option Val := do
    let addr ← env.vars.lookup name
    let b ← t.cellAt addr
    b.value
  if fail then
    for initialized in [false, true] do
      let setup := [entered, fn] ++ (if initialized then [calls] else [])
      let .ok () start := Machine.runUnits 96 setup ready | throw (IO.userError "writer setup")
      let .throw (.error .reference _) bare := Machine.runUnits 96 [invoke] start | throw (IO.userError "writer TDZ")
      let .ok () marked := initVar env "marker" (.num 1) bare | throw (IO.userError "marker cell")
      for first in [false, true] do
        let order := if first then [tag, invoke] else [invoke, tag]
        let .throw (.error .reference _) t := Machine.runUnits 96 order start | throw (IO.userError "expected TDZ")
        let expected := if first then marked else bare
        unless (StateMatch.probe t expected).isSome do throw (IO.userError "different throw store")
        unless cell t "entered" == some (.num (if initialized then 1 else 0)) &&
            cell t "calls" == (if initialized then some (.num 0) else none) &&
            cell t "answer" == none && cell t "marker" == (if first then some (.num 1) else none) do
          throw (IO.userError "wrong partial store: target read, RHS effect, or peer ran out of order")
  else
    let .ok () start := Machine.runUnits 96 [entered, calls, fn] ready | throw (IO.userError "writer setup")
    let after := [snap, invoke, tag]
    let .ok () expected := Machine.runUnits 96 after start | throw (IO.userError "writer did not finish")
    unless cell expected "snapshot" == some (.num 0) && cell expected "calls" == some (.num 1) &&
        cell expected "answer" == some (.num 42) && cell expected "marker" == some (.num 1) do
      throw (IO.userError "wrong normal store")
    -- Use the isolated call as the fuel oracle. Each row gets its own budget;
    -- exchanging the independent literal cannot raise or lower this boundary.
    for n in [:97] do
      for rows in [[snap, tag, invoke], after] do
        match Machine.runUnits n [invoke] start, Machine.runUnits n rows start with
        | .fuel, .fuel => pure ()
        | .ok () _, .ok () t =>
          unless (StateMatch.probe expected t).isSome do throw (IO.userError s!"different store at {n}")
        | _, _ => throw (IO.userError s!"different completion boundary at {n}")
    let .ok () early := Machine.runUnits 96 [invoke, snap, tag] start | throw (IO.userError "early call stopped")
    unless cell early "snapshot" == some (.num 1) && cell early "calls" == some (.num 1) &&
        cell early "answer" == some (.num 42) && !(StateMatch.probe expected early).isSome do
      throw (IO.userError "early write did not change the public snapshot")

public def main : IO Unit := do
  check false
  check true
