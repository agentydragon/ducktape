module

import EsmSplit.CoreJS.Runtime.ECMAScript.Premises
import EsmSplit.CoreJS.Eval

public section

open CoreJS

private def world : World :=
  { World.probe with
    hostRef := fun ref state =>
      (HostPremises.ecmascript.refs.lookup ref).map fun value => (value, state) }

private def objectCtor := Expr.prim (.globalRef "Object") []
private def defineAll := Expr.get objectCtor (.str "defineProperties")
private def target := Expr.var "target"

private def descriptor (value : Expr) := Expr.obj [.init (.str "value") value]

private def expect (label : String) (actual expected : Expr) : Stmt :=
  .ite (.binary .strictEq actual expected) (.block []) (.throw (.str label))

private def check (label : String) (body : List Stmt) : IO Unit := do
  match runProgram world [] 1000 (.single body) with
  | .ok .. => pure ()
  | .throw (.str reason) _ => throw (IO.userError s!"{label}: {reason}")
  | .unknown reason _ => throw (IO.userError s!"{label}: {reason.message}")
  | _ => throw (IO.userError s!"{label}: evaluation did not complete")

private def checkAlias : IO Unit := do
  let getter (key : String) (value : Float) : PropDef :=
    .getter (.str (.text key)) (.mk (.fixed "") .normal false []
      [expect "descriptor getter saw an early write" (.get target (.str "1")) .undef,
        .expr (.assignOp (.var "trace") .add (.str (.text key))),
        .ret (descriptor (.num value))])
  check "saved alias and descriptor collection order" [
    .decl .const "target" (.obj []),
    .decl .let_ "trace" (.str ""),
    .decl .const "saved" defineAll,
    .decl .const "properties" (.obj [getter "2" 22, getter "1" 11]),
    expect "returned a different target"
      (.call (.var "saved") [target, .var "properties"]) target,
    expect "numeric own keys were not visited in order" (.var "trace") (.str "12"),
    expect "first value" (.get target (.str "1")) (.num 11),
    expect "second value" (.get target (.str "2")) (.num 22)]

private def checkFailures : IO Unit := do
  let caught := Stmt.expr (.assign (.var "caught") (.bool true))
  let direct (properties : List PropDef) :=
    Stmt.expr (.callMethod objectCtor (.str "defineProperties") [target, .obj properties])
  check "descriptor conversion failure" [
    .decl .const "target" (.obj []),
    .decl .let_ "caught" (.bool false),
    .tryCatch (direct [.init (.str "first") (descriptor (.num 1)), .init (.str "bad") (.num 2)])
      none (.block [caught]),
    expect "expected a descriptor conversion throw" (.var "caught") (.bool true),
    expect "a failed conversion installed an earlier property" (.get target (.str "first")) .undef]
  check "property definition failure" [
    .decl .const "target" (.obj []),
    .decl .let_ "caught" (.bool false),
    .expr (.prim .defineProperty [target, .str "locked", descriptor (.num 3)]),
    .tryCatch (direct [.init (.str "first") (descriptor (.num 1)),
      .init (.str "locked") (descriptor (.num 4))]) none (.block [caught]),
    expect "expected a property definition throw" (.var "caught") (.bool true),
    expect "definition failure undid an earlier write" (.get target (.str "first")) (.num 1),
    expect "definition failure changed the locked value" (.get target (.str "locked")) (.num 3)]

private def checkUnobservedMethod : IO Unit := do
  let objectOnly : World :=
    { World.probe with hostRef := fun
        | .binding "Object", state => some (.identity IntrinsicName.object, state)
        | _, _ => none }
  match runProgram objectOnly [] 1000 (.single [.expr defineAll]) with
  | .unknown (.unansweredHostRef (.property IntrinsicName.object "defineProperties")) _ => pure ()
  | _ => throw (IO.userError "the intrinsic method was assumed without a host observation")

def main : IO Unit := do
  checkAlias
  checkFailures
  checkUnobservedMethod

end
