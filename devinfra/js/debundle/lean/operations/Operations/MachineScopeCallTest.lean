module

import Operations.MachineScopeCheck

public section

open CoreJS EsmSplit.Approaches.Operations.MachineScope

private def fn (params : List Name) (body : Stmt) : Expr :=
  .func (.mk (.fixed "") .normal false params [body])

-- Run exactly the expression covered by the supplied scope proof.
private def run (a : Expr) (_ : Scoped a) : Res World.probe Machine.Ret :=
  Machine.run true 128 (.expr ⟨[], .undef, none⟩ a, []) (initialState World.probe 1 [])

private def expectThrow (a : Expr) (expected : Float) : IO Unit := do
  let some ⟨proof⟩ := check a | throw <| IO.userError "scope checker rejected invocation"
  let .throw (.num err) _ := run a proof | throw <| IO.userError "expected a numeric throw"
  unless err == expected do throw <| IO.userError s!"expected {expected}, got {err}"

private def savedConstructor : IO Unit := do
  let ctor := fn ["x"] (.expr (.assign (.member .this (.str "value")) (.var "x")))
  let rebind := Func.mk (.fixed "") .normal false [] [
    .expr (.assign (.var "C") (.num 0)), .ret (.num 7)]
  let expr := Expr.new (.var "C") [.get (.var "source") (.str "x")]
  unless (check expr).isSome do throw <| IO.userError "scope checker rejected argument read"
  let program := Program.single [
    .decl .let_ "C" ctor,
    .decl .const "source" (.obj [.getter (.str "x") rebind]),
    .decl .const "result" expr,
    .throw (.get (.var "result") (.str "value"))]
  let .throw (.num v) _ := Machine.runProgram true World.probe [] 256 program
    | throw <| IO.userError "lost constructor across argument getter"
  unless v == 7 do throw <| IO.userError "wrong constructed receiver or argument"

-- The iterator comes from the evaluated value. A throw from next must
-- preserve its effect, skip the later argument and bypass invocation.
private def iteratorThrow : IO Unit := do
  let source := Expr.spreadArg (.var "xs")
  let later := Expr.call (fn [] (.throw (.num 2))) []
  let callee := fn [] (.throw (.num 3))
  for expr in [Expr.call callee [source, later], .new callee [source, later]] do
    unless (check expr).isSome do throw (IO.userError "scope checker rejected spread")
    let action : M World.probe Machine.Ret := do
      let xs ← alloc {proto := some objectProto, props := []}
      let env ← declare ⟨[], .undef, none⟩ [("xs", {value := some (.obj xs), mutable := false})]
      let iter ← makeFunc env (.mk (.fixed "") .method false [] [.ret .this])
      let next ← makeFunc env (.mk (.fixed "") .method false []
        [.expr (.prim .log [.str "next"]), .throw (.num 1)])
      createData xs (.symbol (.wellKnown .iterator)) iter
      createData xs (.str "next") next
      Machine.run true 128 (.expr env expr, [])
    let .throw (.num 1) s := action (initialState World.probe 1 [])
      | throw (IO.userError "lost iterator throw")
    unless s.out == #["next"] do throw (IO.userError "wrong iterator effects")

def main : IO Unit := do
  let invoke := fn ["f"] (.ret (.call (.var "f") []))
  let callback := fn [] (.ret (.num 7))
  let call := Expr.call invoke [callback]
  let some ⟨proof⟩ := check call | throw (IO.userError "scope checker rejected callback")
  let .ok (.val (.num value)) _ := run call proof | throw (IO.userError "function argument")
  unless value == 7 do throw (IO.userError "callback result")

  let first := Expr.call (fn [] (.throw (.num 1))) []
  let second := Expr.call (fn [] (.throw (.num 2))) []
  let outer := fn [] (.throw (.num 3))
  expectThrow (.call first [second]) 1
  expectThrow (.call outer [second, first]) 2
  savedConstructor
  expectThrow (.new first [second]) 1
  expectThrow (.new outer [second, first]) 2
  expectThrow (.new outer []) 3
  expectThrow (.new (.num 0) [second]) 2
  let invalid := Expr.new (.num 0) []
  let some ⟨proof⟩ := check invalid | throw <| IO.userError "scope checker required a constructor"
  let .throw (.error .type _) _ := run invalid proof
    | throw <| IO.userError "expected TypeError for non-constructor"
  iteratorThrow
  let args := [Expr.num 1, .spreadArg (.arr []), .spreadArg (.arr [.num 2, .num 3]), .num 4]
  let last := fn ["a", "b", "c", "d"] (.throw (.var "d"))
  expectThrow (.call last args) 4
  expectThrow (.new last args) 4
  let pause := Expr.prim .awaitValue [.var "xs"]
  if (check (.new (.var "C") [.spreadArg pause])).isSome then
    throw (IO.userError "accepted a pausing spread operand")
