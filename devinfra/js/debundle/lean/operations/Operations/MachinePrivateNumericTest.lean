module

import Operations.MachinePrivateNumeric

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open MachinePrivate

private def exampleProgram (first : Stmt) (arg : Expr) (last : Name) : Program :=
  let id := Expr.func (.mk (.fixed "") .normal false ["x"] [.ret (.var "x")])
  Program.single [first, .decl .const "result" (.call id [arg]), .throw (.var last)]

private def check (arg : Expr) (target : Name) : IO Nat := do
  let p := exampleProgram (.decl .const "hidden" (.bool false)) arg target
  let link ← IO.ofExcept (checkLink p)
  let a ← IO.ofExcept (request link 98 1)
  let .bindResult env x := a.call.site.use | throw (IO.userError "discarded result")
  let some hidden := env.vars.lookup "hidden" | throw (IO.userError "missing private binding")
  let some result := env.vars.lookup x | throw (IO.userError "missing result")
  let spare := a.call.spare
  let .ok (.num 2) _ := Machine.call spare a.call.site.callee .undef a.call.site.args a.state
    | throw (IO.userError "wrong numeric reply")
  if target == "hidden" then
    if (describe hidden result a.call.rest).isSome then
      throw (IO.userError "accepted a private suffix read")
    let .throw (.bool false) _ := Machine.runProgram World.probe [] 100 p
      | throw (IO.userError "private suffix did not expose the hidden value")
  else
    let some ⟨.raiseResult _, _⟩ := describe hidden result a.call.rest
      | throw (IO.userError "missed public suffix")
    let .throw (.num 2) final := Machine.runProgram World.probe [] 100 p
      | throw (IO.userError "lost public result")
    unless final.cellAt result == some ⟨some (.num 2), false⟩ &&
        final.cellAt hidden == some ⟨some (.bool false), false⟩ do
      throw (IO.userError "wrong state after throw")
  return spare

private def paired (second : Float) : IO Unit := do
  let left ← IO.ofExcept (checkLink (exampleProgram (.decl .const "hidden" (.bool false)) (.num 2) "result"))
  let arg := Expr.binary .add (.num 1) (.num second)
  let right ← IO.ofExcept (checkLink (exampleProgram (.decl .const "hidden" (.bool true)) arg "result"))
  let l ← IO.ofExcept (request left 98 1)
  let r ← IO.ofExcept (request right 98 1)
  let .bindResult env _ := l.call.site.use | throw (IO.userError "discarded numeric result")
  let some hidden := env.vars.lookup "hidden" | throw (IO.userError "missing private binding")
  let a ← IO.ofExcept (ending (n := 85) l hidden)
  let b ← IO.ofExcept (ending (n := 85) r hidden)
  letI : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)
  unless (MachinePrivate.compare a b hidden (.bool true)).isOk == (second == 1) do
    throw (IO.userError "incorrect numeric replay decision")

public def main : IO Unit := do
  paired 1
  paired 2
  let literal ← check (.num 2) "result"
  let sum ← check (.binary .add (.num 1) (.num 1)) "result"
  unless sum < literal do throw (IO.userError "lost operand evaluation cost")
  let _ ← check (.num 2) "hidden"
  let stopped ← IO.ofExcept (checkLink (exampleProgram (.throw .null) (.num 2) "result"))
  if (request stopped 98 1).isOk then throw (IO.userError "continued after prefix throw")
