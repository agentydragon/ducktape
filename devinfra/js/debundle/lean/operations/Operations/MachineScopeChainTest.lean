module

import Operations.MachineScopeCheck

open CoreJS EsmSplit.Approaches.Operations.MachineScope

private def run (base : Expr) (steps : List (ChainStep Expr)) : IO (Res World.probe Machine.Ret) := do
  let a := Expr.chain base steps false
  unless (check a).isSome do throw (IO.userError "scope checker rejected chain")
  return Machine.run true 128 (.expr ⟨[], .undef, none⟩ a, []) (initialState World.probe 1 [])

public def main : IO Unit := do
  let fail := Expr.call (.func (.mk (.fixed "") .normal false [] [.throw (.num 9)])) []
  let .ok (.val .undef) _ ← run .null [.guard, .get fail, .call [fail]]
    | throw (IO.userError "evaluated a skipped key or argument")
  let .throw (.num thrown) _ ← run .null [.guard, .get fail, .boundary, .call [fail]]
    | throw (IO.userError "short circuit crossed parentheses")

  unless thrown == 9 do throw (IO.userError "wrong throw after parentheses")
  let read := Func.mk (.fixed "") .normal false [] [.ret (.get .this (.str "value"))]
  let receiver := Expr.obj [.init (.str "value") (.num 4), .method (.str "read") read]
  let .ok (.val (.num value)) _ ← run receiver [.guard, .get (.str "read"), .boundary, .guard, .call []]
    | throw (IO.userError "lost method receiver across parentheses")
  unless value == 4 do throw (IO.userError "wrong receiver")
  let .ok (.val .undef) _ ← run receiver [.get (.str "missing"), .guard, .call [fail]]
    | throw (IO.userError "evaluated argument of a missing method")

  let getter := Func.mk (.fixed "") .normal false [] [.throw (.num 3)]
  let .throw (.num err) _ ← run (.obj [.getter (.str "m") getter]) [.get (.str "m"), .guard, .call [fail]]
    | throw (IO.userError "expected getter throw")
  unless err == 3 do throw (IO.userError "evaluated argument before getter")
  let .ok (.val (.num spread)) _ ← run receiver
      [.get (.str "read"), .guard, .call [.spreadArg (.arr [.num 9])]]
    | throw (IO.userError "lost method receiver across spread")
  unless spread == 4 do throw (IO.userError "wrong receiver after spread")
  let pause := Expr.prim .awaitValue [.var "xs"]
  if (check (.chain receiver [.guard, .call [.spreadArg pause]] false)).isSome then
    throw (IO.userError "accepted a suspending spread operand")
