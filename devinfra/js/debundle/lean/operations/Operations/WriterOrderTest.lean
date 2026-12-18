module

import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.Machine
import EsmSplit.CoreJS.StateMatch

open CoreJS

private abbrev Runner := Nat → List LinkedUnit → M World.probe Unit

private def check (run : Runner) (fail : Bool) : IO Unit := do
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
  let cell (t : State World.probe) (name : Name) : Option Val := do
    let addr ← invoke.env.vars.lookup name
    let b ← t.cellAt addr
    b.value
  if fail then
    for initialized in [false, true] do
      let setup := [entered, fn] ++ (if initialized then [calls] else [])
      let .ok () start := run 96 setup ready | throw (IO.userError "writer setup")
      let .throw (.error .reference _) bare := run 96 [invoke] start | throw (IO.userError "writer TDZ")
      let .ok () marked := initVar tag.env "marker" (.num 1) bare | throw (IO.userError "marker cell")
      for first in [false, true] do
        let order := if first then [tag, invoke] else [invoke, tag]
        let .throw (.error .reference _) t := run 96 order start | throw (IO.userError "expected TDZ")
        let expected := if first then marked else bare
        unless (StateMatch.probe t expected).isSome do throw (IO.userError "different throw store")
        unless cell t "entered" == some (.num (if initialized then 1 else 0)) &&
            cell t "calls" == (if initialized then some (.num 0) else none) &&
            cell t "answer" == none && cell t "marker" == (if first then some (.num 1) else none) do
          throw (IO.userError "wrong partial store: target read, RHS effect, or peer ran out of order")
  else
    let .ok () start := run 96 [entered, calls, fn] ready | throw (IO.userError "writer setup")
    let after := [snap, invoke, tag]
    let .ok () expected := run 96 after start | throw (IO.userError "writer did not finish")
    unless cell expected "snapshot" == some (.num 0) && cell expected "calls" == some (.num 1) &&
        cell expected "answer" == some (.num 42) && cell expected "marker" == some (.num 1) do
      throw (IO.userError "wrong normal store")
    -- Use the isolated call as the fuel oracle. Each row gets its own budget;
    -- exchanging the independent literal cannot raise or lower this boundary.
    for n in [:97] do
      for rows in [[snap, tag, invoke], after] do
        match run n [invoke] start, run n rows start with
        | .fuel, .fuel => pure ()
        | .ok () _, .ok () t =>
          unless (StateMatch.probe expected t).isSome do throw (IO.userError s!"different store at {n}")
        | _, _ => throw (IO.userError s!"different completion boundary at {n}")
    let .ok () early := run 96 [invoke, snap, tag] start | throw (IO.userError "early call stopped")
    unless cell early "snapshot" == some (.num 1) && cell early "calls" == some (.num 1) &&
        cell early "answer" == some (.num 42) && !(StateMatch.probe expected early).isSome do
      throw (IO.userError "early write did not change the public snapshot")

public def main : IO Unit := do
  for run in [Machine.runUnits (W := World.probe), CoreJS.runUnits (W := World.probe)] do
    check run false
    check run true
