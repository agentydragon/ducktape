module

import Operations.AppendExchangeMachine
import Operations.MachineStringAppendPlacement
import EsmSplit.CoreJS.ExactProjectedSwap

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

-- Exercise the public core replay used by raw schedules and diagnostics.
-- The placement caller can accept a fixture even if this replay regresses.
private def checkCase (name : String) (ready : State World.probe) (us vs : List LinkedUnit)
    (script : List Nat) (exact placed : Bool) : IO Bool := do
  let got := (ExactProjectedSwap.checkScheduleSteps ready us vs (some script)).isOk
  let plan := Thunk.mk fun _ => some script
  let selected := MachineStringAppendPlacement.check? ready us vs plan <|>
    MachineStringAppendPlacement.checkRetained? ready us vs plan
  let direct := selected.isSome
  let cutRoute := selected.any fun c => match c.proof with
    | .cut .. => true
    | .rows .. => false
  -- The certificate concerns the append cut. The second exchange in the
  -- insertion script crosses the seed; the existing placement checks that.
  let certified := (do
    let pos ← script.head?
    let cut ← ExchangeScript.position? us pos
    let next := cut.pre ++ cut.right :: cut.left :: cut.tail
    let target := if script.length == 1 then vs else next
    let ⟨_⟩ ← AppendExchangeMachine.checkAt? ready us target pos
    guard (script.length == 1 || direct)
    pure () : Option Unit).isSome
  IO.println s!"{name}: core={got} placed={direct} certified={certified} cutRoute={cutRoute}"
  return got == exact && direct == placed && certified == exact && cutRoute == (placed && script.length == 1)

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
  ok := (← check "var closure pivot" s [init,write,varPivot] [init,varPivot,write] [1] true false) && ok
  ok := (← check "TDZ common prefix" s [tdz,init,write,pivot] [tdz,init,pivot,write] [2] true false) && ok
  -- The prefix tracker promises a text value only on success. The
  -- concrete normal trace cannot skip over an earlier abrupt completion.
  for units in [[tdz,init,write,pivot], [tdz,init,pivot,write]] do
    let .throw _ _ := Machine.runUnits 16 units s | throw (IO.userError "TDZ did not throw")
  ok := (← check "uninitialized before append" s [write,pivot] [pivot,write] [0] false false) && ok
  let .ok () reached := Machine.runUnits 8 [init] s | throw (IO.userError "setup failed")
  ok := (← check "already live" reached [write,pivot] [pivot,write] [0] true true) && ok
  ok := (← check "opposite direction" reached [pivot,write] [write,pivot] [0] false false) && ok
  let some c := write.env.vars.lookup "trace" | throw (IO.userError "missing cell")
  ok := (← check "changed reached value" (reached.assign c (.num 1)) [write,pivot] [pivot,write] [0] false false) && ok
  let locked := {reached with cells := reached.cells.modify c.region (·.modify c.index fun b => {b with mutable := false})}
  ok := (← check "immutable reached binding" locked [write,pivot] [pivot,write] [0] false false) && ok
  let changed : LinkedUnit := (write.id, .expr (.assignOp (.var "trace") .add (.str "?")), write.env)
  ok := (← check "changed final syntax" reached [write,pivot] [pivot,changed] [0] false false) && ok
  -- Diagnostics count the requested positions, including those following
  -- a refused swap. They check the crossing, not the final target syntax.
  let diag := fun state units script => ExactProjectedSwap.diagnoseExchanges state units script
  unless diag s [tdz,init,write,pivot] [2] == some (1, #[]) &&
      diag s [init,write,pivot] [1,0] == some (2, #[]) &&
      diag s [write,pivot] [0] == some (1, #[(write.id, pivot.id)]) &&
      diag reached [write,pivot] [0] == some (1, #[]) &&
      diag reached [write,pivot] [2] == none do
    throw (IO.userError "changed raw replay diagnostics")
  unless ok do throw (IO.userError "append acceptance changed")
