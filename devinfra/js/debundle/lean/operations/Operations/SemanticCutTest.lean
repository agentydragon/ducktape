module

import Operations.SemanticCut
import EsmSplit.CoreJS.Eval
import EsmSplit.CoreJS.Machine
import EsmSplit.CoreJS.LinkWorld
import EsmSplit.CoreJS.StateMatch

open CoreJS CoreJS.LinkedBehavior

open EsmSplit.Approaches.Operations.SemanticCut

-- A consumer must be able to discharge source legality for concrete IDs.
example : Legal (fun i j : Nat => i = 0 ∧ j = 1) (fun _ => False) [0,1] := by
  simp [Legal, Enabled, add]

private abbrev Runner := Nat → List LinkedUnit → M World.probe Unit

private def normal (run : Runner) (s : State World.probe) (us : List LinkedUnit) :
    IO (State World.probe) := do
  let .ok () t := run 64 us s | throw (IO.userError "unexpected non-normal exit")
  return t

/-- Every inverted pair commutes in the source's initial state. But after
X runs, swapping Y with Z changes y. The missing fact is stability under X. -/
private def initialPairs (run : Runner) : IO Unit := do
  let p := Program.single [
    .decl .var "y" (.binary .bitAnd (.var "x") (.var "z")),
    .decl .var "x" (.num 1),
    .decl .var "z" (.num 1)]
  let l ← IO.ofExcept (checkLink p)
  let [y,x,z] := unitsOf l.linked | throw (IO.userError "missing bitwise rows")
  let some dst := y.env.vars.lookup "y" | throw (IO.userError "missing y")
  for peer in [x,z] do
    let before ← normal run l.ready [y,peer]
    let after ← normal run l.ready [peer,y]
    unless (StateMatch.probe before after).isSome do
      throw (IO.userError "not a diamond at the initial state")
  let original ← normal run l.ready [y,x,z]
  let middle ← normal run l.ready [x,y,z]
  let target ← normal run l.ready [x,z,y]
  unless (StateMatch.probe original middle).isSome &&
      (original.cellAt dst).bind Binding.value == some (.num 0) &&
      (target.cellAt dst).bind Binding.value == some (.num 1) do
    throw (IO.userError "expected the second crossing to change y from 0 to 1")


/-- The same exception is not enough: the thrown state records the
preceding write. Even fuel equality can fail with a longer peer. -/
private def abrupt (run : Runner) : IO Unit := do
  let p := Program.single [.throw (.num 7), .decl .var "x" (.binary .bitAnd (.num 1) (.num 1))]
  let l ← IO.ofExcept (checkLink p)
  let [stop,write] := unitsOf l.linked | throw (IO.userError "missing abrupt rows")
  let some dst := write.env.vars.lookup "x" | throw (IO.userError "missing x")
  let .throw (.num a) left := run 64 [stop,write] l.ready | throw (IO.userError "source throw")
  let .throw (.num b) right := run 64 [write,stop] l.ready | throw (IO.userError "target throw")
  unless a == b && (left.cellAt dst).bind Binding.value == some .undef &&
      (right.cellAt dst).bind Binding.value == some (.num 1) do
    throw (IO.userError "same thrown value should carry two different states")
  for fuel in [:64] do
    if let .throw _ _ := run fuel [stop,write] l.ready then
      if let .fuel := run fuel [write,stop] l.ready then return
  throw (IO.userError "missing throw vs fuel witness")

public def main : IO Unit := do
  for run in [runUnits, Machine.runUnits] do
    initialPairs run
    abrupt run
