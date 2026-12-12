module

import Operations.PhysicalExecution
import EsmSplit.CoreJS.Runtime.Web.Startup

public section

open CoreJS EsmSplit.Approaches.Operations.PhysicalContext

private def hand (params : List Name) (body : List Stmt) : Stmt :=
  .expr (.call (.host "queueMicrotask") [.func (.mk (.fixed "") .normal false params body)])

/-- The direct call throws the same receiver in both programs. A scheduled
reader exposes whether the writer saved its argument or its receiver first. -/
private def observeWrite (rhs : Expr) : IO Bool := do
  let w := Startup.world {}
  let read := hand [] [.throw (.var "saved")]
  let write := hand ["argument"] [.expr (.assign (.var "saved") rhs), .throw .this]
  let .ok () initial := runProgram w [] 1000 (.single [.decl .let_ "saved" .undef, read, write])
    | throw (IO.userError "startup did not publish both callbacks")
  let some (.handle reader, rest) := Startup.takeMicrotask initial.world.state
    | throw (IO.userError "first callback missing")
  let some (.handle writer, _) := Startup.takeMicrotask rest
    | throw (IO.userError "second callback missing")
  unless reader != writer do throw (IO.userError "expected distinct callback objects")
  let .ok (.error (.handle reason)) next := invoke 1000 (.handle writer) (.handle writer) [.handle reader] initial
    | throw (IO.userError "the writer did not throw its receiver")
  unless reason == writer do throw (IO.userError "the thrown value lost its identity")
  let .ok (some delivery) _ := Microtask.runOne (w := w) Startup.takeMicrotask 1000 next
    | throw (IO.userError "the queued reader was not delivered")
  let .error (.handle observed) := delivery.result | throw (IO.userError "the reader lost the saved object")
  unless observed == writer || observed == reader do throw (IO.userError "unexpected callback handle")
  return observed == reader

def main : IO Unit := do
  unless (← observeWrite (.var "argument")) && !(← observeWrite .this) do
    throw (IO.userError "a different write before the same throw was not observable")
