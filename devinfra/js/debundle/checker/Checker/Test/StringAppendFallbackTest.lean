module

import Checker.Test.Fixtures.ScriptReplay
import Checker.Machine.Compose
import Checker.LinkedExchange

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

-- Exercise the machine step checker used by raw schedules and diagnostics.
-- The placement caller can accept a fixture even if this replay regresses.
private def checkCase (name : String) (ready : State World.probe) (us vs : List LinkedUnit)
    (script : List Nat) (exact placed : Bool) : IO Bool := do
  let got := (MachineExchange.checkStepsFor (LinkedExchange.step? ready) us vs (some script)).isOk
  let selected := Compose.compare? ready us vs
  IO.println s!"{name}: core={got} placed={selected.isSome}"
  return got == exact && selected.isSome == placed

public def main : IO Unit := do
  let fn := Expr.func (.mk (.fixed "") .arrow false [] [.ret (.var "trace")])
  let seed := Stmt.decl .let_ "trace" (.str "s")
  let append := Stmt.expr (.assignOp (.var "trace") .add (.str "!"))
  let peer := Stmt.decl .const "helper" fn
  let stop := Stmt.decl .const "blocked" (.var "blocked")
  let p := Program.single [stop, seed, append, peer, .decl .var "hoisted" fn]
  let link ← IO.ofExcept (checkLink p)
  let [tdz, init, write, pivot, varPivot] := unitsOf link.linked | throw (IO.userError "bad linked rows")
  let check := checkCase
  let s := link.ready
  let mut ok := true
  ok := (← check "let seed" s [init,write,pivot] [init,pivot,write] [1] true true) && ok
  ok := (← check "also crosses seed" s [init,write,pivot] [pivot,init,write] [1,0] true true) && ok
  ok := (← check "var closure pivot" s [init,write,varPivot] [init,varPivot,write] [1] true true) && ok
  -- The first row throws in every world, so neither order reaches the pair.
  -- The step rule only has to compare states that the prefix can reach.
  ok := (← check "TDZ common prefix" s [tdz,init,write,pivot] [tdz,init,pivot,write] [2] true false) && ok
  -- An append can cross an independent initializer in either direction.
  -- Reading the string instead snapshots different values in the two orders.
  for (rhs, safe) in [(Expr.bool true, true), (.var "trace", false)] do
    let snapshot : LinkedUnit := (pivot.id, .decl .const "helper" rhs, pivot.env)
    let early := [init,write,snapshot]
    let late := [init,snapshot,write]
    for (src,dst) in [(early,late),(late,early)] do
      ok := (← check "append versus initializer" s src dst [1] safe safe) && ok
  -- Neither machine budget reaches the append past an earlier throw.
  for units in [[tdz,init,write,pivot], [tdz,init,pivot,write]] do
    let .throw _ _ := Machine.runUnits 16 units s | throw (IO.userError "TDZ did not throw")
  ok := (← check "uninitialized before append" s [write,pivot] [pivot,write] [0] false false) && ok
  let .ok () reached := Machine.runUnits 8 [init] s | throw (IO.userError "setup failed")
  ok := (← check "already live" reached [write,pivot] [pivot,write] [0] true true) && ok
  -- Pair equality is symmetric. The same comparison handles the inverse.
  ok := (← check "opposite direction" reached [pivot,write] [write,pivot] [0] true true) && ok
  let some c := write.env.vars.lookup "trace" | throw (IO.userError "missing cell")
  ok := (← check "changed reached value" (reached.assign c (.num 1)) [write,pivot] [pivot,write] [0] true true) && ok
  let locked := {reached with cells := reached.cells.modify c.region (·.modify c.index fun b => {b with mutable := false})}
  ok := (← check "immutable reached binding" locked [write,pivot] [pivot,write] [0] false false) && ok
  let changed : LinkedUnit := (write.id, .expr (.assignOp (.var "trace") .add (.str "?")), write.env)
  ok := (← check "changed final syntax" reached [write,pivot] [pivot,changed] [0] false false) && ok
  -- A rejected pair comes from the same replay as the reason. A stale
  -- final capture or an invalid index did not reject an adjacent pair.
  let .error refusal := MachineExchange.checkStepsFor (LinkedExchange.step? s) [write,pivot] [pivot,write] (some [0])
    | throw (IO.userError "expected the uninitialized append to fail")
  let some stop := refusal.exchange | throw (IO.userError "missing refused crossing")
  unless stop.pair == (write.id,pivot.id) && stop.untested.get == some #[] do
    throw (IO.userError "changed raw replay diagnostics")
  for (target, script) in [([pivot,changed], [0]), ([pivot,write], [2])] do
    let .error why := MachineExchange.checkStepsFor (LinkedExchange.step? reached) [write,pivot] target (some script)
      | throw (IO.userError "expected stale target or invalid position")
    if why.exchange.isSome then throw (IO.userError "attributed a non-pair refusal to a crossing")
  unless ok do throw (IO.userError "append acceptance changed")
