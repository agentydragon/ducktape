module

import Operations.DispatchBudget
import EsmSplit.CoreJS.InteractiveSchedule

open CoreJS CoreJS.InteractivePath CoreJS.InteractivePath.Schedule
open EsmSplit.Approaches.Operations EsmSplit.Approaches.Operations.MachineCallBoundary

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)

private def calls (arg : Expr) := Program.single [
  .funDecl (.mk (.fixed "id") .normal false ["x"] [.ret (.var "x")]),
  .decl .const "first" (.call (.var "id") [.num 1]),
  .decl .const "result" (.call (.var "id") [arg]),
  .decl .const "copy" (.var "result")]

/-- At the reached second call, reveal a single bit of the dispatch budget. -/
private def probe (expected fuel : Nat) : Call World.probe := fun _ _ _ =>
  throwVal (.bool (fuel == expected))

/-- Allow both reports at the second call. Production remains mandatory. -/
private def reports : Event → List Reply
  | .call _ .undef [.num 2] => [.raised (.bool false), .raised (.bool true)]
  | _ => []

private def checkPath (n : Nat) (tree : Tree World.probe) (handler : Nat → Call World.probe)
    (request : MachineCallBoundary.Request World.probe) : IO Unit := do
  let .ask (.call _ .undef [.num 1]) _ first := tree | throw (IO.userError "missing first call")
  let some (.ask (.call f .undef args) s resume) := first .production
    | throw (IO.userError "missing second call")
  unless f == request.callee && args == request.args && (StateMatch.probe s request.state).isSome do
    throw (IO.userError "recursive request changed")
  -- Pin the bound to the one actually passed to the production handler.
  have _budget : answer (W := World.probe) n (.call f .undef args) .production =
      callFn (n+1) f .undef args := rfl
  let .throw (.bool bit) after := handler (n+1) f .undef args s
    | throw (IO.userError "probe did not report a budget")
  let some (.finish (.throw (.bool false) t)) := resume (.raised (.bool bit))
    | throw (IO.userError "unexpected recursive dispatch")
  unless (StateMatch.probe after t).isSome do throw (IO.userError "throw changed state")

private def exercise (n : Nat) (tight : Bool) : IO Unit := do
  let p := calls (.num 2)
  let q := calls (.binary .add (.var "first") (.num 1))
  -- The recursive path checker requires the production branch at both sites.
  let cert ← IO.ofExcept (certify p q World.probe [] n [1, 0] [1, 0] reports [] exactState)
  have _ := cert.production
  let a ← IO.ofExcept (findCall cert.source (n+1) 0)
  let b ← IO.ofExcept (findCall cert.target (n+1) 0)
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

  -- The old schedule supplies n+1 to both calls. A common handler can
  -- distinguish the machine cuts even when both real calls finish.
  let handler := probe (l.spare + 3)
  checkPath n (path cert.source n [1, 0]) handler l
  checkPath n (path cert.target n [1, 0]) handler r
  unless (x.later.invoke handler matches .throw (.bool true) _) &&
      (y.later.invoke handler matches .throw (.bool false) _) do
    throw (IO.userError "dispatch ignored residual fuel")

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
