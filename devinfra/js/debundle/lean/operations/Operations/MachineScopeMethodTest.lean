module

import Operations.MachineScopeCheck

public section

open CoreJS EsmSplit.Approaches.Operations.MachineScope

private def fn (body : Stmt) : Func := .mk (.fixed "") .normal false [] [body]

private def invoke (body : Stmt) : Expr := .call (.func (fn body)) []

private theorem scopedInvoke {body : Stmt} : Scoped (invoke body) := by
  refine Scoped.call (f := .func (fn body)) ?_ .nil
  intro w e e' agree k l ret
  exact EsmSplit.Approaches.Operations.OrderedGlobalRead.Immediate.eval (.inlineFunc agree) ret

-- Use an effectful base expression; its result must be the receiver.
private def run (props : List PropDef) (es : List Expr) (args : Args es) : Res World.probe Machine.Ret :=
  let expr := Expr.callMethod (invoke (.ret (.obj props))) (.str "m") es
  have _proof : Scoped expr := Scoped.callMethod scopedInvoke (by
    intro w e e' agree k l ret n
    cases n with
    | zero => rfl
    | succ n => exact ret.value n (.str "m")) args
  Machine.run 128 (.expr ⟨[], .undef, none⟩ expr, []) (initialState World.probe 1 [])

-- The first abrupt operation wins, even with a pending super call frame.
private def superThrow (key : Expr) (prop : PropDef) (expected : Float) : IO Unit := do
  let env : Env := ⟨[], .undef, none⟩
  let .ok (.val (.obj home)) s := Machine.run 128 (.expr env (.obj [.proto (.obj [prop])]), [])
      (initialState World.probe 1 []) | throw (IO.userError "super home")
  let expr := Expr.callSuper key [invoke (.throw (.num 4))]
  let some _ := check expr | throw (IO.userError "lost scoped super call")
  let scope := {env with home := some home, this := .obj home}
  let .throw (.num err) _ := Machine.run 128 (.expr scope expr, []) s
    | throw (IO.userError "expected abrupt super call")
  unless err == expected do throw (IO.userError "wrong super call order")

-- Read on the home object's prototype but write on the receiver.
private def superAssignment : IO Unit := do
  let env : Env := ⟨[], .undef, none⟩
  let proto := Expr.obj [.init (.str "x") (.num 7)]
  let .ok (.val (.obj home)) s := Machine.run 128 (.expr env (.obj [.proto proto]), [])
      (initialState World.probe 1 []) | throw (IO.userError "super home")
  let .ok (.val (.obj receiver)) s := Machine.run 128 (.expr env (.obj []), []) s
    | throw (IO.userError "super receiver")
  let scope := {env with home := some home, this := .obj receiver}
  let expr := Expr.assign (.superMember (.str "x")) (.getSuper (.str "x"))
  let some _ := check expr | throw (IO.userError "lost scoped super assignment")
  let .ok _ after := Machine.run 128 (.expr scope expr, []) s
    | throw (IO.userError "super assignment")
  let some (.data (.num x) ..) := (after.objAt receiver).bind (·.props.lookup (.str "x"))
    | throw (IO.userError "missing receiver property")
  unless x == 7 do throw (IO.userError "wrong super value")

def main : IO Unit := do
  superAssignment
  let getter := PropDef.getter (.str "m") (fn (.throw (.num 3)))
  superThrow (invoke (.throw (.num 2))) getter 2
  superThrow (.str "m") getter 3
  superThrow (.str "m") (.method (.str "m") (fn (.throw (.num 5)))) 4
  let pause := Expr.prim .awaitValue [.var "pending"]
  for expr in [Expr.callSuper pause [], .callSuper (.str "m") [pause],
      .getSuper pause, .assign (.superMember pause) (.num 1)] do
    if (check expr).isSome then throw (IO.userError "accepted a suspended super frame")

  let proto := Expr.obj [.init (.str "x") (.num 1),
    .method (.str "m") (fn (.ret (.get .this (.str "x"))))]
  let .ok (.val (.num x)) _ := run [.proto proto, .init (.str "x") (.num 2)] [] .nil
    | throw <| IO.userError "inherited method call"
  unless x == 2 do throw <| IO.userError "used prototype instead of receiver"

  let arg := invoke (.throw (.num 4))
  let .throw (.num err) _ := run [.getter (.str "m") (fn (.throw (.num 3)))]
      [arg] (.cons scopedInvoke .nil)
    | throw <| IO.userError "expected getter throw"
  unless err == 3 do throw <| IO.userError "evaluated argument before getter"

  let .throw (.num err) _ := run [.method (.str "m") (fn (.throw (.num 5)))]
      [arg] (.cons scopedInvoke .nil)
    | throw <| IO.userError "expected argument throw"
  unless err == 4 do throw <| IO.userError "called method after argument throw"
