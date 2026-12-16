module

import Operations.MachineScopeCall

public section

open CoreJS EsmSplit.Approaches.Operations.MachineScope

private def fn (params : List Name) (body : Stmt) : Expr :=
  .func (.mk (.fixed "") .normal false params [body])

private theorem scopedFn {params : List Name} {body : Stmt} : Scoped (fn params body) := by
  intro w e e' agree k l ret
  exact EsmSplit.Approaches.Operations.OrderedGlobalRead.Immediate.eval (.inlineFunc agree) ret

-- Run exactly the expression covered by the supplied scope proof.
private def run (a : Expr) (_ : Scoped a) : Res World.probe Machine.Ret :=
  Machine.run true 128 (.expr ⟨[], .undef, none⟩ a, []) (initialState World.probe 1 [])

def main : IO Unit := do
  let invoke := fn ["f"] (.ret (.call (.var "f") []))
  let callback := fn [] (.ret (.num 7))
  let .ok (.val (.num value)) _ := run (.call invoke [callback])
      (Scoped.call scopedFn (.cons rfl scopedFn .nil))
    | throw <| IO.userError "function argument"
  unless value == 7 do throw <| IO.userError "callback result"

  let first := Expr.call (fn [] (.throw (.num 1))) []
  let second := Expr.call (fn [] (.throw (.num 2))) []
  let .throw (.num err) _ := run (.call first [second])
      (Scoped.call (Scoped.call scopedFn .nil) (.cons rfl (Scoped.call scopedFn .nil) .nil))
    | throw <| IO.userError "callee must throw"
  unless err == 1 do throw <| IO.userError "evaluated argument after callee throw"

  let outer := fn [] (.throw (.num 3))
  let .throw (.num err) _ := run (.call outer [second, first])
      (Scoped.call scopedFn (.cons rfl (Scoped.call scopedFn .nil)
        (.cons rfl (Scoped.call scopedFn .nil) .nil)))
    | throw <| IO.userError "nested argument must throw"
  unless err == 2 do throw <| IO.userError "argument order or invocation after throw"
