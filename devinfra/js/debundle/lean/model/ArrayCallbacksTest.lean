module

import EsmSplit.CoreJS.Runtime.ECMAScript.Array.ArrayCallbacks
import EsmSplit.CoreJS.Eval

public section

open CoreJS

private def advance (rest : List ArrayCallbacks.Pending) (next : ArrayCallbacks.Next) :=
  (next.1, next.2.toList ++ rest)

private def world : World where
  σ := List ArrayCallbacks.Pending
  init := []
  step := fun _ _ _ state => (.ret .undef, state)
  talk := fun
    | .host fn receiver args false, pending =>
      match ArrayCallbacks.start fn receiver args with
      | some next => advance pending next
      | none => (.unknown s!"unexpected method {fn}", pending)
    | .value value, pending :: rest => advance rest (ArrayCallbacks.resume pending value)
    | .threw value, _ :: rest => (.throw value, rest)
    | .value value, [] => (.done value, [])
    | _, pending => (.unknown "unexpected callback conversation", pending)

private def scenario : M world (List Bool) := do
  let eval := evalExpr 500 ⟨[], .undef, none⟩
  let call := callFn 500
  let array ← eval (.arr [.num 10, .num 20, .num 30])
  discard (deleteProp array (.str "1"))
  let invoke := fun (name : String) args => do
    call (← getProp call array (.str name)) array args
  let index ← eval (.func (.mk (.fixed "index") .method false ["item", "i"] [.ret (.var "i")]))
  let self ← eval (.func (.mk (.fixed "self") .method false [] [.ret .this]))
  let sum ← eval (.func (.mk (.fixed "sum") .method false ["acc", "item"]
    [.ret (.binary .add (.var "acc") (.var "item"))]))
  let receiver ← eval (.obj [])
  let mapped ← invoke "map" [self, receiver]
  let filtered ← invoke "filter" [index]
  let reduced ← invoke "reduce" [sum, .num 2]
  let visited ← invoke "forEach" [index]
  pure [(← getProp call mapped (.str "length")) == .num 3, (← hasProp (.str "1") mapped) == .bool false,
    (← getProp call mapped (.str "2")) == receiver, (← getProp call filtered (.str "length")) == .num 1,
    (← getProp call filtered (.str "0")) == .num 30, reduced == .num 42, visited == .undef]

def main : IO Unit := do
  match scenario (initialState world 1 []) with
  | .ok results _ => for result in results do IO.println (toString result)
  | .unknown reason _ => throw (IO.userError reason.message)
  | _ => throw (IO.userError "array callback traversal did not return")

end
