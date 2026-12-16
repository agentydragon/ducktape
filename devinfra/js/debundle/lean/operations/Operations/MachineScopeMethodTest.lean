module

import Operations.MachineScopeMethod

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
  Machine.run true 128 (.expr ⟨[], .undef, none⟩ expr, []) (initialState World.probe 1 [])

def main : IO Unit := do
  let proto := Expr.obj [.init (.str "x") (.num 1),
    .method (.str "m") (fn (.ret (.get .this (.str "x"))))]
  let .ok (.val (.num x)) _ := run [.proto proto, .init (.str "x") (.num 2)] [] .nil
    | throw <| IO.userError "inherited method call"
  unless x == 2 do throw <| IO.userError "used prototype instead of receiver"

  let arg := invoke (.throw (.num 4))
  let .throw (.num err) _ := run [.getter (.str "m") (fn (.throw (.num 3)))]
      [arg] (.cons rfl scopedInvoke .nil)
    | throw <| IO.userError "expected getter throw"
  unless err == 3 do throw <| IO.userError "evaluated argument before getter"

  let .throw (.num err) _ := run [.method (.str "m") (fn (.throw (.num 5)))]
      [arg] (.cons rfl scopedInvoke .nil)
    | throw <| IO.userError "expected argument throw"
  unless err == 4 do throw <| IO.userError "called method after argument throw"
