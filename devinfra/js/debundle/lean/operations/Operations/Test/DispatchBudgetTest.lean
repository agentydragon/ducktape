module

import EsmSplit.CoreJS.Equivalence.StateMatch
import Operations.DispatchBudget

open CoreJS CoreJS.LinkedBehavior
open EsmSplit.Approaches.Operations EsmSplit.Approaches.Operations.MachineCallBoundary

private def calls (arg : Expr) := Program.single [
  .funDecl (.mk (.fixed "id") .normal false ["x"] [.ret (.var "x")]),
  .decl .const "first" (.call (.var "id") [.num 1]),
  .decl .const "result" (.call (.var "id") [arg]),
  .decl .const "copy" (.var "result")]

/-- At the reached second call, reveal a single bit of the dispatch budget. -/
private def probe (expected fuel : Nat) : Call World.probe := fun _ _ _ =>
  throwVal (.bool (fuel == expected))

private def checkThrow (result : Res World.probe Unit) (bit : Bool) (s : State World.probe) : IO Unit := do
  let .throw (.bool actual) after := result | throw (IO.userError "handler did not throw its budget bit")
  unless actual == bit && (StateMatch.probe after s).isSome do throw (IO.userError "wrong budget bit or throw state")

private def exercise (n : Nat) (tight : Bool) : IO Unit := do
  let p := calls (.num 2)
  let q := calls (.binary .add (.var "first") (.num 1))
  let a ← IO.ofExcept (findCall ((← IO.ofExcept (checkLink p)).forWorld World.probe []) (n+1) 0)
  let b ← IO.ofExcept (findCall ((← IO.ofExcept (checkLink q)).forWorld World.probe []) (n+1) 0)
  unless a.request.args == [.num 1] && b.request.args == [.num 1] do throw (IO.userError "wrong first call")
  let x ← IO.ofExcept (a.segment.next a.request.dispatch 0)
  let y ← IO.ofExcept (b.segment.next b.request.dispatch 0)
  let l := x.later.request
  let r := y.later.request
  let some ⟨callee⟩ := SyntaxMatch.scalarEq r.callee l.callee | throw (IO.userError "callee changed")
  let some ⟨args⟩ := SyntaxMatch.scalarEq r.args l.args | throw (IO.userError "arguments changed")
  let some ⟨state⟩ := StateMatch.probe r.state l.state | throw (IO.userError "call states differ")
  let .isTrue lt := (inferInstance : Decidable (r.spare < l.spare)) | throw (IO.userError "same budget")
  unless l.args == [.num 2] do throw (IO.userError "wrong second call")
  let some ⟨dest⟩ := SyntaxMatch.scalarEq (r.env.vars.lookup r.dest) (l.env.vars.lookup l.dest)
    | throw (IO.userError "different result bindings")
  let ⟨suffix⟩ ← IO.ofExcept (MachineExchange.checkOrdered y.later.rest x.later.rest)
  have returns := y.later.sameReturns_of_suffix x.later dest (suffix.runs World.probe (n+1))
  have _different : ¬ ∀ dispatch, y.later.invoke dispatch = x.later.invoke dispatch :=
    fun all => (Nat.ne_of_lt lt) (((y.later.invoke_iff x.later callee args state).mp all).1)

  -- A fixed allowance hides the difference that the reached machine budgets expose.
  let handler := probe (l.spare + 3)
  let fixed := fun (_ : Nat) => handler (n+1)
  checkThrow (x.later.invoke fixed) false l.state
  checkThrow (y.later.invoke fixed) false r.state
  checkThrow (x.later.invoke handler) true l.state
  checkThrow (y.later.invoke handler) false r.state
  for bit in [false, true] do
    checkThrow (x.later.resume (throwVal (.bool bit))) bit l.state
    checkThrow (y.later.resume (throwVal (.bool bit))) bit r.state

  let .ok () done := Machine.runProgram World.probe [] (n+3) p | throw (IO.userError "literal stopped")
  let some copy := l.env.vars.lookup "copy" | throw (IO.userError "missing copy")
  unless done.cellAt copy == some ⟨some (.num 2), false⟩ do throw (IO.userError "suffix lost result")
  let other := Machine.runProgram World.probe [] (n+3) q
  match ran : r.dispatch r.state with
  | .fuel =>
    unless tight && l.spare + 3 == 7 && r.spare + 3 == 3 && (other matches .fuel) do
      throw (IO.userError "unexpected exhaustion")
  | .ok (.num 2) _ =>
    let .ok () t := other | throw (IO.userError "sum stopped")
    unless !tight && (StateMatch.probe t done).isSome do throw (IO.userError "sum ended differently")
    have eq := y.later.production_le x.later callee args state (Nat.le_of_lt lt)
      (by change r.dispatch r.state ≠ .fuel; rw [ran]; simp) returns
    have _program : Machine.runProgram World.probe [] (n+3) q = Machine.runProgram World.probe [] (n+3) p :=
      MachineCheckpoint.transfer ((b.before.trans y.run).trans (eq.trans (a.before.trans x.run).symm))
    pure ()
  | _ => throw (IO.userError "unexpected second reply")

public def main : IO Unit := do
  exercise 14 true  -- 17 statement steps leave 7 vs 3 for dispatch.
  exercise 61 false
