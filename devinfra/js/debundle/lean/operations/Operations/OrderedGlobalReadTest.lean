module

import Operations.OrderedGlobalRead
import EsmSplit.CoreJS.Runtime.Web.Startup

open CoreJS
open EsmSplit.Approaches.Operations

private def window : Expr := .prim (.globalRef "window") []

-- The standard Window deployment supplies the binding. Its ordinary expando
-- store, not a scripted reply, supplies the value observed by each Get.
private def realm (key : String) : World :=
  HostPremises.windowStartup.specialize (Startup.world { expandos := [⟨"window", key, .primitive⟩] })

private def check (key : String) : IO Unit := do
  let property := Expr.str (.text key)
  let read := Expr.get window property
  let before := Stmt.decl .const "saved" read
  let set := Stmt.expr (.assign (.member window property) (.bool true))
  let fresh := Stmt.decl .const "result" read
  let cached := Stmt.decl .const "result" (.var "saved")
  let observe := Stmt.throw (.var "result")
  let w := realm key
  let run := fun body => Machine.runProgram true w [] 64 (.single body)
  let .throw (.bool true) _ := run [before, set, fresh, observe]
    | throw (IO.userError "a fresh read missed the write")
  let .throw .undef _ := run [before, fresh, set, observe]
    | throw (IO.userError "an early read observed a later write")
  let .throw .undef _ := run [before, set, cached, observe]
    | throw (IO.userError "the saved value followed a later write")
  let other := HostPremises.windowStartup.specialize Startup.world
  let .unknown (.unansweredHostRef (.property "window" missing)) _ :=
    Machine.runProgram true other [] 64 (.single [fresh, observe])
    | throw (IO.userError "an unanswered property was treated as a value")
  unless missing == key do throw (IO.userError "wrong missing property")

public def main : IO Unit := check "sample"
