module

import Operations.Reference
import EsmSplit.CoreJS.FreshObject

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

-- Model the writable global explicitly. The CLI still lowers bare Object
-- as a host reference, checked independently in standalone_builtins_test.
private def binding := Expr.get (.prim .globalObject []) (.str "Object")
private def inherited := Expr.get (.obj []) (.str "constructor")
private def saved := Expr.var "saved"
private def save := Stmt.decl .const "saved" binding

private def expect (label : String) (a b : Expr) : Stmt :=
  .ite (.binary .strictEq a b) (.block []) (.throw (.str (.text label)))

private def run (w : World) (body : List Stmt) (prepare := true) : IO (Res w Unit) := do
  let link ← IO.ofExcept (checkLink (.single body))
  let l := link.forWorld w []
  let s := if prepare then FreshObject.ready l else l.ready
  return (machineTrace 256 0 (unitsOf l.linked) s).finish 256

public def main : IO Unit := do
  let w := referenceWorld []
  let witness := [save, Stmt.ite (.binary .strictEq inherited saved)
    (.throw (.str "same constructor")) (.block [])]
  -- The mixed representation used to skip this throw.
  let .ok () _ ← run w witness false | throw (IO.userError "lost mixed-identity control")
  let .throw (.str "same constructor") _ ← run w witness
    | throw (IO.userError "failed to observe inherited constructor identity")

  let replacement := Expr.var "replacement"
  let body := [save, .decl .const "replacement" (.obj []),
    .expr (.assign (.member (.prim .globalObject []) (.str "Object")) replacement),
    expect "stale binding" binding replacement, expect "wrong inherited value" inherited saved,
    expect "wrong call result" (.callMethod (.obj []) (.str "constructor") [replacement]) replacement,
    .decl .const "Child" (.derived (.fixed "Child") false saved [] none),
    expect "lost new target" (.get (.new (.var "Child") [replacement]) (.str "constructor")) (.var "Child"),
    .expr (.assign (.member (.get saved (.str "prototype")) (.str "constructor")) replacement),
    expect "stale prototype" inherited replacement]
  let .ok () _ ← run w body | throw (IO.userError "global and prototype writes must be independent")
  let .throw (.str "wrong inherited value") _ ← run w body false
    | throw (IO.userError "mixed constructor survived replacement")

  -- A closed world cannot answer native construction. Do not infer support
  -- for new Object from the identity of an ordinary call.
  let .unknown (.world "host value %Object% is constructed") _ ←
    run World.probe [save, .expr (.new saved [.obj []])]
    | throw (IO.userError "unexpected result for unmodeled Object construction")
